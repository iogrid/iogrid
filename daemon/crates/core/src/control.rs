//! What the people of a Mac ask the service: `iogridd status`, `signing-key`, `pause`,
//! `resume`, `stop`, `connect`, `services`, `update` and `ios-image`, and the menu bar app. The job of root
//! that puts new versions in asks `status` too (`iogrid_platform_mac::update_host`), and the installer `free`.
//!
//! On macOS iogridd is a service with an account of its own, and its state folder, with
//! the key of the local web interface, is closed for everybody else. So it listens on a
//! Unix socket that all may open, and the kernel says who asks. Everybody may see how it
//! is. The rest is for the administrators and for the person who installed it, and one thing for
//! him alone: only his account asks macOS for this service ([`crate::reader`]).
//!
//! One question for each connection, a line of JSON: `{"cmd":"pause"}`. The answer is any
//! number of lines `{"say":"..."}` for the person and a last one, `{"ok":true}` or
//! `{"ok":false,"error":"..."}`. For `quit` it is the last one alone. The menu bar app is
//! `installer/macos/statusbar`.

use std::collections::HashMap;
use std::io;
use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::sync::Arc;
use std::time::Duration;

use serde::{Deserialize, Serialize};
use tokio::io::{AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader};
use tokio::net::unix::OwnedWriteHalf;
use tokio::net::{UnixListener, UnixStream};
use tokio::sync::{mpsc, Notify, OwnedSemaphorePermit, Semaphore};
use tokio::time::timeout;

use iogrid_sign_in_help::Seen;
use iogrid_workload_ios::RunnerChoice;

use crate::connect::Connector;
use crate::ios_image::{self, ImageCmd};
use crate::program::{Itself, Program};
use crate::services::{Secret, Services, Window, PUT_READER};
use crate::{status, DaemonConfig, SchedulerHandle};

/// A question is never longer than this.
const LONGEST: u64 = 8 * 1024;
/// How long somebody may take to ask, or to read a line.
pub(crate) const PATIENCE: Duration = Duration::from_secs(if cfg!(test) { 2 } else { 20 });
/// So many questions of one account are answered at the same time. The others have places
/// of their own, so nobody can keep the owner from a pause.
const MOST: usize = 8;

/// A question.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(tag = "cmd", rename_all = "kebab-case")]
pub enum Ask {
    /// How is it?
    Status,
    /// With which key do customers check what this Mac has built? It is public.
    SigningKey,
    /// Take nothing new, until `Resume`.
    Pause,
    /// Go on.
    Resume,
    /// End. launchd starts it again with the Mac.
    Quit,
    /// Where does the browser of this person connect this Mac, or change what it does? The
    /// address holds a secret that counts once, see [`crate::connect`].
    Connect,
    /// Where does the browser of this person choose what this Mac does? The page opens only with
    /// this secret, see [`crate::services`].
    Services {
        /// From whoever asks: only he and the page that he opens have it. A new one for each start of this service.
        secret: Secret,
    },
    /// Is there something that the menu bar app asks this person by itself? And his answer. A yes is the one of
    /// the page of `Services`.
    Question {
        /// What he has pressed.
        #[serde(default)]
        yes: Option<bool>,
    },
    /// Not a question: this one asks macOS for the service, see [`crate::reader`].
    SignInReader {
        /// Of its iogridd.
        version: String,
    },
    /// Take the new version that is there.
    Update,
    /// Take nothing new for some minutes: is somebody still here? See [`Program::make_free`].
    Free,
    /// See [`ImageCmd`].
    IosImage {
        /// What to do.
        what: ImageCmd,
    },
}

/// A line of the answer.
#[derive(Debug, Default, Serialize, Deserialize)]
pub(crate) struct Line {
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub(crate) say: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub(crate) ok: Option<bool>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    error: Option<String>,
    /// How `iogridd` ends that has asked, if not with 0.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    code: Option<i32>,
    /// With the last line of `status`, for the menu bar app.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    machine: Option<Machine>,
    /// With `question`: what the menu bar app shows.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    window: Option<Window>,
}

/// Whose this machine is, what it does for others and which version it has. The menu bar app
/// shows it, and says when that is not what the person has seen there the last time: any program
/// in his account can have changed it with [`Ask::Connect`] or [`Ask::Services`].
#[derive(Debug, Serialize, Deserialize)]
struct Machine {
    account: String,
    iphone: bool,
    android: bool,
    connection: bool,
    /// ioGrid's AI models.
    #[serde(default)]
    programs: bool,
    /// Customers' programs beside them.
    #[serde(default)]
    programs_of_others: bool,
    /// Help with signing in, and whether for other people too.
    #[serde(default)]
    help: bool,
    #[serde(default)]
    help_others: bool,
    #[serde(flatten)]
    program: Itself,
}

impl Machine {
    fn new(config: &DaemonConfig, help: &Seen, program: Itself) -> Self {
        Self {
            program,
            account: config.account.clone(),
            iphone: config.ios_runner != RunnerChoice::Off,
            android: config.android_builds,
            connection: config.share_connection,
            programs: config.programs,
            programs_of_others: config.programs && config.programs_of_others,
            help: help.on,
            help_others: help.others,
        }
    }
}

/// Who may do more than look.
#[derive(Debug, Clone)]
pub struct People {
    /// A file of root with the number of the person who installed iogridd.
    pub installed_by: PathBuf,
    /// The group of the administrators.
    pub admins: u32,
}

fn is(text: &str, number: u32) -> bool {
    text.trim().parse() == Ok(number)
}

impl People {
    /// Whether this is the person who installed iogridd, and nobody else.
    fn installed(&self, uid: u32) -> bool {
        std::fs::read_to_string(&self.installed_by).is_ok_and(|text| is(&text, uid))
    }

    async fn may_change(&self, uid: u32) -> bool {
        if uid == 0 || self.installed(uid) {
            return true;
        }
        let mut id = tokio::process::Command::new("/usr/bin/id");
        id.args(["-G", &uid.to_string()]).kill_on_drop(true);
        let groups = timeout(PATIENCE, id.stdin(Stdio::null()).output()).await;
        groups.is_ok_and(|out| {
            out.is_ok_and(|out| {
                let groups = String::from_utf8_lossy(&out.stdout);
                out.status.success() && groups.split_whitespace().any(|g| is(g, self.admins))
            })
        })
    }
}

/// The side of the service.
#[derive(Debug)]
pub struct Control {
    /// Its state folder.
    pub state_dir: PathBuf,
    /// Knows the pause.
    pub scheduler: SchedulerHandle,
    /// Ends the program.
    pub shutdown: Arc<Notify>,
    /// Waits for the browser.
    pub connector: Arc<Connector>,
    /// The page on this Mac.
    pub services: Arc<Services>,
    /// Knows whether there is a new version.
    pub program: Arc<Program>,
    /// Who may do more than look.
    pub people: People,
}

/// Listen on `socket`, for everybody on this machine. Its folder has to be there.
pub fn listen(socket: &Path) -> io::Result<UnixListener> {
    use std::os::unix::fs::PermissionsExt;
    match std::fs::remove_file(socket) {
        Err(e) if e.kind() != io::ErrorKind::NotFound => return Err(e),
        _ => {}
    }
    let listener = UnixListener::bind(socket)?;
    std::fs::set_permissions(socket, std::fs::Permissions::from_mode(0o666))?;
    Ok(listener)
}

/// The places of each account.
#[derive(Default)]
struct Places(HashMap<u32, Arc<Semaphore>>);

impl Places {
    fn take(&mut self, who: u32) -> Option<OwnedSemaphorePermit> {
        let its = self.0.entry(who);
        let its = its.or_insert_with(|| Arc::new(Semaphore::new(MOST)));
        Arc::clone(its).try_acquire_owned().ok()
    }
}

/// Answer until this future is dropped.
pub async fn serve(listener: UnixListener, control: Arc<Control>) {
    let mut places = Places::default();
    loop {
        let connection = match listener.accept().await {
            Ok((connection, _)) => connection,
            Err(e) => {
                tracing::warn!(error = %e, "the control socket");
                tokio::time::sleep(Duration::from_secs(1)).await;
                continue;
            }
        };
        let Ok(who) = connection.peer_cred().map(|c| c.uid()) else {
            continue;
        };
        let Some(place) = places.take(who) else {
            continue;
        };
        let control = Arc::clone(&control);
        tokio::spawn(async move {
            let _place = place;
            if let Err(e) = control.answer(connection, who).await {
                tracing::debug!(error = %e, "somebody asked and did not hear the answer");
            }
        });
    }
}

impl Control {
    async fn answer(&self, connection: UnixStream, who: u32) -> io::Result<()> {
        let (question, mut to) = connection.into_split();
        let mut question = BufReader::new(question);
        let mut line = String::new();
        let mut first = (&mut question).take(LONGEST);
        timeout(PATIENCE, first.read_line(&mut line)).await??;
        let ask = match serde_json::from_str(&line) {
            Ok(ask) => ask,
            Err(_) => return refuse(&mut to, "this iogridd does not know that").await,
        };
        if let Ask::SignInReader { version } = &ask {
            // What macOS says to the account of somebody else is not for him who installed this.
            if !self.people.installed(who) {
                return end(&mut to).await;
            }
            if version != env!("CARGO_PKG_VERSION") {
                return refuse(&mut to, "this is another version").await;
            }
            let place = self.services.help.place();
            let reader = &self.services.reader;
            return reader.serve(question.into_inner(), to, place).await;
        }
        if !matches!(ask, Ask::Status | Ask::SigningKey) {
            if !self.people.may_change(who).await {
                let why = "only an administrator of this Mac, or the person who installed \
                           iogridd, may do that";
                return refuse(&mut to, why).await;
            }
            // The app looks for this all day.
            if !matches!(ask, Ask::Question { yes: None }) {
                tracing::info!(?ask, who, "asked on the control socket");
            }
        }
        let mut code = 0;
        let mut machine = None;
        let mut window = None;
        match ask {
            Ask::Status => match DaemonConfig::read(&self.state_dir) {
                Ok(config) => {
                    let (words, exit) = status::report(&config).await;
                    say(&mut to, &words).await?;
                    if let Some(words) = self.services.words() {
                        say(&mut to, &words).await?;
                    }
                    code = exit;
                    let help = self.services.help.see();
                    machine = Some(Machine::new(&config, &help, self.program.itself()));
                }
                Err(e) => return refuse(&mut to, &format!("{e:#}")).await,
            },
            Ask::SigningKey => match iogrid_workload_ios::public_key(&self.state_dir) {
                Ok(key) => say(&mut to, &key).await?,
                Err(why) => return refuse(&mut to, &why).await,
            },
            Ask::Pause => {
                self.scheduler.set_manual_pause(true);
                say(&mut to, status::PAUSED).await?;
            }
            Ask::Resume => {
                self.scheduler.set_manual_pause(false);
                say(&mut to, status::RESUMED).await?;
            }
            Ask::Quit => self.shutdown.notify_one(),
            Ask::Update => say(&mut to, &self.program.press()).await?,
            Ask::Free => {
                let free = self.program.make_free();
                let (words, exit) = status::whether_free(&free);
                if !words.is_empty() {
                    say(&mut to, words).await?;
                }
                code = exit;
            }
            // It gets into no log: `ask` is all that is written above.
            Ask::Connect => match self.connector.address().await {
                Ok(address) => say(&mut to, &address).await?,
                Err(e) => return refuse(&mut to, &format!("{e:#}")).await,
            },
            // Nor does this.
            Ask::Services { secret } => {
                let installed = self.people.installed(who);
                let (address, open) = match self.services.open(secret, installed).await {
                    Ok(opened) => opened,
                    Err(why) => return refuse(&mut to, &why).await,
                };
                say(&mut to, &address).await?;
                let mut asked = None;
                let mut more = [0];
                loop {
                    let needs = tokio::select! {
                        needs = open.needs_reader(&mut asked) => needs,
                        // Whoever asked is gone, and the page with him.
                        _ = question.read(&mut more) => return Ok(()),
                    };
                    if !needs {
                        break;
                    }
                    say(&mut to, PUT_READER).await?;
                }
            }
            Ask::Question { yes: None } => window = self.services.question().await,
            Ask::Question { yes: Some(yes) } => {
                let installed = self.people.installed(who);
                match self.services.answer(yes, installed).await {
                    Ok(next) => window = next,
                    Err(why) => return refuse(&mut to, &why).await,
                }
            }
            Ask::SignInReader { .. } => {}
            Ask::IosImage { what } => {
                let config = match DaemonConfig::read(&self.state_dir) {
                    Ok(config) => config,
                    Err(e) => return refuse(&mut to, &format!("{e:#}")).await,
                };
                let (heard, mut lines) = mpsc::unbounded_channel();
                let job = ios_image::run(&config, what, move |line: &str| {
                    let _ = heard.send(line.to_string());
                });
                tokio::pin!(job);
                let mut more = [0];
                let done = loop {
                    tokio::select! {
                        biased;
                        Some(line) = lines.recv() => say(&mut to, &line).await?,
                        done = &mut job => break done,
                        // Whoever asked has pressed Ctrl-C. The job ends with that.
                        _ = question.read(&mut more) => return Ok(()),
                    }
                };
                while let Ok(line) = lines.try_recv() {
                    say(&mut to, &line).await?;
                }
                if let Err(why) = done {
                    return refuse(&mut to, &why).await;
                }
            }
        }
        let end = Line {
            ok: Some(true),
            code: (code != 0).then_some(code),
            machine,
            window,
            ..Line::default()
        };
        write(&mut to, &end).await
    }
}

/// The answer ends well, and has no more to say.
pub(crate) async fn end(to: &mut OwnedWriteHalf) -> io::Result<()> {
    let line = Line {
        ok: Some(true),
        ..Line::default()
    };
    write(to, &line).await
}

pub(crate) async fn say(to: &mut OwnedWriteHalf, words: &str) -> io::Result<()> {
    let line = Line {
        say: Some(words.into()),
        ..Line::default()
    };
    write(to, &line).await
}

async fn refuse(to: &mut OwnedWriteHalf, why: &str) -> io::Result<()> {
    let line = Line {
        ok: Some(false),
        error: Some(why.into()),
        ..Line::default()
    };
    write(to, &line).await
}

async fn write(to: &mut OwnedWriteHalf, line: &Line) -> io::Result<()> {
    let line = serde_json::to_string(line)? + "\n";
    timeout(PATIENCE, to.write_all(line.as_bytes())).await?
}

/// What came of a question.
#[derive(Debug, PartialEq, Eq)]
pub enum Answer {
    /// It is done, and `iogridd` ends with this.
    Done(i32),
    /// The service says why it did not do it.
    No(String),
    /// Nobody answers.
    Nobody(String),
}

/// Ask the service that listens on `socket`. `hear` gets each line for the person.
pub async fn ask(socket: &Path, what: &Ask, mut hear: impl FnMut(&str)) -> Answer {
    let nobody = |e: &dyn std::fmt::Display| Answer::Nobody(e.to_string());
    let connection = match UnixStream::connect(socket).await {
        Ok(connection) => connection,
        Err(e) => return nobody(&format!("nothing answers on {}: {e}", socket.display())),
    };
    let (from, mut to) = connection.into_split();
    let question = serde_json::to_string(what).unwrap_or_default() + "\n";
    if let Err(e) = to.write_all(question.as_bytes()).await {
        return nobody(&e);
    }
    let mut lines = BufReader::new(from).lines();
    while let Ok(Some(line)) = lines.next_line().await {
        let line: Line = match serde_json::from_str(&line) {
            Ok(line) => line,
            Err(_) => return nobody(&"another program answers there"),
        };
        if let Some(words) = &line.say {
            hear(words);
        }
        match line.ok {
            Some(true) => return Answer::Done(line.code.unwrap_or(0)),
            Some(false) => return Answer::No(line.error.unwrap_or_default()),
            None => {}
        }
    }
    nobody(&"it ended before it had answered")
}

#[cfg(test)]
pub(crate) mod tests {
    use super::*;
    use crate::reader::Reader;
    use iogrid_scheduler::{PauseReason, State};
    use iogrid_sign_in_help::Help;

    pub(crate) struct Service {
        pub(crate) dir: tempfile::TempDir,
        scheduler: SchedulerHandle,
        shutdown: Arc<Notify>,
        pub(crate) services: Arc<Services>,
        renewal: Arc<crate::renewal::Renewal>,
    }

    impl Service {
        /// `installed_by` this user, or by another one.
        pub(crate) fn new(by_me: bool) -> Self {
            // Nobody is in this group.
            Self::with(by_me, 4_000_000_000)
        }

        pub(crate) fn with(by_me: bool, admins: u32) -> Self {
            Self::in_folder(tempfile::tempdir().unwrap(), by_me, admins)
        }

        /// Another one with this folder.
        pub(crate) fn starts_again(self) -> Self {
            Self::in_folder(self.dir, true, 4_000_000_000)
        }

        fn in_folder(dir: tempfile::TempDir, by_me: bool, admins: u32) -> Self {
            let me = std::os::unix::fs::MetadataExt::uid(&dir.path().metadata().unwrap());
            let person = if by_me { me } else { me + 1 };
            std::fs::write(dir.path().join("installed-by"), format!("{person}\n")).unwrap();
            let config = DaemonConfig {
                state_dir: dir.path().into(),
                // A port on which nobody listens.
                ui_listen: "127.0.0.1:9".parse().unwrap(),
                account: "al…@example.com".into(),
                android_builds: true,
                // As the start before has left it.
                ..DaemonConfig::read(dir.path()).unwrap()
            };
            config.save().unwrap();
            let shutdown = Arc::new(Notify::new());
            let renewal = Arc::new(crate::renewal::Renewal::new(shutdown.clone()));
            let connector = Arc::new(Connector::new(&config, renewal.clone()));
            let reader = Arc::new(Reader::default());
            let help = Help::open(dir.path(), reader.clone(), || false);
            let services = Arc::new(Services::new(
                &config,
                connector.clone(),
                renewal.clone(),
                Arc::default(),
                Arc::new(help),
                reader,
            ));
            let service = Self {
                scheduler: SchedulerHandle::new(config.scheduler()),
                shutdown,
                dir,
                services,
                renewal: renewal.clone(),
            };
            let control = Control {
                state_dir: service.dir.path().into(),
                scheduler: service.scheduler.clone(),
                shutdown: Arc::clone(&service.shutdown),
                connector,
                services: service.services.clone(),
                program: Arc::new(Program::new(renewal)),
                people: People {
                    installed_by: service.dir.path().join("installed-by"),
                    admins,
                },
            };
            let listener = listen(&service.socket()).unwrap();
            tokio::spawn(serve(listener, Arc::new(control)));
            service
        }

        pub(crate) fn socket(&self) -> PathBuf {
            self.dir.path().join("iogridd.sock")
        }

        pub(crate) async fn ask(&self, what: Ask) -> (Answer, Vec<String>) {
            let mut said = Vec::new();
            let hear = |line: &str| said.push(line.to_string());
            let answer = ask(&self.socket(), &what, hear).await;
            (answer, said)
        }

        fn paused(&self) -> bool {
            self.scheduler.current() == State::Paused(PauseReason::ManuallyPaused)
        }

        pub(crate) async fn raw(&self, question: &str) -> String {
            let mut connection = UnixStream::connect(self.socket()).await.unwrap();
            connection.write_all(question.as_bytes()).await.unwrap();
            let mut answer = String::new();
            connection.read_to_string(&mut answer).await.unwrap();
            answer
        }
    }

    #[tokio::test]
    async fn the_person_who_installed_it_can_pause_and_stop_it() {
        let service = Service::new(true);
        assert_eq!(service.ask(Ask::Pause).await.0, Answer::Done(0));
        assert!(service.paused());
        assert_eq!(service.ask(Ask::Resume).await.0, Answer::Done(0));
        assert!(!service.paused());
        // The menu bar app reads one short line.
        assert_eq!(service.raw("{\"cmd\":\"quit\"}\n").await, "{\"ok\":true}\n");
        timeout(PATIENCE, service.shutdown.notified())
            .await
            .unwrap();
    }

    /// The installer goes on with 0 and waits with the other one.
    #[tokio::test]
    async fn the_installer_hears_whether_somebody_is_here() {
        use crate::renewal::Work;
        let service = Service::new(true);
        assert_eq!(service.ask(Ask::Free).await, (Answer::Done(0), Vec::new()));
        let phone = ("a phone", std::time::SystemTime::now());
        service.renewal.set_here(Work::Builds, vec![phone]);
        let (answer, said) = service.ask(Ask::Free).await;
        assert_eq!(answer, Answer::Done(status::BUSY));
        assert!(
            said.len() == 1 && said[0].starts_with("a phone since "),
            "{said:?}"
        );
    }

    // The icon at the top of the screen opens it, as often as somebody clicks.
    #[tokio::test]
    async fn the_person_who_installed_it_gets_the_page_that_connects_it() {
        let service = Service::new(true);
        let (answer, first) = service.ask(Ask::Connect).await;
        assert_eq!(answer, Answer::Done(0));
        assert_eq!(first.len(), 1);
        assert!(
            first[0].starts_with("https://iogrid.org/connect#v=1&s="),
            "{first:?}"
        );
        let (_, second) = service.ask(Ask::Connect).await;
        assert_ne!(first, second, "each click has a secret of its own");
    }

    #[tokio::test]
    async fn everybody_else_can_only_look() {
        let service = Service::new(false);
        let image = ImageCmd::Delete {
            version: None,
            all: true,
        };
        for ask in [
            Ask::Pause,
            Ask::Resume,
            Ask::Quit,
            Ask::Connect,
            Ask::Services {
                secret: Secret::default(),
            },
            Ask::Question { yes: None },
            Ask::Question { yes: Some(true) },
            Ask::Update,
            Ask::Free,
            Ask::IosImage { what: image },
        ] {
            let Answer::No(why) = service.ask(ask.clone()).await.0 else {
                panic!("{ask:?} was done");
            };
            assert!(why.contains("only an administrator"), "{why}");
        }
        assert!(!service.paused());
        let quit = timeout(Duration::from_millis(100), service.shutdown.notified()).await;
        assert!(quit.is_err());
        // It does not run, or not as this machine: `status` says that with its exit code.
        let (answer, said) = service.ask(Ask::Status).await;
        assert_eq!(answer, Answer::Done(3));
        assert!(said[0].contains("does not run"), "{said:?}");
        // The menu bar app reads this too.
        let answer = service.raw("{\"cmd\":\"status\"}\n").await;
        let machine = r#""code":3,"machine":{"account":"al…@example.com","iphone":false,"android":true,"connection":false,"programs":false,"programs_of_others":false,"help":false,"help_others":false,"#;
        assert!(answer.contains(machine), "{answer}");
        // So does the job of root that has put this version here, and it may be an older one: these
        // names stay for ever (docs/adr/0012).
        let last: serde_json::Value = serde_json::from_str(answer.lines().last().unwrap()).unwrap();
        assert_eq!(last["ok"], true);
        let program: iogrid_platform_mac::update_host::Program =
            serde_json::from_value(last["machine"].clone()).unwrap();
        assert_eq!(program.version, env!("CARGO_PKG_VERSION"));
        assert!(!program.reached && program.up < 60);
        // The key itself stays in the folder of the service.
        let (answer, said) = service.ask(Ask::SigningKey).await;
        assert_eq!(answer, Answer::Done(0));
        assert!(
            said[0].starts_with("-----BEGIN PUBLIC KEY-----\n"),
            "{said:?}"
        );
        let key = std::fs::read_to_string(service.dir.path().join("signing.key")).unwrap();
        assert!(!said[0].contains(key.lines().next().unwrap()));
    }

    #[tokio::test]
    async fn administrators_may_do_it_too() {
        let people = |admins| People {
            installed_by: "/nowhere".into(),
            admins,
        };
        let out = std::process::Command::new("/usr/bin/id").output().unwrap();
        let text = String::from_utf8_lossy(&out.stdout).into_owned();
        let number = |name: &str| -> u32 {
            let rest = text.split_once(name).unwrap().1;
            rest[..rest.find('(').unwrap()].parse().unwrap()
        };
        let (uid, gid) = (number("uid="), number("gid="));
        assert!(people(gid).may_change(uid).await);
        assert!(uid == 0 || !people(4_000_000_000).may_change(uid).await);
        assert!(people(4_000_000_000).may_change(0).await);
    }

    #[tokio::test]
    async fn what_the_images_say_reaches_the_person() {
        let service = Service::new(true);
        let list = Ask::IosImage {
            what: ImageCmd::List,
        };
        let (answer, said) = service.ask(list).await;
        assert_eq!(
            (answer, said),
            (Answer::Done(0), vec!["no image is here".into()])
        );
        let delete = Ask::IosImage {
            what: ImageCmd::Delete {
                version: Some("26.5".into()),
                all: false,
            },
        };
        let (answer, _) = service.ask(delete).await;
        assert_eq!(answer, Answer::No("there is no such image here".into()));
    }

    #[test]
    fn nobody_takes_the_place_of_another_account() {
        let mut places = Places::default();
        let mut taken: Vec<_> = std::iter::from_fn(|| places.take(501)).collect();
        assert_eq!(taken.len(), MOST);
        assert!(places.take(502).is_some());
        taken.pop();
        assert!(places.take(501).is_some());
    }

    #[tokio::test]
    async fn who_says_nothing_or_too_much_is_not_waited_for() {
        let service = Service::new(true);
        let ends = |question: String| {
            let service = &service;
            async move { timeout(PATIENCE * 10, service.raw(&question)).await }
        };
        assert_eq!(ends(String::new()).await.unwrap(), "");
        // It has no end of the line.
        let long = "x".repeat(usize::try_from(LONGEST).unwrap());
        assert!(ends(long).await.unwrap().contains("does not know"));
    }

    #[tokio::test]
    async fn nonsense_and_a_service_that_is_gone() {
        let service = Service::new(true);
        for nonsense in ["nonsense\n".to_string(), "{\"cmd\":\"rm\"}\n".into()] {
            let answer = service.raw(&nonsense).await;
            assert!(
                answer.contains("\"ok\":false") && answer.contains("does not know"),
                "{answer}"
            );
        }
        std::fs::remove_file(service.socket()).unwrap();
        let (answer, _) = service.ask(Ask::Status).await;
        assert!(matches!(answer, Answer::Nobody(_)), "{answer:?}");
    }
}
