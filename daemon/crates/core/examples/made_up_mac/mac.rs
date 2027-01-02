//! What the service of a Mac has for help with signing in, on any Unix: the control socket, the page, and the end of the
//! reader. The program beside this file uses it, and `crates/core/tests/help_with_signing_in.rs`.

use std::sync::Arc;

use iogrid_core::connect::Connector;
use iogrid_core::control::{self, Control, People};
use iogrid_core::program::Program;
use iogrid_core::reader::Reader;
use iogrid_core::renewal::Renewal;
use iogrid_core::services::Services;
use iogrid_core::{BridgeState, DaemonConfig, SchedulerHandle};
use iogrid_sign_in_help::Help;
use tokio::net::TcpListener;

/// The state folder also has the socket, `sock`, and `installed-by` with the number of the person who installed it.
pub fn serve(config: &DaemonConfig, page: TcpListener) -> (Arc<Help>, Arc<Reader>) {
    let dir = &config.state_dir;
    let renewal = Arc::new(Renewal::new(Arc::default()));
    let connector = Arc::new(Connector::new(config, renewal.clone()));
    let reader = Arc::new(Reader::default());
    let help = Arc::new(Help::open(dir, reader.clone(), || false));
    let tries = help.clone();
    tokio::spawn(async move { tries.try_again().await });
    let scheduler = SchedulerHandle::new(config.scheduler());
    let services = Arc::new(Services::new(
        config,
        connector.clone(),
        renewal.clone(),
        scheduler.clone(),
        Arc::default(),
        help.clone(),
        reader.clone(),
    ));
    let bridge = BridgeState {
        services: Some(services.clone()),
        ..BridgeState::default()
    };
    tokio::spawn(iogrid_ui_bridge::serve(page, bridge));
    let control = Control {
        state_dir: dir.clone(),
        scheduler,
        shutdown: Arc::default(),
        connector,
        services: Some(services),
        parts: None,
        program: Arc::new(Program::new(renewal)),
        people: People {
            installed_by: dir.join("installed-by"),
            admins: Some(4_000_000_000),
        },
    };
    let socket = control::listen(&dir.join("sock")).unwrap();
    tokio::spawn(control::serve(socket, Arc::new(control)));
    (help, reader)
}
