//! The two ways on which something comes to this computer: the one line over which our service brings requests
//! (docs/contracts/line-v1.md), for the owner's own devices, for customers' programs and for help with signing in, and
//! beside it the direct way of the owner's own devices (docs/adr/0024). Both ways of the devices wait for the owner's
//! one yes. Guests come by the direct way as well, after a yes of their own (docs/adr/0033).

use std::future::Future;
use std::sync::Arc;
use std::time::Duration;

use iogrid_anti_abuse::Filter;
use iogrid_home_vpn::{ForGuests, Open, Status};
use iogrid_line::{own_devices, Helps, Share};
use iogrid_routing::peer_binder;
use iogrid_routing::EgressGuard;
use iogrid_scheduler::SchedulerHandle;
use tokio::sync::watch;
use tokio::task::JoinSet;

use crate::sharing::{Counts, Sharing};
use crate::{
    authorization, coordinator_http, provider_token, vpn_wiring, why_paused, DaemonConfig,
};

/// How often our service hears how much guests have moved.
const TELLS: Duration = Duration::from_secs(60);

/// The share of the line that customers' programs have, and what keeps it open while somebody wants it. `help` is
/// asked over the same line, and wants it while it is switched on.
pub(crate) fn of_this_computer(
    config: &DaemonConfig,
    guard: Arc<EgressGuard>,
    scheduler: SchedulerHandle,
    help: Option<Arc<dyn Helps>>,
) -> (Share, impl Future<Output = ()>) {
    let (up, stands) = watch::channel(false);
    let (share, others) = Share::new(stands, help.as_ref().map(|help| help.place()));
    let (base, credential) = (config.coordinator_url.clone(), authorization(config));
    let state_dir = config.state_dir.clone();
    let keeps = async move {
        // Without one nothing of this works, and the log has said so.
        let Some(credential) = credential else { return };
        let paused = move || why_paused(&scheduler).is_some();
        own_devices::keep(state_dir, guard, paused, Some(others), move |door, end| {
            let (base, credential) = (base.clone(), credential.clone());
            let (help, up) = (help.clone(), up.clone());
            async move {
                // `true`: another program has the line, and the log has said so.
                let _ = iogrid_line::keep_open(base, credential, Some(door), help, up, end).await;
            }
        })
        .await;
    };
    (share, keeps)
}

/// A device of the owner comes straight to this computer, and a guest. They can while the owner's yes to each of them
/// counts, which [`own_devices::keep`] and [`Sharing::keep`] give and take, and only when our service offers it. Until
/// the first yes nothing is made.
pub(crate) async fn direct_way(
    config: DaemonConfig,
    guard: Arc<EgressGuard>,
    lists: Arc<dyn Filter>,
    sharing: Arc<Sharing>,
) {
    let (mut on, mut shares) = (guard.own_devices(), sharing.opens());
    let over = tokio::select! {
        over = async { on.wait_for(|on| *on).await.is_err() } => over,
        over = async { shares.wait_for(Open::any).await.is_err() } => over,
    };
    if over {
        return;
    }
    let key = match vpn_wiring::load_or_generate_wg_private_key(&config.state_dir) {
        Ok(key) => key.to_bytes(),
        Err(error) => {
            return tracing::error!(%error, "no key, so nobody can come directly");
        }
    };
    let (opens, open) = watch::channel(Open::default());
    let (stops, told) = (sharing.clone(), config.clone());
    let mut status = iogrid_home_vpn::start(
        iogrid_home_vpn::Config {
            server: config.coordinator_url.clone(),
            state: config.state_dir.join("own-devices.json"),
            credential: Arc::new(move || provider_token(&config)),
            key,
            version: env!("CARGO_PKG_VERSION").into(),
            outside: guard.clone(),
            outside_for_guests: Arc::new(ForGuests { guard, lists }),
            stop: Arc::new(move || stops.stop()),
            clock: iogrid_home_vpn::Clock::default(),
        },
        open,
        || async {},
    );
    let mut tells = JoinSet::new();
    tells.spawn(tell_how_much(told, status.clone()));
    let mut was = (0, 0);
    loop {
        opens.send_replace(Open {
            own: *on.borrow_and_update(),
            ..*shares.borrow_and_update()
        });
        tokio::select! {
            changed = on.changed() => if changed.is_err() {
                return;
            },
            changed = shares.changed() => if changed.is_err() {
                return;
            },
            changed = status.changed() => if changed.is_err() {
                return;
            },
        }
        // How many there are, never which ones or where they go.
        let now = status.borrow_and_update().clone();
        sharing.hears(&now);
        let here = now.devices.iter().filter(|d| d.direct.is_some());
        let direct = here.clone().filter(|d| d.direct == Some(true));
        let is = (here.count(), direct.count());
        if is != was {
            tracing::info!(here = is.0, directly = is.1, "the owner's own devices");
            was = is;
        }
    }
}

/// Our service hears once a minute how much guests have moved, when that has changed: the free share of somebody at the
/// VPN is counted by it. Totals, so a report that is lost or comes twice changes nothing.
async fn tell_how_much(config: DaemonConfig, mut status: watch::Receiver<Status>) {
    let http = coordinator_http(&config);
    let base = config.coordinator_url.trim_end_matches('/');
    let url = format!("{base}/v1/vpn/providers/{}/traffic", config.provider_id);
    let (mut counts, mut tells) = (Counts::default(), JoinSet::new());
    let mut minute = tokio::time::interval(TELLS);
    minute.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Delay);
    loop {
        tokio::select! {
            changed = status.changed() => {
                if changed.is_err() {
                    return;
                }
                counts.see(&status.borrow_and_update().guests);
            }
            _ = minute.tick(), if tells.is_empty() => {
                if let Some(report) = counts.report() {
                    let (http, url) = (http.clone(), url.clone());
                    tells.spawn(async move {
                        let told = peer_binder::tell(&http, &url, &report).await;
                        if let Err(error) = &told {
                            tracing::debug!(%error, "how much guests have moved is told later");
                        }
                        told.is_ok().then_some(report)
                    });
                }
            }
            Some(told) = tells.join_next() => {
                if let Ok(Some(report)) = told {
                    counts.arrived(&report);
                }
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use tokio::io::{AsyncBufReadExt, AsyncWriteExt, BufReader};
    use tokio::sync::mpsc;

    use super::*;
    use crate::sharing::{self, Here, Network, Senses};

    /// A service that has neither way: it says so, and which address was asked for.
    async fn service() -> (String, mpsc::UnboundedReceiver<String>) {
        let on = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}", on.local_addr().unwrap());
        let (tell, asked) = mpsc::unbounded_channel();
        tokio::spawn(async move {
            while let Ok((mut socket, _)) = on.accept().await {
                let mut lines = BufReader::new(&mut socket).lines();
                let first = lines.next_line().await.unwrap().unwrap_or_default();
                while lines
                    .next_line()
                    .await
                    .unwrap()
                    .is_some_and(|l| !l.is_empty())
                {}
                let path = first.split(' ').nth(1).unwrap_or_default().to_owned();
                let _ = tell.send(path);
                let no =
                    b"HTTP/1.1 404 Not Found\r\ncontent-length: 0\r\nconnection: close\r\n\r\n";
                let _ = socket.write_all(no).await;
            }
        });
        (url, asked)
    }

    struct AtHome;

    impl Senses for AtHome {
        fn address(&self) -> Option<std::net::IpAddr> {
            Some(std::net::Ipv4Addr::LOCALHOST.into())
        }

        fn look(&self) -> Here {
            let network = Network::Router("a4:2b:b0:01:02:03".into());
            let battery = false;
            Here { network, battery }
        }
    }

    /// A paired computer with both ways, and what it is asked for.
    async fn computer(
        dir: &std::path::Path,
    ) -> (
        Arc<EgressGuard>,
        Arc<Sharing>,
        JoinSet<()>,
        mpsc::UnboundedReceiver<String>,
    ) {
        let (coordinator_url, asked) = service().await;
        let config = DaemonConfig {
            coordinator_url,
            provider_id: "00000000-0000-0000-0000-000000000001".into(),
            state_dir: dir.into(),
            ..DaemonConfig::default()
        };
        let key = rcgen::KeyPair::generate_for(&rcgen::PKCS_ECDSA_P256_SHA256).unwrap();
        std::fs::write(dir.join("key.pem"), key.serialize_pem()).unwrap();
        let guard = Arc::new(EgressGuard::new(&config.coordinator_url, None));
        let scheduler = SchedulerHandle::new(config.scheduler());
        let (_share, keeps) = of_this_computer(&config, guard.clone(), scheduler, None);
        let lists = iogrid_anti_abuse::InMemoryFilter::new();
        let sharing = Sharing::new(dir, guard.clone(), Arc::new(AtHome), || false);
        let sharing = Arc::new(sharing);
        let mut all = JoinSet::new();
        all.spawn(keeps);
        all.spawn(sharing.clone().keep(|_| {}));
        all.spawn(direct_way(
            config,
            guard.clone(),
            Arc::new(lists),
            sharing.clone(),
        ));
        (guard, sharing, all, asked)
    }

    #[tokio::test]
    async fn both_ways_wait_for_the_owners_one_yes() {
        let dir = tempfile::tempdir().unwrap();
        let (guard, _sharing, _all, mut asked) = computer(dir.path()).await;
        let soon = tokio::time::timeout(Duration::from_millis(1500), asked.recv());
        assert!(soon.await.is_err(), "nobody is asked before the yes");
        assert_eq!(std::fs::read_dir(dir.path()).unwrap().count(), 1);

        own_devices::choose(dir.path(), true).unwrap();
        let mut want = vec![iogrid_line::PATH.to_owned(), "/v1/vpn/way".to_owned()];
        while !want.is_empty() {
            let path = tokio::time::timeout(Duration::from_secs(10), asked.recv());
            let path = path.await.expect("both ways are asked for").unwrap();
            want.retain(|w| *w != path);
        }
        assert!(guard.lets_own_devices());

        own_devices::choose(dir.path(), false).unwrap();
        let no = tokio::time::timeout(Duration::from_secs(5), guard.no_own_devices());
        no.await.expect("a no is heard at once");
    }

    #[tokio::test]
    async fn guests_come_by_the_direct_way_alone_and_after_a_yes_of_their_own() {
        let dir = tempfile::tempdir().unwrap();
        let (guard, sharing, _all, mut asked) = computer(dir.path()).await;
        let mut opens = sharing.opens();
        sharing::yes(dir.path(), &AtHome).unwrap();
        let mut comes_to = async |guests: bool| {
            let wait = opens.wait_for(|o| o.guests.is_some() == guests);
            let wait = tokio::time::timeout(Duration::from_secs(5), wait);
            wait.await.unwrap().unwrap();
        };
        comes_to(true).await;
        assert!(guard.lets_guests() && !guard.lets_own_devices());
        let path = tokio::time::timeout(Duration::from_secs(10), asked.recv()).await;
        assert_eq!(path.unwrap().as_deref(), Some("/v1/vpn/way"));

        sharing::no(dir.path()).unwrap();
        comes_to(false).await;
        assert!(!guard.lets_guests());
        assert!(asked.try_recv().is_err(), "the other way is not theirs");
    }
}
