//! What the job of root does with files and programs.

use std::fs;
use std::io::{self, Read, Write};
use std::path::{Path, PathBuf};
use std::process::Command;
use std::time::{Duration, Instant};

use crate::No;

/// Run it, and hear its words and its exit code. `None`: it took too long.
pub fn heard(mut command: Command, patience: Duration) -> io::Result<(Option<i32>, String)> {
    use std::os::unix::process::CommandExt;
    let (mut from, to) = io::pipe()?;
    // Its own group, so that nothing of it stays when it takes too long.
    let mut child = command
        .stdout(to.try_clone()?)
        .stderr(to)
        .process_group(0)
        .spawn()?;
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
        if Instant::now() > until {
            let _ = Command::new("/bin/kill")
                .args(["-KILL", "--", &format!("-{}", child.id())])
                .status();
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
    heard(curl, Duration::from_secs(4 * 3600))
}

/// Whether our service answers a question like that of iogridd. As long as it is there it says
/// that it does not know who asks.
pub fn is_there(mut curl: Command, protocols: &str, service: &str, patience: Duration) -> bool {
    curl.args(["-sS", "-m", "15"]);
    curl.args(["--proto", protocols, "-o", "/dev/null"]);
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
    use std::os::unix::fs::OpenOptionsExt;
    let mut how = fs::OpenOptions::new();
    how.read(true)
        .custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK);
    let file = how.open(file).ok()?;
    let mut text = String::new();
    let plain = file.metadata().is_ok_and(|it| it.is_file());
    file.take(most).read_to_string(&mut text).ok()?;
    plain.then_some(text)
}

/// The file is whole at every moment, also when the power goes.
pub fn write_whole(file: &Path, content: &[u8]) -> io::Result<()> {
    use std::os::unix::fs::PermissionsExt;
    let new = file.with_extension("writing");
    let mut to = fs::File::create(&new)?;
    to.write_all(content)?;
    to.set_permissions(fs::Permissions::from_mode(0o644))?;
    to.sync_all()?;
    fs::rename(new, file)?;
    fs::File::open(file.parent().unwrap_or(file))?.sync_all()
}

/// Make it, if it is not there, and close it for everybody else.
pub fn own_folder(folder: &Path) -> io::Result<()> {
    use std::os::unix::fs::PermissionsExt;
    fs::create_dir_all(folder)?;
    fs::set_permissions(folder, fs::Permissions::from_mode(0o700))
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
pub fn link(saved: &Path, beside: &Path, to: &Path) -> io::Result<()> {
    remove(beside)?;
    fs::hard_link(saved, beside)?;
    fs::rename(beside, to)?;
    // Two names for one file: then the first one has stayed.
    remove(beside)
}

/// Whether it is one file with two names.
pub fn is_one_file(one: &Path, other: &Path) -> bool {
    use std::os::unix::fs::MetadataExt;
    let which = |file: &Path| file.symlink_metadata().map(|it| (it.dev(), it.ino())).ok();
    which(one).is_some_and(|it| which(other) == Some(it))
}

/// All that lies in this folder.
pub fn files_in(folder: &Path) -> Vec<PathBuf> {
    let entries = fs::read_dir(folder).into_iter().flatten().flatten();
    entries.map(|entry| entry.path()).collect()
}
