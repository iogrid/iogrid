//! The mark by which one computer stands once on its owner's page, also after it was set up again: with a new key, so
//! the key does not say it (issue #1075).
//!
//! It is an HMAC-SHA256 over a word of ours, with the number of the computer as the key; that is what systemd asks for
//! where a program wants to use the machine id. The number itself never leaves the computer.
//!
//! **Who could still undo it.** The number is one of 2^122 or more, made by chance or by a hash, so nobody can try all of
//! them. Whoever knows the number of a computer already, like any program that runs there, can make its mark and see
//! whether one that he holds is the same. That is why the mark goes only to ioGrid's server, only with a one-time code,
//! and why the server keeps it only together with the owner (`HardwareMark` in providers-svc): with it nobody finds out
//! that a computer has been in two accounts. The owner is not in it here, because the program does not know him: it has
//! only the code, which is another one each time. A number of which there are few, like one made of the address of a
//! network card, would be found by trying: such a one gives no mark.
//!
//! **Which number.**
//! - macOS: `IOPlatformUUID`. It belongs to the hardware and is the same after macOS was installed anew.
//! - Linux: `/etc/machine-id`, by chance, made with the system. The one of the board (DMI `product_uuid`) would outlive
//!   that, but only root reads it, and whole series of boards have the same.
//! - Windows: `MachineGuid`, for the same reasons.
//!
//! So a computer whose Linux or Windows is new has a new mark. That is no mark of another computer for certain, and the
//! server then goes by nothing: it is a second computer until its owner takes the old one out.
//!
//! No mark is sent where the number may be a copy, as in a virtual machine or a container, or where it is none. Then
//! everything is as it was before there were marks.

use std::path::Path;
use std::time::Duration;

use serde::{Deserialize, Serialize};

/// What goes into every mark. With another one all computers would be new.
const WORD: &[u8] = b"iogrid same computer 1";

/// Longer than the tools of the system need.
const PATIENCE: Duration = Duration::from_secs(10);

/// The mark of a computer, or none. It does not show itself: it belongs into no log.
#[derive(Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(transparent)]
pub struct ComputerMark(String);

impl std::fmt::Debug for ComputerMark {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str(if self.is_none() { "no mark" } else { "a mark" })
    }
}

impl ComputerMark {
    /// Whether there is none.
    pub fn is_none(&self) -> bool {
        self.0.is_empty()
    }

    /// The mark of the computer that this runs on. Whatever goes wrong on the way: none.
    pub async fn of_this_computer() -> Self {
        let number = if cfg!(target_os = "macos") {
            let device = said("/usr/sbin/ioreg", &["-rd1", "-c", "IOPlatformExpertDevice"]).await;
            let copy = said("/usr/sbin/sysctl", &["-n", "kern.hv_vmm_present"]).await;
            of_macos(&device, &copy)
        } else if cfg!(windows) {
            let root = std::env::var("SystemRoot").unwrap_or_else(|_| r"C:\Windows".into());
            let reg = format!(r"{root}\System32\reg.exe");
            let guid = [
                "query",
                r"HKLM\SOFTWARE\Microsoft\Cryptography",
                "/v",
                "MachineGuid",
                "/reg:64",
            ];
            let bios = ["query", r"HKLM\HARDWARE\DESCRIPTION\System\BIOS"];
            of_windows(&said(&reg, &guid).await, &said(&reg, &bios).await)
        } else if cfg!(target_os = "linux") {
            of_linux(Path::new("/"))
        } else {
            None
        };
        number.map(|n| Self::of(&n)).unwrap_or_default()
    }

    fn of(number: &Number) -> Self {
        let key = ring::hmac::Key::new(ring::hmac::HMAC_SHA256, number.0.as_bytes());
        let mark = ring::hmac::sign(&key, WORD);
        Self(mark.as_ref().iter().map(|b| format!("{b:02x}")).collect())
    }
}

/// The number of one computer, and of no other: 32 hexadecimal digits in small letters.
#[derive(PartialEq, Eq)]
#[cfg_attr(test, derive(Debug))]
struct Number(String);

impl Number {
    fn read(text: &str) -> Option<Self> {
        let digits = text.trim().replace('-', "").to_ascii_lowercase();
        if digits.len() != 32 || !digits.bytes().all(|b| b.is_ascii_hexdigit()) {
            return None; // "Default string", "uninitialized", nothing
        }
        // All zeros, all "fe": what a maker writes who writes none. By chance fewer than seven different digits come
        // once in billions of computers.
        let different = (b'0'..=b'9').chain(b'a'..=b'f');
        let different = different.filter(|d| digits.as_bytes().contains(d)).count();
        // The rest is the address of its network card, of which there are few.
        let of_a_card = digits.starts_with("00000000000010008000");
        // The one that a well-known maker of firmware ships.
        let of_everybody = digits == "03000200040005000006000700080009";
        (different >= 7 && !of_a_card && !of_everybody).then_some(Self(digits))
    }
}

/// `device` is what ioreg says of the machine, and `copy` is "1" in a virtual one. An old macOS does not know that name
/// and says nothing.
fn of_macos(device: &str, copy: &str) -> Option<Number> {
    if copy.trim() == "1" {
        return None;
    }
    let line = device.lines().find(|l| l.contains("\"IOPlatformUUID\""))?;
    Number::read(line.split_once('=')?.1.trim().trim_matches('"'))
}

/// `guid` and `bios` are what reg.exe says of these keys: "    MachineGuid    REG_SZ    <value>".
fn of_windows(guid: &str, bios: &str) -> Option<Number> {
    let value = |text: &str, name: &str| {
        let line = text.lines().find(|l| l.trim_start().starts_with(name))?;
        Some(line.split_once("REG_SZ")?.1.trim().to_string())
    };
    let maker = value(bios, "SystemManufacturer")?;
    let product = value(bios, "SystemProductName")?;
    if is_virtual(&maker) || is_virtual(&product) {
        return None;
    }
    Number::read(&value(guid, "MachineGuid")?)
}

/// `root` is "/", but in a test.
fn of_linux(root: &Path) -> Option<Number> {
    let read = |file: &str| std::fs::read_to_string(root.join(file)).unwrap_or_default();
    let container = [
        ".dockerenv",
        "run/.containerenv",
        "run/systemd/container",
        "proc/device-tree/hypervisor",
        "sys/hypervisor/type",
    ];
    // Of an Intel or AMD processor inside a virtual machine.
    let flagged = read("proc/cpuinfo")
        .lines()
        .any(|l| l.starts_with("flags") && l.split_whitespace().any(|f| f == "hypervisor"));
    if flagged
        || container.iter().any(|f| root.join(f).exists())
        || is_virtual(&read("sys/class/dmi/id/sys_vendor"))
        || is_virtual(&read("sys/class/dmi/id/product_name"))
    {
        return None;
    }
    Number::read(&read("etc/machine-id"))
}

/// Whether the maker or the name of a computer is that of a virtual one. Those are copied, with all of their numbers.
fn is_virtual(name: &str) -> bool {
    let name = name.to_ascii_lowercase();
    [
        "virtual",
        "vmware",
        "qemu",
        "kvm",
        "xen",
        "hvm",
        "bochs",
        "bhyve",
        "parallels",
        "openstack",
        "droplet",
        "amazon ec2",
        "compute engine",
    ]
    .iter()
    .any(|word| name.contains(word))
}

/// What a tool of the system says, or nothing.
async fn said(tool: &str, args: &[&str]) -> String {
    let run = tokio::process::Command::new(tool)
        .args(args)
        .stdin(std::process::Stdio::null())
        .kill_on_drop(true)
        .output();
    match tokio::time::timeout(PATIENCE, run).await {
        Ok(Ok(out)) if out.status.success() => String::from_utf8_lossy(&out.stdout).into_owned(),
        _ => String::new(),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const NUMBER: &str = "8F14E45F-CEEA-467A-9575-AB2BCD1D7C33";
    const PLAIN: &str = "8f14e45fceea467a9575ab2bcd1d7c33";

    fn number() -> Option<Number> {
        Some(Number(PLAIN.into()))
    }

    /// Every version has to make the same one, or all computers are new. The value is from another program (Python).
    #[test]
    fn the_mark_of_a_number_stays_what_it_is() {
        let mark = ComputerMark::of(&Number::read(NUMBER).unwrap());
        assert_eq!(
            serde_json::to_value(&mark).unwrap(),
            "51041689088e23f36ce36f03ebfcf5b584de352d94f20478ba831b631730310d"
        );
        let other = Number::read("9F14E45F-CEEA-467A-9575-AB2BCD1D7C33").unwrap();
        assert_ne!(mark, ComputerMark::of(&other));
    }

    #[test]
    fn a_mark_does_not_show_itself() {
        let mark = ComputerMark::of(&Number::read(NUMBER).unwrap());
        let request = crate::identity::PairingRequest {
            computer_mark: mark.clone(),
            ..Default::default()
        };
        let shown = format!("{request:?} {mark:?} {:?}", ComputerMark::default());
        assert!(shown.contains("a mark") && shown.contains("no mark"));
        assert!(!shown.contains(&mark.0[..8]) && !shown.contains("8f14"));
    }

    #[test]
    fn a_number_of_many_computers_or_of_few_is_none() {
        for text in [
            "",
            "Default string",
            "To be filled by O.E.M.",
            "uninitialized",
            "Not Settable",
            "00000000-0000-0000-0000-000000000000",
            "FFFFFFFF-FFFF-FFFF-FFFF-FFFFFFFFFFFF",
            "FEFEFEFE-FEFE-FEFE-FEFE-FEFEFEFEFEFE",
            "03000200-0400-0500-0006-000700080009",
            "00000000-0000-1000-8000-A1B2C3D4E5F6",
            "8F14E45F-CEEA-467A-9575-AB2BCD1D7C3",
            "8F14E45F-CEEA-467A-9575-AB2BCD1D7C3G",
            "8F14E45F-CEEA-467A-9575-AB2BCD1D7C33 8F14E45F-CEEA-467A-9575-AB2BCD1D7C33",
        ] {
            assert!(Number::read(text).is_none(), "{text}");
        }
        assert_eq!(Number::read(&format!(" {NUMBER}\n")), number());
    }

    #[test]
    fn a_mac_has_the_number_of_its_board() {
        let device = format!(
            "+-o Mac16,10  <class IOPlatformExpertDevice, id 0x1000002a3>\n    {{\n      \"IOPlatformSerialNumber\" = \"ABCDEFGHIJ\"\n      \"IOPlatformUUID\" = \"{NUMBER}\"\n      \"model\" = <\"Mac16,10\">\n    }}\n"
        );
        assert_eq!(of_macos(&device, "0\n"), number());
        assert_eq!(of_macos(&device, ""), number(), "an old macOS");
        assert_eq!(of_macos(&device, "1\n"), None, "a virtual one");
        assert_eq!(of_macos("", "0"), None);
        assert_eq!(of_macos("\"IOPlatformUUID\"", "0"), None);
    }

    #[test]
    fn windows_has_the_number_of_its_system() {
        let guid = format!(
            "\r\nHKEY_LOCAL_MACHINE\\SOFTWARE\\Microsoft\\Cryptography\r\n    MachineGuid    REG_SZ    {PLAIN}\r\n\r\n"
        );
        let bios = |maker: &str, product: &str| {
            format!("\r\nHKEY_LOCAL_MACHINE\\HARDWARE\\DESCRIPTION\\System\\BIOS\r\n    BiosMajorRelease    REG_DWORD    0x5\r\n    SystemManufacturer    REG_SZ    {maker}\r\n    SystemProductName    REG_SZ    {product}\r\n")
        };
        let real = bios("LENOVO", "21HMCTO1WW");
        assert_eq!(of_windows(&guid, &real), number());
        assert_eq!(
            of_windows(&guid, &bios("System manufacturer", "System Product Name")),
            number()
        );
        for (maker, product) in [
            ("Microsoft Corporation", "Virtual Machine"),
            ("innotek GmbH", "VirtualBox"),
            ("VMware, Inc.", "VMware20,1"),
            ("QEMU", "Standard PC (Q35 + ICH9, 2009)"),
            (
                "Parallels International GmbH.",
                "Parallels ARM Virtual Machine",
            ),
        ] {
            assert_eq!(of_windows(&guid, &bios(maker, product)), None, "{product}");
        }
        assert_eq!(of_windows(&guid, ""), None, "nobody says what it is");
        assert_eq!(of_windows("", &real), None);
    }

    #[test]
    fn linux_has_the_number_of_its_system() {
        let is = |files: &[(&str, &str)]| {
            let root = tempfile::tempdir().unwrap();
            for (file, text) in files {
                let path = root.path().join(file);
                std::fs::create_dir_all(path.parent().unwrap()).unwrap();
                std::fs::write(path, text).unwrap();
            }
            of_linux(root.path())
        };
        let id = ("etc/machine-id", "8f14e45fceea467a9575ab2bcd1d7c33\n");
        let board = ("sys/class/dmi/id/sys_vendor", "Dell Inc.\n");
        let processor = (
            "proc/cpuinfo",
            "processor\t: 0\nflags\t\t: fpu vme sse2 vmx\n",
        );
        assert_eq!(is(&[id, board, processor]), number());
        assert_eq!(is(&[id]), number(), "a small board without DMI");
        assert_eq!(is(&[board, processor]), None);
        assert_eq!(is(&[("etc/machine-id", "uninitialized\n"), board]), None);
        for copy in [
            (
                "proc/cpuinfo",
                "processor\t: 0\nflags\t\t: fpu vme hypervisor sse2\n",
            ),
            ("sys/class/dmi/id/product_name", "KVM Virtual Machine\n"),
            ("sys/class/dmi/id/sys_vendor", "QEMU\n"),
            (".dockerenv", ""),
            ("run/.containerenv", ""),
            ("run/systemd/container", "lxc\n"),
            ("proc/device-tree/hypervisor/compatible", "linux,kvm"),
        ] {
            assert_eq!(is(&[id, copy]), None, "{copy:?}");
        }
    }

    #[tokio::test]
    async fn a_tool_that_is_not_there_or_fails_says_nothing() {
        assert_eq!(said("/nowhere/ioreg", &[]).await, "");
        // On every system this is itself or nothing, and the same each time.
        let mark = ComputerMark::of_this_computer().await;
        assert_eq!(mark, ComputerMark::of_this_computer().await);
        assert!(mark.is_none() || mark.0.len() == 64);
    }
}
