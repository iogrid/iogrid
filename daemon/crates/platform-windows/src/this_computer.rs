//! What only Windows does for the job of [`crate::update_host`]: its tools, its services, and what ends
//! with a process. Each `unsafe` is one call of the system, or what it is asked with.

use std::ffi::OsStr;
use std::fs::{self, File};
use std::io;
use std::os::windows::ffi::OsStrExt;
use std::os::windows::io::IntoRawHandle;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::time::{Duration, Instant};

use iogrid_update::tools::{of_windows, own_folder};
use iogrid_update::PROGRAM;
use windows_service::service::{
    Service, ServiceAccess, ServiceErrorControl, ServiceInfo, ServiceStartType, ServiceState,
    ServiceType,
};
use windows_service::service_manager::{ServiceManager, ServiceManagerAccess};
use windows_service::Error;
use windows_sys::Win32::Storage::FileSystem::GetDiskFreeSpaceExW;
use windows_sys::Win32::System::Console::{SetStdHandle, STD_OUTPUT_HANDLE};
use windows_sys::Win32::System::JobObjects::{
    AssignProcessToJobObject, CreateJobObjectW, JobObjectExtendedLimitInformation,
    SetInformationJobObject, JOBOBJECT_EXTENDED_LIMIT_INFORMATION,
    JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
};
use windows_sys::Win32::System::Threading::GetCurrentProcess;

use crate::update_host::Windows;
use crate::SERVICE_NAME;

/// The account of iogridd: one with few rights that every Windows has.
const ACCOUNT: &str = r"NT AUTHORITY\LocalService";
/// So long a program may take to end.
const END: Duration = Duration::from_secs(30);
/// The log of the job begins anew when it is larger.
const LOG_LIMIT: u64 = 1024 * 1024;

const ERROR_SERVICE_ALREADY_RUNNING: i32 = 1056;
const ERROR_SERVICE_DOES_NOT_EXIST: i32 = 1060;
const ERROR_SERVICE_NOT_ACTIVE: i32 = 1062;

fn service(name: &str, access: ServiceAccess) -> Result<Service, Error> {
    let manager = ServiceManager::local_computer(None::<&str>, ServiceManagerAccess::CONNECT)?;
    manager.open_service(name, access)
}

/// The number of Windows for what went wrong.
fn number(e: &Error) -> Option<i32> {
    match e {
        Error::Winapi(e) => e.raw_os_error(),
        _ => None,
    }
}

fn words(e: &Error) -> String {
    match e {
        Error::Winapi(e) => format!("the service {SERVICE_NAME}: {e}"),
        e => format!("the service {SERVICE_NAME}: {e}"),
    }
}

fn process_of(service: &Service) -> Option<u32> {
    service.query_status().ok()?.process_id
}

/// Whether Windows has started this process as the service iogridd.
pub(crate) fn runs_as_the_service() -> bool {
    let it = service(SERVICE_NAME, ServiceAccess::QUERY_STATUS);
    it.is_ok_and(|it| process_of(&it) == Some(std::process::id()))
}

/// Whether Windows starts the job by itself.
pub(crate) fn starts_the_job() -> bool {
    let it = service(PROGRAM, ServiceAccess::QUERY_CONFIG).and_then(|it| it.query_config());
    it.is_ok_and(|it| it.start_type == ServiceStartType::AutoStart)
}

/// Wait until it has ended by itself, and then end it.
fn end(service: &Service) -> Result<(), String> {
    match service.stop() {
        Err(e) if number(&e) != Some(ERROR_SERVICE_NOT_ACTIVE) => {
            // It starts or ends just now, or does not listen: the next lines see to it.
            println!("{}", words(&e));
        }
        _ => {}
    }
    let from = Instant::now();
    loop {
        let status = service.query_status().map_err(|e| words(&e))?;
        if status.current_state == ServiceState::Stopped {
            return Ok(());
        }
        if from.elapsed() > END * 2 {
            return Err("it does not end".into());
        }
        if let Some(process) = status.process_id.filter(|_| from.elapsed() > END) {
            let mut kill = Command::new(of_windows("taskkill.exe"));
            kill.args(["/F", "/T", "/PID", &process.to_string()]);
            let _ = kill.stdin(Stdio::null()).status();
        }
        std::thread::sleep(Duration::from_millis(500));
    }
}

/// End the service of the job and delete it. One that there is not is fine.
pub(crate) fn delete_the_job() -> io::Result<()> {
    let access = ServiceAccess::STOP | ServiceAccess::QUERY_STATUS | ServiceAccess::DELETE;
    let job = match service(PROGRAM, access) {
        Err(e) if number(&e) == Some(ERROR_SERVICE_DOES_NOT_EXIST) => return Ok(()),
        job => job.map_err(io::Error::other)?,
    };
    // First of all, so that Windows does not start it again.
    job.delete().map_err(io::Error::other)?;
    end(&job).map_err(io::Error::other)
}

/// All that this process starts from now on ends with it, also when somebody ends it: a power cut looks the same,
/// and the next start goes on from there. Nothing of the last time works beside it then.
pub(crate) fn end_with_me() -> io::Result<()> {
    // SAFETY: it has only numbers, and zero is right for each of them.
    let mut how: JOBOBJECT_EXTENDED_LIMIT_INFORMATION = unsafe { std::mem::zeroed() };
    how.BasicLimitInformation.LimitFlags = JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE;
    let size = u32::try_from(std::mem::size_of_val(&how)).map_err(io::Error::other)?;
    // SAFETY: the two pointers may be null, and then it has no name and the usual rights.
    let all = unsafe { CreateJobObjectW(std::ptr::null(), std::ptr::null()) };
    if all.is_null() {
        return Err(io::Error::last_os_error());
    }
    // SAFETY: `how` is of the kind that this number stands for, and `size` bytes long.
    let set = unsafe {
        let how = std::ptr::from_ref(&how).cast();
        SetInformationJobObject(all, JobObjectExtendedLimitInformation, how, size)
    };
    // SAFETY: both are valid. The first one stays open until this process ends: that is what it is for.
    if set == 0 || unsafe { AssignProcessToJobObject(all, GetCurrentProcess()) } == 0 {
        return Err(io::Error::last_os_error());
    }
    Ok(())
}

/// A service has no console: from now on what this process prints stands in this file.
pub(crate) fn write_into(log: &Path) -> io::Result<()> {
    if log.metadata().is_ok_and(|it| it.len() > LOG_LIMIT) {
        fs::remove_file(log)?;
    }
    let file = File::options().create(true).append(true).open(log)?;
    // SAFETY: the file stays open until this process ends, because nobody closes it.
    if unsafe { SetStdHandle(STD_OUTPUT_HANDLE, file.into_raw_handle()) } == 0 {
        return Err(io::Error::last_os_error());
    }
    Ok(())
}

/// The computer itself.
#[derive(Debug)]
pub(crate) struct ThisComputer {
    /// For what a tool writes in between. The usual folder of the system is open to everybody.
    between: PathBuf,
}

impl ThisComputer {
    pub(crate) fn new(job: &Path) -> io::Result<Self> {
        let between = job.join("between");
        own_folder(&between)?;
        Ok(Self { between })
    }
}

impl Windows for ThisComputer {
    fn tool(&self, name: &str) -> Command {
        self.call(&of_windows(name))
    }

    /// PowerShell and curl need much of what Windows gives to every service, and only administrators change that.
    fn call(&self, program: &Path) -> Command {
        let system = of_windows("");
        let shell = system.join(r"WindowsPowerShell\v1.0");
        let mut call = Command::new(program);
        for (name, _) in std::env::vars_os() {
            // What an administrator has set for the installer is for the one that he starts.
            if name.to_string_lossy().to_uppercase().starts_with("IOGRID_") {
                call.env_remove(name);
            }
        }
        // A program for all people may have put a folder there that everybody may write in.
        let folders = [&*system, system.parent().unwrap_or(&system), &shell];
        call.env("PATH", std::env::join_paths(folders).unwrap_or_default());
        call.env("PSModulePath", shell.join("Modules"));
        call.env("TEMP", &self.between).env("TMP", &self.between);
        call.current_dir(&system).stdin(Stdio::null());
        call
    }

    fn free(&self, folder: &Path) -> Option<u64> {
        let folder: Vec<u16> = folder.as_os_str().encode_wide().chain([0]).collect();
        let (mut free, none) = (0, std::ptr::null_mut());
        // SAFETY: the name ends with a zero, and the call writes one number.
        let ok = unsafe { GetDiskFreeSpaceExW(folder.as_ptr(), &mut free, none, none) };
        (ok != 0).then_some(free / 1_000_000)
    }

    fn says(&self) -> Option<String> {
        let service = service(SERVICE_NAME, ServiceAccess::QUERY_STATUS).ok()?;
        crate::answer::ask(process_of(&service)?)
    }

    fn is_set(&self, program: &Path) -> bool {
        let plain = |text: &OsStr| {
            let text = text.to_string_lossy().to_lowercase();
            text.replace([' ', '"'], "")
        };
        let command = format!("{} run", program.display());
        let config = service(SERVICE_NAME, ServiceAccess::QUERY_CONFIG);
        config.and_then(|it| it.query_config()).is_ok_and(|it| {
            let account = it.account_name.unwrap_or_default();
            it.start_type == ServiceStartType::AutoStart
                && plain(it.executable_path.as_os_str()) == plain(command.as_ref())
                && plain(&account) == plain(ACCOUNT.as_ref())
        })
    }

    fn stop(&self) -> Result<(), String> {
        let access = ServiceAccess::STOP | ServiceAccess::QUERY_STATUS;
        end(&service(SERVICE_NAME, access).map_err(|e| words(&e))?)
    }

    fn start(&self, program: &Path) -> Result<(), String> {
        let access = ServiceAccess::CHANGE_CONFIG | ServiceAccess::START;
        let service = service(SERVICE_NAME, access).map_err(|e| words(&e))?;
        if !self.is_set(program) {
            // As `installer/install.ps1` and the .msi of this version do it.
            let how = ServiceInfo {
                name: SERVICE_NAME.into(),
                display_name: "iogrid provider".into(),
                service_type: ServiceType::OWN_PROCESS,
                start_type: ServiceStartType::AutoStart,
                error_control: ServiceErrorControl::Normal,
                executable_path: program.into(),
                launch_arguments: vec!["run".into()],
                dependencies: Vec::new(),
                account_name: Some(ACCOUNT.into()),
                account_password: None,
            };
            service.change_config(&how).map_err(|e| words(&e))?;
        }
        match service.start::<&OsStr>(&[]) {
            Err(e) if number(&e) != Some(ERROR_SERVICE_ALREADY_RUNNING) => Err(words(&e)),
            _ => Ok(()),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_tool_gets_nothing_that_a_person_has_set() {
        let folder = tempfile::tempdir().unwrap();
        let this = ThisComputer::new(folder.path()).unwrap();
        let mut shell = this.tool(r"WindowsPowerShell\v1.0\powershell.exe");
        shell.args(["-NoProfile", "-NonInteractive", "-Command"]);
        shell.arg("$env:PATH; $env:TEMP; (Get-Location).Path");
        let said = iogrid_update::tools::words_of(shell, Duration::from_secs(120)).unwrap();
        let said = said.to_lowercase();
        let lines: Vec<&str> = said.lines().collect();
        assert!(lines[0].split(';').all(|it| it.starts_with(r"c:\windows")));
        let between = folder.path().join("between");
        assert_eq!(lines[1], between.display().to_string().to_lowercase());
        assert_eq!(lines[2], r"c:\windows\system32");
        assert!(this.free(folder.path()).unwrap() > 0);
    }

    #[test]
    fn this_test_is_no_service() {
        assert!(!runs_as_the_service());
    }
}
