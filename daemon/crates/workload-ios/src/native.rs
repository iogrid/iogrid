//! A build straight on this Mac, because its owner chose that. It gets a folder
//! of its own, which is removed afterwards.

use std::io;
use std::path::{Path, PathBuf};
use std::time::Duration;

use tokio::process::Command;
use uuid::Uuid;

use crate::platform::Platform;
use crate::{mac, Settings};

#[derive(Debug)]
pub(crate) struct Native {
    root: PathBuf,
    df: String,
    min_free_gb: u64,
}

impl Native {
    pub(crate) fn new(settings: &Settings) -> Self {
        Self {
            root: settings.state_dir.join("ios-builds"),
            df: settings.tools.df.clone(),
            min_free_gb: settings.min_free_gb,
        }
    }

    /// An error says why no build can start now.
    pub(crate) async fn ready(&self) -> Result<(), String> {
        let free = mac::free_gb(&self.df, &self.root, mac::ASK).await?;
        if free < self.min_free_gb {
            return Err(mac::too_little_space(free, self.min_free_gb));
        }
        Ok(())
    }

    pub(crate) fn folder(&self, build: Uuid) -> PathBuf {
        self.root.join(format!("{}{build}", Platform::Ios.prefix()))
    }

    /// Make the folder of a build. Only the owner's account can look into it.
    pub(crate) fn create(&self, dir: &Path) -> Result<(), String> {
        let make = || {
            only_for_the_owner(&self.root, true)?;
            only_for_the_owner(dir, false)?;
            only_for_the_owner(&dir.join("home"), false)?;
            only_for_the_owner(&dir.join("tmp"), false)
        };
        make().map_err(|e: io::Error| format!("{}: {e}", dir.display()))
    }

    /// Remove the folder of a build that is over, however it ended.
    pub(crate) async fn remove(&self, dir: &Path) {
        let mut error = None;
        for _ in 0..5 {
            match tokio::fs::remove_dir_all(dir).await {
                Ok(()) => return,
                Err(e) if e.kind() == io::ErrorKind::NotFound => return,
                Err(e) => error = Some(e),
            }
            // A package manager may have taken away the right to write.
            let mut chmod = Command::new("/bin/chmod");
            chmod.arg("-R").arg("u+rwX").arg(dir);
            let _ = mac::output(&mut chmod, Duration::from_secs(60)).await;
            tokio::time::sleep(Duration::from_millis(500)).await;
        }
        tracing::error!(dir = %dir.display(), ?error, "the folder of a build is still there");
    }

    /// Remove what an earlier run of this program left, also in the temporary
    /// folder, where older versions built. Only before the first build.
    pub(crate) async fn sweep(&self) {
        for root in [self.root.clone(), std::env::temp_dir()] {
            let entries = std::fs::read_dir(&root).into_iter().flatten().flatten();
            for entry in entries {
                let build = entry.file_name().to_str().and_then(Platform::of_build);
                // A link of that name is not ours.
                let folder = entry.file_type().is_ok_and(|t| t.is_dir());
                if folder && build.is_some() {
                    let dir = entry.path();
                    tracing::warn!(dir = %dir.display(), "removing an interrupted build");
                    self.remove(&dir).await;
                }
            }
        }
    }
}

fn only_for_the_owner(dir: &Path, keep: bool) -> io::Result<()> {
    let mut builder = std::fs::DirBuilder::new();
    builder.recursive(keep);
    #[cfg(unix)]
    {
        use std::os::unix::fs::DirBuilderExt;
        builder.mode(0o700);
    }
    builder.create(dir)
}
