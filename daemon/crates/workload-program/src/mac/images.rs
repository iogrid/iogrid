//! The images on this Mac, packed as they came: only the machine of a run unpacks one, so no file of a stranger
//! is ever written here by its own name (docs/adr/0025).
//!
//! `<digest>.tar` has all parts of an image, and `<digest>.json`, which is written last, says what is needed to
//! start it. Without that one an image is not here.

use std::fs;
use std::io;
use std::os::unix::fs::OpenOptionsExt;
use std::path::{Path, PathBuf};
use std::time::{Duration, SystemTime};

use serde::{Deserialize, Serialize};
use tokio::io::{AsyncWriteExt, BufWriter};

use crate::fetch::coming::Coming;
use crate::fetch::here;
use crate::fetch::image::{digest, Config};
use crate::fetch::registry::{Broken, Internet, Registry};
use crate::limits::{folder, needs_mib, too_large};
use crate::order::{Order, Processor};
use crate::place::Trouble;

/// What is needed to start a program of an image that is here.
#[derive(Serialize, Deserialize)]
pub(super) struct About {
    /// The digests of its layers, the lowest first.
    pub(super) layers: Vec<String>,
    /// The text about its program, as its registry has it.
    config: String,
}

impl About {
    pub(super) fn config(&self) -> Result<Config, Trouble> {
        Config::read(self.config.as_bytes())
    }
}

/// See the top of this file.
pub(super) struct Images(PathBuf);

/// What has come of an image. It goes with the one that fetches it.
struct Part(PathBuf);

impl Drop for Part {
    fn drop(&mut self) {
        // It has its other name when all of it is here.
        if let Err(e) = remove(&self.0) {
            tracing::warn!(error = %e, "what has come of an image is not gone");
        }
    }
}

fn remove(file: &Path) -> io::Result<()> {
    match fs::remove_file(file) {
        Err(e) if e.kind() == io::ErrorKind::NotFound => Ok(()),
        done => done,
    }
}

/// The digits of the digest, which are the name of a file.
fn name(image: &str) -> Result<&str, Trouble> {
    Ok(digest(image)?.trim_start_matches("sha256:"))
}

fn mib(bytes: u64) -> u32 {
    u32::try_from(bytes.div_ceil(1 << 20)).unwrap_or(u32::MAX)
}

impl Images {
    /// Those in this folder. What an earlier service has begun to fetch goes.
    pub(super) fn of(at: PathBuf) -> io::Result<Self> {
        folder(&at)?;
        let images = Self(at);
        for file in fs::read_dir(&images.0)? {
            let file = file?.path();
            if !file.extension().is_some_and(|e| e == "json" || e == "tar")
                || !file.with_extension("json").exists()
            {
                remove(&file)?;
            }
        }
        Ok(images)
    }

    pub(super) fn folder(&self) -> &Path {
        &self.0
    }

    pub(super) fn archive(&self, image: &str) -> Result<PathBuf, Trouble> {
        Ok(self.0.join(name(image)?).with_extension("tar"))
    }

    /// What is needed to start it, if it is here.
    pub(super) fn about(&self, image: &str) -> Result<Option<About>, Trouble> {
        match fs::read(self.archive(image)?.with_extension("json")) {
            Ok(text) => serde_json::from_slice(&text).map(Some).map_err(here),
            Err(e) if e.kind() == io::ErrorKind::NotFound => Ok(None),
            Err(e) => Err(here(e)),
        }
    }

    /// What it takes here, 0 if it is not.
    pub(super) fn size_mib(&self, image: &str) -> u32 {
        let its = self.archive(image).ok().and_then(|a| fs::metadata(a).ok());
        its.map_or(0, |its| mib(its.len()))
    }

    /// Now it is the last one that goes.
    pub(super) fn is_used(&self, image: &str) -> Result<(), Trouble> {
        let archive = fs::File::options().append(true).open(self.archive(image)?);
        let used = archive.and_then(|file| file.set_modified(SystemTime::now()));
        used.map_err(here)
    }

    /// The archives here, each with when it was used and what it takes. The one that was used last is at the end.
    fn all(&self) -> Vec<(SystemTime, PathBuf, u32)> {
        let files = fs::read_dir(&self.0).into_iter().flatten().flatten();
        let archives = files.filter(|f| f.path().extension().is_some_and(|e| e == "tar"));
        let mut all: Vec<_> = archives
            .filter_map(|f| {
                let about = f.metadata().ok()?;
                Some((about.modified().ok()?, f.path(), mib(about.len())))
            })
            .collect();
        all.sort();
        all
    }

    /// What all of them take.
    pub(super) fn all_mib(&self) -> u32 {
        self.all().iter().fold(0, |all, i| all.saturating_add(i.2))
    }

    /// What has come of those on their way.
    pub(super) fn coming_mib(&self) -> u32 {
        let files = fs::read_dir(&self.0).into_iter().flatten().flatten();
        let parts = files.filter(|f| f.path().extension().is_some_and(|e| e == "part"));
        let sizes = parts.filter_map(|f| Some(mib(f.metadata().ok()?.len())));
        sizes.fold(0, u32::saturating_add)
    }

    /// Removes the one that was not used for longest, if none of these needs it and nobody has used it for so long.
    /// `false`: there is none.
    pub(super) fn forget_one(&self, used: &[String], unused_for: Duration) -> io::Result<bool> {
        let used: Vec<_> = used.iter().filter_map(|i| self.archive(i).ok()).collect();
        let first = self.all().into_iter().find(|(_, a, _)| !used.contains(a));
        // A clock that was set back makes it old.
        let is_old = |since: &SystemTime| since.elapsed().map_or(true, |time| time >= unused_for);
        let Some((_, image, _)) = first.filter(|(since, ..)| is_old(since)) else {
            return Ok(false);
        };
        // First the file without which it is not here.
        remove(&image.with_extension("json"))?;
        remove(&image)?;
        Ok(true)
    }

    /// Fetches the image of an order into one file, straight from its registry.
    pub(super) async fn fetch(
        &self,
        internet: &Internet,
        processor: Processor,
        order: &Order,
        coming: &Coming,
    ) -> Result<(), Trouble> {
        let archive = self.archive(&order.image)?;
        let mut registry = Registry::of(internet, &order.image)?;
        let image = registry.look(&order.image, processor).await?;
        let bytes = image.parts.iter().map(|p| p.size);
        // Unpacked it is at least as large once more.
        if mib(bytes.fold(0, u64::saturating_add)) > needs_mib(order) / 2 {
            return Err(too_large(order));
        }
        let part = Part(self.0.join(format!("{}.part", order.run_id)));
        let mut file = fs::File::options();
        let file = file.write(true).create_new(true).mode(0o600).open(&part.0);
        let file = tokio::fs::File::from_std(file.map_err(here)?);
        let mut to = BufWriter::with_capacity(1 << 20, file);
        let fetched = image.fetch(&mut registry, &mut to, |bytes| coming.bytes(bytes));
        match fetched.await {
            Ok(()) => to.flush().await.map_err(here)?,
            Err(Broken::Trouble(why)) => return Err(why),
            Err(Broken::Reader) => return Err(here("its image could not be written")),
        }
        to.get_ref().sync_all().await.map_err(here)?;
        fs::rename(&part.0, &archive).map_err(here)?;
        let about = image.text().and_then(|config| {
            let about = About {
                layers: image.layers.clone(),
                config: config.into(),
            };
            // In two steps, so that it is either whole or not there.
            let part = Part(part.0.with_extension("text"));
            fs::write(&part.0, serde_json::to_vec(&about).map_err(here)?).map_err(here)?;
            fs::rename(&part.0, archive.with_extension("json")).map_err(here)
        });
        if about.is_err() {
            // Alone it is of no use to anybody.
            remove(&archive).map_err(here)?;
        }
        about
    }
}
