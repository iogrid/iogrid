//! The hosts that no guest reaches through this home, because of fraud or abuse
//! (docs/adr/0033-a-home-is-a-place-of-the-vpn.md).
//!
//! This computer has the whole list, so nobody is asked where a guest wants to go. While the owner shares, it asks our
//! server every few minutes whether that list is still the same. Without one, or with one that is too old
//! ([`are_current`]), [`crate::sharing::Sharing`] lets nobody in.

use std::sync::Arc;
use std::time::{Duration, Instant};

use anyhow::{ensure, Context};
use chrono::Utc;
use iogrid_anti_abuse::{Filter, InMemoryFilter, RulesetSnapshot};
use serde::Deserialize;

use crate::{coordinator_http, sharing, DaemonConfig};

/// Our server loads its lists every few hours, so then they have not come for more than a day.
const TOO_OLD: Duration = Duration::from_secs(2 * 24 * 3600);
/// After an answer that was none, and never more often.
const AGAIN: Duration = Duration::from_millis(if cfg!(test) { 200 } else { 60_000 });
const LOOKS: Duration = Duration::from_millis(if cfg!(test) { 50 } else { 1000 });
const PATIENCE: Duration = Duration::from_secs(60);
/// A list of today is less than a tenth of that.
const MOST: usize = 16 << 20;

/// What our server answers. It leaves the names out when they are those that we have.
#[derive(Deserialize)]
struct List {
    hash: String,
    age_secs: u32,
    #[serde(default)]
    hosts: Vec<String>,
    /// With everything below them.
    #[serde(default)]
    domains: Vec<String>,
}

/// Whether strangers may go out with these lists.
pub(crate) fn are_current(lists: &InMemoryFilter) -> bool {
    lists.lists_age().is_some_and(|age| age < TOO_OLD)
}

/// Keeps the lists current while the owner shares. Never returns.
pub(crate) async fn keep(config: DaemonConfig, lists: Arc<InMemoryFilter>) {
    let http = coordinator_http(&config);
    let base = config.coordinator_url.trim_end_matches('/');
    let url = format!("{base}/v1/vpn/providers/{}/bad-hosts", config.provider_id);
    let every = Duration::from_secs(config.filter_refresh_secs).max(AGAIN);
    let mut next = Instant::now();
    loop {
        if sharing::chosen(&config.state_dir) && next <= Instant::now() {
            let asked = tokio::time::timeout(PATIENCE, ask(&http, &url, &lists)).await;
            let wait = match asked.context("no answer in time").and_then(|got| got) {
                Ok(()) => every,
                Err(error) => {
                    tracing::warn!(
                        error = format!("{error:#}"),
                        "the list of bad hosts did not come"
                    );
                    AGAIN
                }
            };
            next = Instant::now() + wait;
        }
        tokio::time::sleep(LOOKS).await;
    }
}

async fn ask(http: &reqwest::Client, url: &str, lists: &InMemoryFilter) -> anyhow::Result<()> {
    let have = lists.ruleset_snapshot().ruleset_hash;
    let answer = http.get(url).query(&[("have", &have)]).send().await?;
    let mut answer = answer.error_for_status()?;
    let mut text = Vec::new();
    while let Some(piece) = answer.chunk().await? {
        ensure!(text.len() + piece.len() <= MOST, "it is too long");
        text.extend_from_slice(&piece);
    }
    let List {
        hash,
        age_secs,
        hosts,
        domains,
    } = serde_json::from_slice(&text)?;
    let age = Duration::from_secs(age_secs.into());
    if !hash.is_empty() && hash == have {
        lists.confirm(age);
        return Ok(());
    }
    ensure!(!hash.is_empty() && !hosts.is_empty(), "nothing is in it");
    let snapshot = RulesetSnapshot {
        phish_domains: hosts.len(),
        blocked_destinations: domains,
        ruleset_hash: hash,
        last_refreshed_at: Some(Utc::now() - age),
        ..Default::default()
    };
    tracing::info!(hosts = hosts.len(), ?age, "a new list of bad hosts");
    lists.install(snapshot, hosts.into_iter().collect(), Default::default());
    Ok(())
}

#[cfg(test)]
mod tests {
    use std::collections::HashMap;

    use axum::extract::{Query, State};
    use axum::http::StatusCode;
    use iogrid_anti_abuse::{FilterRequest, Verdict};
    use iogrid_routing::EgressGuard;
    use parking_lot::Mutex;

    use super::*;
    use crate::sharing::{tests::AtHome, Sharing};

    /// What our server says now, and which list each computer said that it has.
    #[derive(Default)]
    struct Service {
        says: Mutex<Option<&'static str>>,
        asked: Mutex<Vec<String>>,
    }

    async fn answers(
        State(service): State<Arc<Service>>,
        Query(asks): Query<HashMap<String, String>>,
    ) -> Result<&'static str, StatusCode> {
        service.asked.lock().push(asks["have"].clone());
        service.says.lock().ok_or(StatusCode::SERVICE_UNAVAILABLE)
    }

    /// The owner says yes before there is a list, one comes, and then no newer one: guests are in only with one that
    /// is young enough.
    #[tokio::test]
    async fn guests_come_only_with_lists_that_are_there_and_young_enough() {
        let service = Arc::new(Service::default());
        let app = axum::Router::new()
            .route(
                "/v1/vpn/providers/pc-1/bad-hosts",
                axum::routing::get(answers),
            )
            .with_state(service.clone());
        let on = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let dir = tempfile::tempdir().unwrap();
        let config = DaemonConfig {
            coordinator_url: format!("http://{}", on.local_addr().unwrap()),
            provider_id: "pc-1".into(),
            state_dir: dir.path().into(),
            filter_refresh_secs: 0,
            ..DaemonConfig::default()
        };
        let mut all = tokio::task::JoinSet::new();
        all.spawn(async move { axum::serve(on, app).await.unwrap() });
        let guard = Arc::new(EgressGuard::new(&config.coordinator_url, None));
        let lists = Arc::new(InMemoryFilter::new());
        let senses = Arc::new(AtHome);
        let sharing = Sharing::new(dir.path(), guard.clone(), senses, lists.clone(), || false);
        let (sharing, words) = (Arc::new(sharing), Arc::new(Mutex::new(String::new())));
        let (keeps, tells) = (sharing.clone(), words.clone());
        all.spawn(async move { keeps.keep(move |now| *tells.lock() = now).await });
        all.spawn(keep(config, lists.clone()));
        let until = async |what: &str, is: &dyn Fn() -> bool| {
            let began = Instant::now();
            while !is() {
                assert!(began.elapsed() < Duration::from_secs(10), "{what}");
                tokio::time::sleep(Duration::from_millis(20)).await;
            }
        };
        let waits = || words.lock().contains("list of fraud sites") && !guard.lets_guests();

        tokio::time::sleep(Duration::from_millis(300)).await;
        assert!(service.asked.lock().is_empty(), "nobody shares");
        sharing::yes(dir.path(), &AtHome).unwrap();
        until("it waits for the lists", &waits).await;
        until("it asks again", &|| service.asked.lock().len() > 2).await;
        assert!(waits() && sharing.opens().borrow().waits == Some("lists"));

        for nothing in [
            r#"{"hash":"","age_secs":0,"hosts":["evil.example"]}"#,
            r#"{"hash":"none","age_secs":0}"#,
            r#"{"hash":"no-age","hosts":["evil.example"]}"#,
        ] {
            *service.says.lock() = Some(nothing);
            let so_far = service.asked.lock().len();
            until("it asks", &|| service.asked.lock().len() > so_far + 1).await;
            assert!(lists.lists_age().is_none(), "{nothing}");
        }

        let one = r#"{"hash":"one","age_secs":100,"hosts":["evil.example"],"domains":["closed.example"]}"#;
        *service.says.lock() = Some(one);
        until("guests come", &|| guard.lets_guests()).await;
        for (to, free) in [
            ("evil.example", false),
            ("www.closed.example", false),
            ("good.example", true),
        ] {
            let asked = FilterRequest {
                destination_url: to.into(),
                customer_id: "a guest".into(),
                port: None,
                content_hash: None,
            };
            let says = lists.check(&asked).await.unwrap();
            assert_eq!(says == Verdict::Allow, free, "{to}");
        }
        until("it says what it has", &|| {
            service
                .asked
                .lock()
                .last()
                .is_some_and(|have| have == "one")
        })
        .await;

        // Our server has loaded nothing for two days, and then something at last.
        *service.says.lock() = Some(r#"{"hash":"one","age_secs":172800}"#);
        until("guests are out", &waits).await;
        *service.says.lock() = Some(r#"{"hash":"one","age_secs":5}"#);
        until("they come again", &|| guard.lets_guests()).await;
    }
}
