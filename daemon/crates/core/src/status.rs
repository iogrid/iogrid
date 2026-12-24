//! `iogridd status`: does the daemon run, and is it paired?
//!
//! People, the installers and CI ask the same question and get the answer as
//! an exit code, see [`Health::exit_code`].

use std::time::Duration;

use iogrid_transport::identity::IdentityBundle;

use crate::{DaemonConfig, DaemonStateView};

/// Answer to `iogridd status`.
#[derive(Debug, Clone)]
pub enum Health {
    /// The daemon runs with the identity in the state folder.
    Ready(DaemonStateView),
    /// The daemon runs, but not as the machine in the state folder. The text
    /// says why and what to do.
    NotPaired(&'static str),
    /// Nothing answers. The text is the reason.
    NotRunning(String),
}

impl Health {
    /// 0 = running and paired, 3 = not running (as in `systemctl status`),
    /// 4 = running but not paired. 1 and 2 stay free for errors.
    pub fn exit_code(&self) -> i32 {
        match self {
            Health::Ready(_) => 0,
            Health::NotRunning(_) => 3,
            Health::NotPaired(_) => 4,
        }
    }
}

/// True if the state folder holds an identity: the provider id and a readable
/// certificate and key.
pub fn is_paired(cfg: &DaemonConfig) -> bool {
    !cfg.provider_id.trim().is_empty() && IdentityBundle::load(&cfg.state_dir).is_ok()
}

/// Ask the daemon that belongs to this state folder.
pub async fn check(cfg: &DaemonConfig) -> Health {
    let view = match running(cfg).await {
        Ok(view) => view,
        Err(why) => return Health::NotRunning(why),
    };
    if !is_paired(cfg) {
        return Health::NotPaired(if view.provider_id.is_empty() {
            "this machine is not paired; get your command at https://iogrid.org/onboard"
        } else {
            "the running program uses another state folder; pass it with --state-dir"
        });
    }
    if view.provider_id != cfg.provider_id {
        return Health::NotPaired(
            "the program runs with an older identity than the one on disk; restart it",
        );
    }
    Health::Ready(view)
}

/// `GET /state` on the local UI bridge.
async fn running(cfg: &DaemonConfig) -> Result<DaemonStateView, String> {
    let http = reqwest::Client::builder()
        // The bridge is on this machine; a proxy from the environment is not
        // for it.
        .no_proxy()
        .timeout(Duration::from_secs(3))
        .build()
        .map_err(|e| e.to_string())?;
    let mut req = http.get(format!("http://{}/state", cfg.ui_listen));
    if let Ok(Some(token)) = IdentityBundle::load_bearer(&cfg.state_dir) {
        req = req.bearer_auth(token);
    }
    let resp = req
        .send()
        .await
        .map_err(|_| format!("nothing answers on {}", cfg.ui_listen))?;
    if !resp.status().is_success() {
        return Err(format!(
            "{} answers with {}, that is not the program of this state folder",
            cfg.ui_listen,
            resp.status()
        ));
    }
    resp.json()
        .await
        .map_err(|_| format!("another program answers on {}", cfg.ui_listen))
}

#[cfg(test)]
mod tests {
    use super::*;
    use iogrid_ui_bridge::BridgeState;

    const ID: &str = "00000000-0000-0000-0000-000000000001";

    /// A bridge as the daemon serves it, on a free port.
    async fn serve(provider_id: &str, bearer: Option<&str>) -> std::net::SocketAddr {
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let bridge = BridgeState::new(DaemonStateView {
            provider_id: provider_id.into(),
            ..Default::default()
        })
        .with_bearer_token(bearer.map(String::from));
        tokio::spawn(iogrid_ui_bridge::serve(listener, bridge));
        addr
    }

    fn machine(
        dir: &std::path::Path,
        ui_listen: std::net::SocketAddr,
        paired: bool,
    ) -> DaemonConfig {
        if paired {
            let pem = |kind| format!("-----BEGIN {kind}-----\nx\n-----END {kind}-----\n");
            IdentityBundle {
                cert_pem: pem("CERTIFICATE").into_bytes(),
                key_pem: pem("PRIVATE KEY").into_bytes(),
            }
            .save(dir)
            .unwrap();
        }
        DaemonConfig {
            provider_id: if paired { ID.into() } else { String::new() },
            state_dir: dir.to_path_buf(),
            ui_listen,
            ..DaemonConfig::default()
        }
    }

    #[tokio::test]
    async fn running_and_paired_is_zero_also_with_a_bearer() {
        let dir = tempfile::tempdir().unwrap();
        let addr = serve(ID, None).await;
        let cfg = machine(dir.path(), addr, true);
        assert_eq!(check(&cfg).await.exit_code(), 0);

        let addr = serve(ID, Some("secret")).await;
        let cfg = machine(dir.path(), addr, true);
        // Without the bearer it is somebody else's program.
        assert_eq!(check(&cfg).await.exit_code(), 3);
        IdentityBundle::save_bearer(dir.path(), "secret").unwrap();
        assert_eq!(check(&cfg).await.exit_code(), 0);
    }

    #[tokio::test]
    async fn not_running_is_three() {
        let dir = tempfile::tempdir().unwrap();
        // Bound and not listening: nobody answers, and no other test gets the port.
        let held = tokio::net::TcpSocket::new_v4().unwrap();
        held.bind("127.0.0.1:0".parse().unwrap()).unwrap();
        let cfg = machine(dir.path(), held.local_addr().unwrap(), true);
        assert_eq!(check(&cfg).await.exit_code(), 3);
    }

    #[tokio::test]
    async fn running_without_or_with_another_identity_is_four() {
        let dir = tempfile::tempdir().unwrap();
        let addr = serve("", None).await;
        let cfg = machine(dir.path(), addr, false);
        assert_eq!(check(&cfg).await.exit_code(), 4);
        // Paired on disk, but the program was started before that.
        let cfg = machine(dir.path(), addr, true);
        assert_eq!(check(&cfg).await.exit_code(), 4);
        // Another state folder than the one of the running program.
        let addr = serve(ID, None).await;
        let empty = tempfile::tempdir().unwrap();
        let cfg = machine(empty.path(), addr, false);
        assert_eq!(check(&cfg).await.exit_code(), 4);
    }
}
