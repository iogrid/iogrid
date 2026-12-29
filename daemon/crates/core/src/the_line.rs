//! The two ways on which something comes to this computer: the one line over which our service brings requests
//! (docs/contracts/line-v1.md), for the owner's own devices, for customers' programs and for help with signing in, and
//! beside it the direct way of the owner's own devices (docs/adr/0024). Both ways of the devices wait for the owner's
//! one yes.

use std::future::Future;
use std::sync::Arc;

use iogrid_line::{own_devices, Helps, Share};
use iogrid_routing::EgressGuard;
use iogrid_scheduler::SchedulerHandle;
use tokio::sync::watch;

use crate::{authorization, provider_token, vpn_wiring, why_paused, DaemonConfig};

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

/// A device of the owner comes straight to this computer. It can while the guard has the owner's yes, which
/// [`own_devices::keep`] gives and takes, and only when our service offers it. Until the first yes nothing is made.
pub(crate) async fn direct_way(config: DaemonConfig, guard: Arc<EgressGuard>) {
    let mut on = guard.own_devices();
    if on.wait_for(|on| *on).await.is_err() {
        return;
    }
    let key = match vpn_wiring::load_or_generate_wg_private_key(&config.state_dir) {
        Ok(key) => key.to_bytes(),
        Err(error) => {
            return tracing::error!(%error, "no key, so the owner's own devices cannot come directly");
        }
    };
    let mut status = iogrid_home_vpn::start(
        iogrid_home_vpn::Config {
            server: config.coordinator_url.clone(),
            state: config.state_dir.join("own-devices.json"),
            credential: Arc::new(move || provider_token(&config)),
            key,
            version: env!("CARGO_PKG_VERSION").into(),
            outside: guard,
            clock: iogrid_home_vpn::Clock::default(),
        },
        on,
        || async {},
    );
    let mut was = (0, 0);
    while status.changed().await.is_ok() {
        // How many there are, never which ones or where they go.
        let now = status.borrow_and_update().clone();
        let here = now.devices.iter().filter(|d| d.direct.is_some());
        let direct = here.clone().filter(|d| d.direct == Some(true));
        let is = (here.count(), direct.count());
        if is != was {
            tracing::info!(here = is.0, directly = is.1, "the owner's own devices");
            was = is;
        }
    }
}

#[cfg(test)]
mod tests {
    use std::time::Duration;

    use tokio::io::{AsyncBufReadExt, AsyncWriteExt, BufReader};
    use tokio::sync::mpsc;

    use super::*;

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

    #[tokio::test]
    async fn both_ways_wait_for_the_owners_one_yes() {
        let (coordinator_url, mut asked) = service().await;
        let dir = tempfile::tempdir().unwrap();
        let config = DaemonConfig {
            coordinator_url,
            provider_id: "00000000-0000-0000-0000-000000000001".into(),
            state_dir: dir.path().into(),
            ..DaemonConfig::default()
        };
        let key = rcgen::KeyPair::generate_for(&rcgen::PKCS_ECDSA_P256_SHA256).unwrap();
        std::fs::write(dir.path().join("key.pem"), key.serialize_pem()).unwrap();
        let guard = Arc::new(EgressGuard::new(&config.coordinator_url, None));
        let scheduler = SchedulerHandle::new(config.scheduler());
        let (_share, keeps) = of_this_computer(&config, guard.clone(), scheduler, None);
        let mut both = tokio::task::JoinSet::new();
        both.spawn(keeps);
        both.spawn(direct_way(config, guard.clone()));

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
}
