//! The files of the list on this Mac: fetched from our own releases, checked, and thrown away with a new version.
//!
//! In the folder of this crate, which is `ai` in the state folder of iogridd:
//!
//! | Folder | What is in it |
//! |---|---|
//! | `pack/<name>` | the programs of [`PACK`](crate::list::PACK) |
//! | `models/<name>` | the files of one model; `models/<name>.neural` has the half for the Neural Engine too |
//! | `fetch` | what is on its way. A download that broke off goes on where it was |
//! | `run/<run>` | the sockets of a program that runs. No program can write a byte into a file there |

use std::fs;
use std::io::{self, Read, Write};
use std::path::{Component, Path, PathBuf};
use std::time::Duration;

use sha2::{Digest, Sha256};
use tokio::process::Command;

use crate::list::{File, Model, Pack, PACK};

/// Where our releases are.
pub const RELEASES: &str = "https://releases.iogrid.org";
/// GitHub, which keeps them, takes no file of 2 GiB. A larger one lies there in parts of this size, with
/// `.part1` and so on behind its name.
pub const PART: u64 = 2_000_000_000;
/// This much of the disk stays free for the owner, and for the builds that he may have allowed, if nobody has
/// said another number ([`Files::keeps_free`]).
pub const STAYS_FREE: u64 = 40 << 30;
/// A download that brings nothing for so long is begun again.
const SILENT: Duration = Duration::from_secs(60);
/// So often without a single new byte, and so long after each.
const TRIES: u32 = 5;
const PAUSE: Duration = Duration::from_secs(5);

/// The files on this Mac.
#[derive(Debug, Clone)]
pub struct Files {
    folder: PathBuf,
    from: String,
    http: reqwest::Client,
    stays_free: u64,
    part: u64,
    pause: Duration,
}

impl Files {
    /// In this folder, from [`RELEASES`].
    pub fn new(folder: impl Into<PathBuf>, http: reqwest::Client) -> Self {
        Self {
            folder: folder.into(),
            from: RELEASES.into(),
            http,
            stays_free: STAYS_FREE,
            part: PART,
            pause: PAUSE,
        }
    }

    /// From somewhere else, and with less space, for a trial.
    #[must_use]
    pub fn from(mut self, address: &str, stays_free: u64) -> Self {
        self.from = address.trim_end_matches('/').into();
        self.stays_free = stays_free;
        self
    }

    /// Leaves so many GB of the disk free, and not [`STAYS_FREE`].
    #[must_use]
    pub fn keeps_free(mut self, gb: u64) -> Self {
        self.stays_free = gb.saturating_mul(1 << 30).min(u64::MAX / 2);
        self
    }

    /// The folder of everything.
    pub fn folder(&self) -> &Path {
        &self.folder
    }

    /// The folder of the programs.
    pub fn pack(&self) -> PathBuf {
        self.folder.join("pack").join(PACK.name)
    }

    /// The folder of a model.
    pub fn model(&self, model: &Model, neural: bool) -> PathBuf {
        let name = model.name;
        let models = self.folder.join("models");
        if neural {
            models.join(format!("{name}.neural"))
        } else {
            models.join(name)
        }
    }

    /// The folder for the sockets of a program that runs.
    pub fn scratch(&self, run: &str) -> PathBuf {
        self.folder.join("run").join(run)
    }

    /// Whether the programs are here. [`check_pack`] has looked at each file when they came, and does it again
    /// before each start.
    pub fn has_pack(&self) -> bool {
        self.pack().join("files.sha256").is_file()
    }

    /// Whether every file of a model is here. A file gets its name only after its checksum was right, and
    /// [`Files::check_model`] looks again before each start.
    pub fn has(&self, model: &Model, neural: bool) -> bool {
        let folder = self.model(model, neural);
        let whole = |f: &File| fs::metadata(folder.join(f.name)).is_ok_and(|m| m.len() == f.bytes);
        // In place of the archive for the Neural Engine there is the list of what was in it. An older version has
        // left an empty file there: then it comes again.
        let half = |f: &File| fs::metadata(folder.join(f.name)).is_ok_and(|m| m.len() > 0);
        folder.is_dir()
            && model.files.iter().all(whole)
            && (!neural || model.neural.as_ref().is_some_and(half))
    }

    /// Fetches the programs, if they are not here or not those of the list. An error is one sentence for the owner.
    pub async fn fetch_pack(&self, says: &(dyn Fn(String) + Send + Sync)) -> Result<(), String> {
        if self.has_pack() {
            let pack = self.pack();
            match blocking(move || check_pack(&PACK, &pack)).await {
                Ok(()) => return Ok(()),
                Err(e) => tracing::warn!(error = %e, "the programs for AI come again"),
            }
        }
        let archive = self.fetch(PACK.name, &PACK.archive, 3, says).await?;
        let new = self.folder.join("pack").join("new");
        let place = self.pack();
        let unpacked = async {
            fresh(&new)?;
            unpack(&["/usr/bin/tar", "-xzf"], &archive, &new).await?;
            let inside = new.join(PACK.name);
            let checked = inside.clone();
            blocking(move || check_pack(&PACK, &checked)).await?;
            remove(&place)?;
            fs::rename(&inside, &place)
        };
        let done = unpacked.await;
        let _ = remove(&new);
        let _ = fs::remove_file(&archive);
        done.map_err(|e| format!("the programs for AI cannot be unpacked: {e}"))
    }

    /// Fetches the files of a model that are not here.
    pub async fn fetch_model(
        &self,
        model: &Model,
        neural: bool,
        says: &(dyn Fn(String) + Send + Sync),
    ) -> Result<(), String> {
        if self.has(model, neural) {
            return Ok(());
        }
        let folder = self.model(model, neural);
        let cannot = |e: io::Error| format!("{} cannot be put into its folder: {e}", model.name);
        fs::create_dir_all(&folder).map_err(cannot)?;
        for file in model.files {
            let place = folder.join(file.name);
            // The other folder has it already, when this is the one with the half for the Neural Engine.
            let there = self.model(model, !neural).join(file.name);
            if neural && fs::metadata(&there).is_ok_and(|m| m.len() == file.bytes) {
                let _ = fs::remove_file(&place);
                fs::hard_link(&there, &place).map_err(cannot)?;
                continue;
            }
            let came = self.fetch(PACK.models, file, 1, says).await?;
            // From here on only its length is looked at. So all of it has to be on the disk before it has its name:
            // the first thing that happens to it can take the Mac down.
            let whole = came.clone();
            let whole = blocking(move || fs::File::open(whole)?.sync_all()).await;
            whole
                .and_then(|()| fs::rename(came, &place))
                .map_err(cannot)?;
        }
        if let (true, Some(half)) = (neural, &model.neural) {
            let came = self.fetch(PACK.models, half, 2, says).await?;
            let unpacked = unpack(&["/usr/bin/ditto", "-xk"], &came, &folder).await;
            let _ = fs::remove_file(&came);
            unpacked.map_err(cannot)?;
            let (inside, place) = (folder.clone(), folder.join(half.name));
            let listed = blocking(move || {
                // Written beside it first: half a list must never look like a whole one.
                let new = place.with_extension("new");
                fs::write(&new, list_of(&inside)?)?;
                fs::File::open(&new)?.sync_all()?;
                fs::rename(new, place)
            });
            listed.await.map_err(cannot)?;
        }
        Ok(())
    }

    /// Fetches the one file that this folder is for, from another release of ours, and checks it each time that it is
    /// asked for. A damaged one is deleted and comes with the next time; that of another version goes.
    pub async fn one(
        &self,
        release: &str,
        file: &File,
        says: &(dyn Fn(String) + Send + Sync),
    ) -> Result<PathBuf, String> {
        self.sweep("fetch", |name| name == file.sha256);
        self.fetch(release, file, 1, says).await
    }

    /// Compares all of a model with the list, before it starts. A wrong file goes, so that it comes again: a disk
    /// loses something now and then, and a model with a hole in it answers nonsense.
    pub fn check_model(&self, model: &Model, neural: bool) -> io::Result<()> {
        let folder = self.model(model, neural);
        for file in model.files {
            if sha256(&folder.join(file.name))? != file.sha256 {
                // In both folders: it is one file with two names.
                for half in [false, true] {
                    remove(&self.model(model, half).join(file.name))?;
                }
                return Err(wrong(file.name));
            }
        }
        if let (true, Some(half)) = (neural, &model.neural) {
            let list = folder.join(half.name);
            if let Err(e) = check_list(&folder, &fs::read_to_string(&list)?) {
                remove(&list)?;
                return Err(e);
            }
        }
        Ok(())
    }

    /// Deletes what the programs of an earlier start have left, and other packs than that of this version.
    pub fn tidy(&self) {
        self.sweep("pack", |name| name == PACK.name);
        self.sweep("run", |_| false);
    }

    /// Deletes every model but these, also what is on its way of the others: the disk is the owner's. A program
    /// that runs keeps what it has opened.
    pub fn keep_only(&self, models: &[&Model]) {
        self.sweep("models", |name| {
            let name = name.strip_suffix(".neural").unwrap_or(name);
            models.iter().any(|m| m.name == name)
        });
        self.sweep("fetch", |name| {
            let files = models.iter().flat_map(|m| m.files.iter().chain(&m.neural));
            files.chain([&PACK.archive]).any(|f| f.sha256 == name)
        });
    }

    /// Deletes what lies in this folder and does not stay there.
    fn sweep(&self, folder: &str, stays: impl Fn(&str) -> bool) {
        let Ok(all) = fs::read_dir(self.folder.join(folder)) else {
            return;
        };
        for one in all.flatten() {
            if !stays(&one.file_name().to_string_lossy()) {
                if let Err(e) = remove(&one.path()) {
                    tracing::warn!(error = %e, "an old file of the programs for AI stays");
                }
            }
        }
    }

    /// Brings a file into the folder `fetch` and checks it. `times`: so many times its size is needed while it
    /// is unpacked.
    async fn fetch(
        &self,
        release: &str,
        file: &File,
        times: u64,
        says: &(dyn Fn(String) + Send + Sync),
    ) -> Result<PathBuf, String> {
        let folder = self.folder.join("fetch");
        let write = |e: io::Error| format!("{} cannot be written: {e}", file.name);
        fs::create_dir_all(&folder).map_err(write)?;
        // By its checksum, so that half of another version is never taken for half of this one.
        let place = folder.join(file.sha256);
        let mut has = fs::metadata(&place).map_or(0, |m| m.len());
        if has > file.bytes {
            fs::remove_file(&place).map_err(write)?;
            has = 0;
        }
        let needs = file.bytes * times - has;
        let free = free_space(&folder).map_err(write)?;
        if needs > 0 && free < needs + self.stays_free {
            let gb = |bytes: u64| bytes.div_ceil(1 << 30);
            return Err(format!(
                "there is not enough space on the disk: {} needs {} GB, and {} GB have to stay free. Free are {} GB",
                file.name,
                gb(needs),
                gb(self.stays_free),
                free >> 30,
            ));
        }
        let mut left = TRIES;
        while has < file.bytes {
            let before = has;
            let came = self.more(release, file, &place, &mut has, says).await;
            if has > before {
                left = TRIES;
            }
            if let Err(why) = came {
                left -= 1;
                if left == 0 {
                    return Err(format!("{} does not come: {why}", file.name));
                }
                tokio::time::sleep(self.pause).await;
            }
        }
        let read = place.clone();
        let sum = blocking(move || sha256(&read)).await.map_err(write)?;
        if sum != file.sha256 {
            let _ = fs::remove_file(&place);
            return Err(format!(
                "{} is another file than the one that this version of iogridd wants",
                file.name
            ));
        }
        Ok(place)
    }

    /// Goes on with a download until its end, the end of a part, or a fault.
    async fn more(
        &self,
        release: &str,
        file: &File,
        place: &Path,
        has: &mut u64,
        says: &(dyn Fn(String) + Send + Sync),
    ) -> Result<(), String> {
        let (part, at) = (*has / self.part, *has % self.part);
        let name = if file.bytes > self.part {
            format!("{}.part{}", file.name, part + 1)
        } else {
            file.name.into()
        };
        let ask = self
            .http
            .get(format!("{}/{release}/{name}", self.from))
            .header(reqwest::header::RANGE, format!("bytes={at}-"))
            .send();
        let mut answer = in_time(ask).await?;
        let status = answer.status();
        let whole = status == reqwest::StatusCode::OK && at == 0;
        if !whole && status != reqwest::StatusCode::PARTIAL_CONTENT {
            return Err(format!("the server answers {status}"));
        }
        let end = ((part + 1) * self.part).min(file.bytes);
        let mut out = fs::OpenOptions::new()
            .create(true)
            .append(true)
            .open(place)
            .map_err(|e| e.to_string())?;
        let mut said = None;
        while *has < end {
            let Some(piece) = in_time(answer.chunk()).await? else {
                return Err("it broke off".into());
            };
            // Never more than the list says, whatever the server sends.
            let most = usize::try_from(end - *has).unwrap_or(usize::MAX);
            let piece = &piece[..piece.len().min(most)];
            out.write_all(piece).map_err(|e| e.to_string())?;
            *has += piece.len() as u64;
            let percent = *has * 100 / file.bytes;
            if said != Some(percent) {
                said = Some(percent);
                says(format!("fetching {}: {percent} %", file.name));
            }
        }
        Ok(())
    }
}

async fn in_time<T>(
    what: impl std::future::Future<Output = reqwest::Result<T>>,
) -> Result<T, String> {
    match tokio::time::timeout(SILENT, what).await {
        Ok(Ok(done)) => Ok(done),
        // Without the address: it is a long one with a key of the server in it.
        Ok(Err(e)) => Err(e.without_url().to_string()),
        Err(_) => Err("the server is silent".into()),
    }
}

async fn blocking<T: Send + 'static>(
    what: impl FnOnce() -> io::Result<T> + Send + 'static,
) -> io::Result<T> {
    tokio::task::spawn_blocking(what)
        .await
        .map_err(io::Error::other)?
}

/// Compares every file of the pack with the list in it, and that list with the checksum in this program.
pub fn check_pack(pack: &Pack, folder: &Path) -> io::Result<()> {
    let list = folder.join("files.sha256");
    if sha256(&list)? != pack.files_sha256 {
        return Err(wrong("files.sha256"));
    }
    check_list(folder, &fs::read_to_string(&list)?)
}

fn wrong(what: &str) -> io::Error {
    let what = format!("{what} is another file than the one of this version");
    io::Error::new(io::ErrorKind::InvalidData, what)
}

/// Compares the files of a list, `<sha256>  <name>` in each line, with those in the folder.
fn check_list(folder: &Path, list: &str) -> io::Result<()> {
    for line in list.lines() {
        let (sum, name) = line.split_once("  ").ok_or_else(|| wrong(line))?;
        let plain = |c| matches!(c, Component::Normal(_));
        let file = folder.join(name);
        let link = fs::symlink_metadata(&file)?.file_type().is_symlink();
        if link || !Path::new(name).components().all(plain) || sha256(&file)? != sum {
            return Err(wrong(name));
        }
    }
    Ok(())
}

/// Such a list of all files in the folders of this folder. What it names is on the disk, and not on its way.
fn list_of(folder: &Path) -> io::Result<String> {
    fn walk(at: &Path, from: &Path, all: &mut Vec<String>) -> io::Result<()> {
        for one in fs::read_dir(at)? {
            let one = one?;
            let (kind, path) = (one.file_type()?, one.path());
            if kind.is_dir() {
                walk(&path, from, all)?;
            } else if at != from {
                fs::File::open(&path)?.sync_all()?;
                let name = path.strip_prefix(from).unwrap_or(&path);
                all.push(format!("{}  {}\n", sha256(&path)?, name.display()));
            }
        }
        Ok(())
    }
    let mut all = Vec::new();
    walk(folder, folder, &mut all)?;
    all.sort();
    Ok(all.concat())
}

fn sha256(file: &Path) -> io::Result<String> {
    use std::fmt::Write as _;
    let mut file = fs::File::open(file)?;
    let mut sum = Sha256::new();
    let mut piece = vec![0; 1 << 20];
    loop {
        match file.read(&mut piece)? {
            0 => break,
            n => sum.update(&piece[..n]),
        }
    }
    Ok(sum.finalize().iter().fold(String::new(), |mut hex, b| {
        let _ = write!(hex, "{b:02x}"); // a String takes everything
        hex
    }))
}

/// What programs of this account may still write there.
fn free_space(folder: &Path) -> io::Result<u64> {
    #[cfg(test)]
    if let Some(free) = tests::FREE.get() {
        return Ok(free);
    }
    let s = nix::sys::statvfs::statvfs(folder)?;
    // The types are different ones on Linux and macOS.
    #[allow(clippy::unnecessary_cast, clippy::useless_conversion)]
    let free = u64::from(s.blocks_available()) * s.fragment_size() as u64;
    Ok(free)
}

async fn unpack(with: &[&str], archive: &Path, folder: &Path) -> io::Result<()> {
    let mut command = Command::new(with[0]);
    command.args(&with[1..]).arg(archive);
    if with[0].ends_with("tar") {
        command.arg("-C");
    }
    let out = command.arg(folder).kill_on_drop(true).output().await?;
    if out.status.success() {
        return Ok(());
    }
    let words = String::from_utf8_lossy(&out.stderr);
    Err(io::Error::other(
        words.lines().last().unwrap_or("no reason").to_string(),
    ))
}

fn fresh(folder: &Path) -> io::Result<()> {
    remove(folder)?;
    fs::create_dir_all(folder)
}

/// A file or a folder; nothing there is right too.
pub(crate) fn remove(place: &Path) -> io::Result<()> {
    let gone = match fs::symlink_metadata(place) {
        Ok(m) if m.is_dir() => fs::remove_dir_all(place),
        Ok(_) => fs::remove_file(place),
        Err(e) => Err(e),
    };
    match gone {
        Err(e) if e.kind() == io::ErrorKind::NotFound => Ok(()),
        other => other,
    }
}

#[cfg(test)]
mod tests {
    use std::sync::atomic::{AtomicUsize, Ordering};
    use std::sync::Arc;

    use axum::extract::{Path as Of, State};
    use axum::http::{HeaderMap, StatusCode};
    use axum::response::IntoResponse;

    use super::*;

    const WORDS: &[u8] = b"these are the words of a model";

    fn leaked(bytes: &'static [u8], name: &'static str) -> File {
        let folder = tempfile::tempdir().unwrap();
        fs::write(folder.path().join("x"), bytes).unwrap();
        let sum = sha256(&folder.path().join("x")).unwrap();
        File {
            name,
            bytes: bytes.len() as u64,
            sha256: Box::leak(sum.into_boxed_str()),
        }
    }

    /// Gives 7 bytes and then breaks off, as often as it is asked.
    async fn releases(asked: Arc<AtomicUsize>) -> String {
        async fn give(
            State(asked): State<Arc<AtomicUsize>>,
            Of((release, name)): Of<(String, String)>,
            head: HeaderMap,
        ) -> impl IntoResponse {
            asked.fetch_add(1, Ordering::Relaxed);
            let of = match name.as_str() {
                "alone.bin" => "alone-1",
                name if name == PACK.archive.name => PACK.name,
                _ => PACK.models,
            };
            assert_eq!(release, of, "{name}");
            let range = head["range"].to_str().unwrap();
            let from = range.strip_prefix("bytes=").unwrap();
            let from: usize = from.strip_suffix('-').unwrap().parse().unwrap();
            match name.as_str() {
                "model.bin" | "alone.bin" => {
                    let to = WORDS.len().min(from + 7);
                    (StatusCode::PARTIAL_CONTENT, WORDS[from..to].to_vec())
                }
                // 10 bytes in each part.
                part if part.starts_with("large.bin.part") => {
                    let n: usize = part["large.bin.part".len()..].parse().unwrap();
                    let from = (n - 1) * 10 + from;
                    let to = WORDS.len().min(from + 7).min(n * 10);
                    (StatusCode::PARTIAL_CONTENT, WORDS[from..to].to_vec())
                }
                "longer.bin" => (StatusCode::OK, [WORDS, b" and more"].concat()),
                _ => (StatusCode::NOT_FOUND, vec![]),
            }
        }
        let app = axum::Router::new()
            .route("/:release/:name", axum::routing::get(give))
            .with_state(asked);
        let socket = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let address = format!("http://{}", socket.local_addr().unwrap());
        tokio::spawn(async move { axum::serve(socket, app).await.unwrap() });
        address
    }

    async fn files(stays_free: u64) -> (tempfile::TempDir, Files, Arc<AtomicUsize>) {
        let folder = tempfile::tempdir().unwrap();
        let asked = Arc::default();
        let address = releases(Arc::clone(&asked)).await;
        let http = reqwest::Client::builder().no_proxy().build().unwrap();
        let mut files = Files::new(folder.path(), http).from(&address, stays_free);
        files.pause = Duration::ZERO;
        (folder, files, asked)
    }

    #[tokio::test]
    async fn a_download_goes_on_where_it_broke_off() {
        let (_folder, files, asked) = files(0).await;
        let said = parking_lot::Mutex::new(Vec::new());
        let file = leaked(WORDS, "model.bin");
        let place = files
            .fetch(PACK.models, &file, 1, &|w| said.lock().push(w))
            .await;
        assert_eq!(fs::read(place.unwrap()).unwrap(), WORDS);
        assert_eq!(asked.load(Ordering::Relaxed), WORDS.len().div_ceil(7));
        assert_eq!(
            said.lock().last().unwrap(),
            "fetching model.bin: 100 %",
            "the owner sees how far it is"
        );
        // Another start of iogridd finds it.
        files.fetch(PACK.models, &file, 1, &|_| ()).await.unwrap();
        assert_eq!(asked.load(Ordering::Relaxed), WORDS.len().div_ceil(7));
    }

    /// The usual listener is larger than what GitHub takes in one piece.
    #[tokio::test]
    async fn a_large_file_comes_in_parts() {
        let (_folder, mut files, asked) = files(0).await;
        files.part = 10;
        let file = leaked(WORDS, "large.bin");
        let place = files.fetch(PACK.models, &file, 1, &|_| ()).await.unwrap();
        assert_eq!(fs::read(place).unwrap(), WORDS);
        // Two times for each of the three.
        assert_eq!(asked.load(Ordering::Relaxed), 6);
    }

    #[tokio::test]
    async fn another_file_is_never_kept() {
        let (_folder, files, _) = files(0).await;
        let mut file = leaked(b"these are the words of a mod3l", "model.bin");
        let why = files
            .fetch(PACK.models, &file, 1, &|_| ())
            .await
            .unwrap_err();
        assert!(why.contains("another file"), "{why}");
        assert!(!files.folder().join("fetch").join(file.sha256).exists());
        // One that is longer is read no further than the list says.
        file = leaked(WORDS, "longer.bin");
        files.fetch(PACK.models, &file, 1, &|_| ()).await.unwrap();
        file = leaked(b"others", "missing.bin");
        let why = files
            .fetch(PACK.models, &file, 1, &|_| ())
            .await
            .unwrap_err();
        assert!(why.contains("404"), "{why}");
    }

    thread_local! {
        /// A disk with so much free space.
        pub(super) static FREE: std::cell::Cell<Option<u64>> = const { std::cell::Cell::new(None) };
    }

    /// The owner has one number for the builds and for the models on his Mac.
    #[tokio::test]
    async fn as_much_stays_free_as_the_settings_say() {
        let (_folder, files, asked) = files(STAYS_FREE).await;
        let usual = Files::new(files.folder(), reqwest::Client::new());
        assert_eq!(usual.stays_free, 40 << 30, "nobody has said a number");
        let model = Model {
            files: Box::leak(Box::new([leaked(WORDS, "model.bin")])),
            ..*crate::list::find("whisper-small.en").unwrap()
        };
        FREE.set(Some(38 << 30));
        let why = files.fetch_model(&model, false, &|_| ()).await.unwrap_err();
        let says = "model.bin needs 1 GB, and 40 GB have to stay free. Free are 38 GB";
        assert!(why.ends_with(says), "{why}");

        let files = files.keeps_free(36);
        FREE.set(Some(35 << 30));
        let why = files.fetch_model(&model, false, &|_| ()).await.unwrap_err();
        let says = "model.bin needs 1 GB, and 36 GB have to stay free. Free are 35 GB";
        assert!(why.ends_with(says), "{why}");
        assert_eq!(asked.load(Ordering::Relaxed), 0);
        FREE.set(Some(38 << 30));
        files.fetch_model(&model, false, &|_| ()).await.unwrap();
        assert!(files.has(&model, false));

        // A number that no disk has lets nothing in, and is no fault.
        let files = files.keeps_free(u64::MAX);
        let why = files.fetch_pack(&|_| ()).await.unwrap_err();
        assert!(why.contains("not enough space"), "{why}");
    }

    /// One of an older version, or one that a crash has damaged.
    #[tokio::test]
    async fn a_wrong_pack_comes_again() {
        let (_folder, files, asked) = files(0).await;
        fs::create_dir_all(files.pack()).unwrap();
        fs::write(files.pack().join("files.sha256"), "").unwrap();
        assert!(files.has_pack());
        let why = files.fetch_pack(&|_| ()).await.unwrap_err();
        assert!(
            why.contains("404") && asked.load(Ordering::Relaxed) > 0,
            "{why}"
        );
    }

    #[tokio::test]
    async fn a_full_disk_stays_as_it_is() {
        let (_folder, files, asked) = files(u64::MAX / 2).await;
        let file = leaked(WORDS, "model.bin");
        let why = files
            .fetch(PACK.models, &file, 1, &|_| ())
            .await
            .unwrap_err();
        assert!(why.starts_with("there is not enough space on the disk: model.bin needs 1 GB"));
        assert_eq!(asked.load(Ordering::Relaxed), 0);
    }

    /// The disk of a virtual machine is alone in its folder.
    #[tokio::test]
    async fn a_file_of_another_release_is_looked_at_each_time() {
        let (_folder, files, _) = files(0).await;
        let old = files.folder().join("fetch/that of an older version");
        fs::create_dir_all(old.parent().unwrap()).unwrap();
        fs::write(&old, "old").unwrap();
        let file = leaked(WORDS, "alone.bin");
        let place = files.one("alone-1", &file, &|_| ()).await.unwrap();
        assert_eq!(fs::read(&place).unwrap(), WORDS);
        assert!(!old.exists());
        // It is here, so a disk that is full since then takes it from nobody.
        let full = files.clone().from("http://127.0.0.1:1", u64::MAX / 2);
        full.one("alone-1", &file, &|_| ()).await.unwrap();
        fs::write(&place, WORDS.to_ascii_uppercase()).unwrap();
        let why = full.one("alone-1", &file, &|_| ()).await.unwrap_err();
        assert!(why.contains("another file") && !place.exists(), "{why}");
    }

    /// A pack with two files, and its description.
    fn made(folder: &Path) -> Pack {
        fs::create_dir_all(folder.join("bin")).unwrap();
        fs::write(folder.join("bin/one"), "1").unwrap();
        fs::write(folder.join("two"), "2").unwrap();
        let list = format!(
            "{}  bin/one\n{}  two\n",
            sha256(&folder.join("bin/one")).unwrap(),
            sha256(&folder.join("two")).unwrap()
        );
        fs::write(folder.join("files.sha256"), list).unwrap();
        let sum = sha256(&folder.join("files.sha256")).unwrap();
        Pack {
            files_sha256: Box::leak(sum.into_boxed_str()),
            ..PACK
        }
    }

    #[test]
    fn a_program_that_was_changed_does_not_start() {
        let folder = tempfile::tempdir().unwrap();
        let pack = made(folder.path());
        check_pack(&pack, folder.path()).unwrap();
        fs::write(folder.path().join("bin/one"), "x").unwrap();
        let why = check_pack(&pack, folder.path()).unwrap_err().to_string();
        assert!(why.starts_with("bin/one is another file"), "{why}");
        // Nor with a list that fits to it.
        made(folder.path());
        fs::write(folder.path().join("two"), "x").unwrap();
        let other = made(folder.path());
        assert_eq!(other.files_sha256, pack.files_sha256);
        let list = fs::read_to_string(folder.path().join("files.sha256")).unwrap();
        fs::write(folder.path().join("files.sha256"), list + "\n").unwrap();
        assert!(check_pack(&pack, folder.path()).is_err());
        // Nor when it is only the name of another one.
        let pack = made(folder.path());
        fs::remove_file(folder.path().join("two")).unwrap();
        fs::write(folder.path().join("aside"), "2").unwrap();
        std::os::unix::fs::symlink("aside", folder.path().join("two")).unwrap();
        assert!(check_pack(&pack, folder.path()).is_err());
    }

    /// A disk loses something now and then. The length stays the same.
    #[tokio::test]
    async fn a_damaged_model_does_not_start_and_comes_again() {
        let (_folder, files, asked) = files(0).await;
        let model = Model {
            name: "small",
            files: Box::leak(Box::new([leaked(WORDS, "model.bin")])),
            neural: Some(leaked(b"an archive", "half.zip")),
            ..*crate::list::find("whisper-small.en").unwrap()
        };
        files.fetch_model(&model, false, &|_| ()).await.unwrap();
        files.check_model(&model, false).unwrap();
        // The other folder has the same file, and what was in the archive.
        let (graphics, neural) = (files.model(&model, false), files.model(&model, true));
        fs::create_dir_all(neural.join("half.mlmodelc/weights")).unwrap();
        fs::hard_link(graphics.join("model.bin"), neural.join("model.bin")).unwrap();
        for name in ["coremldata.bin", "weights/weight.bin"] {
            fs::write(neural.join("half.mlmodelc").join(name), name).unwrap();
        }
        // An older version left an empty file in place of the archive.
        fs::write(neural.join("half.zip"), "").unwrap();
        assert!(!files.has(&model, true));
        let list = list_of(&neural).unwrap();
        assert_eq!(list.lines().count(), 2, "{list}");
        fs::write(neural.join("half.zip"), list).unwrap();
        assert!(files.has(&model, true));
        files.check_model(&model, true).unwrap();

        fs::write(
            neural.join("half.mlmodelc/weights/weight.bin"),
            "weights/weight.bix",
        )
        .unwrap();
        let why = files.check_model(&model, true).unwrap_err().to_string();
        assert!(
            why.starts_with("half.mlmodelc/weights/weight.bin is another file"),
            "{why}"
        );
        assert!(!files.has(&model, true) && files.has(&model, false));

        let before = asked.load(Ordering::Relaxed);
        fs::write(graphics.join("model.bin"), vec![0; WORDS.len()]).unwrap();
        assert!(
            files.has(&model, false),
            "only its length is looked at here"
        );
        let why = files.check_model(&model, false).unwrap_err().to_string();
        assert!(why.starts_with("model.bin is another file"), "{why}");
        // It is one file with two names, and the wrong one must not come back from the other folder.
        assert!(!files.has(&model, false) && !neural.join("model.bin").exists());
        files.fetch_model(&model, false, &|_| ()).await.unwrap();
        files.check_model(&model, false).unwrap();
        assert!(asked.load(Ordering::Relaxed) > before);
    }

    #[tokio::test]
    async fn old_things_go() {
        let (_folder, files, _) = files(0).await;
        let at = |p: &str| files.folder().join(p);
        let stays = [
            format!("pack/{}", PACK.name),
            "models/whisper-small.en".into(),
            "models/whisper-small.en.neural".into(),
            format!("fetch/{}", PACK.archive.sha256),
        ];
        let goes = [
            "pack/ai-mac-0",
            "pack/new",
            "models/whisper-tiny",
            "models/whisper-large-v3-turbo",
            "fetch/x",
            "run/abc",
        ];
        for p in stays.iter().map(String::as_str).chain(goes) {
            fs::create_dir_all(at(p)).unwrap();
        }
        files.tidy();
        files.keep_only(&[crate::list::find("whisper-small.en").unwrap()]);
        assert!(stays.iter().all(|p| at(p).exists()));
        assert!(!goes.iter().any(|p| at(p).exists()));
    }
}
