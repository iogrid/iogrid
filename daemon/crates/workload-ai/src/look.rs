//! What this Mac is: its chip, the cores of it, and how much of the memory the graphics part may use.
//!
//! Only Metal knows that last number (`recommendedMaxWorkingSetSize`), and it says it to a program that uses
//! it. llama.cpp prints it for each chip that it finds. So it is asked in the sandbox, which shows at the same
//! time that the rules let a program at the graphics chip of this Mac.

use std::process::Stdio;
use std::time::Duration;

use serde::{Deserialize, Serialize};
use tokio::process::Command;

use crate::files::{check_pack, remove, Files};
use crate::keeper::in_sandbox;
use crate::list::PACK;
use crate::place::new_folder;

const ASK: Duration = Duration::from_secs(60);

/// The facts. 0 and an empty word are "not known".
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct Chip {
    /// "Apple M4".
    pub chip: String,
    /// The version of macOS.
    pub macos: String,
    /// All processors.
    pub cores: u32,
    /// The fast ones of them.
    pub fast_cores: u32,
    /// The cores of the graphics part.
    pub graphics_cores: u32,
    /// All memory, in MiB. The graphics part shares it.
    pub memory_mib: u64,
    /// What of it the graphics part may use, in MiB.
    pub graphics_mib: u64,
}

/// All memory of this Mac, in MiB. `None`: it does not say.
pub(crate) async fn memory_mib() -> Option<u64> {
    let bytes = say("/usr/sbin/sysctl", &["-n", "hw.memsize"]).await?;
    Some(bytes.trim().parse::<u64>().ok()? >> 20)
}

/// What a Mac says about itself without our programs.
pub async fn chip() -> Chip {
    let sysctl = |name: &'static str| async move { say("/usr/sbin/sysctl", &["-n", name]).await };
    let number = |words: Option<String>| words.and_then(|w| w.trim().parse::<u64>().ok());
    let count = |words: Option<String>| {
        let n = number(words).unwrap_or_default();
        u32::try_from(n).unwrap_or(u32::MAX)
    };
    let graphics = say(
        "/usr/sbin/ioreg",
        &["-r", "-d", "1", "-w", "0", "-c", "IOAccelerator"],
    );
    Chip {
        chip: sysctl("machdep.cpu.brand_string").await.unwrap_or_default(),
        macos: say("/usr/bin/sw_vers", &["-productVersion"])
            .await
            .unwrap_or_default(),
        cores: count(sysctl("hw.physicalcpu").await),
        fast_cores: count(sysctl("hw.perflevel0.physicalcpu").await),
        graphics_cores: graphics.await.map_or(0, |w| graphics_cores(&w)),
        memory_mib: memory_mib().await.unwrap_or_default(),
        graphics_mib: 0,
    }
}

/// The boot session of this Mac: another one after each restart. Empty is "not known".
pub async fn boot() -> String {
    let words = say("/usr/sbin/sysctl", &["-n", "kern.bootsessionuuid"]).await;
    words.unwrap_or_default()
}

/// Whether this Mac runs on its battery now. One without a battery never does, and no answer keeps nothing back.
pub(crate) async fn on_battery() -> bool {
    let words = say("/usr/bin/pmset", &["-g", "batt"]).await;
    words.is_some_and(|w| from_battery(&w))
}

/// Whether macOS says that it is short of memory: 1 is normal, 2 a warning, and 4 the last one.
pub(crate) async fn short_of_memory() -> bool {
    let ask = ["-n", "kern.memorystatus_vm_pressure_level"];
    let level = say("/usr/sbin/sysctl", &ask).await;
    level.is_some_and(|l| l.trim().parse::<u32>().is_ok_and(|l| l > 1))
}

/// Whether this Mac would write memory to its disk as it is. No program can keep its own memory out of that. But
/// macOS encrypts what it writes there, with a key that is gone at the next start, and says so. Without an answer
/// nobody knows it, and that counts as open.
pub async fn swap_is_open() -> bool {
    let words = say("/usr/sbin/sysctl", &["-n", "vm.swapusage"]).await;
    words.is_none_or(|w| in_the_clear(&w))
}

/// Memory for the graphics part, in MiB. An error is why our programs cannot use it, in their own words.
pub async fn graphics_mib(files: &Files) -> Result<u64, String> {
    let pack = files.pack();
    let checked = pack.clone();
    tokio::task::spawn_blocking(move || check_pack(&PACK, &checked))
        .await
        .map_err(|e| e.to_string())?
        .map_err(|e| e.to_string())?;
    let real = |e: std::io::Error| e.to_string();
    new_folder(&files.scratch("looks")).map_err(real)?;
    let (pack, scratch) = (
        pack.canonicalize().map_err(real)?,
        files.scratch("looks").canonicalize().map_err(real)?,
    );
    let command = [
        format!("{}/bin/llama-server", pack.display()),
        "--list-devices".into(),
    ];
    let (program, args) = in_sandbox(&command, |name| match name {
        "PACK" | "MODEL" => pack.clone(),
        _ => scratch.clone(),
    });
    let out = Command::new(program)
        .args(args)
        .env_clear()
        .env("HOME", &scratch)
        .env("TMPDIR", &scratch)
        .current_dir(&scratch)
        .stdin(Stdio::null())
        .kill_on_drop(true)
        .output();
    let out = tokio::time::timeout(ASK, out).await;
    let _ = remove(&scratch);
    let out = out
        .map_err(|_| "it did not answer".to_string())?
        .map_err(real)?;
    let words = [out.stdout, out.stderr].concat();
    let words = String::from_utf8_lossy(&words);
    metal_mib(&words).ok_or_else(|| {
        let last = words.lines().map(str::trim).rfind(|l| !l.is_empty());
        last.unwrap_or("it said nothing")
            .chars()
            .take(200)
            .collect()
    })
}

async fn say(program: &str, args: &[&str]) -> Option<String> {
    let out = Command::new(program)
        .args(args)
        .stdin(Stdio::null())
        .kill_on_drop(true)
        .output();
    let out = tokio::time::timeout(ASK, out).await.ok()?.ok()?;
    let words = String::from_utf8_lossy(&out.stdout).trim().to_string();
    (out.status.success() && !words.is_empty()).then_some(words)
}

/// `Now drawing from 'Battery Power'`, and in the next lines how full it is.
fn from_battery(words: &str) -> bool {
    let first = words.lines().next().unwrap_or_default();
    first.contains("'Battery Power'")
}

/// `total = 2048.00M  used = 1012.25M  free = 1035.75M  (encrypted)`
fn in_the_clear(words: &str) -> bool {
    !words.contains("(encrypted)")
}

/// `"gpu-core-count" = 10`
fn graphics_cores(words: &str) -> u32 {
    let after = words.split("\"gpu-core-count\" = ").nth(1);
    let digits = after.and_then(|w| w.split(|c: char| !c.is_ascii_digit()).next());
    digits.and_then(|d| d.parse().ok()).unwrap_or_default()
}

/// `  MTL0: Apple M4 (12124 MiB, 12123 MiB free)`
fn metal_mib(words: &str) -> Option<u64> {
    let line = words.lines().find(|l| l.trim_start().starts_with("MTL"))?;
    let (_, sizes) = line.rsplit_once('(')?;
    sizes.split_once(" MiB")?.0.parse().ok().filter(|n| *n > 0)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_words_of_macos_and_of_llama_are_read() {
        let ioreg = "+-o AGXAcceleratorG16G  <class AGXAcceleratorG16G>\n    {\n      \"model\" = \"Apple M4\"\n      \"gpu-core-count\" = 10\n    }";
        assert_eq!(graphics_cores(ioreg), 10);
        assert_eq!(graphics_cores("nothing"), 0);
        let list = "Available devices:\n  MTL0: Apple M4 (Pro) (12124 MiB, 12123 MiB free)\n  BLAS: Accelerate (0 MiB, 0 MiB free)\n";
        assert_eq!(metal_mib(list), Some(12124));
        assert_eq!(metal_mib("  MTL0: Apple M1 (0 MiB, 0 MiB free)"), None);
        assert_eq!(metal_mib("Available devices:\n"), None);
        let rest = "\n -InternalBattery-0 (id=1234)\t100%; charged; 0:00 remaining present: true\n";
        assert!(from_battery(&format!(
            "Now drawing from 'Battery Power'{rest}"
        )));
        assert!(!from_battery(&format!("Now drawing from 'AC Power'{rest}")));
        assert!(!from_battery("Now drawing from 'AC Power'\n"));
        assert!(!from_battery(""));
        let swap = "total = 2048.00M  used = 1012.25M  free = 1035.75M";
        assert!(in_the_clear(swap) && !in_the_clear(&format!("{swap}  (encrypted)")));
    }
}
