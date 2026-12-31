//! Stands in for the Mac in `installer/test/help-over-the-line.sh made-up`, because `iogridd` has help with signing in
//! on a Mac alone. It is made of the same parts, and `iogridd pair` has put it into an account before.
//!
//! `MADE_UP_MAC` names its folder: `state` is the state folder, `values` stands for `iogridd sign-in-values`, and
//! `agent` is there as long as launchd would have the part in the session of the owner.
//!
//!   made_up_mac run                   the service
//!   made_up_mac services --sign-in    `iogridd services`, and that part

#[cfg(unix)]
mod mac;

#[cfg(not(unix))]
fn main() {}

#[cfg(unix)]
#[tokio::main]
async fn main() {
    let _ = rustls::crypto::ring::default_provider().install_default();
    let dir = std::path::PathBuf::from(std::env::var_os("MADE_UP_MAC").unwrap());
    match std::env::args().nth(1).as_deref() {
        Some("run") => run(&dir).await,
        Some("services") => services(&dir).await,
        _ => panic!("run or services"),
    }
}

/// As `the_line.rs` has it: `own_devices::keep` holds the line.
#[cfg(unix)]
async fn run(dir: &std::path::Path) {
    use iogrid_line::{own_devices, Share};
    use std::sync::Arc;

    tracing_subscriber::fmt()
        .with_env_filter(iogrid_core::log_filter())
        .with_ansi(false)
        .with_writer(std::io::stderr)
        .init();
    let state = dir.join("state");
    let config = iogrid_core::DaemonConfig::read(&state).unwrap();
    let page = tokio::net::TcpListener::bind(config.ui_listen).await;
    let (help, _reader) = mac::serve(&config, page.unwrap());

    let token = iogrid_transport::identity::provider_token(&state, &config.provider_id).unwrap();
    let mut credential = reqwest::header::HeaderValue::try_from(format!("Bearer {token}")).unwrap();
    credential.set_sensitive(true);
    let guard = iogrid_routing::EgressGuard::new(&config.coordinator_url, None);
    let (up, stands) = tokio::sync::watch::channel(false);
    let (_share, others) = Share::new(stands, Some(help.place()));
    let line = move |door, end| {
        let (base, credential) = (config.coordinator_url.clone(), credential.clone());
        let (help, up) = (help.clone(), up.clone());
        async move {
            let _ = iogrid_line::keep_open(base, credential, Some(door), Some(help), up, end).await;
        }
    };
    own_devices::keep(state, Arc::new(guard), || false, Some(others), line).await;
}

#[cfg(unix)]
async fn services(dir: &std::path::Path) {
    use iogrid_core::control::{ask, Ask};
    use iogrid_core::services::{Secret, PUT_READER};

    let (socket, agent) = (dir.join("state/sock"), dir.join("agent"));
    let (put, puts) = tokio::sync::oneshot::channel();
    let asks = socket.clone();
    tokio::spawn(async move {
        let mut put = Some(put);
        let secret = Secret::default();
        let hear = |line: &str| {
            if let Some(put) = put.take_if(|_| line == PUT_READER) {
                let _ = put.send(());
            }
        };
        ask(&asks, &Ask::Services { secret }, hear).await
    });
    puts.await.expect("the service wants nobody who asks macOS");
    std::fs::write(&agent, "").unwrap();
    while !iogrid_core::reader::read(&socket, &dir.join("values"))
        .await
        .is_ok_and(|off| off)
    {
        tokio::time::sleep(std::time::Duration::from_millis(200)).await;
    }
    std::fs::remove_file(&agent).unwrap();
}
