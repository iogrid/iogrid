//! Anti-abuse — local pre-flight filters.
//!
//! It holds the bad hosts that `antiabuse-svc` knows, so that the provider can
//! audit, from the local UI bridge, exactly which rules are active on their
//! daemon. `bad_hosts.rs` in `iogrid-core` fetches them while the owner shares
//! the internet of this home. Before that the filter is empty and allows
//! everything: [`InMemoryFilter::lists_age`] says so, and whoever lets strangers
//! out has to ask it.
//!
//! The implementation is intentionally allocation-light: the active ruleset
//! lives behind an `Arc<RwLock<Inner>>` and `check()` only takes the read
//! lock, so SOCKS5 / proxy traffic on the hot path does not contend with the
//! refresh.

#![forbid(unsafe_code)]
#![deny(missing_docs)]

use std::collections::{HashMap, HashSet};
use std::sync::Arc;
use std::time::{Duration, Instant};

use async_trait::async_trait;
use chrono::{DateTime, Utc};
use parking_lot::RwLock;
use serde::{Deserialize, Serialize};
use thiserror::Error;

/// Anti-abuse errors.
#[derive(Debug, Error)]
pub enum AntiAbuseError {
    /// Filter ruleset failed to parse.
    #[error("invalid ruleset: {0}")]
    InvalidRuleset(String),
    /// Failed to refresh from coordinator.
    #[error("ruleset refresh failed: {0}")]
    RefreshFailed(String),
}

/// One filter check verdict.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub enum Verdict {
    /// Traffic is allowed through.
    Allow,
    /// Traffic is allowed but flagged for review.
    Review {
        /// Reason category.
        category: String,
        /// Human-readable detail.
        detail: String,
    },
    /// Traffic is blocked; the daemon will reject the workload.
    Block {
        /// Reason category (`csam`, `phish`, `port`, `destination`, `rate-limit`, …).
        category: String,
        /// Human-readable detail (logged + surfaced in the audit feed).
        detail: String,
    },
}

/// What we're being asked to vet.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct FilterRequest {
    /// Destination URL (including scheme + host + path) OR host:port for SOCKS.
    pub destination_url: String,
    /// Customer id submitting the workload.
    pub customer_id: String,
    /// Optional explicit destination port (for SOCKS5 CONNECT).
    pub port: Option<u16>,
    /// Optional content hash (for CSAM / PhotoDNA-class checks).
    pub content_hash: Option<String>,
}

/// Filter trait — the same surface server-side `antiabuse-svc` exposes.
#[async_trait]
pub trait Filter: Send + Sync {
    /// Check a request.
    async fn check(&self, req: &FilterRequest) -> Result<Verdict, AntiAbuseError>;

    /// Snapshot of the active ruleset (for the local audit UI).
    fn ruleset_snapshot(&self) -> RulesetSnapshot;
}

/// Active ruleset for display in the local UI bridge.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct RulesetSnapshot {
    /// Phish/scam domain blocklist size.
    pub phish_domains: usize,
    /// CSAM hash blocklist size (NCMEC PhotoDNA).
    pub csam_hashes: usize,
    /// Disallowed outbound destination domain patterns (glob suffixes — e.g. `*.chase.com`).
    pub blocked_destinations: Vec<String>,
    /// Disallowed outbound TCP ports.
    pub blocked_ports: Vec<u16>,
    /// Per-customer requests per minute cap (0 = unlimited).
    pub per_customer_rpm: u32,
    /// SHA-256 hex of the ruleset content — compared with coordinator for drift.
    pub ruleset_hash: String,
    /// When the lists were current, by the clock of this computer. `None`:
    /// nobody knows.
    pub last_refreshed_at: Option<DateTime<Utc>>,
}

#[derive(Debug, Default)]
struct Inner {
    snapshot: RulesetSnapshot,
    /// How old the lists were at that moment.
    came: Option<(Instant, Duration)>,
    phish_set: HashSet<String>,
    csam_set: HashSet<String>,
    blocked_ports_set: HashSet<u16>,
    blocked_destination_suffixes: Vec<String>,
    rate_buckets: HashMap<String, (DateTime<Utc>, u32)>, // (window_start, count)
}

/// In-memory filter — used for tests + first-boot before coordinator sync,
/// and as the actual production type (rules ARE in-memory by design).
#[derive(Debug, Default, Clone)]
pub struct InMemoryFilter {
    inner: Arc<RwLock<Inner>>,
}

impl InMemoryFilter {
    /// Build an empty in-memory filter.
    pub fn new() -> Self {
        Self::default()
    }

    /// Replace the active ruleset (atomically).
    pub fn install(
        &self,
        snapshot: RulesetSnapshot,
        phish: HashSet<String>,
        csam: HashSet<String>,
    ) {
        let mut g = self.inner.write();
        g.blocked_ports_set = snapshot.blocked_ports.iter().copied().collect();
        g.blocked_destination_suffixes = snapshot
            .blocked_destinations
            .iter()
            .map(|p| {
                p.trim_start_matches('*')
                    .trim_start_matches('.')
                    .to_lowercase()
            })
            .collect();
        g.came = snapshot
            .last_refreshed_at
            .map(|at| (Instant::now(), since(at)));
        g.snapshot = snapshot;
        g.phish_set = phish;
        g.csam_set = csam;
    }

    /// The same lists are still current, and `age` old.
    pub fn confirm(&self, age: Duration) {
        let mut g = self.inner.write();
        g.came = Some((Instant::now(), age));
        g.snapshot.last_refreshed_at = chrono::Duration::from_std(age)
            .ok()
            .and_then(|age| Utc::now().checked_sub_signed(age));
    }

    /// How old the list of bad hosts is, or `None` without one: then this filter
    /// stops nobody.
    pub fn lists_age(&self) -> Option<Duration> {
        let g = self.inner.read();
        if g.phish_set.is_empty() {
            return None;
        }
        // One clock stands still while this computer sleeps, and the other one can be set back.
        let (came, age) = g.came?;
        let by_the_wall = since(g.snapshot.last_refreshed_at?);
        Some(by_the_wall.max(age.saturating_add(came.elapsed())))
    }

    /// Per-customer rate-limit gate. Sliding 60-second window.
    fn check_rate_limit(&self, customer_id: &str, rpm_cap: u32, now: DateTime<Utc>) -> bool {
        if rpm_cap == 0 {
            return true;
        }
        let mut g = self.inner.write();
        if !g.rate_buckets.contains_key(customer_id) {
            // Whoever is gone leaves nothing behind.
            g.rate_buckets
                .retain(|_, (from, _)| (now - *from).num_seconds() < 60);
        }
        let entry = g
            .rate_buckets
            .entry(customer_id.to_string())
            .or_insert((now, 0));
        if (now - entry.0).num_seconds() >= 60 {
            *entry = (now, 1);
            return true;
        }
        if entry.1 >= rpm_cap {
            return false;
        }
        entry.1 += 1;
        true
    }
}

#[async_trait]
impl Filter for InMemoryFilter {
    async fn check(&self, req: &FilterRequest) -> Result<Verdict, AntiAbuseError> {
        // 1. CSAM hash check.
        if let Some(hash) = req.content_hash.as_deref() {
            if self.inner.read().csam_set.contains(hash) {
                return Ok(Verdict::Block {
                    category: "csam".into(),
                    detail: "content hash matched NCMEC blocklist".into(),
                });
            }
        }
        // 2. Port check (for SOCKS5).
        if let Some(p) = req.port {
            if self.inner.read().blocked_ports_set.contains(&p) {
                return Ok(Verdict::Block {
                    category: "port".into(),
                    detail: format!("destination port {p} is blocked"),
                });
            }
        }
        // 3. Host-based checks.
        let host = host_of(&req.destination_url).map(|h| h.trim_end_matches('.').to_lowercase());
        if let Some(host) = host.as_deref() {
            let g = self.inner.read();
            // The lists name a site without its www, and it is the same site with it.
            let bare = host.strip_prefix("www.").unwrap_or(host);
            if g.phish_set.contains(host) || g.phish_set.contains(bare) {
                return Ok(Verdict::Block {
                    category: "phish".into(),
                    detail: format!("destination host {host} on phish blocklist"),
                });
            }
            for suffix in g.blocked_destination_suffixes.iter() {
                if host == suffix || host.ends_with(&format!(".{suffix}")) {
                    return Ok(Verdict::Block {
                        category: "destination".into(),
                        detail: format!(
                            "destination host {host} matches blocklist pattern *.{suffix}"
                        ),
                    });
                }
            }
        }
        // 4. Per-customer rate-limit.
        let rpm_cap = self.inner.read().snapshot.per_customer_rpm;
        if !self.check_rate_limit(&req.customer_id, rpm_cap, Utc::now()) {
            return Ok(Verdict::Block {
                category: "rate-limit".into(),
                detail: format!("customer {} exceeded {} req/min", req.customer_id, rpm_cap),
            });
        }
        Ok(Verdict::Allow)
    }

    fn ruleset_snapshot(&self) -> RulesetSnapshot {
        self.inner.read().snapshot.clone()
    }
}

fn since(at: DateTime<Utc>) -> Duration {
    (Utc::now() - at).to_std().unwrap_or_default()
}

fn host_of(url: &str) -> Option<&str> {
    let rest = url.split("://").nth(1).unwrap_or(url);
    let after_userinfo = rest.rsplit('@').next().unwrap_or(rest);
    let host = after_userinfo.split('/').next().unwrap_or(after_userinfo);
    // Strip :port if present.
    let host = host.split(':').next().unwrap_or(host);
    if host.is_empty() {
        None
    } else {
        Some(host)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn req(url: &str) -> FilterRequest {
        FilterRequest {
            destination_url: url.into(),
            customer_id: "c1".into(),
            port: None,
            content_hash: None,
        }
    }

    #[tokio::test]
    async fn empty_filter_allows_everything() {
        let f = InMemoryFilter::new();
        assert_eq!(
            f.check(&req("https://example.com/foo")).await.unwrap(),
            Verdict::Allow
        );
    }

    #[tokio::test]
    async fn phish_block_fires() {
        let f = InMemoryFilter::new();
        let mut phish = HashSet::new();
        phish.insert("evil.example".to_string());
        f.install(
            RulesetSnapshot {
                phish_domains: 1,
                ..Default::default()
            },
            phish,
            HashSet::new(),
        );
        for url in [
            "https://evil.example/x",
            "EVIL.example.:443",
            "www.evil.example",
        ] {
            let v = f.check(&req(url)).await.unwrap();
            assert!(matches!(v, Verdict::Block { ref category, .. } if category == "phish"));
        }
    }

    #[tokio::test]
    async fn blocked_destination_pattern_matches_subdomain() {
        let f = InMemoryFilter::new();
        f.install(
            RulesetSnapshot {
                blocked_destinations: vec!["*.chase.com".into()],
                ..Default::default()
            },
            HashSet::new(),
            HashSet::new(),
        );
        let v = f.check(&req("https://login.chase.com/")).await.unwrap();
        assert!(matches!(v, Verdict::Block { category, .. } if category == "destination"));
    }

    #[tokio::test]
    async fn blocked_port_for_socks5() {
        let f = InMemoryFilter::new();
        f.install(
            RulesetSnapshot {
                blocked_ports: vec![25],
                ..Default::default()
            },
            HashSet::new(),
            HashSet::new(),
        );
        let mut r = req("smtp.example.com:25");
        r.port = Some(25);
        let v = f.check(&r).await.unwrap();
        assert!(matches!(v, Verdict::Block { category, .. } if category == "port"));
    }

    #[tokio::test]
    async fn csam_hash_blocks() {
        let f = InMemoryFilter::new();
        let mut csam = HashSet::new();
        csam.insert("deadbeef".to_string());
        f.install(
            RulesetSnapshot {
                csam_hashes: 1,
                ..Default::default()
            },
            HashSet::new(),
            csam,
        );
        let mut r = req("https://x.example/img");
        r.content_hash = Some("deadbeef".into());
        let v = f.check(&r).await.unwrap();
        assert!(matches!(v, Verdict::Block { category, .. } if category == "csam"));
    }

    #[tokio::test]
    async fn rate_limit_blocks_after_cap() {
        let f = InMemoryFilter::new();
        f.install(
            RulesetSnapshot {
                per_customer_rpm: 2,
                ..Default::default()
            },
            HashSet::new(),
            HashSet::new(),
        );
        let r = req("https://example.com");
        for _ in 0..2 {
            assert_eq!(f.check(&r).await.unwrap(), Verdict::Allow);
        }
        let v = f.check(&r).await.unwrap();
        assert!(matches!(v, Verdict::Block { category, .. } if category == "rate-limit"));
        // Another one has a count of their own, and those of a minute ago leave none.
        f.inner.write().rate_buckets.get_mut("c1").unwrap().0 -= chrono::Duration::seconds(60);
        let other = FilterRequest {
            customer_id: "c2".into(),
            ..r
        };
        assert_eq!(f.check(&other).await.unwrap(), Verdict::Allow);
        assert_eq!(f.inner.read().rate_buckets.len(), 1);
    }

    #[test]
    fn lists_are_as_old_as_the_server_says_and_grow_older() {
        let hours = |n: u64| Duration::from_secs(n * 3600);
        let f = InMemoryFilter::new();
        let install = |hosts: &[&str], at| {
            let snapshot = RulesetSnapshot {
                last_refreshed_at: at,
                ..Default::default()
            };
            let hosts = hosts.iter().map(|h| h.to_string()).collect();
            f.install(snapshot, hosts, HashSet::new());
        };
        assert_eq!(f.lists_age(), None, "none has come");
        install(&["evil.example"], None);
        assert_eq!(f.lists_age(), None, "nobody knows from when they are");
        install(&[], Some(Utc::now()));
        assert_eq!(f.lists_age(), None, "nothing is in them");
        install(&["evil.example"], Some(Utc::now() - hours(3)));
        let age = f.lists_age().unwrap();
        assert!(age >= hours(3) && age < hours(4), "{age:?}");
        f.confirm(hours(1));
        let age = f.lists_age().unwrap();
        assert!(age >= hours(1) && age < hours(2), "{age:?}");
        // Somebody sets the clock back, and the lists do not get younger by it.
        f.inner.write().snapshot.last_refreshed_at = Some(Utc::now() + hours(50));
        assert!(f.lists_age().unwrap() >= hours(1));
        // The computer has slept, and only the clock on the wall has gone on.
        f.inner.write().snapshot.last_refreshed_at = Some(Utc::now() - hours(50));
        assert!(f.lists_age().unwrap() >= hours(50));
    }

    #[test]
    fn host_of_strips_scheme_path_and_port() {
        assert_eq!(
            host_of("https://example.com:443/x?y=1"),
            Some("example.com")
        );
        assert_eq!(host_of("example.com:8080"), Some("example.com"));
        assert_eq!(host_of("https://u:p@example.com"), Some("example.com"));
    }
}
