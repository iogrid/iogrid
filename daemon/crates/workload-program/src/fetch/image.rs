//! What an image says about its program.

use std::collections::BTreeMap;

use serde::de::IgnoredAny;
use serde::Deserialize;

use crate::order::{Order, Processor};
use crate::place::Trouble;

/// Where programs are looked for when the image does not say it.
pub(crate) const PATH: &str = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin";

/// More folders for its data than any image has, and longer names. Each of their parts can be a folder to make.
const MOST_FOLDERS: usize = 100;
const LONGEST_FOLDER: usize = 256;

/// The name with its digest, as it may stand on a command line.
pub(crate) fn digest(image: &str) -> Result<&str, Trouble> {
    let bad = || Trouble::Image("its name is not one with a digest".into());
    let (name, digest) = image.split_once('@').ok_or_else(bad)?;
    let of_a_name = |b: u8| b.is_ascii_alphanumeric() || b"._-/:".contains(&b);
    let first = name.bytes().next().ok_or_else(bad)?;
    if first.is_ascii_alphanumeric() && name.bytes().all(of_a_name) && is_digest(digest) {
        Ok(digest)
    } else {
        Err(bad())
    }
}

pub(crate) fn is_digest(digest: &str) -> bool {
    let of_hex = |b: u8| b.is_ascii_digit() || (b'a'..=b'f').contains(&b);
    let hex = digest.strip_prefix("sha256:");
    hex.is_some_and(|hex| hex.len() == 64 && hex.bytes().all(of_hex))
}

/// An index of images for several processors, or the manifest of one.
#[derive(Deserialize)]
pub(crate) struct Manifest {
    #[serde(default)]
    manifests: Vec<Entry>,
    config: Option<Blob>,
    #[serde(default)]
    layers: Vec<Blob>,
}

/// A part of an image.
#[derive(Debug, Clone, Deserialize)]
pub(crate) struct Blob {
    pub(crate) digest: String,
    #[serde(default)]
    pub(crate) size: u64,
}

#[derive(Deserialize)]
struct Entry {
    digest: String,
    platform: Option<Platform>,
}

#[derive(Deserialize)]
struct Platform {
    os: String,
    architecture: String,
}

/// What to read next.
#[derive(Debug, PartialEq, Eq)]
pub(crate) enum Next {
    /// This manifest.
    Manifest(String),
    /// This is the text about the program.
    Config(String),
}

impl Manifest {
    pub(crate) fn read(json: &[u8]) -> Result<Self, Trouble> {
        serde_json::from_slice(json).map_err(|e| Trouble::Image(format!("its manifest: {e}")))
    }

    pub(crate) fn is_an_index(&self) -> bool {
        self.config.is_none()
    }

    /// What one image is made of.
    pub(crate) fn blobs(&self) -> Vec<Blob> {
        self.config.iter().chain(&self.layers).cloned().collect()
    }

    pub(crate) fn next(self, processor: Processor) -> Result<Next, Trouble> {
        if let Some(config) = self.config {
            return Ok(Next::Config(config.digest));
        }
        let fits = |e: &Entry| {
            let platform = e.platform.as_ref();
            platform.is_some_and(|p| p.os == "linux" && p.architecture == processor.word())
        };
        let entry = self.manifests.into_iter().find(fits);
        entry
            .map(|e| Next::Manifest(e.digest))
            .ok_or_else(|| Trouble::Image(format!("there is none for {} in it", processor.word())))
    }
}

/// The text about the program in an image.
#[derive(Debug, Default, Deserialize)]
#[serde(default)]
pub(crate) struct Config {
    architecture: String,
    config: Words,
}

#[derive(Debug, Default, Deserialize)]
#[serde(default, rename_all = "PascalCase")]
struct Words {
    env: Option<Vec<String>>,
    entrypoint: Option<Vec<String>>,
    cmd: Option<Vec<String>>,
    user: Option<String>,
    working_dir: Option<String>,
    stop_signal: Option<String>,
    volumes: Option<BTreeMap<String, IgnoredAny>>,
}

/// The program of an order, as far as that can be said without a look at the files of its image. It is in no log:
/// there are the customer's settings in it.
pub(crate) struct Command {
    pub(crate) args: Vec<String>,
    pub(crate) env: BTreeMap<String, String>,
    pub(crate) cwd: String,
    /// As images say it: `name`, `7`, `name:group`, `7:8`, or nothing.
    pub(crate) user: String,
}

impl Config {
    pub(crate) fn read(json: &[u8]) -> Result<Self, Trouble> {
        serde_json::from_slice(json).map_err(|e| Trouble::Image(format!("its settings: {e}")))
    }

    /// Whether it is made for this computer.
    pub(crate) fn fits(&self, processor: Processor) -> Result<(), Trouble> {
        if self.architecture == processor.word() {
            return Ok(());
        }
        let (its, ours) = (&self.architecture, processor.word());
        let its: String = its.chars().take(20).collect();
        Err(Trouble::Image(format!("it is for {its}, not for {ours}")))
    }

    /// How the program is asked to end.
    pub(crate) fn stop_signal(&self) -> String {
        let its = self.config.stop_signal.as_deref().unwrap_or_default();
        let good = !its.is_empty()
            && its.len() < 16
            && its
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || b"+-".contains(&b))
            && !its.starts_with('-');
        if good { its } else { "SIGTERM" }.into()
    }

    /// The folders for its data (`VOLUME`), from the root of its files on and without a step back. An image does not
    /// have to bring them: whoever runs it makes them.
    pub(crate) fn folders(&self) -> Result<Vec<String>, Trouble> {
        let said = self.config.volumes.iter().flat_map(BTreeMap::keys);
        let mut folders = Vec::new();
        for said in said {
            if folders.len() == MOST_FOLDERS || said.len() > LONGEST_FOLDER || said.contains('\0') {
                return Err(Trouble::Image(
                    "the folders for its data are too many, or one is none".into(),
                ));
            }
            let mut steps = Vec::new();
            for step in said.split('/') {
                match step {
                    "" | "." => {}
                    ".." => drop(steps.pop()),
                    step => steps.push(step),
                }
            }
            folders.push(format!("/{}", steps.join("/")));
        }
        Ok(folders)
    }

    /// `more` stands before the settings of the customer, so he may change it.
    pub(crate) fn command(
        &self,
        order: &Order,
        more: &[(&str, String)],
    ) -> Result<Command, Trouble> {
        let words = &self.config;
        let mut args = words.entrypoint.clone().unwrap_or_default();
        if order.arguments.0.is_empty() {
            args.extend(words.cmd.clone().unwrap_or_default());
        } else {
            args.extend(order.arguments.0.iter().cloned());
        }
        if args.first().is_none_or(String::is_empty) {
            return Err(Trouble::Start("the image names no command".into()));
        }

        let mut env = BTreeMap::from([("PATH".to_string(), PATH.to_string())]);
        for line in words.env.iter().flatten() {
            if let Some((name, value)) = line.split_once('=') {
                env.insert(name.into(), value.into());
            }
        }
        for (name, value) in more {
            let value = match (*name, env.get(*name)) {
                // It goes before what the image has there.
                ("LD_LIBRARY_PATH", Some(its)) if !its.is_empty() => format!("{value}:{its}"),
                _ => value.clone(),
            };
            env.insert((*name).into(), value);
        }
        for (name, value) in &order.settings.0 {
            if name.is_empty() || name.contains(['=', '\0']) {
                return Err(Trouble::Start("the name of a setting is none".into()));
            }
            env.insert(name.clone(), value.clone());
        }
        let mut all = args.iter().chain(env.keys()).chain(env.values());
        if all.any(|word| word.contains('\0')) {
            return Err(Trouble::Start(
                "an argument or a setting has a zero in it".into(),
            ));
        }

        let cwd = words.working_dir.clone().unwrap_or_default();
        Ok(Command {
            args,
            env,
            cwd: if cwd.starts_with('/') {
                cwd
            } else {
                format!("/{cwd}")
            },
            user: words.user.clone().unwrap_or_default(),
        })
    }
}
