//! A Mac that went down while a model was on its graphics chip does not get that model again.
//!
//! A fault in the driver of a graphics chip can take the whole computer down, at the first try or after hours of
//! customers' calls. So a mark stands on the disk while a program of ours loads, while it works on a call and
//! while it is measured, with the boot session of the Mac in it. A mark of another session says that the Mac ended
//! in the middle of that. Then this version of iogridd leaves the model alone. A mark of the same session says
//! only that iogridd has ended, and goes.
//!
//! A power cut looks the same as a fault. It costs this Mac a model only when it comes in the middle of that
//! work, and then until the next version; a program that only waits for calls has no mark. When iogridd is told
//! to end, as at every ordinary restart, the marks go first.

use std::collections::BTreeSet;
use std::fs::{self, File};
use std::io::{self, Write};
use std::path::PathBuf;
use std::sync::atomic::{AtomicU64, Ordering::Relaxed};
use std::sync::Arc;

use parking_lot::Mutex;

/// Why a model is left alone, for the owner and for the service.
pub const WENT_DOWN: &str = "this Mac went down while it ran, so this version leaves it alone";

/// The marks of this Mac. They lie beside the models and not among them: who switches the models off and on
/// again has the same Mac.
#[derive(Debug)]
pub struct Marks {
    folder: PathBuf,
    version: String,
    /// `kern.bootsessionuuid`. Without one, no mark is taken for one of this session.
    boot: String,
    down: BTreeSet<String>,
    /// The marks that stand now; `None` once iogridd ends.
    stand: Arc<Mutex<Option<BTreeSet<PathBuf>>>>,
    /// So many were made. Each has its own name: that of a call may go only after the next call has its own.
    made: AtomicU64,
}

/// A program is at work. The mark goes with this value.
#[derive(Debug)]
pub struct Mark {
    file: PathBuf,
    stand: Arc<Mutex<Option<BTreeSet<PathBuf>>>>,
}

impl Marks {
    /// Reads what an earlier start has left. An error means that nobody can say whether this Mac went down.
    pub fn open(folder: PathBuf, version: &str, boot: &str) -> io::Result<Self> {
        fs::create_dir_all(&folder)?;
        let mut down = BTreeSet::new();
        for entry in fs::read_dir(&folder)? {
            let entry = entry?;
            if !boot.is_empty() && fs::read(entry.path())? == boot.as_bytes() {
                fs::remove_file(entry.path())?;
                continue;
            }
            // "<version> <model> <run> <number>". The marks of other versions stay: one of them may come back.
            let name = entry.file_name();
            let mut words = name.to_str().unwrap_or_default().split(' ');
            if let (Some(of), Some(model)) = (words.next(), words.next()) {
                if of == version {
                    down.insert(model.to_string());
                }
            }
        }
        if let Some(parent) = folder.parent() {
            File::open(parent)?.sync_all()?;
        }
        Ok(Self {
            folder,
            version: version.into(),
            boot: boot.into(),
            down,
            stand: Arc::new(Mutex::new(Some(BTreeSet::new()))),
            made: AtomicU64::new(0),
        })
    }

    /// Whether this Mac went down while `model` ran, with this version.
    pub fn went_down(&self, model: &str) -> bool {
        self.down.contains(model)
    }

    /// To be called before `model` goes to work. When this returns the mark is on the disk, and not only on its way.
    pub fn begin(&self, model: &str, run: &str) -> Result<Mark, String> {
        if self.went_down(model) {
            return Err(WENT_DOWN.into());
        }
        let number = self.made.fetch_add(1, Relaxed);
        let name = format!("{} {model} {run} {number}", self.version);
        let file = self.folder.join(name);
        let mut stand = self.stand.lock();
        // At the end of iogridd nothing new is marked: what still begins ends in the same moment.
        if let Some(stand) = stand.as_mut() {
            let write = || {
                let mut mark = File::create(&file)?;
                mark.write_all(self.boot.as_bytes())?;
                mark.sync_all()?;
                File::open(&self.folder)?.sync_all()
            };
            write().map_err(|e| {
                let _ = fs::remove_file(&file);
                format!("no mark can be written, so it does not start: {e}")
            })?;
            stand.insert(file.clone());
        }
        drop(stand);
        Ok(Mark {
            file,
            stand: Arc::clone(&self.stand),
        })
    }

    /// iogridd was told to end. The Mac may end before the programs have, and that is no fault.
    pub fn ordinary_end(&self) {
        for file in self.stand.lock().take().unwrap_or_default() {
            gone(&file);
        }
    }
}

impl Drop for Mark {
    fn drop(&mut self) {
        let mut stand = self.stand.lock();
        if stand.as_mut().is_some_and(|s| s.remove(&self.file)) {
            gone(&self.file);
        }
    }
}

fn gone(file: &std::path::Path) {
    if let Err(e) = fs::remove_file(file) {
        tracing::warn!(error = %e, "the mark of a program for AI stays: after a restart its model is left alone");
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn marks(folder: &std::path::Path, version: &str, boot: &str) -> Marks {
        Marks::open(folder.join("marks"), version, boot).unwrap()
    }

    #[test]
    fn a_mac_that_went_down_never_gets_the_same_model_again() {
        let folder = tempfile::tempdir().unwrap();
        let first = marks(folder.path(), "1.0", "boot-1");
        drop(first.begin("ended", "a").unwrap());
        // The Mac loses its power: nobody takes this mark away.
        std::mem::forget(first.begin("ran", "b").unwrap());
        for boot in ["boot-2", "boot-3", ""] {
            let after = marks(folder.path(), "1.0", boot);
            assert!(after.went_down("ran") && !after.went_down("ended"));
            assert_eq!(after.begin("ran", "c").unwrap_err(), WENT_DOWN);
            assert!(after.begin("ended", "c").is_ok());
        }
        // Another version may do better, and the one before it has not forgotten.
        assert!(!marks(folder.path(), "1.1", "boot-4").went_down("ran"));
        assert!(marks(folder.path(), "1.0", "boot-4").went_down("ran"));
    }

    #[test]
    fn iogridd_that_ended_alone_costs_nothing() {
        let folder = tempfile::tempdir().unwrap();
        std::mem::forget(marks(folder.path(), "1.0", "boot-1").begin("ran", "a"));
        // An update began it again. After a later restart the old mark must not count either.
        assert!(!marks(folder.path(), "1.1", "boot-1").went_down("ran"));
        assert!(!marks(folder.path(), "1.0", "boot-2").went_down("ran"));
    }

    #[test]
    fn an_ordinary_restart_costs_nothing() {
        let folder = tempfile::tempdir().unwrap();
        let first = marks(folder.path(), "1.0", "boot-1");
        let runs = first.begin("ran", "a").unwrap();
        first.ordinary_end();
        let late = first.begin("late", "b").unwrap();
        // The Mac is off before the programs have ended.
        std::mem::forget((runs, late));
        let after = marks(folder.path(), "1.0", "boot-2");
        assert!(!after.went_down("ran") && !after.went_down("late"));
    }

    #[test]
    fn two_calls_of_one_program_have_a_mark_each() {
        let folder = tempfile::tempdir().unwrap();
        let first = marks(folder.path(), "1.0", "boot-1");
        let (one, two) = (
            first.begin("m", "a").unwrap(),
            first.begin("m", "a").unwrap(),
        );
        drop(one);
        std::mem::forget(two);
        assert!(marks(folder.path(), "1.0", "boot-2").went_down("m"));
    }
}
