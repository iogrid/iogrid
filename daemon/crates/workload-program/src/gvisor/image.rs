//! What an image says about its program, and what becomes of that with an order.

use std::collections::BTreeMap;
use std::fs::File;
use std::io::Read;
use std::path::Path;

use rustix::fs::{openat2, Mode, OFlags, ResolveFlags, CWD};
use serde::Deserialize;

use crate::order::{Order, Processor};
use crate::place::Trouble;

/// Where programs are looked for when the image does not say it.
const PATH: &str = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin";

/// The name with its digest, as it may stand on a command line.
pub(super) fn digest(image: &str) -> Result<&str, Trouble> {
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

pub(super) fn is_digest(digest: &str) -> bool {
    let of_hex = |b: u8| b.is_ascii_digit() || (b'a'..=b'f').contains(&b);
    let hex = digest.strip_prefix("sha256:");
    hex.is_some_and(|hex| hex.len() == 64 && hex.bytes().all(of_hex))
}

/// An index of images for several processors, or the manifest of one.
#[derive(Deserialize)]
pub(super) struct Manifest {
    #[serde(default)]
    manifests: Vec<Entry>,
    config: Option<Blob>,
    #[serde(default)]
    layers: Vec<Blob>,
}

/// A part of an image.
#[derive(Debug, Clone, Deserialize)]
pub(super) struct Blob {
    pub(super) digest: String,
    #[serde(default)]
    pub(super) size: u64,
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
pub(super) enum Next {
    /// This manifest.
    Manifest(String),
    /// This is the text about the program.
    Config(String),
}

impl Manifest {
    pub(super) fn read(json: &[u8]) -> Result<Self, Trouble> {
        serde_json::from_slice(json).map_err(|e| Trouble::Image(format!("its manifest: {e}")))
    }

    pub(super) fn is_an_index(&self) -> bool {
        self.config.is_none()
    }

    /// What one image is made of.
    pub(super) fn blobs(&self) -> Vec<Blob> {
        self.config.iter().chain(&self.layers).cloned().collect()
    }

    pub(super) fn next(self, processor: Processor) -> Result<Next, Trouble> {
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
pub(super) struct Config {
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
}

/// What is started. Its fields are in no log: there are the customer's settings in it.
#[derive(Default, PartialEq, Eq)]
pub(super) struct Process {
    pub(super) args: Vec<String>,
    pub(super) env: Vec<String>,
    pub(super) cwd: String,
    pub(super) uid: u32,
    pub(super) gid: u32,
    pub(super) groups: Vec<u32>,
}

impl Config {
    pub(super) fn read(json: &[u8]) -> Result<Self, Trouble> {
        serde_json::from_slice(json).map_err(|e| Trouble::Image(format!("its settings: {e}")))
    }

    /// Whether it is made for this computer.
    pub(super) fn fits(&self, processor: Processor) -> Result<(), Trouble> {
        if self.architecture == processor.word() {
            return Ok(());
        }
        let (its, ours) = (&self.architecture, processor.word());
        let its: String = its.chars().take(20).collect();
        Err(Trouble::Image(format!("it is for {its}, not for {ours}")))
    }

    /// How the program is asked to end.
    pub(super) fn stop_signal(&self) -> String {
        let its = self.config.stop_signal.as_deref().unwrap_or_default();
        let good = !its.is_empty()
            && its.len() < 16
            && its
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || b"+-".contains(&b))
            && !its.starts_with('-');
        if good { its } else { "SIGTERM" }.into()
    }

    /// The program of this order. `root` is the folder with the files of the image; `more` stands before the
    /// settings of the customer, so he may change it.
    pub(super) fn process(
        &self,
        order: &Order,
        root: &Path,
        more: &[(&str, String)],
    ) -> Result<Process, Trouble> {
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
        let user = User::find(words.user.as_deref().unwrap_or_default(), root)?;
        if !env.contains_key("HOME") {
            env.insert("HOME".into(), user.home);
        }
        let env: Vec<String> = env.into_iter().map(|(n, v)| format!("{n}={v}")).collect();
        if args.iter().chain(&env).any(|word| word.contains('\0')) {
            return Err(Trouble::Start(
                "an argument or a setting has a zero in it".into(),
            ));
        }

        let cwd = words.working_dir.clone().unwrap_or_default();
        Ok(Process {
            args,
            env,
            cwd: if cwd.starts_with('/') {
                cwd
            } else {
                format!("/{cwd}")
            },
            uid: user.uid,
            gid: user.gid,
            groups: user.groups,
        })
    }
}

/// Opens a file of an image. A link in it leads to a place in the image and never to one of this computer.
pub(super) fn open_in(root: &Path, path: &str, flags: OFlags) -> rustix::io::Result<File> {
    let root = rustix::fs::openat(
        CWD,
        root,
        OFlags::PATH | OFlags::DIRECTORY | OFlags::CLOEXEC,
        Mode::empty(),
    )?;
    let flags = flags | OFlags::RDONLY | OFlags::CLOEXEC | OFlags::NONBLOCK;
    let within = ResolveFlags::IN_ROOT | ResolveFlags::NO_MAGICLINKS;
    openat2(&root, path, flags, Mode::empty(), within).map(File::from)
}

/// Whether a folder of the image has nothing in it, or is not there.
pub(super) fn is_empty_in(root: &Path, path: &str) -> bool {
    let Ok(folder) = open_in(root, path, OFlags::DIRECTORY) else {
        return true;
    };
    let Ok(names) = rustix::fs::Dir::read_from(&folder) else {
        return false;
    };
    names
        .flatten()
        .all(|n| matches!(n.file_name().to_bytes(), b"." | b".."))
}

struct User {
    uid: u32,
    gid: u32,
    groups: Vec<u32>,
    home: String,
}

impl User {
    /// `name`, `7`, `name:group`, `7:8`, as images say it. Nothing: root of the image, which has no rights on
    /// this computer.
    fn find(said: &str, root: &Path) -> Result<Self, Trouble> {
        let (user, group) = match said.split_once(':') {
            Some((user, group)) => (user, Some(group).filter(|g| !g.is_empty())),
            None => (said, None),
        };
        let user = if user.is_empty() { "0" } else { user };
        let number = user.parse::<u32>().ok();
        let people = table(root, "etc/passwd");
        // name:x:uid:gid:words:home:shell
        let line = people.lines().map(|l| l.split(':').collect::<Vec<_>>());
        let line = line.into_iter().find(|l| {
            let uid = l.get(2).and_then(|n| n.parse::<u32>().ok());
            l.len() >= 6
                && uid.is_some()
                && if number.is_some() {
                    uid == number
                } else {
                    l[0] == user
                }
        });
        let known = line.map(|l| {
            let gid = l[3].parse().unwrap_or(0);
            (
                l[0].to_string(),
                l[2].parse().unwrap_or(0),
                gid,
                l[5].to_string(),
            )
        });
        let (name, uid, own_group, home) = match (known, number) {
            (Some(known), _) => known,
            (None, Some(uid)) => (String::new(), uid, 0, "/".into()),
            (None, None) => {
                return Err(Trouble::Start(format!(
                    "the image has no user {}",
                    short(user)
                )))
            }
        };
        let groups = table(root, "etc/group");
        // name:x:gid:people
        let groups = || groups.lines().map(|l| l.split(':').collect::<Vec<_>>());
        if let Some(group) = group {
            let known = groups().find(|l| l.len() >= 3 && l[0] == group);
            let gid = group.parse().ok();
            let gid = gid
                .or(known.and_then(|l| l[2].parse().ok()))
                .ok_or_else(|| {
                    Trouble::Start(format!("the image has no group {}", short(group)))
                })?;
            return Ok(Self {
                uid,
                gid,
                groups: Vec::new(),
                home,
            });
        }
        let is_in = |l: &Vec<&str>| {
            l.len() >= 4 && !name.is_empty() && l[3].split(',').any(|n| n.trim() == name)
        };
        let more = groups().filter(is_in).filter_map(|l| l[2].parse().ok());
        Ok(Self {
            uid,
            gid: own_group,
            groups: more.filter(|g| *g != own_group).collect(),
            home: if home.is_empty() { "/".into() } else { home },
        })
    }
}

fn short(word: &str) -> String {
    word.chars().take(40).collect()
}

/// A small text of the image; empty if there is none.
fn table(root: &Path, path: &str) -> String {
    let mut text = Vec::new();
    if let Ok(file) = open_in(root, path, OFlags::empty()) {
        if file.metadata().is_ok_and(|m| m.is_file()) {
            let _ = file.take(1 << 20).read_to_end(&mut text);
        }
    }
    String::from_utf8_lossy(&text).into_owned()
}

#[cfg(test)]
mod tests {
    use super::*;

    fn order(more: serde_json::Value) -> Order {
        let mut order = serde_json::json!({
            "run_id": "a".repeat(32), "program_id": "p", "copy": 1, "image": "i", "processor": "amd64",
            "cpus": 1, "memory_mib": 512, "card_memory_mib": 0, "ends_after_secs": 0, "port": 8080,
        });
        for (k, v) in more.as_object().unwrap() {
            order[k] = v.clone();
        }
        serde_json::from_value(order).unwrap()
    }

    fn config(words: serde_json::Value) -> Config {
        let text = serde_json::json!({"architecture": "amd64", "config": words});
        Config::read(text.to_string().as_bytes()).unwrap()
    }

    #[test]
    fn only_a_name_with_a_digest_comes_on_a_command_line() {
        let hex = "0123456789abcdef".repeat(4);
        let good = format!("registry.example:5000/a/b_c@sha256:{hex}");
        assert_eq!(digest(&good).unwrap(), format!("sha256:{hex}"));
        for bad in [
            "docker.io/library/busybox:1".to_string(),
            format!("--user=x@sha256:{hex}"),
            format!("a b@sha256:{hex}"),
            format!("@sha256:{hex}"),
            format!("a@sha256:{}", &hex[1..]),
            format!("a@sha256:{hex}@sha256:{hex}"),
        ] {
            assert!(matches!(digest(&bad), Err(Trouble::Image(_))), "{bad}");
        }
    }

    #[test]
    fn the_image_for_this_processor_is_taken() {
        let index = br#"{"manifests":[
            {"digest":"sha256:w","platform":{"os":"windows","architecture":"amd64"}},
            {"digest":"sha256:x"},
            {"digest":"sha256:a","platform":{"os":"linux","architecture":"arm64","variant":"v8"}},
            {"digest":"sha256:b","platform":{"os":"linux","architecture":"amd64"}}]}"#;
        for (processor, want) in [
            (Processor::Amd64, "sha256:b"),
            (Processor::Arm64, "sha256:a"),
        ] {
            let next = Manifest::read(index).unwrap().next(processor).unwrap();
            assert_eq!(next, Next::Manifest(want.into()));
        }
        let one = br#"{"config":{"digest":"sha256:c"},"layers":[]}"#;
        let next = Manifest::read(one).unwrap().next(Processor::Amd64).unwrap();
        assert_eq!(next, Next::Config("sha256:c".into()));
        let none = Manifest::read(b"{}").unwrap().next(Processor::Amd64);
        assert!(matches!(none, Err(Trouble::Image(_))));
        let other = config(serde_json::json!({})).fits(Processor::Arm64);
        assert!(matches!(other, Err(Trouble::Image(_))));
    }

    #[test]
    fn arguments_and_settings_go_over_those_of_the_image() {
        let root = tempfile::tempdir().unwrap();
        let config = config(serde_json::json!({
            "Entrypoint": ["/serve"], "Cmd": ["--slow"], "WorkingDir": "/app",
            "Env": ["LANG=C", "MODE=image", "LD_LIBRARY_PATH=/its"], "StopSignal": "SIGQUIT",
        }));
        assert_eq!(config.stop_signal(), "SIGQUIT");
        let of_the_image = config.process(&order(serde_json::json!({})), root.path(), &[]);
        assert_eq!(of_the_image.ok().unwrap().args, ["/serve", "--slow"]);
        let order = order(serde_json::json!({
            "arguments": ["--fast"], "settings": {"MODE": "mine", "KEY": "a=b"},
        }));
        let card = [("LD_LIBRARY_PATH", "/card".to_string())];
        let process = config.process(&order, root.path(), &card).ok().unwrap();
        assert_eq!(process.args, ["/serve", "--fast"]);
        assert_eq!(process.cwd, "/app");
        let path = format!("PATH={PATH}");
        let want = [
            "HOME=/",
            "KEY=a=b",
            "LANG=C",
            "LD_LIBRARY_PATH=/card:/its",
            "MODE=mine",
        ];
        assert_eq!(process.env[..5], want);
        assert_eq!(process.env[5], path);
        assert_eq!((process.uid, process.gid), (0, 0));
    }

    #[test]
    fn an_image_without_a_command_does_not_start() {
        let root = tempfile::tempdir().unwrap();
        let none = config(serde_json::json!({"Env": null})).process(
            &order(serde_json::json!({})),
            root.path(),
            &[],
        );
        assert!(matches!(none, Err(Trouble::Start(_))));
    }

    #[test]
    fn a_user_is_the_one_of_the_image() {
        let root = tempfile::tempdir().unwrap();
        let etc = root.path().join("etc");
        std::fs::create_dir(&etc).unwrap();
        std::fs::write(
            etc.join("passwd"),
            "root:x:0:0:root:/root:/bin/sh\nweb:x:101:102:w:/srv:/bin/sh\n",
        )
        .unwrap();
        std::fs::write(
            etc.join("group"),
            "web:x:102:\nlogs:x:7:other,web\nroot:x:0:\n",
        )
        .unwrap();
        for (said, uid, gid, groups, home) in [
            ("", 0, 0, vec![], "/root"),
            ("web", 101, 102, vec![7], "/srv"),
            ("101", 101, 102, vec![7], "/srv"),
            ("web:logs", 101, 7, vec![], "/srv"),
            ("5000:6", 5000, 6, vec![], "/"),
            ("5000", 5000, 0, vec![], "/"),
        ] {
            let user = User::find(said, root.path()).ok().unwrap();
            assert_eq!((user.uid, user.gid), (uid, gid), "{said}");
            assert_eq!((user.groups, user.home.as_str()), (groups, home), "{said}");
        }
        for nobody in ["ghost", "web:ghosts"] {
            let user = User::find(nobody, root.path());
            assert!(matches!(user, Err(Trouble::Start(_))), "{nobody}");
        }
    }

    #[test]
    fn a_link_in_an_image_does_not_lead_out_of_it() {
        let root = tempfile::tempdir().unwrap();
        let etc = root.path().join("etc");
        std::fs::create_dir(&etc).unwrap();
        std::os::unix::fs::symlink("/etc/passwd", etc.join("group")).unwrap();
        std::os::unix::fs::symlink("../../../../../../etc/passwd", etc.join("passwd")).unwrap();
        // Each leads to a file of the image, and that is the link itself.
        assert_eq!(table(root.path(), "etc/passwd"), "");
        assert_eq!(table(root.path(), "etc/group"), "");
        assert!(is_empty_in(root.path(), "tmp"));
        assert!(!is_empty_in(root.path(), "etc"));
    }
}
