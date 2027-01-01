//! `iogridd container`: the first process in a container (docs/adr/0034).
//!
//! It stores what the command of the container shares, connects this computer with an account, starts `iogridd run` and
//! starts it again when it has ended, and brings new versions with [`Host`]. It is the program of the image, also when
//! the one that it starts is newer.

use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::Duration;

use anyhow::{ensure, Context, Result};
use iogrid_platform_linux::answer::SOCKET;
use iogrid_platform_linux::container::{
    ask_to_end, cards, has_a_volume, the_vpn_misses, way_out, Host, KEEPER,
};
use iogrid_transport::identity::IdentityError;
use tokio::io::AsyncReadExt;
use tokio::process::{Child, Command};
use tokio::signal::unix::{signal, Signal, SignalKind};
use tokio::sync::Notify;
use tokio::time::{sleep, timeout, Instant};

use crate::pair::{refusal, run_pair};
use crate::renewal::EXIT_CODE;
use crate::{status, DaemonConfig};

pub use iogrid_platform_linux::container::{is_here, take_rights};

/// Our service for the VPN, as the install command names it.
const OURS: &str = "https://api.iogrid.org";
/// Where Docker and Podman put a secret of this name.
const CODE_FILE: &str = "/run/secrets/iogrid-pair-code";
/// What the last container on this state shared. So a no by hand holds until another one says something else.
const CHOICE: &str = "container-choice";
const SHARES: &str = "share-connection";
/// Between two looks at a file.
const LOOK: Duration = Duration::from_secs(2);
/// After our service gave no answer: first so long, then longer.
const AGAIN: Duration = Duration::from_secs(5);
const LONGEST: Duration = Duration::from_secs(60);
/// Docker gives a container ten seconds to end.
const TO_END: Duration = Duration::from_secs(8);
/// Before a program that has ended starts again, as systemd does it.
const REST: Duration = Duration::from_secs(10);
/// One that ends three times in a row within so long does not work.
const QUICK: Duration = Duration::from_secs(60);

const BY_HAND: &str = "docker exec -it iogrid iogridd pair";

/// What the command that made this container names.
#[derive(Debug, Clone, Default)]
pub struct Choice {
    /// Share the connection of this home.
    pub share: bool,
    /// The service of the VPN. `None`: the usual one. Empty: by proxy alone.
    pub vpn: Option<String>,
    /// Another server than ours, for a trial.
    pub server: Option<String>,
}

impl Choice {
    /// Write it into the settings. Nothing named, nothing shared, whatever was on before.
    fn store(&self, state_dir: &Path) -> Result<DaemonConfig> {
        let file = state_dir.join(CHOICE);
        let mut config = DaemonConfig::load_or_init(state_dir)?;
        let off_by_hand = said_yes(state_dir) && !config.share_connection;
        config.share_connection = self.share && !off_by_hand;
        // The state may be that of an installation outside, which did more.
        config.ios_runner = iogrid_workload_ios::RunnerChoice::Off;
        config.android_builds = false;
        config.programs = false;
        config.programs_of_others = false;
        let server = self.server.as_deref().map(|it| it.trim_end_matches('/'));
        if let Some(server) = server {
            config.coordinator_url = server.into();
        }
        let usual = || server.unwrap_or(OURS).to_string();
        config.vpn.vpn_svc_url = if self.share {
            self.vpn.clone().unwrap_or_else(usual)
        } else {
            String::new()
        };
        config.save()?;
        std::fs::write(&file, if self.share { SHARES } else { "" })
            .with_context(|| format!("write {}", file.display()))?;
        Ok(config)
    }
}

/// Whether the command that made this container says yes.
fn said_yes(state_dir: &Path) -> bool {
    std::fs::read_to_string(state_dir.join(CHOICE)).is_ok_and(|it| it == SHARES)
}

/// What `iogridd configure` changes in here. `docker exec` brings the environment of the container along, so only what
/// was `typed` is a word of the owner. By hand he can take back his own no; a yes stands in the command.
pub fn by_hand(state_dir: &Path, typed: bool, share: Option<bool>) -> Result<Option<bool>> {
    let share = share.filter(|_| typed);
    ensure!(
        share != Some(true) || said_yes(state_dir),
        "The command that made this container shares nothing. Make it again with -e IOGRID_SHARE_CONNECTION=yes, as on \
         https://iogrid.org/install: with the same volume it is the same computer"
    );
    Ok(share)
}

fn is_for_the_vpn(config: &DaemonConfig) -> bool {
    config.share_connection && !config.vpn.vpn_svc_url.trim().is_empty()
}

/// What the owner reads first in the log.
fn words(config: &DaemonConfig, said: bool) -> String {
    let shares = if is_for_the_vpn(config) {
        "It shares the internet of this home, as a place of the VPN and by proxy."
    } else if config.share_connection {
        "It shares the internet of this home, by proxy alone."
    } else if said {
        "It shares nothing, because you have switched that off. On again: docker exec iogrid iogridd configure \
         --share-connection yes"
    } else {
        "It shares nothing. To share the internet of this home, make this container again with -e \
         IOGRID_SHARE_CONNECTION=yes"
    };
    format!(
        "iogridd {} in a container. {shares}",
        env!("CARGO_PKG_VERSION")
    )
}

/// What `iogridd status` says more in a container.
pub fn about() -> Vec<String> {
    let image = format!("image: {}", env!("CARGO_PKG_VERSION"));
    let card = |it: String| format!("graphics card: {it}. Nothing in a container uses it yet");
    std::iter::once(image)
        .chain(cards().into_iter().map(card))
        .collect()
}

/// Do all of it until somebody stops the container.
pub async fn keep(state_dir: &Path, choice: &Choice) -> Result<()> {
    let mut stop = Stop::new()?;
    ensure!(
        std::env::var_os("IOGRID_PAIR_CODE").is_none(),
        "Take IOGRID_PAIR_CODE out of the command: everybody who may use Docker reads it there. Type the code instead, \
         once this container runs: {BY_HAND}. Or give it as a file, {CODE_FILE}"
    );
    let renew = Arc::new(Notify::new());
    let asked = renew.clone();
    let host = Host::new(state_dir, move || asked.notify_one()).with_context(|| {
        format!(
            "This container cannot write into {0}. Give it a volume, -v iogrid:{0}. A folder of yours has to belong \
             to the account 10001",
            state_dir.display()
        )
    })?;
    let config = choice.store(state_dir)?;
    println!("{}", words(&config, choice.share));
    for line in about().iter().skip(1) {
        println!("{line}");
    }
    if !has_a_volume(state_dir) {
        println!(
            "No volume: the next container will be another computer. To keep this one, make it with -v iogrid:{}",
            state_dir.display()
        );
    }
    if let Some(missing) = the_vpn_misses().filter(|_| is_for_the_vpn(&config)) {
        anyhow::bail!(
            "For the VPN the command of this container has to have {missing} as well, and no --security-opt \
             no-new-privileges. Or share by proxy alone: -e IOGRID_VPN_SVC_URL="
        );
    }
    tokio::select! {
        () = connect(state_dir) => {}
        () = stop.come() => return Ok(()),
    }
    run(state_dir, Arc::new(host), &renew, &mut stop).await
}

/// Both words to end: of `docker stop`, and of the keys in a terminal.
struct Stop(Signal, Signal);

impl Stop {
    fn new() -> Result<Self> {
        let of = |kind| signal(kind).context("hear the signals");
        Ok(Self(
            of(SignalKind::terminate())?,
            of(SignalKind::interrupt())?,
        ))
    }

    async fn come(&mut self) {
        tokio::select! {
            _ = self.0.recv() => {}
            _ = self.1.recv() => {}
        }
    }
}

/// Until this computer is in an account: with the code in the file, or because somebody typed one.
async fn connect(state_dir: &Path) {
    let file = std::env::var_os("IOGRID_PAIR_CODE_FILE");
    let file = file.map_or_else(|| CODE_FILE.into(), PathBuf::from);
    connect_with(state_dir, &file).await;
}

async fn connect_with(state_dir: &Path, file: &Path) {
    // Said once each, and a code that was refused is not tried again.
    let mut said = String::new();
    let mut say = |words: String| {
        if words != said {
            println!("{words}");
            said = words;
        }
    };
    let mut refused = None;
    let mut wait = AGAIN;
    while !DaemonConfig::read(state_dir).is_ok_and(|it| status::is_paired(&it)) {
        let code = std::fs::read_to_string(file).map(|it| it.trim().to_string());
        match code {
            Ok(code) if code.is_empty() => {
                say(format!("There is no code in {}", file.display()));
            }
            Ok(code) if refused.as_ref() != Some(&code) => {
                match run_pair(state_dir, &code, None, false, false).await {
                    Ok(words) => {
                        say(words);
                        continue;
                    }
                    Err(e) if was_refused(&e) => {
                        let why = refusal(&e).0;
                        say(format!(
                            "{why}. Put another one into {}, or type it: {BY_HAND}",
                            file.display()
                        ));
                        refused = Some(code);
                    }
                    Err(e) => {
                        say(format!("Not connected yet: {e:#}. It tries again"));
                        sleep(wait).await;
                        wait = (wait * 2).min(LONGEST);
                    }
                }
            }
            Ok(_) => {}
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => say(format!(
                "This computer is in no account yet. Get a code at https://iogrid.org/onboard and type it: {BY_HAND}"
            )),
            Err(e) => say(format!(
                "{}: {e}. The account 10001 has to be allowed to read it. Or type the code: {BY_HAND}",
                file.display()
            )),
        }
        sleep(LOOK).await;
    }
}

fn was_refused(e: &anyhow::Error) -> bool {
    matches!(e.downcast_ref(), Some(IdentityError::Refused { .. }))
}

/// What counts only with a new start of the program: another account, and a yes.
#[derive(Debug, Clone, PartialEq, Eq)]
struct Word {
    computer: String,
    shares: bool,
}

impl Word {
    fn of(state_dir: &Path) -> Option<Self> {
        let config = DaemonConfig::read(state_dir).ok()?;
        Some(Self {
            computer: config.provider_id,
            shares: config.share_connection,
        })
    }

    /// A no is heard by the program itself, at once.
    fn needs_a_start(&self, now: &Self) -> bool {
        self.computer != now.computer || now.shares && !self.shares
    }

    /// Until somebody has said something that does.
    async fn changes(state_dir: &Path) {
        let mut before = Self::of(state_dir);
        loop {
            sleep(LOOK).await;
            let now = Self::of(state_dir);
            if let (Some(was), Some(is)) = (&before, &now) {
                if was.needs_a_start(is) {
                    return;
                }
            }
            before = now.or(before);
        }
    }
}

/// Keep the program running.
async fn run(state_dir: &Path, host: Arc<Host>, renew: &Notify, stop: &mut Stop) -> Result<()> {
    let mut job = Some(host.clone());
    let mut quick = 0;
    loop {
        let program = host.program_to_start();
        let mut it = Command::new(&program);
        it.arg("run").env(KEEPER, "1").kill_on_drop(true);
        it.env("IOGRID_STATE_DIR", state_dir);
        if std::env::var_os("IOGRID_WAN_IFACE").is_none() {
            it.envs(way_out().map(|way| ("IOGRID_WAN_IFACE", way)));
        }
        let mut child = it
            .spawn()
            .with_context(|| format!("start {}", program.display()))?;
        host.started(child.id().unwrap_or(0));
        if let Some(host) = job.take() {
            std::thread::spawn(move || host.work());
        }
        let begun = Instant::now();
        let another_start = async {
            tokio::select! {
                () = renew.notified() => {}
                () = Word::changes(state_dir) => {}
            }
        };
        let ended = tokio::select! {
            ended = child.wait() => ended,
            () = another_start => {
                end(&mut child).await;
                quick = 0;
                continue;
            }
            () = stop.come() => {
                end(&mut child).await;
                return Ok(());
            }
        };
        let on_purpose = ended.as_ref().is_ok_and(|it| it.code() == Some(EXIT_CODE));
        let how = ended.map_or_else(|e| e.to_string(), |it| it.to_string());
        quick = if on_purpose || begun.elapsed() > QUICK {
            0
        } else {
            quick + 1
        };
        if !on_purpose {
            println!("iogridd has ended ({how}). It starts again");
        }
        if quick >= 3 && host.give_up() {
            println!("The new version ends again and again. The program of the image goes on");
            quick = 0;
        }
        tokio::select! {
            () = sleep(if on_purpose { LOOK } else { REST }) => {}
            () = renew.notified() => {}
            () = stop.come() => return Ok(()),
        }
    }
}

/// First a word, and when it does not hear that, without one.
async fn end(child: &mut Child) {
    if let Some(process) = child.id() {
        ask_to_end(process);
    }
    if timeout(TO_END, child.wait()).await.is_err() {
        println!("iogridd does not end by itself");
        let _ = child.kill().await;
    }
}

/// What the image asks every half minute: it is connected with an account, our service has answered it, and the tunnel
/// of the VPN is there where it has to be.
pub async fn check(config: &DaemonConfig) -> Result<()> {
    let (words, code) = status::report(config).await;
    ensure!(code == 0, words);
    let mut line = String::new();
    let socket = config.state_dir.join(SOCKET);
    let asked = async {
        let mut call = tokio::net::UnixStream::connect(&socket).await?;
        call.read_to_string(&mut line).await
    };
    timeout(Duration::from_secs(5), asked)
        .await
        .context("it does not answer")?
        .with_context(|| format!("ask {}", socket.display()))?;
    let says: iogrid_update::Program = serde_json::from_str(&line)?;
    ensure!(
        says.reached,
        "our service has not answered since the program started"
    );
    let name = match config.vpn.tun_ifname.trim() {
        "" => iogrid_routing::DEFAULT_TUN_IFNAME,
        name => name,
    };
    let tunnel = Path::new("/sys/class/net").join(name);
    ensure!(
        !is_for_the_vpn(config) || tunnel.exists(),
        "the tunnel of the VPN is not there"
    );
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn yes() -> Choice {
        Choice {
            share: true,
            ..Choice::default()
        }
    }

    #[test]
    fn only_what_this_container_names_is_shared() {
        let dir = tempfile::tempdir().unwrap();
        let state = dir.path();
        let config = Choice::default().store(state).unwrap();
        assert!(!config.share_connection && config.vpn.vpn_svc_url.is_empty());
        // The usual service, or none, or another.
        let config = yes().store(state).unwrap();
        assert!(is_for_the_vpn(&config));
        assert_eq!(config.vpn.vpn_svc_url, OURS);
        let alone = Choice {
            vpn: Some(String::new()),
            ..yes()
        };
        let config = alone.store(state).unwrap();
        assert!(config.share_connection && !is_for_the_vpn(&config));
        let trial = Choice {
            server: Some("http://127.0.0.1:1/".into()),
            ..yes()
        };
        let config = trial.store(state).unwrap();
        assert_eq!(config.coordinator_url, "http://127.0.0.1:1");
        assert_eq!(config.vpn.vpn_svc_url, "http://127.0.0.1:1");
        // The next one on the same state names nothing, and that did what no container does.
        let mut config = DaemonConfig::read(state).unwrap();
        config.programs = true;
        config.save().unwrap();
        Choice::default().store(state).unwrap();
        let config = DaemonConfig::read(state).unwrap();
        assert!(!config.share_connection && !config.programs);
    }

    #[test]
    fn a_no_by_hand_holds_until_another_container_says_more() {
        let dir = tempfile::tempdir().unwrap();
        let state = dir.path();
        let by_hand_it_is = |share| {
            let mut config = DaemonConfig::read(state).unwrap();
            config.share_connection = share;
            config.save().unwrap();
        };
        let shares = |choice: &Choice| choice.store(state).unwrap().share_connection;
        assert!(shares(&yes()));
        by_hand_it_is(false);
        assert!(!shares(&yes()), "a restart");
        by_hand_it_is(true);
        assert!(shares(&yes()));
        by_hand_it_is(false);
        assert!(!shares(&Choice::default()));
        assert!(shares(&yes()), "a new choice");
    }

    #[test]
    fn a_yes_by_hand_only_takes_back_a_no() {
        let dir = tempfile::tempdir().unwrap();
        let state = dir.path();
        Choice::default().store(state).unwrap();
        assert!(by_hand(state, true, Some(true)).is_err());
        assert_eq!(by_hand(state, true, Some(false)).unwrap(), Some(false));
        yes().store(state).unwrap();
        assert_eq!(by_hand(state, true, Some(true)).unwrap(), Some(true));
        // It came with the environment of the container.
        assert_eq!(by_hand(state, false, Some(true)).unwrap(), None);
    }

    #[test]
    fn a_no_needs_no_new_start() {
        let word = |computer: &str, shares| Word {
            computer: computer.into(),
            shares,
        };
        let (on, off) = (word("a", true), word("a", false));
        assert!(off.needs_a_start(&on) && on.needs_a_start(&word("b", false)));
        assert!(!on.needs_a_start(&off) && !on.needs_a_start(&on));
    }

    /// Our service, which takes the code `good` only.
    async fn service() -> String {
        use axum::http::StatusCode;
        use axum::{routing::post, Json, Router};
        let pair = |body: String| async move {
            let code: serde_json::Value = serde_json::from_str(&body).unwrap();
            if !code.to_string().contains("good") {
                let no = serde_json::json!({ "error": "this code is not valid" });
                return (StatusCode::FORBIDDEN, Json(no));
            }
            let yes = serde_json::json!({
                "provider_id": "11111111-2222-3333-4444-555555555555",
                "cert_pem": "-----BEGIN CERTIFICATE-----\nx\n-----END CERTIFICATE-----\n",
                "server_ca_pem": "",
            });
            (StatusCode::OK, Json(yes))
        };
        let app = Router::new().route("/api/v1/providers/pair", post(pair));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let address = listener.local_addr().unwrap();
        tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        format!("http://{address}")
    }

    #[tokio::test]
    async fn the_code_comes_by_a_file() {
        let dir = tempfile::tempdir().unwrap();
        let (state, file) = (dir.path().join("state"), dir.path().join("code"));
        let choice = Choice {
            server: Some(service().await),
            ..Choice::default()
        };
        choice.store(&state).unwrap();
        // Nothing yet, then one that is refused, then the right one.
        let connected = connect_with(&state, &file);
        let owner = async {
            sleep(Duration::from_millis(100)).await;
            std::fs::write(&file, "bad\n").unwrap();
            sleep(LOOK + LOOK / 2).await;
            let config = DaemonConfig::read(&state).unwrap();
            assert!(!status::is_paired(&config));
            std::fs::write(&file, "good\n").unwrap();
        };
        let both = async { tokio::join!(connected, owner) };
        timeout(Duration::from_secs(30), both).await.unwrap();
        assert!(status::is_paired(&DaemonConfig::read(&state).unwrap()));
        // Whoever is connected needs no code.
        std::fs::remove_file(&file).unwrap();
        let again = connect_with(&state, &file);
        timeout(Duration::from_secs(1), again).await.unwrap();
    }

    #[tokio::test]
    async fn it_is_not_well_before_all_of_it_works() {
        let dir = tempfile::tempdir().unwrap();
        let mut config = Choice::default().store(dir.path()).unwrap();
        config.ui_listen = "127.0.0.1:9".parse().unwrap();
        let why = check(&config).await.unwrap_err().to_string();
        assert!(why.contains("does not run"), "{why}");
    }
}
