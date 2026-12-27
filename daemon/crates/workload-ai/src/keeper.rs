//! `iogridd ai-host`: one process for each program, between iogridd and the program.
//!
//! iogridd starts it with the name of a model and holds its standard input. The keeper checks the files of the
//! pack and of the model, starts its program in the sandbox `native.sb` as a process group of its own, and ends the
//! whole group when the program ends, when it takes too much memory, when iogridd closes the input, or when
//! iogridd is gone, however that happened: macOS has no word for "end with my parent".
//!
//! The keeper is in a group of its own too. launchd kills what is left in the group of iogridd, and a keeper that
//! goes in the same moment could end nobody any more. If the keeper itself is killed, `ai-sound` sees that its
//! parent has changed, and ends its group.

use std::ffi::OsString;
use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::time::Duration;

use iogrid_workload_program::Exit;
use nix::sys::resource::{setrlimit, Resource};
use nix::sys::signal::{killpg, Signal};
use nix::unistd::Pid;
use tokio::io::{AsyncBufReadExt, AsyncRead, AsyncReadExt, BufReader};
use tokio::process::{Child, ChildStdin, Command};
use tokio::signal::unix::{signal, SignalKind};
use tokio::task::JoinHandle;

use crate::files::{check_pack, Files};
use crate::list::{self, How, Model, LONGEST_SOUND, PACK};

/// The rules of the sandbox.
pub const PROFILE: &str = include_str!("native.sb");
/// The program of macOS that puts another one into a sandbox. Apple calls it deprecated and starts its own
/// services by the same rules (docs/adr/0019).
const SANDBOX: &str = "/usr/bin/sandbox-exec";

/// What a program has to end by itself once it is asked.
const GRACE: Duration = Duration::from_secs(3);
/// How often its memory is looked at.
const LOOK: Duration = Duration::from_secs(2);
/// The exit code of a program that was killed.
pub(crate) const KILLED: i32 = 137;
/// What the keeper says on its standard output when it was for memory.
const MEMORY: &str = "too much memory";

/// What stands behind `iogridd ai-host`. Returns the exit code of the program.
pub async fn host(folder: &Path, model: &str, how: How, run: &str) -> Result<i32, String> {
    let model = list::find(model).ok_or("there is no such model")?;
    if how.longest_sound > LONGEST_SOUND || how.longest_sound.is_zero() {
        return Err("no Mac takes a sound of that length".into());
    }
    let plain = |b: u8| b.is_ascii_alphanumeric() || b == b'-';
    if run.is_empty() || !run.bytes().all(plain) {
        return Err("this is no name of a run".into());
    }
    // The rules compare real names: /var is /private/var on a Mac.
    let folder = folder.canonicalize().map_err(|e| e.to_string())?;
    let files = Files::new(&folder, reqwest::Client::new());
    let life = life().map_err(|e| format!("it cannot hear when it has to end: {e}"))?;
    tokio::pin!(life);
    let here = files.clone();
    let check = tokio::task::spawn_blocking(move || {
        check_pack(&PACK, &here.pack())?;
        here.check_model(model, how.neural)
    });
    // Some seconds with a large model, and a build does not wait for that.
    tokio::select! {
        checked = check => {
            let checked = checked.map_err(|e| e.to_string())?;
            checked.map_err(|e| format!("{e}, so it comes again"))?;
        }
        () = &mut life => return Ok(KILLED),
    }
    let mut own = files.model(model, how.neural);
    if model.files.is_empty() {
        own = files.pack(); // everything of it is there
    }
    let scratch = files.scratch(run);
    let command = in_sandbox(
        &model.command(&files.pack(), &own, &scratch, how),
        |name| match name {
            "PACK" => files.pack(),
            "MODEL" => own.clone(),
            _ => scratch.clone(),
        },
    );
    limit()?;
    let program = start(command, &scratch, model.speaks)?;
    let exit = hold(program, life, model.memory_limit_mib()).await;
    if exit.memory {
        println!("{MEMORY}");
    }
    Ok(exit.code)
}

/// Puts a command behind `sandbox-exec`, with the folders that the rules speak of.
pub(crate) fn in_sandbox(
    command: &[String],
    folder: impl Fn(&str) -> PathBuf,
) -> (OsString, Vec<OsString>) {
    let mut args: Vec<OsString> = vec!["-p".into(), PROFILE.into()];
    for name in ["PACK", "MODEL", "SCRATCH"] {
        let mut set = OsString::from(format!("{name}="));
        set.push(folder(name));
        args.extend(["-D".into(), set]);
    }
    args.extend(command.iter().map(OsString::from));
    (SANDBOX.into(), args)
}

/// What this process and all that it starts may use. Nothing of a customer comes on the disk: no crash writes the
/// memory of a program there, and a file gets no byte, whatever a program has in mind. They need none: a socket has
/// a name in the folder of the run, and nothing in it.
fn limit() -> Result<(), String> {
    for (what, most) in [
        (Resource::RLIMIT_CORE, 0),
        (Resource::RLIMIT_FSIZE, 0),
        (Resource::RLIMIT_NOFILE, 1024),
    ] {
        setrlimit(what, most, most).map_err(|e| format!("a limit cannot be set: {e}"))?;
    }
    Ok(())
}

/// Starts a program with an empty environment, in a process group of its own.
fn start(
    (program, args): (OsString, Vec<OsString>),
    scratch: &Path,
    speaks: bool,
) -> Result<Child, String> {
    let mut command = Command::new(program);
    command
        .args(args)
        .current_dir(scratch)
        .env_clear()
        // It gets no path to a program, a home or a folder for temporary files but its own.
        .env("PATH", scratch)
        .env("HOME", scratch)
        .env("TMPDIR", scratch)
        // With whom ai-sound has to end, also if this process is gone before ai-sound can look.
        .env("IOGRID_KEEPER", std::process::id().to_string())
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(if speaks {
            Stdio::inherit()
        } else {
            Stdio::null()
        })
        .process_group(0)
        .kill_on_drop(true);
    command.spawn().map_err(|e| format!("it cannot start: {e}"))
}

/// Returns when the program is not wanted any more: iogridd closes the input of this process, or somebody asks
/// this process to end. To be called before the program begins.
fn life() -> std::io::Result<impl std::future::Future<Output = ()>> {
    let mut asked = [
        signal(SignalKind::terminate())?,
        signal(SignalKind::interrupt())?,
        signal(SignalKind::hangup())?,
    ];
    Ok(async move {
        let [term, int, hup] = &mut asked;
        tokio::select! {
            () = closed(tokio::io::stdin()) => {}
            _ = term.recv() => {}
            _ = int.recv() => {}
            _ = hup.recv() => {}
        }
    })
}

/// Returns when the other end is closed.
async fn closed(mut input: impl AsyncRead + Unpin) {
    let mut nothing = [0; 64];
    while !matches!(input.read(&mut nothing).await, Ok(0) | Err(_)) {}
}

/// With a program until it is over, or until `life` returns.
async fn hold(
    mut program: Child,
    life: impl std::future::Future<Output = ()>,
    most_mib: u64,
) -> Exit {
    let group = program.id().and_then(|id| i32::try_from(id).ok());
    let Some(group) = group.map(Pid::from_raw) else {
        return Exit {
            code: KILLED,
            memory: false,
        };
    };
    let mut memory = false;
    let mut look = tokio::time::interval(LOOK);
    tokio::pin!(life);
    let ended = loop {
        tokio::select! {
            ended = program.wait() => break Some(ended),
            () = &mut life => break None,
            _ = look.tick() => {
                if group_mib(group).await > most_mib {
                    memory = true;
                    break None;
                }
            }
        }
    };
    let ended = match ended {
        Some(ended) => ended,
        None => {
            let _ = killpg(
                group,
                if memory {
                    Signal::SIGKILL
                } else {
                    Signal::SIGTERM
                },
            );
            match tokio::time::timeout(GRACE, program.wait()).await {
                Ok(ended) => ended,
                Err(_) => {
                    let _ = killpg(group, Signal::SIGKILL);
                    program.wait().await
                }
            }
        }
    };
    // What it has started must not stay either.
    let _ = killpg(group, Signal::SIGKILL);
    let code = ended.ok().and_then(|s| s.code()).unwrap_or(KILLED);
    Exit { code, memory }
}

/// The memory of all processes of a group. 0 when nobody knows: then the next look counts.
async fn group_mib(group: Pid) -> u64 {
    let ps = Command::new("/bin/ps")
        .args(["-A", "-o", "pgid=,rss="])
        .stderr(Stdio::null())
        .kill_on_drop(true)
        .output();
    let Ok(Ok(out)) = tokio::time::timeout(LOOK, ps).await else {
        return 0;
    };
    let group = group.as_raw().to_string();
    let of_the_group = |line: &str| {
        let mut words = line.split_whitespace();
        (words.next()? == group).then(|| words.next()?.parse::<u64>().ok())?
    };
    let words = String::from_utf8_lossy(&out.stdout);
    words.lines().filter_map(of_the_group).sum::<u64>() / 1024
}

/// A keeper, as iogridd sees it. When this is dropped the program ends.
#[derive(Debug)]
pub(crate) struct Kept {
    keeper: Child,
    life: Option<ChildStdin>,
    /// Passes on what it says, until its last word.
    words: Option<JoinHandle<()>>,
    memory: bool,
}

impl Kept {
    /// Starts one. `words` gets what our own program says, line by line.
    pub(crate) fn start(
        iogridd: &Path,
        files: &Files,
        model: &Model,
        how: How,
        run: &str,
        words: impl Fn(&str) + Send + 'static,
    ) -> Result<Self, String> {
        let mut command = Command::new(iogridd);
        command.arg("ai-host").arg("--folder").arg(files.folder());
        command.args(["--model", model.name, "--run", run]);
        let longest = how.longest_sound.as_secs().to_string();
        command.args(["--longest-sound", &longest]);
        if how.neural {
            command.arg("--neural");
        }
        command
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::piped())
            .process_group(0);
        let mut keeper = command
            .spawn()
            .map_err(|e| format!("iogridd cannot start the keeper of a program: {e}"))?;
        let life = keeper.stdin.take();
        let words = keeper.stderr.take().map(|err| {
            tokio::spawn(async move {
                let mut lines = BufReader::new(err).lines();
                while let Ok(Some(line)) = lines.next_line().await {
                    words(&line);
                }
            })
        });
        Ok(Self {
            keeper,
            life,
            words,
            memory: false,
        })
    }

    /// Asks the program to end.
    pub(crate) fn end(&mut self) {
        self.life = None;
    }

    /// Returns when the program is over.
    pub(crate) async fn ended(&mut self) -> Exit {
        let mut said = String::new();
        if let Some(out) = self.keeper.stdout.as_mut() {
            let _ = out.take(64).read_to_string(&mut said).await;
            self.memory |= said.contains(MEMORY);
        }
        let code = self.keeper.wait().await.ok().and_then(|s| s.code());
        // Its last word says why it has ended.
        if let Some(words) = &mut self.words {
            let _ = tokio::time::timeout(LOOK, words).await;
            self.words = None;
        }
        Exit {
            code: code.unwrap_or(KILLED),
            memory: self.memory,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn sh(words: &str) -> (tempfile::TempDir, Child) {
        let folder = tempfile::tempdir().unwrap();
        let words = format!("PATH=/usr/bin:/bin; {words}");
        let args = vec!["-c".into(), words.into()];
        let child = start(("/bin/sh".into(), args), folder.path(), false).unwrap();
        (folder, child)
    }

    fn lives(pid: &str) -> bool {
        let pid = Pid::from_raw(pid.trim().parse().unwrap());
        nix::sys::signal::kill(pid, None).is_ok()
    }

    async fn gone(pid: &str) -> bool {
        for _ in 0..100 {
            if !lives(pid) {
                return true;
            }
            tokio::time::sleep(Duration::from_millis(50)).await;
        }
        false
    }

    async fn written(file: &Path) -> String {
        for _ in 0..200 {
            if let Ok(words) = std::fs::read_to_string(file) {
                if words.ends_with('\n') {
                    return words;
                }
            }
            tokio::time::sleep(Duration::from_millis(20)).await;
        }
        panic!("nothing in {}", file.display());
    }

    /// iogridd was killed: nobody asks the program to end, only its pipe is closed.
    #[tokio::test]
    async fn all_of_it_ends_with_iogridd() {
        let (folder, program) =
            sh("trap '' TERM; (trap '' TERM; echo $$ > other; sleep 60 & echo $! > child; wait) & wait");
        let (ours, life) = tokio::io::duplex(8);
        let held = tokio::spawn(hold(program, closed(life), 1 << 20));
        let child = written(&folder.path().join("child")).await;
        assert!(lives(&child) && !held.is_finished());
        drop(ours);
        assert_eq!(held.await.unwrap().code, KILLED);
        assert!(gone(&child).await, "a child of the program lives on");
    }

    /// Not a test: the keeper of the next one, in a process of its own.
    #[tokio::test]
    #[ignore = "the_keeper_is_asked_to_end starts it"]
    async fn a_keeper() {
        let life = life().unwrap();
        let (folder, program) = sh("sleep 60 & echo $! > child; wait");
        let child = written(&folder.path().join("child")).await;
        std::fs::write(std::env::var("CHILD").unwrap(), child).unwrap();
        hold(program, life, 1 << 20).await;
    }

    /// Not iogridd closes the input, but somebody ends the keeper: launchd, the owner, a restart.
    #[tokio::test]
    async fn the_keeper_is_asked_to_end() {
        for asked in [Signal::SIGTERM, Signal::SIGINT, Signal::SIGHUP] {
            let folder = tempfile::tempdir().unwrap();
            let file = folder.path().join("child");
            let mut keeper = Command::new(std::env::current_exe().unwrap())
                .args(["--exact", "keeper::tests::a_keeper", "--ignored"])
                .env("CHILD", &file)
                .stdin(Stdio::piped())
                .stdout(Stdio::null())
                .spawn()
                .unwrap();
            let child = written(&file).await;
            assert!(lives(&child));
            let pid = Pid::from_raw(keeper.id().unwrap().try_into().unwrap());
            nix::sys::signal::kill(pid, asked).unwrap();
            assert!(gone(&child).await, "{asked}: the program lives on");
            keeper.wait().await.unwrap();
        }
    }

    /// Not a test: a program behind the limits of a keeper, which hold for this process too.
    #[tokio::test]
    #[ignore = "no_program_writes_into_a_file starts it"]
    async fn a_limited_program() {
        limit().unwrap();
        // It hears no, and goes on: images/ai-sound sees to that for the programs that it starts.
        let (folder, program) = sh("trap '' XFSZ; echo words > left; [ -f left ] && exit 7");
        let exit = hold(program, std::future::pending(), 1 << 20).await;
        assert_eq!(exit.code, 7);
        let left = std::fs::read(folder.path().join("left")).unwrap();
        assert!(left.is_empty(), "{left:?}");
    }

    #[tokio::test]
    async fn no_program_writes_into_a_file() {
        let limited = Command::new(std::env::current_exe().unwrap())
            .args(["--exact", "keeper::tests::a_limited_program", "--ignored"])
            .output();
        let limited = limited.await.unwrap();
        let said = String::from_utf8_lossy(&limited.stdout);
        assert!(
            limited.status.success() && said.contains("1 passed"),
            "{said}"
        );
    }

    /// What launchd kills with iogridd is the group of iogridd.
    #[tokio::test]
    async fn a_keeper_is_not_in_the_group_of_iogridd() {
        let folder = tempfile::tempdir().unwrap();
        let iogridd = folder.path().join("iogridd");
        // A shell writes it, not we: a program that another test starts in that moment would hold it open
        // for writing too, and such a file cannot be started ("Text file busy").
        let text = "#!/bin/sh\nps -o pgid= -p $$ >&2\necho $$ >&2\n";
        let written = std::process::Command::new("/bin/sh")
            .args(["-c", r#"printf %s "$2" > "$1" && chmod 755 "$1""#, "sh"])
            .args([iogridd.as_os_str(), text.as_ref()])
            .status();
        assert!(written.unwrap().success());
        let files = Files::new(folder.path(), reqwest::Client::new());
        let (says, mut said) = tokio::sync::mpsc::unbounded_channel();
        let words = move |line: &str| says.send(line.trim().to_string()).unwrap();
        let model = list::find("whisper-small.en").unwrap();
        let how = How::default();
        let mut kept = Kept::start(&iogridd, &files, model, how, "a", words).unwrap();
        kept.ended().await;
        assert_eq!(said.recv().await.unwrap(), said.recv().await.unwrap());
    }

    #[tokio::test]
    async fn what_a_program_leaves_behind_ends_with_it() {
        let (folder, program) = sh("sleep 60 & echo $! > child; exit 3");
        let exit = hold(program, std::future::pending(), 1 << 20).await;
        assert!(exit.code == 3 && !exit.memory);
        assert!(gone(&written(&folder.path().join("child")).await).await);
    }

    #[tokio::test]
    async fn too_much_memory_is_its_end() {
        let (_folder, program) = sh("sleep 60");
        let exit = hold(program, std::future::pending(), 0).await;
        assert!(exit.memory && exit.code == KILLED, "{exit:?}");
    }

    #[tokio::test]
    async fn a_program_gets_nothing_of_our_environment() {
        let (folder, program) = sh("env > all.new; mv all.new all; echo >> all");
        let held = hold(program, std::future::pending(), 1 << 20);
        assert_eq!(held.await.code, 0);
        let all = written(&folder.path().join("all")).await;
        let ours = format!("IOGRID_KEEPER={}", std::process::id());
        assert!(all.lines().any(|l| l == ours), "{all}");
        let known = [
            "PATH",
            "HOME",
            "TMPDIR",
            "PWD",
            "SHLVL",
            "OLDPWD",
            "_",
            "IOGRID_KEEPER",
        ];
        for line in all.lines().filter(|l| !l.is_empty()) {
            let name = line.split('=').next().unwrap();
            assert!(known.contains(&name), "{line}");
        }
    }

    #[test]
    fn the_sandbox_knows_its_folders_and_forbids_the_rest() {
        let command = ["/p/bin/ai-sound".to_string(), "speak".into()];
        let (program, args) = in_sandbox(&command, |name| format!("/{name}/x y").into());
        assert_eq!(program, SANDBOX);
        let args: Vec<_> = args.iter().map(|a| a.to_str().unwrap()).collect();
        assert_eq!(args[..2], ["-p", PROFILE]);
        assert_eq!(
            args[2..],
            [
                "-D",
                "PACK=/PACK/x y",
                "-D",
                "MODEL=/MODEL/x y",
                "-D",
                "SCRATCH=/SCRATCH/x y",
                "/p/bin/ai-sound",
                "speak"
            ]
        );
        let rules: Vec<_> = PROFILE.lines().filter(|l| !l.starts_with(';')).collect();
        assert_eq!(rules[..2], ["(version 1)", "(deny default)"]);
        // Each folder that a rule names is one that `in_sandbox` sets.
        for rule in PROFILE.split("(param \"").skip(1) {
            let name = rule.split('"').next().unwrap();
            assert!(["PACK", "MODEL", "SCRATCH"].contains(&name), "{name}");
        }
        // The one rule for the network is about files in its own folder.
        let network: Vec<_> = rules.iter().filter(|r| r.contains("network")).collect();
        assert_eq!(
            network,
            [&"(allow network-bind network-inbound network-outbound (subpath (param \"SCRATCH\")))"]
        );
    }

    #[tokio::test]
    async fn only_a_model_of_the_list_and_a_plain_run() {
        let here = tempfile::tempdir().unwrap();
        for (model, run) in [
            ("sh", "a"),
            ("piper", ""),
            ("piper", "../a"),
            ("piper", "a b"),
        ] {
            let begun = host(here.path(), model, How::default(), run).await;
            assert!(begun.is_err());
        }
        for secs in [0, 901] {
            let how = How {
                neural: false,
                longest_sound: Duration::from_secs(secs),
            };
            let why = host(here.path(), "zonos3-mini", how, "a").await;
            assert_eq!(why.unwrap_err(), "no Mac takes a sound of that length");
        }
    }
}
