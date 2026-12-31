//! Who asks macOS for the values of help with signing in (docs/contracts/sign-in-help-v1.md).
//!
//! macOS gives them only to the person who is signed in, and neither to the account of the service nor to root. So
//! an agent of launchd in the session of the person who installed iogridd (`iogridd sign-in-reader`,
//! `iogrid_platform_mac::agent`) connects to the control socket, says that it is there, and answers each question
//! of the service. It keeps nothing. For each question it starts `iogridd sign-in-values`, so a crash inside
//! Apple's framework ends only that.
//!
//! The service says a line of JSON for each question, as to everybody on that socket. The answer is one byte for how
//! it went, two for the length, and the values. They are only ever in memory that is wiped.

use std::io;
use std::path::Path;
use std::process::Stdio;
use std::time::{Duration, Instant};

use async_trait::async_trait;
use iogrid_line::Helping;
use iogrid_sign_in_help::{No, ThisMac, MAX_VALUES};
use parking_lot::Mutex;
use tokio::io::{AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader};
use tokio::net::unix::{OwnedReadHalf, OwnedWriteHalf};
use tokio::net::UnixStream;
use tokio::sync::{mpsc, oneshot, watch};
use tokio::time::timeout;
use zeroize::Zeroizing;

use crate::control::{end, say, Ask, Line, PATIENCE};

/// The question of the service.
const VALUES: &str = "values";
/// With which `iogridd sign-in-values` ends when this macOS does not give them.
pub const NOT_THIS_MACOS: i32 = 3;
/// How long that may take. The service waits 10 seconds in all.
const WITHIN: Duration = Duration::from_secs(if cfg!(test) { 1 } else { 9 });
/// It starts again by itself after a new start of the service, and only then somebody has to know that it is missing.
const SOON: Duration = Duration::from_secs(20);

type Values = Result<Zeroizing<Vec<u8>>, No>;

/// The service's end. One reader at a time answers, and the newest counts.
#[derive(Debug)]
pub struct Reader {
    newest: Mutex<Option<mpsc::Sender<oneshot::Sender<Values>>>>,
    /// Since when there is none.
    gone: Mutex<Instant>,
}

impl Default for Reader {
    fn default() -> Self {
        Self {
            newest: Mutex::default(),
            gone: Mutex::new(Instant::now()),
        }
    }
}

#[async_trait]
impl ThisMac for Reader {
    async fn values(&self) -> Values {
        let to = self.newest.lock().clone().ok_or(No::Failed)?;
        let (answer, answered) = oneshot::channel();
        to.send(answer).await.map_err(|_| No::Failed)?;
        answered.await.map_err(|_| No::Failed)?
    }
}

impl Reader {
    /// Whether somebody is there to be asked.
    pub(crate) fn is_there(&self) -> bool {
        let newest = self.newest.lock();
        newest.as_ref().is_some_and(|to| !to.is_closed())
    }

    /// Whether the person has to do something so that there is one.
    pub(crate) fn is_missing(&self) -> bool {
        !self.is_there() && self.gone.lock().elapsed() > SOON
    }

    #[cfg(test)]
    pub(crate) fn is_gone_since(&self, time: Duration) {
        *self.gone.lock() = Instant::now() - time;
    }

    /// It is expected from now on.
    pub(crate) fn begins(&self) {
        *self.gone.lock() = Instant::now();
    }

    /// Serves one that has connected, until it is gone, a newer one comes, or help is switched off. Only then the
    /// answer ends with a word: the reader takes itself away.
    pub(crate) async fn serve(
        &self,
        mut from: OwnedReadHalf,
        mut to: OwnedWriteHalf,
        mut place: watch::Receiver<Option<Helping>>,
    ) -> io::Result<()> {
        let (wishes, mut wished) = mpsc::channel(1);
        *self.newest.lock() = Some(wishes);
        let _until = OnDrop(|| self.begins());
        loop {
            let mut more = [0];
            let off = async { drop(place.wait_for(Option::is_none).await) };
            let wish = tokio::select! {
                biased;
                () = off => return end(&mut to).await,
                wish = wished.recv() => match wish {
                    Some(wish) => wish,
                    None => return Ok(()),
                },
                // It says something that nobody has asked, or it is gone.
                _ = from.read(&mut more) => return Ok(()),
            };
            say(&mut to, VALUES).await?;
            let values = timeout(PATIENCE, hear(&mut from)).await??;
            let _ = wish.send(values);
        }
    }
}

struct OnDrop<F: FnMut()>(F);
impl<F: FnMut()> Drop for OnDrop<F> {
    fn drop(&mut self) {
        (self.0)();
    }
}

async fn hear(from: &mut OwnedReadHalf) -> io::Result<Values> {
    let mut head = [0; 3];
    from.read_exact(&mut head).await?;
    let size = usize::from(u16::from_be_bytes([head[1], head[2]]));
    if size > MAX_VALUES {
        return Err(io::ErrorKind::InvalidData.into());
    }
    let mut values = Zeroizing::new(vec![0; size]);
    from.read_exact(&mut values).await?;
    Ok(match head[0] {
        0 => Ok(values),
        1 => Err(No::Macos),
        _ => Err(No::Failed),
    })
}

/// The end of the person: answers the service that listens on `socket` with what `program`, which is iogridd, says.
/// Returns whether help is switched off. Otherwise the service ended or has another version, and launchd starts
/// this again in a moment.
pub async fn read(socket: &Path, program: &Path) -> io::Result<bool> {
    let (from, mut to) = UnixStream::connect(socket).await?.into_split();
    let here = Ask::SignInReader {
        version: env!("CARGO_PKG_VERSION").into(),
    };
    let here = serde_json::to_string(&here)? + "\n";
    to.write_all(here.as_bytes()).await?;
    let mut lines = BufReader::new(from).lines();
    while let Some(line) = lines.next_line().await? {
        let line: Line = serde_json::from_str(&line)?;
        if let Some(ok) = line.ok {
            return Ok(ok);
        }
        if line.say.as_deref() != Some(VALUES) {
            continue; // of a service of later
        }
        let (how, values) = match this_mac(program).await {
            Ok(values) => (0, values),
            Err(No::Macos) => (1, Zeroizing::default()),
            Err(_) => (2, Zeroizing::default()),
        };
        let size = u16::try_from(values.len()).map_err(|_| io::ErrorKind::InvalidData)?;
        let size = size.to_be_bytes();
        to.write_all(&[how, size[0], size[1]]).await?;
        to.write_all(&values).await?;
    }
    Ok(false)
}

/// What `iogridd sign-in-values` says now.
async fn this_mac(program: &Path) -> Values {
    let mut child = tokio::process::Command::new(program)
        .arg("sign-in-values")
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        // Whatever it says there, nobody shall read it.
        .stderr(Stdio::null())
        .kill_on_drop(true)
        .spawn()
        .map_err(|_| No::Failed)?;
    let mut out = child.stdout.take().ok_or(No::Failed)?;
    let mut said = Zeroizing::new(vec![0; MAX_VALUES + 1]);
    let work = async {
        let mut size = 0;
        while size < said.len() {
            match out.read(&mut said[size..]).await? {
                0 => break,
                more => size += more,
            }
        }
        io::Result::Ok((size, child.wait().await?.code()))
    };
    // What takes too long is killed here, because `child` goes.
    match timeout(WITHIN, work).await {
        Ok(Ok((size @ 1..=MAX_VALUES, Some(0)))) => {
            said.truncate(size);
            Ok(said)
        }
        Ok(Ok((_, Some(NOT_THIS_MACOS)))) => Err(No::Macos),
        _ => Err(No::Failed),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::control::tests::Service;
    use std::os::unix::fs::PermissionsExt;
    use std::path::PathBuf;

    /// What stands for iogridd: it does what the file `says` holds.
    fn program(dir: &Path) -> PathBuf {
        let (script, program) = (dir.join("script"), dir.join("iogridd"));
        let text = format!(
            "#!/bin/sh\n[ \"$*\" = sign-in-values ] || exit 9\n. {}/says\n",
            dir.display()
        );
        std::fs::write(&script, text).unwrap();
        std::fs::set_permissions(&script, std::fs::Permissions::from_mode(0o755)).unwrap();
        // Another process writes it, else one that a test beside this starts could still have it open.
        let mut copy = std::process::Command::new("/bin/cp");
        let copied = copy.arg("-p").arg(&script).arg(&program).status();
        assert!(copied.unwrap().success());
        program
    }

    fn says(service: &Service, what: &str) {
        std::fs::write(service.dir.path().join("says"), what).unwrap();
    }

    /// Answers as the agent of launchd does, until the service ends that.
    fn reads(service: &Service) -> tokio::task::JoinHandle<io::Result<bool>> {
        let (socket, program) = (service.socket(), program(service.dir.path()));
        tokio::spawn(async move { read(&socket, &program).await })
    }

    async fn until(it: impl Fn() -> bool) {
        let is = async {
            while !it() {
                tokio::time::sleep(Duration::from_millis(5)).await;
            }
        };
        timeout(PATIENCE * 5, is).await.expect("it does not come");
    }

    #[tokio::test]
    async fn it_brings_what_macos_says_and_never_why_not() {
        let service = Service::new(true);
        let reader = service.services.reader.clone();
        assert!(reader.values().await == Err(No::Failed), "nobody is there");
        service.services.help.switch(true).unwrap();
        says(&service, "printf '{\"nine\":1}'");
        let person = reads(&service);
        until(|| reader.is_there()).await;
        assert!(!reader.is_missing());
        for _ in 0..2 {
            assert_eq!(&reader.values().await.unwrap()[..], b"{\"nine\":1}");
        }
        let most = format!("head -c {MAX_VALUES} /dev/zero");
        let more = format!("head -c {} /dev/zero", MAX_VALUES + 1);
        for (what, want) in [
            (most.as_str(), Ok(MAX_VALUES)),
            (&more, Err(No::Failed)),
            ("", Err(No::Failed)),
            ("exit 3", Err(No::Macos)),
            // What it has said before it fell over is worth nothing.
            ("printf half; exit 1", Err(No::Failed)),
            ("printf half; kill -SEGV $$", Err(No::Failed)),
            ("exec sleep 60", Err(No::Failed)),
        ] {
            says(&service, what);
            let got = reader.values().await.map(|v| v.len());
            assert_eq!(got, want, "{what}");
        }
        // After all of that it is still there. Off ends it, and it hears why.
        assert!(reader.is_there());
        service.services.help.switch(false).unwrap();
        assert!(person.await.unwrap().unwrap(), "it takes itself away");
        until(|| !reader.is_there()).await;
        assert!(reader.values().await == Err(No::Failed));
        // Nor does one stay that comes while it is off.
        assert!(reads(&service).await.unwrap().unwrap());
    }

    /// Whoever could take this place would be asked for the values of this Mac, and could answer with others.
    #[tokio::test]
    async fn only_the_person_who_installed_iogridd_is_asked() {
        let out = std::process::Command::new("/usr/bin/id").arg("-g").output();
        let group = String::from_utf8(out.unwrap().stdout).unwrap();
        let group: u32 = group.trim().parse().unwrap();
        // The one who asks is an administrator, or nobody.
        for admins in [group, 4_000_000_000] {
            let service = Service::with(false, admins);
            service.services.help.switch(true).unwrap();
            says(&service, "printf theirs");
            let gone = timeout(PATIENCE * 5, reads(&service)).await;
            let gone = gone.expect("he is taken as the reader").unwrap().unwrap();
            assert!(gone, "it does not come again");
            assert!(!service.services.reader.is_there());
            let values = service.services.reader.values().await;
            assert!(values == Err(No::Failed));
        }
    }

    #[tokio::test]
    async fn the_newest_counts_and_another_version_does_not() {
        let service = Service::new(true);
        let reader = &service.services.reader;
        service.services.help.switch(true).unwrap();
        says(&service, "printf new");
        let connect = |version: &str| {
            let here = Ask::SignInReader {
                version: version.into(),
            };
            let line = serde_json::to_string(&here).unwrap() + "\n";
            let socket = service.socket();
            async move {
                let mut it = UnixStream::connect(socket).await.unwrap();
                it.write_all(line.as_bytes()).await.unwrap();
                it
            }
        };
        let hears = |mut it: UnixStream| async move {
            let mut all = String::new();
            it.read_to_string(&mut all).await.unwrap();
            all
        };
        // launchd starts it again, and then it is the new one.
        let old = connect("0.0.1").await;
        let answer = timeout(PATIENCE * 5, hears(old)).await;
        let answer = answer.expect("it is taken as the reader");
        assert!(answer.starts_with("{\"ok\":false"), "{answer}");
        assert!(!reader.is_there());

        let first = connect(env!("CARGO_PKG_VERSION")).await;
        until(|| reader.is_there()).await;
        let second = reads(&service);
        assert_eq!(hears(first).await, "", "it ends without a word");
        until(|| reader.is_there()).await;
        assert_eq!(&reader.values().await.unwrap()[..], b"new");

        // One that speaks when nobody has asked is none, and one that says too much neither.
        second.abort();
        until(|| !reader.is_there()).await;
        let mut speaks = connect(env!("CARGO_PKG_VERSION")).await;
        until(|| reader.is_there()).await;
        speaks.write_all(b"x").await.unwrap();
        assert_eq!(hears(speaks).await, "");
        let mut long = connect(env!("CARGO_PKG_VERSION")).await;
        until(|| reader.is_there()).await;
        let answers = async {
            let mut question = [0; 64];
            let _ = long.read(&mut question).await.unwrap();
            long.write_all(&[0, 0xff, 0xff]).await.unwrap();
        };
        let (values, ()) = tokio::join!(reader.values(), answers);
        assert!(values == Err(No::Failed));
    }
}
