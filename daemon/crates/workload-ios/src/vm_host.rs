//! Starts the virtual machines.
//!
//! macOS gives a VM the key of its hardware only if launchd itself has started the program
//! that runs it; a child of another program is refused, also one of a service (measured
//! with macOS 26). So there is a second service beside this one, `org.iogrid.vm-host`:
//! launchd listens to its socket and starts `iogridd vm-host` for each connection. That
//! reads one [`Order`] and then becomes `tart run` ([`serve`]). The connection stays
//! Tart's two outputs: it brings its last words, and it ends when Tart ends. Why a machine
//! has stopped by itself Tart says on its standard output, and then it ends with 0.
//!
//! launchd gives that service a security session of its own (`SessionCreate`). Without it
//! AppKit, which Tart needs also without a window, finds the screen of whoever sits at the
//! Mac, and macOS 15 ends a process that asks for the window manager of another account.

#![cfg_attr(not(unix), allow(dead_code))]

use std::future::Future;
use std::path::{Path, PathBuf};
use std::pin::Pin;
use std::sync::{Arc, Mutex};

use serde::{Deserialize, Serialize};
use tokio::process::Command;
use tokio::sync::oneshot;
use tokio::task::JoinHandle;

use crate::ended::End;
use crate::mac::{Blocked, Tools};
use crate::platform::Platform;
use crate::program;
use crate::tart::lock;

/// Where launchd listens. The folder belongs to root, and the socket to the account of the
/// service. `installer/install.sh` has it too.
#[cfg_attr(feature = "stand-in-mac", allow(dead_code))]
pub(crate) const SOCKET: &str = "/Library/Application Support/iogrid/vm.sock";

/// Which VM is to start, and with what. Nothing in it is a word for a command line: the
/// one that reads it makes that itself, and always with the protection of the home.
#[derive(Debug, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub(crate) struct Order {
    vm: String,
    blocked: Blocked,
    /// The VM of an image in the making may read the Mac's Xcode.
    xcode: Option<PathBuf>,
}

impl Order {
    pub(crate) fn new(vm: &str, blocked: &Blocked, xcode: Option<&Path>) -> Self {
        Self {
            vm: vm.into(),
            blocked: blocked.clone(),
            xcode: xcode.map(Path::to_path_buf),
        }
    }

    /// `tart run` for it, with the VMs in `home`.
    fn command(&self, tools: &Tools, home: &Path) -> Result<Command, String> {
        let mut command = tools.tart(home);
        command.args(["run", "--no-graphics", "--no-clipboard", "--no-audio"]);
        if program::of_vm(&self.vm).is_some() {
            if self.xcode.is_some() {
                return Err(format!("nothing is lent to {}", self.vm));
            }
            command.arg(format!("--net-softnet-block={}", Blocked::everything()));
            command.args(program::options(&home.join("vms").join(&self.vm))?);
            command.arg(&self.vm);
            return Ok(command);
        }
        let Some(platform) = Platform::of_vm(&self.vm) else {
            return Err(format!("{:?} is not a virtual machine of iogridd", self.vm));
        };
        let making = self.vm == Platform::Ios.making();
        self.blocked.check()?;
        command.arg(format!("--net-softnet-block={}", self.blocked));
        command.args(platform.options());
        if let Some(app) = &self.xcode {
            let path = app.to_str().unwrap_or_default();
            // Tart would read on behind these two.
            let plain = !path.contains([':', ',']);
            if !making || !plain || !app.is_absolute() || !path.ends_with(".app") {
                return Err(format!("{app:?} is nothing to lend to {}", self.vm));
            }
            command.arg(format!("--dir=xcode:{path}:ro"));
        }
        command.arg(&self.vm);
        Ok(command)
    }
}

/// The first line of the answer. What follows are the words of Tart.
#[derive(Debug, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
enum Answer {
    /// The process that is Tart now.
    Pid(i32),
    No(String),
}

pub(crate) type Started<'a> = Pin<Box<dyn Future<Output = Result<Running, String>> + Send + 'a>>;

/// Starts a VM.
pub(crate) trait Starter: std::fmt::Debug + Send + Sync {
    /// An error says why it can start none, as far as that can be seen.
    fn ready(&self) -> Result<(), String>;
    fn start<'a>(&'a self, order: &'a Order) -> Started<'a>;
}

/// `tart run`, which lives as long as its VM. It ends with this value.
#[derive(Debug)]
pub(crate) struct Running {
    pid: i32,
    last_words: Arc<Mutex<Vec<u8>>>,
    /// Reads the connection to its end.
    life: JoinHandle<()>,
    pub(crate) since: std::time::SystemTime,
    end: EndOf,
}

/// Brings how a process ended, or nothing when nobody can tell.
type EndOf = oneshot::Receiver<End>;
/// The process may need a moment longer than its connection.
const END_TELLS: std::time::Duration = std::time::Duration::from_secs(2);

impl Running {
    /// How it ended, as far as macOS says that.
    pub(crate) async fn end(&mut self) -> Option<End> {
        let told = tokio::time::timeout(END_TELLS, &mut self.end).await;
        told.ok()?.ok()
    }

    pub(crate) fn has_ended(&self) -> bool {
        self.life.is_finished()
    }

    pub(crate) async fn ended(&mut self) {
        if !self.life.is_finished() {
            let _ = (&mut self.life).await;
        }
    }

    pub(crate) fn last_words(&self) -> String {
        String::from_utf8_lossy(&lock(&self.last_words)).into_owned()
    }

    pub(crate) fn kill(&self) {
        // The number belongs to Tart as long as the connection is there.
        #[cfg(unix)]
        if !self.has_ended() {
            use nix::sys::signal::{kill, Signal};
            let _ = kill(nix::unistd::Pid::from_raw(self.pid), Signal::SIGKILL);
        }
    }
}

impl Drop for Running {
    fn drop(&mut self) {
        self.kill();
    }
}

#[cfg(unix)]
pub(crate) use unix::*;

#[cfg(unix)]
mod unix {
    use std::convert::Infallible;
    use std::io::{self, BufRead, Read, Write};
    use std::os::fd::{AsFd, OwnedFd};
    use std::os::unix::net::UnixStream;
    use std::os::unix::process::CommandExt;
    use std::process::Stdio;
    use std::time::Duration;

    use tokio::io::{AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader};

    use super::*;
    use crate::mac;

    /// An order or an answer is never longer than this.
    const LONGEST: u64 = 16 * 1024;
    /// How long somebody who has connected may think about his order.
    const ORDER_LIMIT: Duration = Duration::from_secs(10);
    /// launchd waits up to ten seconds before it starts the same thing again.
    const START_LIMIT: Duration = Duration::from_secs(60);

    /// The way on a Mac.
    #[cfg_attr(feature = "stand-in-mac", allow(dead_code))]
    #[derive(Debug)]
    pub(crate) struct Launchd(pub(crate) PathBuf);

    impl Starter for Launchd {
        fn ready(&self) -> Result<(), String> {
            if self.0.exists() {
                return Ok(());
            }
            Err(
                "the service that starts virtual machines is not here; run the install \
                 command again"
                    .into(),
            )
        }

        fn start<'a>(&'a self, order: &'a Order) -> Started<'a> {
            Box::pin(async move {
                let connection = UnixStream::connect(&self.0).map_err(|e| {
                    format!("the service that starts virtual machines does not answer: {e}")
                })?;
                begin(connection, order, end_of).await
            })
        }
    }

    /// Learns how the process `pid` ends. It is no child of this program, but macOS tells
    /// that also whoever may kill it (READ: `filt_procattach` in its kernel, macOS 15 and 26).
    #[cfg(target_os = "macos")]
    fn end_of(pid: i32) -> EndOf {
        use nix::errno::Errno;
        use nix::sys::event::{EvFlags, EventFilter, FilterFlag, KEvent, Kqueue};

        // NOTE_EXIT_DETAIL in macOS's sys/event.h, which nix does not name.
        const DETAIL: FilterFlag = FilterFlag::from_bits_retain(0x0200_0000);

        let (tell, end) = oneshot::channel();
        let what = FilterFlag::NOTE_EXIT | FilterFlag::NOTE_EXITSTATUS | DETAIL;
        let number = usize::try_from(pid).unwrap_or_default();
        let process = EventFilter::EVFILT_PROC;
        let ask = KEvent::new(number, process, EvFlags::EV_ADD, what, 0, 0);
        let queue = Kqueue::new().and_then(|q| q.kevent(&[ask], &mut [], None).map(|_| q));
        match queue {
            Ok(queue) => {
                // It sleeps in the kernel for as long as the machine runs.
                std::thread::spawn(move || {
                    let mut seen = [ask];
                    let told = loop {
                        match queue.kevent(&[], &mut seen, None) {
                            Err(Errno::EINTR) => {}
                            told => break told,
                        }
                    };
                    if let (Ok(1), Ok(status)) = (told, i32::try_from(seen[0].data())) {
                        let _ = tell.send(End(status));
                    }
                });
            }
            Err(e) => tracing::warn!(error = %e, "nobody will tell how this machine ends"),
        }
        end
    }

    #[cfg(not(target_os = "macos"))]
    fn end_of(_: i32) -> EndOf {
        oneshot::channel().1
    }

    /// Does what launchd does, for tests: starts a program for a connection.
    #[cfg(any(test, feature = "stand-in-mac"))]
    #[derive(Debug)]
    pub(crate) struct Child {
        pub(crate) program: PathBuf,
        pub(crate) args: Vec<String>,
        pub(crate) state_dir: PathBuf,
    }

    #[cfg(any(test, feature = "stand-in-mac"))]
    impl Child {
        fn connect(&self) -> io::Result<(UnixStream, EndOf)> {
            let (ours, theirs) = UnixStream::pair()?;
            // It leads a session of its own there.
            let mut child = std::process::Command::new("setsid")
                .arg(&self.program)
                .args(&self.args)
                .env("IOGRID_STATE_DIR", &self.state_dir)
                .stdin(OwnedFd::from(theirs))
                .stdout(Stdio::null())
                .stderr(Stdio::null())
                .spawn()?;
            // Nobody else collects it.
            let (tell, end) = oneshot::channel();
            std::thread::spawn(move || {
                let status = std::os::unix::process::ExitStatusExt::into_raw(child.wait()?);
                let _ = tell.send(End(status));
                io::Result::Ok(())
            });
            Ok((ours, end))
        }
    }

    #[cfg(any(test, feature = "stand-in-mac"))]
    impl Starter for Child {
        fn ready(&self) -> Result<(), String> {
            Ok(())
        }

        fn start<'a>(&'a self, order: &'a Order) -> Started<'a> {
            Box::pin(async move {
                let (connection, end) = self.connect().map_err(|e| e.to_string())?;
                begin(connection, order, |_| end).await
            })
        }
    }

    /// Give the order, and wait until the program at the other end is Tart.
    pub(super) async fn begin(
        connection: UnixStream,
        order: &Order,
        end_of: impl FnOnce(i32) -> EndOf,
    ) -> Result<Running, String> {
        let since = std::time::SystemTime::now();
        let order = serde_json::to_string(order).map_err(|e| e.to_string())? + "\n";
        let ask = async {
            connection.set_nonblocking(true)?;
            let mut connection = BufReader::new(tokio::net::UnixStream::from_std(connection)?);
            let sent = connection.get_mut().write_all(order.as_bytes()).await;
            let mut line = String::new();
            let read = (&mut connection).take(LONGEST).read_line(&mut line).await;
            // A program that has ended before it read the order may have said why.
            if line.is_empty() {
                sent?;
                read?;
            }
            io::Result::Ok((connection, line))
        };
        let no = |why: &str| format!("the virtual machine did not start: {why}");
        let (connection, line) = match tokio::time::timeout(START_LIMIT, ask).await {
            Err(_) => return Err(no("launchd starts nothing for it")),
            Ok(done) => done.map_err(|e| no(&e.to_string()))?,
        };
        let pid = match serde_json::from_str(&line) {
            Ok(Answer::Pid(pid @ 2..)) => pid,
            Ok(Answer::No(why)) => return Err(no(&why)),
            // Whatever else comes there are the last words of that program.
            _ => {
                let why = "the program that launchd starts for it does not answer";
                return Err(no(&format!("{why}: {}", line.trim())));
            }
        };
        let end = end_of(pid);
        let last_words = Arc::new(Mutex::new(Vec::new()));
        let words = Arc::clone(&last_words);
        let read = async move {
            mac::listen(Some(connection), |new| {
                mac::keep_end(&mut lock(&words), new)
            })
            .await;
        };
        Ok(Running {
            pid,
            last_words,
            life: tokio::spawn(read),
            since,
            end,
        })
    }

    /// Take one order from the standard input and become the VM that it names. It returns
    /// only when that did not work, and whoever asked knows it then.
    pub(crate) fn serve(tools: &Tools, home: &Path) -> String {
        let connection = match io::stdin().as_fd().try_clone_to_owned() {
            Ok(connection) => UnixStream::from(connection),
            Err(e) => return e.to_string(),
        };
        let why = match read_order(&connection).and_then(|order| order.command(tools, home)) {
            Ok(mut tart) => match become_it(&connection, tart.as_std_mut()) {
                Ok(never) => match never {},
                // These are the last words of what did not become Tart.
                Err(e) => format!("{}: {e}", tools.tart),
            },
            Err(why) => serde_json::to_string(&Answer::No(why)).unwrap_or_default(),
        };
        let _ = writeln!(&connection, "{why}");
        why
    }

    fn read_order(connection: &UnixStream) -> Result<Order, String> {
        let mut line = String::new();
        let mut read = || {
            // It may come from a listener that does not wait.
            connection.set_nonblocking(false)?;
            connection.set_read_timeout(Some(ORDER_LIMIT))?;
            io::BufReader::new(connection.take(LONGEST)).read_line(&mut line)
        };
        read().map_err(|e| format!("no order came: {e}"))?;
        serde_json::from_str(&line).map_err(|e| format!("this is no order: {e}"))
    }

    fn become_it(
        connection: &UnixStream,
        tart: &mut std::process::Command,
    ) -> io::Result<Infallible> {
        let output = OwnedFd::from(connection.try_clone()?);
        let errors = OwnedFd::from(connection.try_clone()?);
        let pid = i32::try_from(std::process::id()).map_err(io::Error::other)?;
        let mut connection = connection;
        writeln!(connection, "{}", serde_json::to_string(&Answer::Pid(pid))?)?;
        tart.stdin(Stdio::null()).stdout(output).stderr(errors);
        Err(tart.exec())
    }
}

/// There is no launchd, and no VM with macOS.
#[cfg(not(unix))]
#[derive(Debug)]
pub(crate) struct Launchd(pub(crate) PathBuf);

#[cfg(not(unix))]
impl Starter for Launchd {
    fn ready(&self) -> Result<(), String> {
        Err("virtual machines with macOS need a Mac".into())
    }

    fn start<'a>(&'a self, _: &'a Order) -> Started<'a> {
        Box::pin(async { self.ready().and(Err(String::new())) })
    }
}

#[cfg(all(test, unix))]
mod tests {
    use super::*;

    const MAKING: &str = "iogridd-making";

    fn blocked() -> Blocked {
        serde_json::from_str(r#"{"networks":[["203.0.113.64",27]],"ports":true}"#).unwrap()
    }

    fn words(order: &Order) -> Result<Vec<String>, String> {
        let command = order.command(&Tools::default(), Path::new("/state/tart"))?;
        let words = command.as_std().get_args();
        Ok(words.map(|w| w.to_str().unwrap().to_string()).collect())
    }

    const BUILD: &str = "iogridd-ios-11111111-1111-4111-8111-111111111111";
    const ANDROID: &str = "iogridd-android-11111111-1111-4111-8111-111111111111";

    #[test]
    fn a_vm_starts_only_with_the_protection_of_the_home() {
        let block = "--net-softnet-block=@host,224.0.0.0/4,203.0.113.64/27,out proto tcp port 25";
        let quiet = ["run", "--no-graphics", "--no-clipboard", "--no-audio"];
        assert_eq!(
            words(&Order::new(BUILD, &blocked(), None)).unwrap(),
            [&quiet[..], &[block, BUILD][..]].concat()
        );
        let xcode = Path::new("/Applications/Xcode 26.app");
        assert_eq!(
            words(&Order::new(MAKING, &blocked(), Some(xcode))).unwrap(),
            [
                &quiet[..],
                &[block, "--dir=xcode:/Applications/Xcode 26.app:ro", MAKING][..]
            ]
            .concat()
        );
        // The machine for Android has the same, and Rosetta for Google's programs.
        for vm in [ANDROID, "iogridd-making-android"] {
            assert_eq!(
                words(&Order::new(vm, &blocked(), None)).unwrap(),
                [&quiet[..], &[block, "--rosetta=rosetta", vm][..]].concat()
            );
        }
    }

    #[test]
    fn the_machine_of_a_program_gets_no_network_whatever_was_ordered() {
        let vm = &format!("iogridd-program-{}", "0a".repeat(16));
        let nothing = "--net-softnet-block=@host,224.0.0.0/4,0.0.0.0/0";
        let image = &format!("--disk=/state/tart/vms/{vm}/image.tar:ro");
        let data = &format!("--disk=/state/tart/vms/{vm}/data.img:sync=none");
        let all = [
            "run",
            "--no-graphics",
            "--no-clipboard",
            "--no-audio",
            nothing,
            "--root-disk-opts=ro",
            image,
            data,
            vm,
        ];
        assert_eq!(words(&Order::new(vm, &blocked(), None)).unwrap(), all);
        let xcode = Path::new("/Applications/Xcode.app");
        let why = words(&Order::new(vm, &blocked(), Some(xcode))).unwrap_err();
        assert!(why.starts_with("nothing is lent"), "{why}");
        // Tart would read these as something else than one file.
        for home in ["/a:ro,b", "/a,b", "~/tart", "tart"] {
            let order = Order::new(vm, &blocked(), None);
            let why = order.command(&Tools::default(), Path::new(home));
            assert!(why.unwrap_err().contains("cannot have its disks"), "{home}");
        }
    }

    #[tokio::test]
    async fn a_program_that_is_no_starter_says_why() {
        let old = Child {
            program: "sh".into(),
            args: ["-c", "echo no such command >&0"].map(String::from).into(),
            state_dir: "/".into(),
        };
        let order = Order::new(BUILD, &blocked(), None);
        let why = old.start(&order).await.unwrap_err();
        assert!(why.ends_with("does not answer: no such command"), "{why}");
    }

    #[tokio::test]
    async fn a_program_that_ended_before_the_order_says_why() {
        let (ours, mut its) = std::os::unix::net::UnixStream::pair().unwrap();
        std::io::Write::write_all(&mut its, b"no such command\n").unwrap();
        drop(its);
        let order = Order::new(BUILD, &blocked(), None);
        let nobody = |_| oneshot::channel().1;
        let why = unix::begin(ours, &order, nobody).await.unwrap_err();
        assert!(why.ends_with("does not answer: no such command"), "{why}");
    }

    #[test]
    fn nothing_else_can_be_ordered() {
        for vm in [
            "",
            "--version",
            "sequoia",
            "iogridd-image-26.5-one",
            "iogridd-image-android-1-one",
            "iogridd-android-x",
            "iogridd-ios-x",
            "iogridd-program-x",
            "iogridd-program-0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0/",
            "../x",
        ] {
            let why = words(&Order::new(vm, &blocked(), None)).unwrap_err();
            assert!(why.contains("is not a virtual machine of iogridd"), "{why}");
        }
        for (vm, xcode) in [
            (BUILD, "/Applications/Xcode.app"),
            (ANDROID, "/Applications/Xcode.app"),
            ("iogridd-making-android", "/Applications/Xcode.app"),
            (MAKING, "/Users/me"),
            (MAKING, "Xcode.app"),
            (MAKING, "/a:rw,tag=x/Xcode.app"),
        ] {
            let why = words(&Order::new(vm, &blocked(), Some(Path::new(xcode)))).unwrap_err();
            assert!(why.contains("nothing to lend"), "{why}");
        }
        for text in [
            r#"{"vm":"x","blocked":{"networks":[["203.0.113.64,@any",27]],"ports":true},"xcode":null}"#,
            r#"{"vm":"x","blocked":{"networks":[],"ports":true},"xcode":null,"args":["--net-bridged"]}"#,
            r#"{"vm":"x","xcode":null}"#,
        ] {
            assert!(serde_json::from_str::<Order>(text).is_err(), "{text}");
        }
        let far = r#"{"networks":[["203.0.113.64",99]],"ports":true}"#;
        let far: Blocked = serde_json::from_str(far).unwrap();
        assert!(words(&Order::new(BUILD, &far, None)).is_err());
    }
}
