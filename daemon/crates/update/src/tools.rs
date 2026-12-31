//! What the job of root does with files and programs.

use std::fs;
use std::io::{self, Read, Write};
use std::path::{Path, PathBuf};
use std::process::{Child, Command};
use std::time::{Duration, Instant};

use crate::No;

/// Where nothing stays.
const NOWHERE: &str = if cfg!(windows) { "NUL" } else { "/dev/null" };

/// Run it, and hear its words and its exit code. `None`: it took too long.
pub fn heard(command: Command, patience: Duration) -> io::Result<(Option<i32>, String)> {
    heard_while(command, patience, || true)
}

/// The same, and it ends as soon as `may` says no.
fn heard_while(
    mut command: Command,
    patience: Duration,
    may: impl Fn() -> bool,
) -> io::Result<(Option<i32>, String)> {
    let (mut from, to) = io::pipe()?;
    // Its own group, so that nothing of it stays when it takes too long.
    #[cfg(unix)]
    std::os::unix::process::CommandExt::process_group(&mut command, 0);
    let mut child = command.stdout(to.try_clone()?).stderr(to).spawn()?;
    // This holds the other end of the pipe too.
    drop(command);
    let words = std::thread::spawn(move || {
        let mut words = Vec::new();
        // The last ones say what went wrong.
        let _ = from.read_to_end(&mut words);
        String::from_utf8_lossy(&words[words.len().saturating_sub(64 * 1024)..]).into_owned()
    });
    let until = Instant::now() + patience;
    let code = loop {
        if let Some(status) = child.try_wait()? {
            break Some(status.code().unwrap_or(-1));
        }
        if Instant::now() > until || !may() {
            end_all(&mut child);
            child.wait()?;
            break None;
        }
        std::thread::sleep(Duration::from_millis(50));
    };
    // What it has left in the background may hold the pipe.
    let until = Instant::now() + Duration::from_secs(5);
    while !words.is_finished() && Instant::now() < until {
        std::thread::sleep(Duration::from_millis(20));
    }
    let words = words.is_finished().then(|| words.join().ok()).flatten();
    Ok((code, words.unwrap_or_default()))
}

/// It, and what it has started.
fn end_all(child: &mut Child) {
    #[cfg(unix)]
    let _ = Command::new("/bin/kill")
        .args(["-KILL", "--", &format!("-{}", child.id())])
        .status();
    #[cfg(windows)]
    {
        let _ = Command::new(of_windows("taskkill.exe"))
            .args(["/F", "/T", "/PID", &child.id().to_string()])
            .status();
        let _ = child.kill();
    }
}

/// A program of Windows by its whole name: the search for one looks into folders that others than
/// administrators may write in.
#[cfg(windows)]
pub fn of_windows(name: &str) -> PathBuf {
    let windows = std::env::var_os("SystemRoot").unwrap_or_else(|| r"C:\Windows".into());
    Path::new(&windows).join("System32").join(name)
}

/// Its words, or why it did not work.
pub fn words_of(command: Command, patience: Duration) -> Result<String, String> {
    match heard(command, patience) {
        Ok((Some(0), words)) => Ok(words),
        Ok((None, _)) => Err("it takes too long".into()),
        Ok((_, words)) => Err(words.trim().lines().last().unwrap_or("no word").into()),
        Err(e) => Err(e.to_string()),
    }
}

/// So often it goes on at once after a line that broke, if each time brought something.
const TRIES: u32 = 5;

/// Get `address` into `part`, over https alone unless `protocols` says more. A line that breaks
/// costs only what is missing: it goes on where it ended, at once, because a laptop may be awake
/// for a few minutes only. The next call goes on there too.
pub fn load(
    curl: impl Fn() -> Command,
    protocols: &str,
    address: &str,
    most: u64,
    part: &Path,
) -> Result<(), No> {
    let (mut had, mut tries) = (0, 0);
    loop {
        tries += 1;
        let (code, words) = load_once(curl(), protocols, address, most, part)?;
        if code == Some(0) {
            return Ok(());
        }
        // The server refused, also to send the rest: then the next try begins anew.
        let refused = matches!(code, Some(22 | 33 | 36 | 63));
        if refused {
            let _ = fs::remove_file(part);
        }
        if code == Some(63) {
            return Err(No::Refused("the file has no end".into()));
        }
        let has = part.metadata().map_or(0, |it| it.len());
        if refused || code.is_none() || has <= had || has > most || tries == TRIES {
            let last = words.lines().last().unwrap_or("it broke off").trim();
            return Err(No::Later(format!("the download did not work: {last}")));
        }
        had = has;
        std::thread::sleep(Duration::from_secs(1));
    }
}

fn load_once(
    mut curl: Command,
    protocols: &str,
    address: &str,
    most: u64,
    part: &Path,
) -> io::Result<(Option<i32>, String)> {
    // HTTP/2 brings nothing for one file, and it is what broke off on two MacBooks (curl: (92)).
    curl.args(["-fsSL", "-C", "-", "--http1.1"]);
    curl.args(["--proto", protocols, "--connect-timeout", "20"]);
    // Slower than this for two minutes is as good as gone.
    curl.args(["--speed-limit", "1000", "--speed-time", "120"]);
    curl.args(["--max-filesize", &most.to_string()]).arg("-o");
    curl.arg(part).arg(address);
    // An older curl looks only at what the server says of the size.
    let fits = || part.metadata().map_or(true, |it| it.len() <= most);
    heard_while(curl, Duration::from_secs(4 * 3600), fits)
}

/// Whether our service answers a question like that of iogridd. As long as it is there it says
/// that it does not know who asks.
pub fn is_there(mut curl: Command, protocols: &str, service: &str, patience: Duration) -> bool {
    curl.args(["-sS", "-m", "15"]);
    curl.args(["--proto", protocols, "-o", NOWHERE]);
    curl.args(["-w", "%{http_code}", "-X", "POST", service]);
    let answer = heard(curl, patience);
    answer.is_ok_and(|(_, words)| ["401", "403", "404"].contains(&words.trim()))
}

/// So many MB are free where `df` looks. `None`: it does not say.
pub fn free(df: Command, patience: Duration) -> io::Result<Option<u64>> {
    let (_, words) = heard(df, patience)?;
    let free = words.lines().last();
    let free = free.and_then(|line| line.split_whitespace().nth(3));
    Ok(free
        .and_then(|free| free.parse::<u64>().ok())
        .map(|free| free / 1000))
}

/// The words in a plain file of somebody else, `most` bytes at most. Root opens no link there and
/// nothing that never ends.
pub fn plain(file: &Path, most: u64) -> Option<String> {
    let mut how = fs::OpenOptions::new();
    how.read(true);
    #[cfg(unix)]
    std::os::unix::fs::OpenOptionsExt::custom_flags(&mut how, libc::O_NOFOLLOW | libc::O_NONBLOCK);
    #[cfg(windows)]
    {
        use std::os::windows::fs::OpenOptionsExt;
        const FILE_FLAG_OPEN_REPARSE_POINT: u32 = 0x0020_0000;
        // A folder above it may lead to a pipe of somebody: he does not hear who calls, so he can do nothing
        // in our name.
        const SECURITY_ANONYMOUS: u32 = 0;
        how.custom_flags(FILE_FLAG_OPEN_REPARSE_POINT)
            .security_qos_flags(SECURITY_ANONYMOUS);
    }
    let file = how.open(file).ok()?;
    if !file.metadata().is_ok_and(|it| it.is_file()) {
        return None;
    }
    let mut text = String::new();
    file.take(most).read_to_string(&mut text).ok()?;
    Some(text)
}

/// The file is whole at every moment, also when the power goes.
pub fn write_whole(file: &Path, content: &[u8]) -> io::Result<()> {
    let new = file.with_extension("writing");
    let mut to = fs::File::create(&new)?;
    to.write_all(content)?;
    #[cfg(unix)]
    to.set_permissions(std::os::unix::fs::PermissionsExt::from_mode(0o644))?;
    to.sync_all()?;
    drop(to);
    rename(&new, file)?;
    // On Windows a file that goes to the disk takes along what its folder has noted before.
    let noted = if cfg!(windows) {
        fs::OpenOptions::new().write(true).open(file)
    } else {
        fs::File::open(file.parent().unwrap_or(file))
    };
    noted?.sync_all()
}

/// As `std::fs::rename`. On Windows a program that looks at each new file, against viruses for example, holds it
/// for a moment.
pub fn rename(from: &Path, to: &Path) -> io::Result<()> {
    const HELD: [i32; 3] = [5, 32, 33];
    let mut tries = 0;
    loop {
        tries += 1;
        match fs::rename(from, to) {
            Err(e) if cfg!(windows) && tries < 40 => match e.raw_os_error() {
                Some(why) if HELD.contains(&why) => std::thread::sleep(Duration::from_millis(250)),
                _ => return Err(e),
            },
            done => return done,
        }
    }
}

/// Make it, if it is not there, and close it for everybody else. On Windows it is as closed as the folder of the
/// programs, where it lies: only administrators and the system write there.
pub fn own_folder(folder: &Path) -> io::Result<()> {
    fs::create_dir_all(folder)?;
    #[cfg(unix)]
    fs::set_permissions(folder, std::os::unix::fs::PermissionsExt::from_mode(0o700))?;
    Ok(())
}

/// A file or a folder. One that is not there is fine.
pub fn remove(path: &Path) -> io::Result<()> {
    let removed = if path.is_dir() && !path.is_symlink() {
        fs::remove_dir_all(path)
    } else {
        fs::remove_file(path)
    };
    match removed {
        Err(e) if e.kind() != io::ErrorKind::NotFound => Err(e),
        _ => Ok(()),
    }
}

/// `saved` in the place of `to`, which is there at every moment. `beside` is a name that is free,
/// on the same disk.
#[cfg(unix)]
pub fn link(saved: &Path, beside: &Path, to: &Path) -> io::Result<()> {
    remove(beside)?;
    fs::hard_link(saved, beside)?;
    fs::rename(beside, to)?;
    // Two names for one file: then the first one has stayed.
    remove(beside)
}

/// Whether it is one file with two names.
#[cfg(unix)]
pub fn is_one_file(one: &Path, other: &Path) -> bool {
    use std::os::unix::fs::MetadataExt;
    let which = |file: &Path| file.symlink_metadata().map(|it| (it.dev(), it.ino())).ok();
    which(one).is_some_and(|it| which(other) == Some(it))
}

/// Whether two files say the same.
pub fn same(one: &Path, other: &Path) -> bool {
    fs::read(one).is_ok_and(|it| fs::read(other).is_ok_and(|o| it == o))
}

/// All that lies in this folder.
pub fn files_in(folder: &Path) -> Vec<PathBuf> {
    let entries = fs::read_dir(folder).into_iter().flatten().flatten();
    entries.map(|entry| entry.path()).collect()
}
