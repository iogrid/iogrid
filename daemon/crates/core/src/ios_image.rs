//! `iogridd ios-image`: the images for builds on this Mac, with macOS and Xcode and with
//! Linux for Android.

use std::path::PathBuf;

use iogrid_workload_ios::image;
use serde::{Deserialize, Serialize};

use crate::DaemonConfig;

/// What to do with them.
#[derive(Debug, Clone, clap::Subcommand, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum ImageCmd {
    /// Show the images that are here, and what is being made now.
    List,
    /// Make one on this Mac: a base with macOS that is fetched (27 GB), a copy of the
    /// Xcode that is here, and the iOS platform from Apple. Run it again after it was
    /// broken off: it goes on from there.
    Make {
        /// The Xcode to copy, if not /Applications/Xcode.app.
        #[arg(long)]
        xcode: Option<PathBuf>,
        /// Make the one with Linux for Android builds instead: about 8 GB, and no Xcode.
        #[arg(long, conflicts_with = "xcode")]
        #[serde(default, skip_serializing_if = "std::ops::Not::not")]
        android: bool,
    },
    /// Fetch the ready-made one for a version of Xcode. It takes 70 to 85 GB.
    Get {
        /// For example 26.5.
        version: String,
    },
    /// Delete the one for a version of Xcode, that for Android, or all.
    Delete {
        /// For example 26.5, or `android`.
        #[arg(required_unless_present = "all")]
        version: Option<String>,
        /// All that are here.
        #[arg(long, conflicts_with = "version")]
        all: bool,
    },
}

impl ImageCmd {
    /// Whether it can take an hour, so that a person wants to know when each line came.
    pub fn takes_long(&self) -> bool {
        matches!(self, Self::Make { .. } | Self::Get { .. })
    }
}

/// Do it. `say` gets each line for the person. What this starts ends with the future.
pub async fn run(
    config: &DaemonConfig,
    what: ImageCmd,
    say: impl Fn(&str) + Send + Sync + Clone + 'static,
) -> Result<(), String> {
    let settings = config.ios_settings();
    match what {
        ImageCmd::List => {
            for line in image::list(&settings).await {
                say(&line);
            }
        }
        ImageCmd::Make { android: true, .. } => image::make_android(&settings, say).await?,
        ImageCmd::Make { xcode, .. } => image::make(&settings, xcode.as_deref(), say).await?,
        ImageCmd::Get { version } => image::fetch(&settings, &version, say).await?,
        ImageCmd::Delete { version, .. } => {
            for line in image::delete(&settings, version.as_deref()).await? {
                say(&line);
            }
        }
    }
    Ok(())
}
