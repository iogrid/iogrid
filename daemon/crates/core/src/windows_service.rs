//! `iogridd run` as a Windows service, and the job that gets new versions as another one.
//!
//! The Service Control Manager starts the same command as a person would. It
//! then expects the process to connect back within 30 seconds, to report its
//! state and to obey "stop"; a program that does not is killed (error 1053).

use std::ffi::OsString;
use std::future::Future;
use std::path::Path;
use std::sync::{mpsc, Arc, Mutex};
use std::time::Duration;

use anyhow::{Context, Result};
use clap::Parser;
use iogrid_platform_windows::{update_host, SERVICE_NAME};
use iogrid_update::PROGRAM;
use tokio::sync::Notify;
use windows_service::service::{
    ServiceControl, ServiceControlAccept, ServiceExitCode, ServiceState, ServiceStatus, ServiceType,
};
use windows_service::service_control_handler::{
    self, ServiceControlHandlerResult, ServiceStatusHandle,
};
use windows_service::{define_windows_service, service_dispatcher};

/// `StartServiceCtrlDispatcher` in a process the service manager did not start.
const ERROR_FAILED_SERVICE_CONTROLLER_CONNECT: i32 = 1063;

/// Size at which a new start begins a new log file.
const LOG_LIMIT: u64 = 10 * 1024 * 1024;

/// So long the service may take to end. Windows Installer waits 30 seconds for it, and cannot take
/// away the program after that.
const END: Duration = Duration::from_secs(20);

define_windows_service!(ffi_service_main, service_main);
define_windows_service!(ffi_job_main, job_main);

/// Run as a service if the service manager started this process, and return
/// when it is stopped. `false` means a person started it: run in the
/// foreground.
pub fn run_as_service() -> Result<bool> {
    was_a_service(service_dispatcher::start(SERVICE_NAME, ffi_service_main))
}

/// The same for the service `iogrid-update`.
pub fn run_the_job() -> Result<bool> {
    was_a_service(service_dispatcher::start(PROGRAM, ffi_job_main))
}

fn was_a_service(ended: windows_service::Result<()>) -> Result<bool> {
    match ended {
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
    let asked = Arc::new(Notify::new());
    let on_stop = [stop.clone(), asked.clone()];
    let manager = Manager::hears(SERVICE_NAME, move || {
        on_stop.iter().for_each(|it| it.notify_one());
    })?;
    let cli = crate::Cli::parse();
    let state_dir = cli
        .state_dir
        .clone()
        .unwrap_or_else(crate::default_state_dir);
    let result = log_to_file(&state_dir)
        .and_then(|()| crate::runtime())
        .and_then(|rt| {
            let runs = async {
                if let Err(e) = iogrid_routing::beside_vpn::begin().await {
                    tracing::warn!(error = %e, "ioGrid stands still here while the VPN of this computer is on");
                }
                crate::run_daemon(&state_dir, &cli, Some(stop)).await
            };
            let result = rt.block_on(in_time(runs, asked));
            // For what still works in a thread of its own.
            rt.shutdown_timeout(Duration::from_secs(5));
            result
        });
    // A failure must reach the service manager, or it would not start the
    // service again.
    manager.ended(u32::from(result.is_err()))?;
    result
}

/// Until it ends by itself, or has not ended in time after it was asked to.
async fn in_time(runs: impl Future<Output = Result<()>>, asked: Arc<Notify>) -> Result<()> {
    let late = async {
        asked.notified().await;
        tokio::time::sleep(END).await;
    };
    tokio::select! {
        result = runs => result,
        () = late => {
            tracing::warn!("iogridd has not ended in time; the service stops now");
            Ok(())
        }
    }
}

/// The job ends itself when a new version should do it, and the service manager starts that one: it
/// takes every end that nobody has asked for as a failure.
fn job_main(_args: Vec<OsString>) {
    let (say, ends) = mpsc::channel();
    let stop = say.clone();
    let stop = move || {
        let _ = stop.send(0);
    };
    let Ok(manager) = Manager::hears(PROGRAM, stop) else {
        return;
    };
    std::thread::spawn(move || {
        if let Err(e) = update_host::stay() {
            println!("it cannot look for new versions: {e}");
        }
        let _ = say.send(1);
    });
    // What it has started ends with this process, wherever it is.
    let _ = manager.ended(ends.recv().unwrap_or(1));
}

/// The service manager of Windows, for a service of this process.
struct Manager(ServiceStatusHandle);

impl Manager {
    /// The service runs now, and `stop` is called when it should end.
    fn hears(service: &str, stop: impl Fn() + Send + 'static) -> Result<Self> {
        let hear = move |control| match control {
            ServiceControl::Stop | ServiceControl::Shutdown => {
                stop();
                ServiceControlHandlerResult::NoError
            }
            ServiceControl::Interrogate => ServiceControlHandlerResult::NoError,
            _ => ServiceControlHandlerResult::NotImplemented,
        };
        let manager = service_control_handler::register(service, hear)
            .context("register with the Windows service manager")?;
        let takes = ServiceControlAccept::STOP | ServiceControlAccept::SHUTDOWN;
        let manager = Self(manager);
        manager.report(ServiceState::Running, takes, 0)?;
        Ok(manager)
    }

    fn ended(&self, code: u32) -> windows_service::Result<()> {
        self.report(ServiceState::Stopped, ServiceControlAccept::empty(), code)
    }

    fn report(
        &self,
        current_state: ServiceState,
        controls_accepted: ServiceControlAccept,
        code: u32,
    ) -> windows_service::Result<()> {
        self.0.set_service_status(ServiceStatus {
            service_type: ServiceType::OWN_PROCESS,
            current_state,
            controls_accepted,
            exit_code: ServiceExitCode::Win32(code),
            checkpoint: 0,
            wait_hint: Duration::ZERO,
            process_id: None,
        })
    }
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

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test(start_paused = true)]
    async fn a_daemon_that_does_not_end_holds_up_nobody() {
        let asked = Arc::new(Notify::new());
        let day = Duration::from_secs(24 * 3600);
        let mut runs = std::pin::pin!(in_time(std::future::pending(), asked.clone()));
        assert!(tokio::time::timeout(day, &mut runs).await.is_err());
        asked.notify_one();
        let from = tokio::time::Instant::now();
        runs.await.unwrap();
        assert!(from.elapsed() < END + Duration::from_secs(1));
    }
}
