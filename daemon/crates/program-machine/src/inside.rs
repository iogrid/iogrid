//! The machine itself: what its kernel starts first, and how a program is locked in.
//!
//! The lock towards the Mac is the kernel of this machine. What is here holds the program in its own memory and
//! its own network, so that the machine can go on telling how it is.

use std::fs::{self, File};
use std::io::{self, IoSlice, Read, Write};
use std::os::fd::{AsFd, AsRawFd, OwnedFd};
use std::os::unix::fs::{fchown, symlink};
use std::os::unix::net::UnixStream;
use std::os::unix::process::{CommandExt, ExitStatusExt};
use std::path::{Path, PathBuf};
use std::process::{Child, Command, ExitCode, Stdio};
use std::str::FromStr;
use std::sync::{Arc, OnceLock};
use std::thread;

use nix::kmod::{finit_module, ModuleInitFlags};
use nix::libc;
use nix::mount::{mount, MsFlags};
use nix::sched::{setns, unshare, CloneFlags};
use nix::sys::resource::{setrlimit, Resource};
use nix::sys::signal::{kill, Signal};
use nix::sys::socket as sock;
use nix::sys::stat::{makedev, mknod, umask, Mode, SFlag};
use nix::unistd::{Gid, Pid, Uid};
use rustix::net::{accept_with, SocketFlags};
use rustix::thread::{remove_capability_from_bounding_set, CapabilitySet};
use seccompiler::{
    BpfProgram, SeccompAction, SeccompCmpArgLen, SeccompCmpOp, SeccompCondition, SeccompFilter,
    SeccompRule,
};
use serde::{Deserialize, Serialize};

use crate::serve::{serve, Inside};
use crate::unpack::unpack;
use crate::user::{self, User};
use crate::{No, Start, LEASE, LINES, PORT};

/// The drivers, in the order in which they are loaded (`machine/make.sh`).
const DRIVERS: &str = "/drivers";
/// The disk of this run.
const DATA: &str = "/data";
/// The files of the image on it.
const ROOT: &str = "/data/root";
/// The control group of the program.
const GROUP: &str = "/sys/fs/cgroup/program";
const PROCESSES: u32 = 4096;
const OPEN_FILES: u64 = 65536;

/// The first process. It never comes back: when it cannot go on, the machine goes off.
pub fn first() -> ! {
    let machine = Arc::new(Machine::default());
    let ended = boot().map(|listener| {
        // A program is a child of this process, and no line to the Mac may go on into it.
        let own = SocketFlags::CLOEXEC;
        let accept = || Ok(UnixStream::from(accept_with(&listener, own)?));
        serve(Arc::clone(&machine), LEASE, accept)
    });
    // Only somebody who started this machine by hand sees it.
    eprintln!("iogrid-machine: {ended:?}");
    machine.off();
    loop {
        thread::park();
    }
}

fn boot() -> io::Result<OwnedFd> {
    let quiet = MsFlags::MS_NOSUID | MsFlags::MS_NODEV | MsFlags::MS_NOEXEC;
    for (what, to, flags) in [
        ("devtmpfs", "/dev", MsFlags::MS_NOSUID),
        ("proc", "/proc", quiet),
        ("sysfs", "/sys", quiet),
        ("cgroup2", "/sys/fs/cgroup", quiet),
    ] {
        fs::create_dir_all(to)?;
        put(what, to, flags, None)?;
    }
    let mut drivers: Vec<PathBuf> = fs::read_dir(DRIVERS)?
        .map(|e| Ok(e?.path()))
        .collect::<io::Result<_>>()?;
    drivers.sort();
    for driver in drivers {
        let about = |e| io::Error::other(format!("{}: {e}", driver.display()));
        let file = File::open(&driver)?;
        finit_module(file, c"", ModuleInitFlags::empty()).map_err(about)?;
    }
    // From here on nobody loads one, also not the one for a network card.
    fs::write("/proc/sys/kernel/modules_disabled", "1")?;
    // Nobody writes the memory of a program to a disk.
    fs::write("/proc/sys/kernel/core_pattern", "")?;
    // In one of its own a program could mount what `rights` takes from it.
    fs::write("/proc/sys/user/max_user_namespaces", "0")?;
    // It opens sockets too, and `no_socket_to_the_mac` does not see them.
    fs::write("/proc/sys/kernel/io_uring_disabled", "2")?;
    // Its group holds a program at its memory. Without this a small machine would refuse what it only reserves.
    fs::write("/proc/sys/vm/overcommit_memory", "1")?;
    fs::write("/sys/fs/cgroup/cgroup.subtree_control", "+memory +pids")?;
    let listener = sock::socket(
        sock::AddressFamily::Vsock,
        sock::SockType::Stream,
        sock::SockFlag::SOCK_CLOEXEC,
        None,
    )?;
    // From anywhere: only the Mac is on the other side.
    let here = sock::VsockAddr::new(u32::MAX, PORT);
    sock::bind(listener.as_raw_fd(), &here)?;
    // All of them can come at once. nix allows only 128.
    rustix::net::listen(&listener, LINES as i32)?;
    Ok(listener)
}

fn put(what: &str, to: &str, flags: MsFlags, more: Option<&str>) -> io::Result<()> {
    mount(Some(what), to, Some(what), flags, more)
        .map_err(|e| io::Error::other(format!("{what} at {to}: {e}")))
}

#[derive(Default)]
struct Machine {
    program: OnceLock<Program>,
}

struct Program {
    network: File,
    stop_signal: Signal,
}

/// What the last step before the program needs of the order.
#[derive(Serialize, Deserialize)]
struct Begin {
    start: Start,
    uid: u32,
    gid: u32,
    groups: Vec<u32>,
    home: String,
}

fn here(e: impl std::fmt::Display) -> No {
    No::Here(e.to_string())
}

impl Inside for Machine {
    fn start(&self, start: &Start, log: io::PipeWriter) -> Result<Child, No> {
        let archive = disks().map_err(here)?;
        let user = files(archive, start)?;
        group(start.memory_mib).map_err(here)?;
        let (mut its, mine) = UnixStream::pair().map_err(here)?;
        let child = Command::new("/proc/self/exe")
            .arg("lock")
            .env_clear()
            .stdin(OwnedFd::from(mine))
            .stdout(log.try_clone().map_err(here)?)
            .stderr(log)
            .spawn()
            .map_err(here)?;
        let begin = Begin {
            start: start.clone(),
            uid: user.uid,
            gid: user.gid,
            groups: user.groups,
            home: user.home,
        };
        // It says why it cannot start the program; when the program has taken its place it says nothing.
        let mut why = Vec::new();
        serde_json::to_vec(&begin)
            .map_err(io::Error::from)
            .and_then(|begin| its.write_all(&begin))
            .and_then(|()| its.shutdown(std::net::Shutdown::Write))
            .and_then(|()| its.read_to_end(&mut why))
            .map_err(here)?;
        if !why.is_empty() {
            return Err(serde_json::from_slice(&why).unwrap_or_else(here));
        }
        let network = File::open(format!("/proc/{}/ns/net", child.id())).map_err(here)?;
        let _ = self.program.set(Program {
            network,
            stop_signal: signal(&start.stop_signal),
        });
        Ok(child)
    }

    fn ask_to_end(&self) {
        let signal = self.program.get().map(|p| p.stop_signal);
        for pid in first_of_the_group() {
            let _ = kill(pid, signal);
        }
    }

    fn end(&self) {
        let _ = fs::write(Path::new(GROUP).join("cgroup.kill"), "1");
    }

    fn wanted_memory(&self) -> bool {
        let events = fs::read_to_string(Path::new(GROUP).join("memory.events"));
        let events = events.unwrap_or_default();
        let kills = events.lines().find_map(|l| l.strip_prefix("oom_kill "));
        kills.is_some_and(|n| n.trim() != "0")
    }

    fn enter_network(&self) -> io::Result<()> {
        let program = self.program.get().ok_or(io::ErrorKind::NotConnected)?;
        Ok(setns(&program.network, CloneFlags::CLONE_NEWNET)?)
    }

    fn off(&self) {
        let _ = nix::sys::reboot::reboot(nix::sys::reboot::RebootMode::RB_POWER_OFF);
    }
}

/// As images say it: `SIGQUIT`, `QUIT` or `3`.
fn signal(said: &str) -> Signal {
    let number = said.parse::<i32>().ok();
    let named = || Signal::from_str(&format!("SIG{}", said.trim_start_matches("SIG"))).ok();
    let signal = number.map_or_else(named, |n| Signal::try_from(n).ok());
    signal.unwrap_or(Signal::SIGTERM)
}

/// The program itself: in its own table of processes it is the first one.
fn first_of_the_group() -> Vec<Pid> {
    let all = fs::read_to_string(Path::new(GROUP).join("cgroup.procs")).unwrap_or_default();
    let is_first = |pid: &&str| {
        let about = fs::read_to_string(format!("/proc/{pid}/status")).unwrap_or_default();
        let numbers = about.lines().find_map(|l| l.strip_prefix("NSpid:"));
        let numbers: Vec<&str> = numbers.unwrap_or_default().split_whitespace().collect();
        numbers.len() > 1 && numbers.last() == Some(&"1")
    };
    let pids = all.lines().filter(is_first).filter_map(|p| p.parse().ok());
    pids.map(Pid::from_raw).collect()
}

/// Makes the disk of this run ready, and opens the archive. The archive is the disk that nobody can write; the
/// one that the machine starts from has parts.
fn disks() -> io::Result<File> {
    let (mut archive, mut data) = (None, None);
    for disk in fs::read_dir("/sys/block")? {
        let disk = disk?;
        let Some(name) = disk.file_name().to_str().map(str::to_owned) else {
            continue;
        };
        if !name.starts_with("vd") {
            continue;
        }
        // The one that the machine starts from cannot be written to either.
        if disk.path().join(format!("{name}1")).exists() {
            continue;
        }
        let read = |what: &str| fs::read_to_string(disk.path().join(what));
        if read("ro")?.trim() == "1" {
            archive = Some(name);
        } else {
            data = Some((name, read("size")?.trim().to_owned()));
        }
    }
    let (Some(archive), Some((data, blocks))) = (archive, data) else {
        return Err(io::Error::other("a disk is missing"));
    };
    // The key is made here and is nowhere else, so nobody reads this disk after the machine is off: not what is
    // left of it on the disk of the Mac, and not a copy that the Mac's backup has made.
    let mut key = [0; 64];
    File::open("/dev/random")?.read_exact(&mut key)?;
    let key: String = key.iter().map(|b| format!("{b:02x}")).collect();
    let blocks = blocks.parse::<u64>().map_err(io::Error::other)? / 8 * 8;
    let table =
        format!("0 {blocks} crypt aes-xts-plain64 {key} 0 /dev/{data} 0 1 sector_size:4096\n");
    tool("dmsetup", &["create", "--noudevsync", "data"], &table)?;
    // Without a journal: nobody ever mounts it again.
    let words =
        "-q -F -t ext4 -m 0 -i 8192 -O ^has_journal -E nodiscard,lazy_itable_init=1 /dev/dm-0";
    tool("mke2fs", &words.split(' ').collect::<Vec<_>>(), "")?;
    fs::create_dir_all(DATA)?;
    let how = Some("noinit_itable");
    mount(
        Some("/dev/dm-0"),
        DATA,
        Some("ext4"),
        MsFlags::MS_NODEV,
        how,
    )?;
    File::open(format!("/dev/{archive}"))
}

/// One of Debian's own programs that are in this machine. No customer has said anything yet.
fn tool(name: &str, words: &[&str], input: &str) -> io::Result<()> {
    let mut child = Command::new(format!("/tools/{name}"))
        .args(words)
        .env_clear()
        .env("LD_LIBRARY_PATH", "/tools")
        .stdin(Stdio::piped())
        .stdout(Stdio::null())
        .stderr(Stdio::piped())
        .spawn()?;
    if let Some(mut to) = child.stdin.take() {
        to.write_all(input.as_bytes())?;
    }
    let done = child.wait_with_output()?;
    if done.status.success() {
        return Ok(());
    }
    let said = String::from_utf8_lossy(&done.stderr);
    Err(io::Error::other(format!("{name}: {}", said.trim())))
}

/// Unpacks the image, and finds its user.
fn files(archive: File, start: &Start) -> Result<User, No> {
    fs::create_dir(ROOT).map_err(here)?;
    thread::scope(|scope| {
        let unpacks = scope.spawn(|| {
            // Only this thread goes into the folder.
            unshare(CloneFlags::CLONE_FS).map_err(here)?;
            nix::unistd::chroot(ROOT).map_err(here)?;
            std::env::set_current_dir("/").map_err(here)?;
            unpack(&archive, &start.layers, Path::new("/"))?;
            user::find(&start.user, &table("/etc/passwd"), &table("/etc/group")).map_err(No::Start)
        });
        unpacks
            .join()
            .unwrap_or_else(|_| Err(here("unpacking broke off")))
    })
}

/// A table of users of the image, and no more of it than one has.
fn table(path: &str) -> String {
    let mut text = Vec::new();
    if let Ok(file) = File::open(path) {
        let _ = file.take(1 << 20).read_to_end(&mut text);
    }
    String::from_utf8_lossy(&text).into_owned()
}

/// Holds the program at what was ordered, as the place on Linux does.
fn group(memory_mib: u32) -> io::Result<()> {
    fs::create_dir(GROUP)?;
    let ordered = u64::from(memory_mib) << 20;
    // Close to the end it becomes slow, and only after that it is ended.
    let more = u64::from((memory_mib / 32).clamp(16, 128)) << 20;
    for (name, value) in [
        ("memory.high", ordered.to_string()),
        ("memory.max", (ordered + more).to_string()),
        ("memory.oom.group", "1".into()),
        ("pids.max", PROCESSES.to_string()),
    ] {
        fs::write(Path::new(GROUP).join(name), value)?;
    }
    Ok(())
}

/// The process beside the program (`iogrid-machine lock`): it goes into the group and leaves everything that
/// belongs to the machine, starts the program there as the first process, and ends as that one ends.
pub fn lock() -> ExitCode {
    let locked = || -> io::Result<_> {
        fs::write(Path::new(GROUP).join("cgroup.procs"), "0")?;
        unshare(
            CloneFlags::CLONE_NEWNS
                | CloneFlags::CLONE_NEWPID
                | CloneFlags::CLONE_NEWNET
                | CloneFlags::CLONE_NEWIPC
                | CloneFlags::CLONE_NEWUTS
                | CloneFlags::CLONE_NEWCGROUP,
        )?;
        nix::unistd::sethostname("program")?;
        loopback()?;
        fs::write("/proc/sys/net/ipv4/ip_unprivileged_port_start", "0")?;
        Command::new("/proc/self/exe").arg("begin").spawn()
    };
    let mut child = match locked() {
        Ok(child) => child,
        Err(e) => return say_no(&io::stdin(), &here(e)),
    };
    // From now on only the program holds the other end, so its start can be seen.
    if let Ok(nothing) = File::open("/dev/null") {
        let _ = rustix::stdio::dup2_stdin(nothing);
    }
    let code = child.wait().ok().and_then(|status| {
        let code = status.code().or(status.signal().map(|s| 128 + s));
        code.and_then(|c| u8::try_from(c).ok())
    });
    ExitCode::from(code.unwrap_or(u8::MAX))
}

fn say_no(to: &impl AsFd, no: &No) -> ExitCode {
    if let Ok(to) = to.as_fd().try_clone_to_owned() {
        let _ = File::from(to).write_all(&serde_json::to_vec(no).unwrap_or_default());
    }
    ExitCode::FAILURE
}

/// Switches the loopback on. A new network has no more than that one, and it has the number 1.
fn loopback() -> io::Result<()> {
    let netlink = sock::socket(
        sock::AddressFamily::Netlink,
        sock::SockType::Raw,
        sock::SockFlag::SOCK_CLOEXEC,
        sock::SockProtocol::NetlinkRoute,
    )?;
    // struct nlmsghdr: length, RTM_NEWLINK, NLM_F_REQUEST and NLM_F_ACK, number, sender.
    // struct ifinfomsg: family, kind, number of the card, IFF_UP, and that only this one is to change.
    let mut ask = Vec::new();
    ask.extend(32u32.to_ne_bytes());
    ask.extend(16u16.to_ne_bytes());
    ask.extend(5u16.to_ne_bytes());
    ask.extend([0; 8]);
    ask.extend([0; 4]);
    ask.extend(1i32.to_ne_bytes());
    ask.extend(1u32.to_ne_bytes());
    ask.extend(1u32.to_ne_bytes());
    let kernel = sock::NetlinkAddr::new(0, 0);
    let words = [IoSlice::new(&ask)];
    let flags = sock::MsgFlags::empty();
    sock::sendmsg(netlink.as_raw_fd(), &words, &[], flags, Some(&kernel))?;
    // struct nlmsgerr after the same head: 0, or the number of the error below it.
    let mut answer = [0; 512];
    let length = sock::recv(netlink.as_raw_fd(), &mut answer, flags)?;
    let code = answer[..length].get(16..20).and_then(|c| c.try_into().ok());
    match code.map(i32::from_ne_bytes) {
        Some(0) => Ok(()),
        Some(e) => Err(io::Error::from_raw_os_error(-e)),
        None => Err(io::ErrorKind::InvalidData.into()),
    }
}

/// The last step before the program (`iogrid-machine begin`), and then the program itself.
pub fn begin() -> ExitCode {
    // The program does not get this end: it closes in the moment in which the program begins.
    let Ok(answer) = rustix::io::fcntl_dupfd_cloexec(io::stdin(), 3) else {
        return ExitCode::FAILURE;
    };
    let no = match become_it() {
        Ok(never) => match never {},
        Err(no) => no,
    };
    say_no(&answer, &no)
}

fn become_it() -> Result<std::convert::Infallible, No> {
    let begin: Begin = serde_json::from_reader(io::stdin().lock()).map_err(here)?;
    let start = &begin.start;
    room(start.memory_mib).map_err(here)?;
    // As with others, a folder that the image names and does not have is made. From here on every way ends in the
    // files of the image, also one over a link or `..`.
    for folder in &start.folders {
        fs::create_dir_all(Path::new("/").join(folder))
            .map_err(|_| No::Start("a folder for its data cannot be one".into()))?;
    }
    let cwd = Path::new("/").join(&start.cwd);
    fs::create_dir_all(&cwd)
        .and_then(|()| std::env::set_current_dir(&cwd))
        .map_err(|_| No::Start("the folder in which it begins cannot be one".into()))?;
    let (name, words) = start
        .args
        .split_first()
        .ok_or_else(|| No::Start("the image names no command".into()))?;
    let mut program = Command::new(name);
    program.args(words).env_clear().stdin(Stdio::null());
    if !start.env.iter().any(|e| e.starts_with("HOME=")) {
        program.env("HOME", &begin.home);
    }
    program.envs(start.env.iter().filter_map(|e| e.split_once('=')));
    // In many images the log files are links to /dev/stdout and /dev/stderr. Whoever opens one opens this pipe, and
    // that only its owner may.
    let (user, group) = (Some(begin.uid), Some(begin.gid));
    fchown(io::stdout(), user, group).map_err(here)?;
    fchown(io::stderr(), user, group).map_err(here)?;
    rights(&begin).map_err(here)?;
    let e = program.exec();
    Err(No::Start(match e.kind() {
        io::ErrorKind::NotFound => "the image does not have its command".into(),
        io::ErrorKind::PermissionDenied => "its command may not be executed".into(),
        _ => format!("its command cannot be started: {e}"),
    }))
}

/// Goes into the files of the image, and gives them what every program expects of a computer.
fn room(memory_mib: u32) -> io::Result<()> {
    let none: Option<&str> = None;
    // Nothing that is mounted here is seen by the machine.
    mount(none, "/", none, MsFlags::MS_REC | MsFlags::MS_PRIVATE, none)?;
    mount(Some(ROOT), ROOT, none, MsFlags::MS_BIND, none)?;
    std::env::set_current_dir(ROOT)?;
    // The root of a machine that started from memory cannot be exchanged (pivot_root), only covered.
    mount(Some("."), "/", none, MsFlags::MS_MOVE, none)?;
    nix::unistd::chroot(".")?;
    std::env::set_current_dir("/")?;

    let (nosuid, noexec) = (MsFlags::MS_NOSUID, MsFlags::MS_NOEXEC);
    let quiet = nosuid | noexec | MsFlags::MS_NODEV;
    let only_read = MsFlags::MS_RDONLY;
    let shared = format!("mode=1777,size={}m", memory_mib / 2);
    for (what, to, flags, more) in [
        ("proc", "/proc", quiet, None),
        ("sysfs", "/sys", quiet | only_read, None),
        ("cgroup2", "/sys/fs/cgroup", quiet | only_read, None),
        ("tmpfs", "/dev", nosuid | noexec, Some("mode=755,size=64k")),
        (
            "devpts",
            "/dev/pts",
            nosuid | noexec,
            Some("newinstance,ptmxmode=0666,mode=0620"),
        ),
        ("tmpfs", "/dev/shm", quiet, Some(shared.as_str())),
    ] {
        fs::create_dir_all(to)?;
        put(what, to, flags, more)?;
    }
    // These are for everybody, not only for root of the image.
    let before = umask(Mode::empty());
    for (name, major, minor) in [
        ("null", 1, 3),
        ("zero", 1, 5),
        ("full", 1, 7),
        ("random", 1, 8),
        ("urandom", 1, 9),
        ("tty", 5, 0),
    ] {
        let all = Mode::from_bits_truncate(0o666);
        let path = Path::new("/dev").join(name);
        mknod(&path, SFlag::S_IFCHR, all, makedev(major, minor))?;
    }
    umask(before);
    for (name, to) in [
        ("ptmx", "pts/ptmx"),
        ("fd", "/proc/self/fd"),
        ("stdin", "/proc/self/fd/0"),
        ("stdout", "/proc/self/fd/1"),
        ("stderr", "/proc/self/fd/2"),
    ] {
        symlink(to, Path::new("/dev").join(name))?;
    }
    // The number of root is enough to write there, without any right.
    for path in ["/proc/sys", "/proc/sysrq-trigger", "/proc/irq", "/proc/bus"] {
        if Path::new(path).exists() {
            mount(Some(path), path, none, MsFlags::MS_BIND, none)?;
            let again = MsFlags::MS_BIND | MsFlags::MS_REMOUNT | quiet | only_read;
            mount(none, path, none, again, none)?;
        }
    }
    let _ = fs::create_dir_all("/etc");
    for (path, text) in [
        ("/etc/hostname", "program\n"),
        ("/etc/hosts", "127.0.0.1 localhost program\n::1 localhost\n"),
    ] {
        // Whatever the image has there.
        let _ = fs::remove_file(path);
        fs::write(path, text)?;
    }
    Ok(())
}

/// Takes away what the program does not have. The rights are those of the place on Linux.
fn rights(begin: &Begin) -> io::Result<()> {
    let kept = CapabilitySet::CHOWN
        | CapabilitySet::DAC_OVERRIDE
        | CapabilitySet::FOWNER
        | CapabilitySet::FSETID
        | CapabilitySet::KILL
        | CapabilitySet::NET_BIND_SERVICE
        | CapabilitySet::SETGID
        | CapabilitySet::SETPCAP
        | CapabilitySet::SETUID
        | CapabilitySet::SYS_CHROOT;
    let last = fs::read_to_string("/proc/sys/kernel/cap_last_cap")?;
    let last: u32 = last.trim().parse().map_err(io::Error::other)?;
    for number in 0..=last {
        let right = CapabilitySet::from_bits_retain(1 << number);
        if !kept.contains(right) {
            remove_capability_from_bounding_set(right)?;
        }
    }
    setrlimit(Resource::RLIMIT_CORE, 0, 0)?;
    setrlimit(Resource::RLIMIT_NOFILE, OPEN_FILES, OPEN_FILES)?;
    umask(Mode::from_bits_truncate(0o022));
    nix::unistd::setsid()?;
    let groups: Vec<Gid> = begin.groups.iter().map(|g| Gid::from_raw(*g)).collect();
    nix::unistd::setgroups(&groups)?;
    nix::unistd::setgid(Gid::from_raw(begin.gid))?;
    nix::unistd::setuid(Uid::from_raw(begin.uid))?;
    rustix::thread::set_no_new_privs(true)?;
    no_socket_to_the_mac().map_err(io::Error::other)
}

/// The machine's socket to the Mac belongs to no network that could be taken away. At its other end is a process of
/// Apple that breaks down when somebody opens some hundreds at once (macOS 26.7.4), and no program has any use for it.
/// So for a program there is no such kind of socket, as in the place on Linux.
fn no_socket_to_the_mac() -> Result<(), seccompiler::Error> {
    // The kernel reads no more than these 32 bits either.
    let (first, length) = (0, SeccompCmpArgLen::Dword);
    let vsock = SeccompCondition::new(first, length, SeccompCmpOp::Eq, libc::AF_VSOCK as u64)?;
    let filter = SeccompFilter::new(
        [(libc::SYS_socket, vec![SeccompRule::new(vec![vsock])?])].into(),
        SeccompAction::Allow,
        SeccompAction::Errno(libc::EAFNOSUPPORT as u32),
        std::env::consts::ARCH.try_into()?,
    )?;
    seccompiler::apply_filter(&BpfProgram::try_from(filter)?)
}

#[cfg(test)]
mod tests {
    use nix::errno::Errno;

    use super::*;

    #[test]
    fn a_program_gets_no_socket_to_the_mac() {
        // For good, but only for this thread.
        let program = thread::spawn(|| {
            rustix::thread::set_no_new_privs(true).unwrap();
            no_socket_to_the_mac().unwrap();
            let socket = |family| {
                let (kind, flags) = (sock::SockType::Stream, sock::SockFlag::empty());
                sock::socket(family, kind, flags, None).map(drop)
            };
            assert_eq!(socket(sock::AddressFamily::Vsock), Err(Errno::EAFNOSUPPORT));
            assert_eq!(socket(sock::AddressFamily::Inet), Ok(()));
            assert_eq!(socket(sock::AddressFamily::Unix), Ok(()));
        });
        program.join().unwrap();
    }

    #[test]
    fn a_signal_is_read_as_images_write_it() {
        for (said, is) in [
            ("SIGQUIT", Signal::SIGQUIT),
            ("QUIT", Signal::SIGQUIT),
            ("3", Signal::SIGQUIT),
            ("", Signal::SIGTERM),
            ("SIGRTMIN+3", Signal::SIGTERM),
            ("99", Signal::SIGTERM),
        ] {
            assert_eq!(signal(said), is, "{said}");
        }
    }
}
