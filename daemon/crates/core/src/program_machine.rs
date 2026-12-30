//! The disk that the machines of customers' programs start from (docs/adr/0025). It comes from a public release of
//! ours, as the programs and models for AI do, and only after the owner's yes. Nobody can put another one in its
//! place: its checksum is compiled in. With his no it goes (`iogrid_workload_ios::forget_programs`).

use std::path::PathBuf;
use std::sync::Arc;
use std::time::Duration;

use iogrid_workload_ai::files::Files;
use iogrid_workload_ai::list::File;
use parking_lot::Mutex;
use tokio::sync::Notify;

/// The release that has it. Another disk gets another number: older versions of iogridd go on wanting theirs.
const RELEASE: &str = "program-machine-2";
/// Made by `daemon/crates/program-machine/machine/release.sh`, which reads its name and its checksum here.
const DISK: File = File {
    name: "program-machine-2.img",
    bytes: 78_643_200,
    sha256: "e97e02b34805c857d0fe4b1a101eafd5ef52fc2a922f7aa3cbd86d1ae2224fa1",
};
/// A disk loses something now and then, and somebody may tidy up. So it is looked at again, and each machine looks
/// at its own copy before it starts.
const LOOKS: Duration = Duration::from_secs(3600);
const AGAIN: Duration = Duration::from_secs(300);

/// Where it is and its checksum, or why it is not here: a sentence for the owner.
#[derive(Debug, Clone)]
pub(crate) struct Disk(Arc<(Mutex<Place>, Notify)>);

type Place = Result<(PathBuf, String), String>;

impl Default for Disk {
    fn default() -> Self {
        let not_yet = "ioGrid has not got their virtual machine yet";
        Self(Arc::new((Mutex::new(Err(not_yet.into())), Notify::new())))
    }
}

impl Disk {
    pub(crate) fn place(&self) -> Place {
        self.0 .0.lock().clone()
    }

    /// The copy for a machine was another one. Until it is here again, no program comes.
    pub(crate) fn is_damaged(&self) {
        let again = "their virtual machine was damaged, and ioGrid fetches it again";
        *self.0 .0.lock() = Err(again.into());
        self.0 .1.notify_one();
    }

    /// Fetches it into this folder, and again when it is damaged or gone, for as long as this program runs.
    pub(crate) async fn keep(&self, files: Files) {
        self.keep_one(&files, RELEASE, &DISK).await;
    }

    async fn keep_one(&self, files: &Files, release: &str, disk: &File) {
        loop {
            let rest = self.look(files, release, disk).await;
            tokio::select! {
                () = tokio::time::sleep(rest) => {}
                () = self.0 .1.notified() => {}
            }
        }
    }

    async fn look(&self, files: &Files, release: &str, disk: &File) -> Duration {
        let says = |now: String| {
            let mut place = self.0 .0.lock();
            if place.is_err() {
                *place = Err(now);
            }
        };
        let came = files.one(release, disk, &says).await;
        let rest = if came.is_ok() { LOOKS } else { AGAIN };
        *self.0 .0.lock() = came.map(|at| (at, disk.sha256.into()));
        rest
    }
}

#[cfg(unix)]
impl iogrid_workload_ios::ProgramDisk for Disk {
    fn place(&self) -> Place {
        self.place()
    }

    fn is_damaged(&self) {
        self.is_damaged();
    }
}

#[cfg(test)]
mod tests {
    use std::fmt::Write as _;
    use std::fs;
    use std::path::Path;

    use sha2::{Digest, Sha256};

    use super::*;

    /// What the disk is made of: [`the_disk_is_made_of_these_sources`].
    const MADE_OF: &str = "f59d5a26eb5fcb239f6887f696292f5783f6457d980ab4cc4edcd9b646524d48";

    /// iogridd and the machine speak one language, and the machine is the one that the release has. Whoever changes
    /// one of these files makes the disk again (`release.sh`). If it is another one, it gets a new number as soon as
    /// the old one is published. Then what this test says is written above.
    #[test]
    fn the_disk_is_made_of_these_sources() {
        let at = Path::new(env!("CARGO_MANIFEST_DIR")).join("../program-machine");
        let mut all: Vec<String> = fs::read_dir(at.join("src"))
            .unwrap()
            .map(|one| format!("src/{}", one.unwrap().file_name().to_str().unwrap()))
            .filter(|name| name != "src/stand_in.rs")
            .collect();
        all.extend(["Cargo.toml", "machine/make.sh", "machine/debian.txt"].map(String::from));
        all.sort();
        let mut sum = Sha256::new();
        for name in all {
            let text = fs::read_to_string(at.join(&name)).unwrap();
            sum.update(format!("{name}\n{text}"));
        }
        assert_eq!(hex(sum), MADE_OF);
    }

    fn hex(sum: Sha256) -> String {
        sum.finalize().iter().fold(String::new(), |mut hex, b| {
            write!(hex, "{b:02x}").unwrap();
            hex
        })
    }

    #[tokio::test]
    async fn it_comes_and_comes_again_when_it_is_damaged() {
        const WORDS: &str = "the disk of a small machine";
        let small = File {
            name: "disk.img",
            bytes: WORDS.len() as u64,
            sha256: "8302699759c43ac66ef67e33758b91e66aa2c883d802075ae20b432dae1514ee",
        };
        let shop = axum::Router::new().route("/machine-7/disk.img", axum::routing::get(WORDS));
        let socket = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let from = format!("http://{}", socket.local_addr().unwrap());
        tokio::spawn(async move { axum::serve(socket, shop).await.unwrap() });
        let folder = tempfile::tempdir().unwrap();
        let http = reqwest::Client::builder().no_proxy().build().unwrap();
        let files = Files::new(folder.path(), http).from(&from, 0);

        let disk = Disk::default();
        assert!(disk.place().unwrap_err().contains("not got"));
        assert_eq!(disk.look(&files, "machine-7", &small).await, LOOKS);
        let (place, sum) = disk.place().unwrap();
        assert_eq!(fs::read_to_string(&place).unwrap(), WORDS);
        assert_eq!(sum, small.sha256);

        fs::write(&place, WORDS.replace("small", "SMALL")).unwrap();
        assert_eq!(disk.look(&files, "machine-7", &small).await, AGAIN);
        assert!(disk.place().unwrap_err().contains("another file"));
        assert_eq!(disk.look(&files, "machine-7", &small).await, LOOKS);
        assert_eq!(fs::read_to_string(&place).unwrap(), WORDS);

        // The copy of a machine says it long before the hour is over, and between two looks.
        let disk = Disk::default();
        let is_here = || async {
            while disk.place().is_err() {
                tokio::time::sleep(Duration::from_millis(20)).await;
            }
        };
        let says = async {
            is_here().await;
            fs::remove_file(&place).unwrap();
            disk.is_damaged();
            assert!(disk.place().unwrap_err().contains("fetches it again"));
            is_here().await;
        };
        tokio::select! {
            () = disk.keep_one(&files, "machine-7", &small) => {}
            done = tokio::time::timeout(Duration::from_secs(20), says) => done.unwrap(),
        }
        assert_eq!(fs::read_to_string(&place).unwrap(), WORDS);
    }
}
