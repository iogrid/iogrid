//! `iogridd run` as a Windows service.
//!
//! The Service Control Manager starts the same command as a person would. It
//! then expects the process to connect back within 30 seconds, to report its
//! state and to obey "stop"; a program that does not is killed (error 1053).

use std::ffi::OsString;
use std::path::Path;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use anyhow::{Context, Result};
use clap::Parser;
use iogrid_platform_windows::SERVICE_NAME;
use tokio::sync::Notify;
use windows_service::service::{
    ServiceControl, ServiceControlAccept, ServiceExitCode, ServiceState, ServiceStatus, ServiceType,
};
use windows_service::service_control_handler::{self, ServiceControlHandlerResult};
use windows_service::{define_windows_service, service_dispatcher};

/// `StartServiceCtrlDispatcher` in a process the service manager did not start.
const ERROR_FAILED_SERVICE_CONTROLLER_CONNECT: i32 = 1063;

/// Size at which a new start begins a new log file.
const LOG_LIMIT: u64 = 10 * 1024 * 1024;

define_windows_service!(ffi_service_main, service_main);

/// Run as a service if the service manager started this process, and return
/// when it is stopped. `false` means a person started it: run in the
/// foreground.
pub fn run_as_service() -> Result<bool> {
    match service_dispatcher::start(SERVICE_NAME, ffi_service_main) {
        Ok(()) => Ok(true),
        Err(windows_service::Error::Winapi(e))
            if e.raw_os_error() == Some(ERROR_FAILED_SERVICE_CONTROLLER_CONNECT) =>
        {
            Ok(false)
        }
        Err(e) => Err(e).context("connect to the Windows service manager"),
    }
}

/// Entry point the service manager calls. Its arguments are not ours: the
/// options stand in the command line of the process.
fn service_main(_args: Vec<OsString>) {
    if let Err(e) = serve() {
        tracing::error!(error = %format!("{e:#}"), "iogridd service ended");
    }
}

fn serve() -> Result<()> {
    let stop = Arc::new(Notify::new());
    let on_stop = stop.clone();
    let manager = service_control_handler::register(SERVICE_NAME, move |control| match control {
        ServiceControl::Stop | ServiceControl::Shutdown => {
            on_stop.notify_one();
            ServiceControlHandlerResult::NoError
        }
        ServiceControl::Interrogate => ServiceControlHandlerResult::NoError,
        _ => ServiceControlHandlerResult::NotImplemented,
    })
    .context("register with the Windows service manager")?;
    let report = |current_state, controls_accepted, exit_code| {
        manager.set_service_status(ServiceStatus {
            service_type: ServiceType::OWN_PROCESS,
            current_state,
            controls_accepted,
            exit_code: ServiceExitCode::Win32(exit_code),
            checkpoint: 0,
            wait_hint: Duration::ZERO,
            process_id: None,
        })
    };

    report(
        ServiceState::Running,
        ServiceControlAccept::STOP | ServiceControlAccept::SHUTDOWN,
        0,
    )?;
    let cli = crate::Cli::parse();
    let state_dir = cli
        .state_dir
        .clone()
        .unwrap_or_else(crate::default_state_dir);
    let result = log_to_file(&state_dir)
        .and_then(|()| crate::runtime())
        .and_then(|rt| rt.block_on(crate::run_daemon(&state_dir, &cli, Some(stop))));
    // A failure must reach the service manager, or it would not start the
    // service again.
    report(
        ServiceState::Stopped,
        ServiceControlAccept::empty(),
        u32::from(result.is_err()),
    )?;
    result
}

/// A service has no console: write the log next to the state.
fn log_to_file(state_dir: &Path) -> Result<()> {
    std::fs::create_dir_all(state_dir).context("create the state folder")?;
    let path = crate::service_log_path(state_dir);
    if std::fs::metadata(&path).is_ok_and(|m| m.len() > LOG_LIMIT) {
        let _ = std::fs::rename(&path, path.with_extension("log.old"));
    }
    let file = std::fs::OpenOptions::new()
        .create(true)
        .append(true)
        .open(&path)
        .with_context(|| format!("open {}", path.display()))?;
    let _ = tracing_subscriber::fmt()
        .json()
        .with_writer(Mutex::new(file))
        .try_init();
    Ok(())
}
