//! NVIDIA's graphics cards: which ones are here, whether a program may have one, and that nothing of the
//! program is left on it.
//!
//! gVisor passes only those calls on to the driver that it knows, and it knows them for exact versions of
//! the driver. So a card is used only with one of these. The files of the driver are copied and mounted; no
//! tool of NVIDIA runs with the customer's image.

use std::fs;
use std::io;
use std::os::unix::fs::{MetadataExt, PermissionsExt};
use std::path::{Path, PathBuf};
use std::time::Duration;

use serde::{Deserialize, Serialize};

use super::command::{ask, command, must};
use super::Settings;

/// `nvidia-smi` wakes a card that sleeps, and that takes some seconds.
const LOOK: Duration = Duration::from_secs(30);
/// A card with more in use than this has somebody else on it: a game, or a model of the owner.
const OF_THE_SCREEN_MIB: u32 = 1536;
/// Where a program finds the files of the driver.
pub(super) const LIBRARIES: &str = "/usr/local/nvidia/lib";
/// What a program needs to count on a card. Nothing for pictures or a screen.
const FILES: [&str; 11] = [
    "libcuda.so",
    "libcudadebugger.so",
    "libnvidia-allocator.so",
    "libnvidia-cfg.so",
    "libnvidia-compiler.so",
    "libnvidia-gpucomp.so",
    "libnvidia-ml.so",
    "libnvidia-nvvm.so",
    "libnvidia-opencl.so",
    "libnvidia-pkcs11",
    "libnvidia-ptxjitcompiler.so",
];

/// A graphics card of this computer.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Card {
    /// As its maker calls it.
    pub name: String,
    /// All of its memory, in MiB.
    pub memory_mib: u32,
    /// The version of its driver; empty if there is none.
    pub driver: String,
    /// One sentence for the owner why no program gets it; empty if one can.
    #[serde(default)]
    pub cannot: String,
    /// For NVIDIA's tool.
    #[serde(default)]
    pub(super) uuid: String,
    /// `/dev/nvidia<minor>`.
    #[serde(default)]
    pub(super) minor: u32,
    /// What nobody uses, in MiB.
    #[serde(default)]
    pub(super) free_mib: u32,
}

impl Card {
    /// The memory that a program would have now; 0 if somebody else uses the card.
    pub(super) fn offers(&self) -> u32 {
        let used = self.memory_mib.saturating_sub(self.free_mib);
        if self.cannot.is_empty() && used <= OF_THE_SCREEN_MIB {
            self.free_mib
        } else {
            0
        }
    }
}

/// The cards from the family RTX 20 and GTX 16 on. An older one has no calls in gVisor's list, and one that
/// nobody has heard of has to be tried first.
fn is_known(name: &str) -> bool {
    let name = name
        .trim_start_matches("NVIDIA ")
        .trim_start_matches("Tesla ");
    if name.contains("RTX") || name.contains("GTX 16") {
        return true;
    }
    let model = name.split([' ', '-']).next().unwrap_or_default();
    [
        "T4", "T4G", "T400", "T500", "T550", "T600", "T1000", "T1200", "A2", "A10", "A10G", "A16",
        "A30", "A40", "A100", "L4", "L20", "L40", "L40S", "H100", "H200",
    ]
    .contains(&model)
}

fn version(text: &str) -> Vec<u32> {
    text.split('.').map(|n| n.parse().unwrap_or(0)).collect()
}

/// What the owner has to do with his driver, if anything.
fn about_the_driver(driver: &str, known: &[String]) -> String {
    if known.iter().any(|k| k == driver) {
        return String::new();
    }
    let now = version(driver);
    let mut all: Vec<_> = known.iter().map(|k| (version(k), k)).collect();
    all.sort();
    // The newest one of the first family that has a newer one: the smallest step.
    let next = all.iter().find(|(v, _)| *v > now).map(|(v, _)| v[0]);
    let better = next.and_then(|family| all.iter().rfind(|(v, _)| v[0] == family));
    match (better, all.last()) {
        (Some((_, better)), _) => format!(
            "The graphics card cannot be used with its driver {driver}. Please update the driver to {better}."
        ),
        (None, Some((_, newest))) => format!(
            "The driver {driver} of the graphics card is newer than ioGrid knows. Programs get the card with \
             the driver {newest}, or after an update of ioGrid."
        ),
        (None, None) => "ioGrid cannot say which drivers of the graphics card it knows.".into(),
    }
}

/// The versions in the answer of `runsc nvproxy list-supported-drivers`.
fn versions(text: &str) -> Vec<String> {
    let is_one = |w: &&str| {
        w.contains('.')
            && w.split('.')
                .all(|n| !n.is_empty() && n.bytes().all(|b| b.is_ascii_digit()))
    };
    text.split_whitespace()
        .filter(is_one)
        .map(Into::into)
        .collect()
}

/// All NVIDIA cards of this computer. An error is something that ioGrid cannot find out.
pub(super) async fn all(settings: &Settings) -> Result<Vec<Card>, String> {
    let fields = "--query-gpu=uuid,pci.bus_id,name,memory.total,memory.free,driver_version";
    let mut ask_it = command(&settings.nvidia_smi);
    let answer = ask(ask_it.args([fields, "--format=csv,noheader,nounits"]), LOOK).await;
    let answer = match answer {
        Ok(answer) if answer.code == 0 => answer,
        _ => return Ok(without_a_driver(&settings.sys)),
    };
    let mut list = command(&settings.runsc);
    let list = must(list.args(["nvproxy", "list-supported-drivers"]), LOOK).await?;
    let known = versions(&list.text());
    Ok(answer
        .text()
        .lines()
        .filter_map(|line| read(line, &settings.proc))
        .map(|mut card| {
            card.cannot = if is_known(&card.name) {
                about_the_driver(&card.driver, &known)
            } else {
                format!(
                    "ioGrid does not use the graphics card {} for programs. It knows those from the families RTX \
                     20 and GTX 16 on.",
                    card.name
                )
            };
            card
        })
        .collect())
}

fn read(line: &str, proc: &Path) -> Option<Card> {
    let part: Vec<&str> = line.split(',').map(str::trim).collect();
    let [uuid, bus, name, total, free, driver] = part[..] else {
        return None;
    };
    Some(Card {
        name: name.into(),
        memory_mib: total.parse().ok()?,
        driver: driver.into(),
        cannot: String::new(),
        uuid: uuid.into(),
        minor: minor(proc, bus)?,
        free_mib: free.parse().ok()?,
    })
}

/// The number in the name of the card's device. The order of NVIDIA's tool is not that of the devices.
fn minor(proc: &Path, bus: &str) -> Option<u32> {
    // The tool says 00000000:01:00.0, the folder is 0000:01:00.0.
    let bus = bus.to_ascii_lowercase();
    let bus = bus.get(bus.len().checked_sub(12)?..)?;
    let text = fs::read_to_string(
        proc.join("driver/nvidia/gpus")
            .join(bus)
            .join("information"),
    )
    .ok()?;
    let line = text.lines().find_map(|l| l.strip_prefix("Device Minor:"))?;
    line.trim().parse().ok()
}

/// A card that the system sees and no driver of NVIDIA works for.
fn without_a_driver(sys: &Path) -> Vec<Card> {
    let word =
        |folder: &Path, name: &str| fs::read_to_string(folder.join(name)).unwrap_or_default();
    let devices = fs::read_dir(sys.join("bus/pci/devices"));
    let devices = devices.into_iter().flatten().flatten().map(|d| d.path());
    let is_a_card =
        |d: &PathBuf| word(d, "vendor").trim() == "0x10de" && word(d, "class").starts_with("0x03");
    devices
        .filter(is_a_card)
        .map(|_| Card {
            name: "NVIDIA".into(),
            memory_mib: 0,
            driver: String::new(),
            cannot: "The graphics card has no working driver from NVIDIA. Please install it, then restart the \
                     computer."
                .into(),
            uuid: String::new(),
            minor: 0,
            free_mib: 0,
        })
        .collect()
}

/// A device for a program.
#[derive(Debug, Clone, PartialEq, Eq)]
pub(super) struct Device {
    pub(super) path: String,
    pub(super) major: u32,
    pub(super) minor: u32,
}

/// The devices of one card, and of no other one.
pub(super) async fn devices(settings: &Settings, card: &Card) -> Result<Vec<Device>, String> {
    let uvm = settings.dev.join("nvidia-uvm");
    if !uvm.exists() {
        // The system makes this one only when somebody asks for it.
        let _ = ask(
            command(&settings.nvidia_modprobe).args(["-u", "-c=0"]),
            LOOK,
        )
        .await;
    }
    let names = [
        "nvidiactl".into(),
        "nvidia-uvm".into(),
        format!("nvidia{}", card.minor),
    ];
    let device = |name: String| {
        let at = settings.dev.join(&name);
        let about = fs::metadata(&at).map_err(|e| format!("{}: {e}", at.display()))?;
        Ok(Device {
            path: format!("/dev/{name}"),
            major: rustix::fs::major(about.rdev()),
            minor: rustix::fs::minor(about.rdev()),
        })
    };
    names.into_iter().map(device).collect()
}

/// The folder with the files of this driver, made once for each version.
pub(super) async fn libraries(settings: &Settings, driver: &str) -> Result<PathBuf, String> {
    let folder = settings.disk.join("driver").join(driver);
    if folder.is_dir() {
        return Ok(folder);
    }
    let list = must(command(&settings.ldconfig).arg("-p"), LOOK)
        .await?
        .text();
    let files = of_the_driver(&list);
    if !files.iter().any(|(name, _)| name == "libcuda.so.1") {
        return Err("libcuda.so.1 is missing in the driver of the graphics card".into());
    }
    let to = folder.clone();
    tokio::task::spawn_blocking(move || copy(&files, &to))
        .await
        .map_err(|e| e.to_string())?
        .map_err(|e| format!("the files of the driver: {e}"))?;
    Ok(folder)
}

/// Name and place of its files, from the list of the system.
fn of_the_driver(list: &str) -> Vec<(String, PathBuf)> {
    let kind = if cfg!(target_arch = "aarch64") {
        "AArch64"
    } else {
        "x86-64"
    };
    let mut files: Vec<(String, PathBuf)> = Vec::new();
    for line in list.lines() {
        let Some((name, at)) = line.trim().split_once(" => ") else {
            continue;
        };
        let Some((name, of)) = name.split_once(' ') else {
            continue;
        };
        let wanted = FILES.iter().any(|f| name.starts_with(f)) && of.contains(kind);
        // The first one is the one that the system itself would take.
        if wanted && !name.contains('/') && !files.iter().any(|(n, _)| n == name) {
            files.push((name.into(), at.trim().into()));
        }
    }
    files
}

fn copy(files: &[(String, PathBuf)], to: &Path) -> io::Result<()> {
    let half = to.with_extension("half");
    if half.exists() {
        fs::remove_dir_all(&half)?;
    }
    // Of another version, which nobody needs any more once the driver is a new one.
    if let Some(old) = to.parent().filter(|p| p.is_dir()) {
        for old in fs::read_dir(old)? {
            fs::remove_dir_all(old?.path())?;
        }
    }
    fs::create_dir_all(&half)?;
    for (name, at) in files {
        fs::copy(at, half.join(name))?;
        fs::set_permissions(half.join(name), fs::Permissions::from_mode(0o755))?;
    }
    fs::rename(half, to)
}

/// Whether nobody counts on this card any more. Its memory belongs to processes, and goes with them; the
/// driver empties it before another one gets it.
pub(super) async fn is_empty(settings: &Settings, card: &Card) -> Result<bool, String> {
    let ask_it = ["--query-compute-apps=gpu_uuid,pid", "--format=csv,noheader"];
    let answer = must(command(&settings.nvidia_smi).args(ask_it), LOOK).await?;
    Ok(!answer
        .text()
        .lines()
        .any(|l| l.trim().starts_with(&card.uuid)))
}

/// Starts the card anew. The driver refuses that while a screen hangs on it.
pub(super) async fn reset(settings: &Settings, card: &Card) -> Result<(), String> {
    let mut it = command(&settings.nvidia_smi);
    must(it.args(["--gpu-reset", "-i", &card.uuid]), LOOK)
        .await
        .map(drop)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn an_owner_reads_what_to_do_with_his_driver() {
        let known: Vec<String> = versions(
            "NVIDIA drivers:\n535.129.03\n535.309.01\n550.90.12\n570.124.06\n570.211.01\n580.95.05\n",
        );
        assert_eq!(known.len(), 6);
        assert_eq!(about_the_driver("550.90.12", &known), "");
        for (driver, says) in [
            ("535.100.01", "to 535.309.01"),
            ("550.120.00", "to 570.211.01"),
            ("390.10", "to 535.309.01"),
            ("999.1.1", "newer than ioGrid knows"),
        ] {
            let words = about_the_driver(driver, &known);
            assert!(words.contains(says), "{driver}: {words}");
        }
        assert!(!about_the_driver("550.1", &[]).is_empty());
    }

    #[test]
    fn cards_from_rtx_20_and_gtx_16_on_are_known() {
        for name in [
            "NVIDIA GeForce RTX 3060",
            "NVIDIA GeForce GTX 1650",
            "Tesla T4",
            "NVIDIA A100-SXM4-40GB",
            "NVIDIA RTX A2000 12GB",
            "NVIDIA L4",
        ] {
            assert!(is_known(name), "{name}");
        }
        for name in [
            "NVIDIA GeForce GTX 1080 Ti",
            "Tesla P100-PCIE-16GB",
            "Quadro K620",
            "NVIDIA",
        ] {
            assert!(!is_known(name), "{name}");
        }
    }

    #[test]
    fn a_card_that_the_owner_uses_is_not_offered() {
        let mut card = Card {
            name: "NVIDIA GeForce RTX 3060".into(),
            memory_mib: 12288,
            driver: "550.90.12".into(),
            cannot: String::new(),
            uuid: "GPU-1".into(),
            minor: 0,
            free_mib: 11900,
        };
        assert_eq!(card.offers(), 11900);
        card.free_mib = 6000;
        assert_eq!(card.offers(), 0);
        card.free_mib = 12282;
        card.cannot = "Please update the driver.".into();
        assert_eq!(card.offers(), 0);
    }

    #[test]
    fn a_card_without_a_driver_is_told_about() {
        let sys = tempfile::tempdir().unwrap();
        for (name, vendor, class) in [
            ("0000:00:02.0", "0x8086", "0x030000"),
            ("0000:01:00.0", "0x10de", "0x030000"),
            ("0000:01:00.1", "0x10de", "0x040300"),
        ] {
            let device = sys.path().join("bus/pci/devices").join(name);
            fs::create_dir_all(&device).unwrap();
            fs::write(device.join("vendor"), format!("{vendor}\n")).unwrap();
            fs::write(device.join("class"), format!("{class}\n")).unwrap();
        }
        let cards = without_a_driver(sys.path());
        assert_eq!(cards.len(), 1);
        assert!(cards[0].cannot.contains("driver"), "{cards:?}");
        assert!(without_a_driver(Path::new("/nowhere")).is_empty());
    }

    #[test]
    fn only_the_files_for_counting_are_taken() {
        let kind = if cfg!(target_arch = "aarch64") {
            "AArch64"
        } else {
            "x86-64"
        };
        let list = format!(
            "9 libs found in cache `/etc/ld.so.cache'\n\
             \tlibnvidia-ml.so.1 (libc6,{kind}) => /lib/a/libnvidia-ml.so.1\n\
             \tlibcuda.so.1 (libc6,{kind}) => /lib/a/libcuda.so.1\n\
             \tlibcuda.so.1 (libc6) => /lib32/libcuda.so.1\n\
             \tlibcuda.so (libc6,{kind}) => /lib/a/libcuda.so\n\
             \tlibnvidia-glcore.so.550.90.12 (libc6,{kind}) => /lib/a/libnvidia-glcore.so.550.90.12\n\
             \tlibc.so.6 (libc6,{kind}) => /lib/a/libc.so.6\n"
        );
        let names: Vec<_> = of_the_driver(&list)
            .into_iter()
            .map(|(name, _)| name)
            .collect();
        assert_eq!(names, ["libnvidia-ml.so.1", "libcuda.so.1", "libcuda.so"]);
    }

    #[test]
    fn the_files_of_the_last_driver_go() {
        let disk = tempfile::tempdir().unwrap();
        let from = disk.path().join("libcuda.so.1");
        fs::write(&from, "one").unwrap();
        let files = [("libcuda.so.1".to_string(), from)];
        let all = disk.path().join("driver");
        copy(&files, &all.join("550.1")).unwrap();
        copy(&files, &all.join("570.1")).unwrap();
        let there: Vec<_> = fs::read_dir(&all)
            .unwrap()
            .map(|e| e.unwrap().file_name())
            .collect();
        assert_eq!(there, ["570.1"]);
        assert_eq!(
            fs::read_to_string(all.join("570.1/libcuda.so.1")).unwrap(),
            "one"
        );
    }
}
