//! `iogridd status`: does the daemon run, and is it paired?
//!
//! People, the installers and CI ask the same question and get the answer as
//! an exit code, see [`Health::exit_code`].

use std::time::Duration;

use iogrid_transport::identity::IdentityBundle;
use iogrid_ui_bridge::Free;
use iogrid_workload_ios::RunnerChoice;

use crate::{DaemonConfig, DaemonStateView};

/// What a person reads after `iogridd pause`.
pub const PAUSED: &str = "Paused: this machine takes nothing new, also after a restart. A build \
                          or a connection that is open for a customer goes on to its end. A \
                          phone closes within some minutes, and whoever is at it reads that \
                          before. Programs of customers end now, and so does the way out for \
                          your own iPhone. To go on: iogridd resume";
/// What a person reads after `iogridd resume`.
pub const RESUMED: &str = "This machine works again.";

/// How `iogridd free` ends when somebody still works here. The installer waits then, and takes every
/// other code for a program that does not know the question.
pub const BUSY: i32 = 5;

/// Answer to `iogridd status`.
#[derive(Debug, Clone)]
pub enum Health {
    /// The daemon runs with the identity in the state folder.
    Ready(Box<DaemonStateView>),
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

/// What the line about builds speaks of. The installer looks for these words. `small`: this Mac
/// has the memory for Android phones alone.
fn what_runs(runner: RunnerChoice, android: bool, small: bool) -> &'static str {
    match runner {
        // The owner's own apps, without a virtual machine: the memory is no limit there.
        RunnerChoice::Native => "iOS builds",
        _ if small => "Android phones",
        RunnerChoice::Off if android => "Android builds",
        _ => "iOS builds",
    }
}

/// What a person reads after `iogridd status`, and the exit code.
pub async fn report(cfg: &DaemonConfig) -> (String, i32) {
    let health = check(cfg).await;
    let mut words = match &health {
        Health::Ready(view) => {
            let mut words = format!(
                "iogridd {} runs and is paired as provider {}",
                view.version, view.provider_id
            );
            match view.pause_reason.as_deref() {
                Some(reason) => {
                    if let Some(why) = why_it_waits(reason, view.wanted_back, cfg.share_connection)
                    {
                        words += &format!("\n{why}");
                    }
                }
                None => words += &format!(" ({})", view.state),
            }
            if !cfg.account.is_empty() {
                words += &format!("\naccount: {}", cfg.account);
            }
            if !cfg.share_connection && !cfg.vpn.vpn_svc_url.trim().is_empty() {
                words += "\nVPN exit: closed, because you do not share this connection. To switch that on, ";
                words += how_to_share();
            }
            if !view.ios_builds.is_empty() {
                let small = cfg.ios_settings().is_for_phones_only();
                let what = what_runs(cfg.ios_runner, cfg.android_builds, small);
                words += &format!("\n{what}: {}", view.ios_builds);
            }
            if !view.programs.is_empty() {
                words += &format!("\nprograms: {}", view.programs);
            }
            if !view.sharing.is_empty() {
                words += &format!("\nshare my internet: {}", view.sharing);
            }
            if !view.here.is_empty() {
                // The installer looks for the first words.
                words += &format!("\nrunning for customers: {}", view.here);
            }
            if let Some(key) = iogrid_workload_ios::key_in_use(&cfg.state_dir) {
                words += &format!("\nkey under the results of builds: {key}");
            }
            if !view.update.is_empty() {
                words += &format!("\n{}", view.update);
            }
            words
        }
        Health::NotPaired(why) => format!("iogridd runs, but {why}"),
        Health::NotRunning(why) => format!("iogridd does not run: {why}"),
    };
    if !matches!(health, Health::Ready(_)) {
        let paired = if is_paired(cfg) {
            "paired"
        } else {
            "not paired"
        };
        words += &format!("\nstate folder: {} ({paired})", cfg.state_dir.display());
    }
    (words, health.exit_code())
}

fn how_to_share() -> &'static str {
    #[cfg(target_os = "linux")]
    if crate::container::is_here() {
        return "run: docker exec iogrid iogridd configure --share-connection yes";
    }
    "run the install command with IOGRID_VPN=1"
}

/// Only the first two are a pause for the owner. The others hold back traffic and no
/// builds, so they say nothing about a machine that `shares` no connection. The reasons are
/// those of [`iogrid_scheduler::PauseReason::slug`].
fn why_it_waits(reason: &str, wanted_back: bool, shares: bool) -> Option<String> {
    let why = match reason {
        "manually_paused" => {
            let paused = "You have paused this machine: it takes nothing new. A build or a \
                          connection goes on to its end, a phone closes within some minutes. \
                          To go on: iogridd resume";
            return Some(paused.into());
        }
        "operations_pause" if !wanted_back => {
            let paused = "iogrid has paused this machine: it takes nothing new now, and what is \
                          open goes on to its end";
            return Some(paused.into());
        }
        "operations_pause" => {
            let paused = "This machine is paused on the website: it takes nothing new. A build \
                          or a connection goes on to its end, a phone closes within some \
                          minutes";
            return Some(paused.into());
        }
        "user_active" => "somebody uses this machine (idle_only)",
        "cpu_cap" => "its processors are busy (cpu_cap_pct)",
        "memory_cap" => "its memory is full, or iogridd has as much as you allow (memory_cap_pct)",
        "bandwidth_cap" => "what you give in a month is used up (bandwidth_cap_gb)",
        "outside_calendar" => "this is not one of the hours that you have set (calendar)",
        other => other,
    };
    shares.then(|| format!("Traffic waits now: {why}"))
}

/// Pause this machine or let it go on, through the web interface of the daemon that
/// belongs to this state folder.
pub async fn pause(cfg: &DaemonConfig, on: bool) -> Result<(), String> {
    let pause = serde_json::json!({ "manual_pause": on });
    say(cfg, "config", &pause).await.map(drop)
}

/// Take the new version that is there. Returns what the owner reads.
pub async fn update(cfg: &DaemonConfig) -> Result<String, String> {
    say(cfg, "update", &serde_json::Value::Null).await
}

/// Take nothing new for some minutes, and hear whether somebody is still here.
pub async fn free(cfg: &DaemonConfig) -> Result<Free, String> {
    let answer = say(cfg, "free", &serde_json::Value::Null).await?;
    serde_json::from_str(&answer).map_err(|e| e.to_string())
}

/// What `iogridd free` prints, and its exit code.
pub fn whether_free(free: &Free) -> (&str, i32) {
    (&free.here, if free.free { 0 } else { BUSY })
}

/// Say something to the daemon that belongs to this state folder.
async fn say(cfg: &DaemonConfig, what: &str, how: &serde_json::Value) -> Result<String, String> {
    let ask = local_client()?.post(format!("http://{}/{what}", cfg.ui_listen));
    match with_bearer(ask, cfg).json(how).send().await {
        Ok(answer) if answer.status().is_success() => {
            answer.text().await.map_err(|e| e.to_string())
        }
        Ok(answer) => Err(format!(
            "{} answers with {}",
            cfg.ui_listen,
            answer.status()
        )),
        Err(_) => Err(format!("nothing answers on {}", cfg.ui_listen)),
    }
}

fn local_client() -> Result<reqwest::Client, String> {
    let http = reqwest::Client::builder()
        // The bridge is on this machine; a proxy from the environment is not
        // for it.
        .no_proxy()
        .timeout(Duration::from_secs(3));
    http.build().map_err(|e| e.to_string())
}

fn with_bearer(ask: reqwest::RequestBuilder, cfg: &DaemonConfig) -> reqwest::RequestBuilder {
    match IdentityBundle::load_bearer(&cfg.state_dir) {
        Ok(Some(token)) => ask.bearer_auth(token),
        _ => ask,
    }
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
    Health::Ready(Box::new(view))
}

/// `GET /state` on the local UI bridge.
async fn running(cfg: &DaemonConfig) -> Result<DaemonStateView, String> {
    let ask = local_client()?.get(format!("http://{}/state", cfg.ui_listen));
    let resp = with_bearer(ask, cfg)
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
        let view = DaemonStateView {
            provider_id: provider_id.into(),
            ..Default::default()
        };
        serve_view(view, bearer).await
    }

    async fn serve_view(view: DaemonStateView, bearer: Option<&str>) -> std::net::SocketAddr {
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let bridge = BridgeState::new(view).with_bearer_token(bearer.map(String::from));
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

    /// Customers refuse the results when the key is another one than they know. The owner
    /// sees here which one it is, and since when.
    #[tokio::test]
    async fn the_owner_sees_the_key_under_the_results() {
        let dir = tempfile::tempdir().unwrap();
        let addr = serve(ID, None).await;
        let cfg = machine(dir.path(), addr, true);
        let (words, _) = report(&cfg).await;
        assert!(!words.contains("key"), "nothing has asked for one: {words}");
        assert!(!dir.path().join(iogrid_workload_ios::KEY_FILE).exists());

        iogrid_workload_ios::public_key(dir.path()).unwrap();
        let key = iogrid_workload_ios::key_in_use(dir.path()).unwrap();
        assert!(
            key.starts_with("SHA256:") && key.contains(", made 20"),
            "{key}"
        );
        let (words, _) = report(&cfg).await;
        let line = format!("\nkey under the results of builds: {key}");
        assert!(words.ends_with(&line), "{words}");
    }

    #[test]
    fn a_small_mac_speaks_of_phones_unless_it_builds_for_its_owner() {
        use RunnerChoice::{Native, Off, Tart};
        for (runner, android, small, what) in [
            (Tart, true, true, "Android phones"),
            (Tart, false, true, "Android phones"),
            (Off, true, true, "Android phones"),
            (Native, false, true, "iOS builds"),
            (Native, true, true, "iOS builds"),
            (Tart, true, false, "iOS builds"),
            (Off, true, false, "Android builds"),
            (Native, false, false, "iOS builds"),
        ] {
            let case = format!("{runner:?}, Android {android}, small {small}");
            assert_eq!(what_runs(runner, android, small), what, "{case}");
        }
    }

    #[tokio::test]
    async fn only_a_pause_is_called_a_pause() {
        use crate::SchedPauseReason as Reason;
        let dir = tempfile::tempdir().unwrap();
        let stopped = "iogrid has paused this machine: it takes nothing new now, and what is open \
                       goes on to its end";
        for (reason, words) in [
            (Reason::OperationsPause, stopped),
            (Reason::UserActive, "Traffic waits now: somebody uses"),
            (Reason::CpuCapReached, "Traffic waits now: its processors"),
            (Reason::MemoryCapReached, "Traffic waits now: its memory"),
            (
                Reason::BandwidthCapReached,
                "Traffic waits now: what you give",
            ),
            (
                Reason::OutsideCalendarWindow,
                "Traffic waits now: this is not",
            ),
            (Reason::ManuallyPaused, "You have paused this machine"),
            (
                Reason::OperationsPause,
                "This machine is paused on the website",
            ),
        ] {
            let view = DaemonStateView {
                provider_id: ID.into(),
                state: "paused".into(),
                pause_reason: Some(reason.slug().into()),
                wanted_back: words != stopped,
                ..Default::default()
            };
            let mut cfg = machine(dir.path(), serve_view(view, None).await, true);
            // No traffic waits where there is none.
            let (said, _) = report(&cfg).await;
            assert_eq!(said.lines().count() == 1, words.starts_with("Traffic"));
            cfg.vpn.vpn_svc_url = "https://api.example".into();
            let (said, _) = report(&cfg).await;
            assert!(said.contains("VPN exit: closed"), "{said}");
            cfg.share_connection = true;
            let (said, code) = report(&cfg).await;
            assert!(!said.contains("VPN exit"), "{said}");
            let second = said.lines().nth(1).unwrap();
            assert!(second.starts_with(words), "{reason:?}: {said}");
            assert_eq!(
                said.contains("paused"),
                !second.starts_with("Traffic"),
                "{said}"
            );
            assert_eq!(code, 0);
            // What is open is not cut, so no sentence says that there is no traffic any more.
            for says in [second, PAUSED] {
                let traffic = says.starts_with("Traffic");
                assert_eq!(says.contains("goes on to its end"), !traffic, "{says}");
                let closes = says.contains("phone closes within some minutes");
                assert_eq!(closes, !traffic && says != stopped, "{says}");
            }
        }
    }

    #[tokio::test]
    async fn the_owner_can_pause_it_from_the_command_line() {
        let dir = tempfile::tempdir().unwrap();
        let scheduler = crate::SchedulerHandle::new(DaemonConfig::default().scheduler());
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let bridge = BridgeState::default()
            .with_scheduler(scheduler.clone())
            .with_bearer_token(Some("secret".into()));
        tokio::spawn(iogrid_ui_bridge::serve(listener, bridge));
        let cfg = machine(dir.path(), addr, true);
        assert!(pause(&cfg, true).await.is_err(), "without the bearer");
        IdentityBundle::save_bearer(dir.path(), "secret").unwrap();
        let paused = iogrid_scheduler::State::Paused(crate::SchedPauseReason::ManuallyPaused);
        pause(&cfg, true).await.unwrap();
        assert_eq!(scheduler.current(), paused);
        pause(&cfg, false).await.unwrap();
        assert_ne!(scheduler.current(), paused);
    }

    #[tokio::test]
    async fn the_owner_takes_a_new_version_from_the_command_line() {
        let dir = tempfile::tempdir().unwrap();
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let mut bridge = BridgeState::default().with_bearer_token(Some("secret".into()));
        bridge.update = Some(std::sync::Arc::new(|| "Version 9.0.1 comes now.".into()));
        tokio::spawn(iogrid_ui_bridge::serve(listener, bridge));
        let cfg = machine(dir.path(), addr, true);
        assert!(update(&cfg).await.is_err(), "without the bearer");
        IdentityBundle::save_bearer(dir.path(), "secret").unwrap();
        assert_eq!(update(&cfg).await.unwrap(), "Version 9.0.1 comes now.");
    }

    #[tokio::test]
    async fn the_installer_hears_what_still_runs() {
        let dir = tempfile::tempdir().unwrap();
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let view = DaemonStateView {
            provider_id: ID.into(),
            update: "Version 9.0.1 is there.".into(),
            ..Default::default()
        };
        let mut bridge = BridgeState::new(view).with_bearer_token(Some("secret".into()));
        let here = "a phone since 14:05";
        bridge.here = Some(std::sync::Arc::new(move || here.into()));
        bridge.free = Some(std::sync::Arc::new(move || Free {
            free: false,
            here: here.into(),
        }));
        tokio::spawn(iogrid_ui_bridge::serve(listener, bridge));
        let cfg = machine(dir.path(), addr, true);
        assert!(free(&cfg).await.is_err(), "without the bearer");
        IdentityBundle::save_bearer(dir.path(), "secret").unwrap();
        assert_eq!(whether_free(&free(&cfg).await.unwrap()), (here, BUSY));
        let (said, code) = report(&cfg).await;
        let line = "\nrunning for customers: a phone since 14:05\nVersion 9.0.1 is there.";
        assert!(said.ends_with(line) && code == 0, "{said}");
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
