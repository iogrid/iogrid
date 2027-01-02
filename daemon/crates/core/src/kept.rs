//! What stays on a Mac when its person takes iogridd away and wants to keep something: downloads of many gigabytes,
//! and the settings with the key of this Mac in his account (docs/adr/0036). Nothing is moved. It stays where it lies
//! in the state folder, and a note beside it says what it is, so that a new iogridd downloads nothing twice.
//!
//! After that every part is off, and what is off gives its space back. So a download that stands in the note is
//! spared until its part is on again; from then on it is one like all others.

use std::path::{Path, PathBuf};

use iogrid_line::own_devices;
use iogrid_platform_mac::service::Stays;
use iogrid_transport::identity::write_private;
use iogrid_workload_ios::{Platform, RunnerChoice};
use serde::{Deserialize, Serialize};

use crate::DaemonConfig;

/// In the state folder. The removal lays a copy where everybody can read it, for the application without iogridd.
pub const NOTE: &str = "kept.json";

/// What a person can keep.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum What {
    /// The images for iPhone builds, and one that is begun.
    Iphone,
    /// The same for Android.
    Android,
    /// Our own models and what runs them.
    Models,
    /// The identity of this Mac in the account, and what he has chosen.
    Settings,
}

/// One of them, as it lies here.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Kept {
    /// [`What::id`].
    pub id: String,
    /// For people.
    pub name: String,
    /// What it takes of the disk.
    pub bytes: u64,
    /// Nothing of it is missing. Otherwise a download goes on from here.
    pub whole: bool,
    /// Its files and folders, from the state folder on.
    pub places: Vec<PathBuf>,
}

/// What stands in [`NOTE`].
#[derive(Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct Note {
    /// Each of them.
    pub kept: Vec<Kept>,
}

const MODELS: [&str; 2] = ["ai", "ai-marks"];
const SETTINGS: [&str; 8] = [
    "config.toml",
    "cert.pem",
    "key.pem",
    "bearer.txt",
    "wg.key",
    "signing.key",
    "provider_id",
    "paused",
];
/// That a virtual machine with macOS has started here once. Too little to ask anybody about.
const HAS_STARTED: &str = "ios-image/macos-has-started";

/// A word that this version does not know ends a removal before anything is gone.
impl std::str::FromStr for What {
    type Err = String;

    fn from_str(id: &str) -> Result<Self, String> {
        Self::of(id).ok_or_else(|| {
            let all = Self::ALL.map(Self::id).join(", ");
            format!("iogridd can keep {all}")
        })
    }
}

impl What {
    /// In the order of the window.
    pub const ALL: [Self; 4] = [Self::Iphone, Self::Android, Self::Models, Self::Settings];

    /// Its word in the contract.
    #[must_use]
    pub const fn id(self) -> &'static str {
        match self {
            Self::Iphone => "iphone",
            Self::Android => "android",
            Self::Models => "models",
            Self::Settings => "settings",
        }
    }

    /// The one with this word.
    #[must_use]
    pub fn of(id: &str) -> Option<Self> {
        Self::ALL.into_iter().find(|what| what.id() == id)
    }

    const fn name(self) -> &'static str {
        match self {
            Self::Iphone => "Downloads for iPhone apps",
            Self::Android => "Downloads for Android apps",
            Self::Models => "AI models",
            Self::Settings => "Settings",
        }
    }

    const fn platform(self) -> Option<Platform> {
        match self {
            Self::Iphone => Some(Platform::Ios),
            Self::Android => Some(Platform::Android),
            Self::Models | Self::Settings => None,
        }
    }

    fn is_on(self, config: &DaemonConfig) -> bool {
        match self {
            Self::Iphone => config.ios_runner != RunnerChoice::Off,
            Self::Android => config.android_builds,
            Self::Models => config.programs && config.ai_models,
            Self::Settings => false,
        }
    }

    /// Whether nothing of it has to be downloaded before it can begin.
    pub(crate) fn is_whole(self, state: &Path) -> bool {
        match self.platform() {
            Some(platform) => iogrid_workload_ios::has_image(&builds(state), platform),
            // A file gets its name there when its sum is right.
            None if self == Self::Models => std::fs::read_dir(state.join("ai/models"))
                .is_ok_and(|mut files| files.next().is_some()),
            None => true,
        }
    }

    /// What of it is in this state folder. Root asks this too, so it believes nothing that stands in the settings.
    fn look(self, state: &Path) -> Option<Kept> {
        let of = |names: &[&str]| names.iter().map(|name| state.join(name)).collect();
        let mut places: Vec<PathBuf> = match self.platform() {
            Some(platform) => iogrid_workload_ios::downloads(&builds(state), platform),
            None if self == Self::Models => of(&MODELS),
            // Without a key in an account they are those of any new Mac.
            None if state.join("cert.pem").exists() => of(&SETTINGS),
            None => Vec::new(),
        };
        let here = |place: &PathBuf| place.symlink_metadata().is_ok();
        places.retain(here);
        if places.is_empty() {
            return None;
        }
        places.extend(
            self.platform()
                .map(|_| state.join(HAS_STARTED))
                .filter(here),
        );
        let bytes = places
            .iter()
            .map(|place| iogrid_workload_ios::space_of(place));
        Some(Kept {
            id: self.id().into(),
            name: self.name().into(),
            bytes: bytes.sum(),
            whole: self.is_whole(state),
            places: (places
                .iter()
                .filter_map(|place| place.strip_prefix(state).ok()))
            .map(Path::to_path_buf)
            .collect(),
        })
    }
}

fn builds(state: &Path) -> iogrid_workload_ios::Settings {
    let usual = DaemonConfig {
        state_dir: state.into(),
        ..DaemonConfig::default()
    };
    usual.ios_settings()
}

impl Note {
    /// What of these is here now.
    #[must_use]
    pub fn about(state: &Path, whats: &[What]) -> Self {
        let here = |what: &What| what.look(state);
        Self {
            kept: whats.iter().filter_map(here).collect(),
        }
    }

    /// The one of this state folder, empty when there is none.
    fn read(state: &Path) -> anyhow::Result<Self> {
        match std::fs::read(state.join(NOTE)) {
            Ok(text) => Ok(serde_json::from_slice(&text)?),
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(Self::default()),
            Err(e) => Err(e.into()),
        }
    }

    fn has(&self, what: What) -> bool {
        self.kept.iter().any(|kept| kept.id == what.id())
    }

    /// As it stands in the file.
    fn text(&self) -> anyhow::Result<String> {
        Ok(serde_json::to_string(self)? + "\n")
    }

    /// Everything that stays, from the state folder on.
    fn places(&self) -> Vec<PathBuf> {
        let places = self.kept.iter().flat_map(|kept| kept.places.clone());
        places.chain([NOTE.into()]).collect()
    }

    fn write(&self, state: &Path) -> anyhow::Result<()> {
        if self.kept.is_empty() {
            return Ok(std::fs::remove_file(state.join(NOTE))?);
        }
        Ok(write_private(&state.join(NOTE), self.text()?.as_bytes())?)
    }
}

/// What the removal leaves of this state folder when he keeps these. `None`: nothing of them is here.
pub fn stays(state: &Path, keep: &[What]) -> Result<Option<Stays>, String> {
    let note = Note::about(state, keep);
    if note.kept.is_empty() {
        return Ok(None);
    }
    Ok(Some(Stays {
        places: note.places(),
        note: note.text().map_err(|e| format!("{e:#}"))?,
    }))
}

/// Whether nobody may delete this although it is off. A note that nobody can read spares everything.
pub(crate) fn spares(state: &Path, what: What) -> bool {
    Note::read(state).map_or(true, |note| note.has(what))
}

/// After a new installation, before anything else looks at the settings. Those that were kept bring the account back
/// and no yes: he has taken all of it off this Mac, so each part waits until he switches it on again. Without a note that
/// can be read it is the same, and a new one names what is here.
pub fn settle(config: &mut DaemonConfig) {
    if let Err(e) = try_to_settle(config) {
        tracing::warn!("what was kept stays as it is until the next start: {e:#}");
    }
}

fn try_to_settle(config: &mut DaemonConfig) -> anyhow::Result<()> {
    let state = config.state_dir.clone();
    let (mut note, unread) = match Note::read(&state) {
        Ok(note) => (note, None),
        Err(e) => {
            let downloads = [What::Iphone, What::Android, What::Models];
            (Note::about(&state, &downloads), Some(e))
        }
    };
    if let Some(e) = &unread {
        tracing::warn!("nobody can read what was kept, so every part is off: {e:#}");
    }
    let before = note.kept.len();
    if unread.is_some() || note.has(What::Settings) {
        config.switch_programs(false);
        config.ios_runner = RunnerChoice::Off;
        config.android_builds = false;
        config.share_connection = false;
        // First this, else a stop here would leave them on.
        config.save()?;
        own_devices::choose(&state, false)?;
        crate::sharing::no(&state)?;
        note.kept.retain(|kept| kept.id != What::Settings.id());
    }
    let is_on = |id: &str| What::of(id).is_some_and(|what| what.is_on(config));
    note.kept.retain(|kept| !is_on(&kept.id));
    if unread.is_some() || note.kept.len() < before {
        note.write(&state)?;
    }
    Ok(())
}

#[cfg(all(test, target_os = "linux"))]
mod tests {
    use super::*;

    fn put(state: &Path, name: &str, text: &str) {
        let path = state.join(name);
        std::fs::create_dir_all(path.parent().unwrap()).unwrap();
        std::fs::write(path, text).unwrap();
    }

    /// A Mac that has downloaded everything, and has one image that nobody knows.
    fn full() -> tempfile::TempDir {
        let dir = tempfile::tempdir().unwrap();
        for (name, text) in [
            (
                "tart/vms/iogridd-image-26.6-a/iogrid.json",
                r#"{"xcode":"26.6","build":"17G1"}"#,
            ),
            ("tart/vms/iogridd-image-26.6-a/disk.img", "forty gigabytes"),
            (
                "tart/vms/iogridd-image-android-b/iogrid.json",
                r#"{"xcode":"android","platform":"android"}"#,
            ),
            ("tart/vms/iogridd-image-nobody/disk.img", ""),
            ("tart/vms/iogridd-making/disk.img", "half"),
            ("tart-incoming/tmp/half", "50"),
            ("ios-image/macos-has-started", ""),
            ("ios-image/report.json", ""),
            ("ai/models/one.gguf", "a model"),
            ("ai/fetch/two", "half of one"),
            ("ai-marks/zonos3-mini", ""),
            ("cert.pem", "a certificate"),
            ("key.pem", "a key"),
            ("share-internet-yes", "router"),
            ("own-devices", "yes\n"),
        ] {
            put(dir.path(), name, text);
        }
        let config = DaemonConfig {
            state_dir: dir.path().into(),
            programs: true,
            programs_of_others: true,
            ios_runner: RunnerChoice::Tart,
            android_builds: true,
            share_connection: true,
            account: "somebody@example.com".into(),
            ..DaemonConfig::default()
        };
        config.save().unwrap();
        dir
    }

    fn places(kept: &Kept) -> Vec<&str> {
        kept.places.iter().map(|p| p.to_str().unwrap()).collect()
    }

    #[test]
    fn it_finds_all_that_can_be_kept_and_nothing_else() {
        let dir = full();
        let all = Note::about(dir.path(), &What::ALL).kept;
        let ids: Vec<_> = all.iter().map(|kept| kept.id.as_str()).collect();
        assert_eq!(ids, ["iphone", "android", "models", "settings"]);
        assert_eq!(
            places(&all[0]),
            [
                "tart/vms/iogridd-image-26.6-a",
                "tart/vms/iogridd-making",
                "tart-incoming",
                "ios-image/macos-has-started"
            ]
        );
        assert_eq!(
            places(&all[1]),
            [
                "tart/vms/iogridd-image-android-b",
                "ios-image/macos-has-started"
            ]
        );
        assert_eq!(places(&all[2]), ["ai", "ai-marks"]);
        assert_eq!(places(&all[3]), ["config.toml", "cert.pem", "key.pem"]);
        assert!(all[2].whole && all[3].whole && all[2].bytes > 0);
        // A disk without what Tart needs beside it is no image yet.
        assert!(!all[0].whole);

        let note = Note::about(dir.path(), &[What::Models]);
        assert_eq!(note.places(), ["ai", "ai-marks", NOTE].map(PathBuf::from));
        let empty = tempfile::tempdir().unwrap();
        assert_eq!(Note::about(empty.path(), &What::ALL), Note::default());
        // A Mac in no account has nothing to keep of its settings.
        put(empty.path(), "config.toml", "");
        assert_eq!(Note::about(empty.path(), &What::ALL), Note::default());
    }

    #[test]
    fn with_kept_settings_everything_is_off_and_nothing_is_lost() {
        let dir = full();
        let state = dir.path();
        Note::about(state, &What::ALL).write(state).unwrap();
        let mut config = DaemonConfig::read(state).unwrap();
        settle(&mut config);
        assert!(!own_devices::chosen(state));
        assert!(!state.join("share-internet-yes").exists());
        for config in [&config, &DaemonConfig::read(state).unwrap()] {
            assert!(!config.programs && !config.programs_of_others && !config.android_builds);
            assert!(!config.share_connection && config.ios_runner == RunnerChoice::Off);
            assert_eq!(config.account, "somebody@example.com");
        }
        let spared = || What::ALL.map(|what| spares(state, what));
        assert_eq!(spared(), [true, true, true, false]);
        crate::run_ai::away(state);
        assert!(state.join("ai/models/one.gguf").exists());

        // What he switches on again is from then on as it always was, and only that.
        config.programs = true;
        config.save().unwrap();
        settle(&mut config);
        assert!(config.programs, "the settings come back once");
        assert_eq!(spared(), [true, true, false, false]);
        crate::run_ai::away(state);
        assert!(!state.join("ai").exists());
        config.ios_runner = RunnerChoice::Tart;
        config.android_builds = true;
        settle(&mut config);
        assert!(!state.join(NOTE).exists());
        settle(&mut config);
        assert_eq!(spared(), [false; 4]);
    }

    #[test]
    fn a_note_that_nobody_can_read_spares_the_downloads_and_switches_nothing_on() {
        let dir = full();
        let state = dir.path();
        put(state, NOTE, "{\"kept\":[{");
        assert!(What::ALL.iter().all(|what| spares(state, *what)));
        let mut config = DaemonConfig::read(state).unwrap();
        assert!(config.programs && config.android_builds, "as it was before");
        settle(&mut config);
        assert!(!own_devices::chosen(state));
        assert!(!state.join("share-internet-yes").exists());
        for config in [&config, &DaemonConfig::read(state).unwrap()] {
            assert!(!config.programs && !config.programs_of_others && !config.android_builds);
            assert!(!config.share_connection && config.ios_runner == RunnerChoice::Off);
        }
        let spared = || What::ALL.map(|what| spares(state, what));
        assert_eq!(spared(), [true, true, true, false]);
        crate::run_ai::away(state);
        assert!(state.join("ai/models/one.gguf").exists());
        // Only once: what he switches on from then on stays on.
        config.programs = true;
        config.save().unwrap();
        settle(&mut config);
        assert!(config.programs);
        assert_eq!(spared(), [true, true, false, false]);
    }
}
