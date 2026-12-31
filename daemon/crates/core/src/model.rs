//! Which model this computer is, so that the website draws it as its own box whatever its owner calls it.
//!
//! A Mac says what Apple calls it ("Mac16,10"), and the website knows which box that is: a new Mac needs no
//! new program. Any other computer says one word. All computers of one model say the same: a serial number
//! is neither kept nor sent.

#[cfg(any(target_os = "linux", test))]
use std::path::Path;

/// `Mac16,10`, `laptop`, `desktop` or `server`; empty if this computer does not say it.
pub(crate) fn read() -> String {
    #[cfg(target_os = "macos")]
    {
        let sysctl = std::process::Command::new("/usr/sbin/sysctl")
            .args(["-n", "hw.model"])
            .output();
        sysctl
            .map(|said| of_apple(&String::from_utf8_lossy(&said.stdout)))
            .unwrap_or_default()
    }
    #[cfg(target_os = "linux")]
    {
        of_linux(Path::new("/sys/class/dmi/id"))
    }
    #[cfg(target_os = "windows")]
    {
        let (case, maker) = iogrid_platform_windows::case_and_maker();
        of_case(case, &maker).into()
    }
}

/// The service takes no other letters and nothing longer.
#[cfg(any(target_os = "macos", test))]
fn of_apple(said: &str) -> String {
    let said = said.trim();
    let fits = said.len() <= 32 && said.chars().all(|c| c.is_ascii_alphanumeric() || c == ',');
    if fits { said } else { "" }.into()
}

/// `dmi` is the folder where Linux shows what the maker of the computer wrote into it. A small board such as
/// a Raspberry Pi has none.
#[cfg(any(target_os = "linux", test))]
fn of_linux(dmi: &Path) -> String {
    let file = |name| std::fs::read_to_string(dmi.join(name)).unwrap_or_default();
    let maker = format!("{} {}", file("sys_vendor"), file("product_name"));
    of_case(file("chassis_type").trim().parse().unwrap_or(0), &maker).into()
}

/// `case` is the number for the kind of case that every maker uses (SMBIOS, "System Enclosure or Chassis
/// Types").
#[cfg(any(target_os = "linux", target_os = "windows", test))]
fn of_case(case: u8, maker: &str) -> &'static str {
    // A virtual machine calls its case what it likes. It runs in somebody's server.
    const VIRTUAL: &[&str] = &[
        "virtual",
        "vmware",
        "kvm",
        "qemu",
        "standard pc",
        "bochs",
        "hvm domu",
        "openstack",
        "amazon ec2",
        "compute engine",
    ];
    let maker = maker.to_ascii_lowercase();
    if VIRTUAL.iter().any(|name| maker.contains(name)) {
        return "server";
    }
    match case {
        8 | 9 | 10 | 14 | 30 | 31 | 32 => "laptop",
        3 | 4 | 6 | 7 | 13 | 15 | 16 | 24 | 35 | 36 => "desktop",
        17 | 23 | 25 | 28 | 29 => "server",
        _ => "",
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_mac_says_what_apple_calls_it() {
        assert_eq!(of_apple("Mac16,10\n"), "Mac16,10");
        assert_eq!(of_apple("MacBookPro16,1\n"), "MacBookPro16,1");
        for strange in ["", "\n", "Mac 16", "<b>", "Mäc16,1", &"M".repeat(33)] {
            assert_eq!(of_apple(strange), "", "{strange}");
        }
    }

    #[test]
    fn a_computer_with_linux_says_one_word() {
        let word = |files: &[(&str, &str)]| {
            let dmi = tempfile::tempdir().unwrap();
            for (name, text) in files {
                std::fs::write(dmi.path().join(name), text).unwrap();
            }
            of_linux(dmi.path())
        };
        let of = |case, vendor, product| {
            word(&[
                ("chassis_type", case),
                ("sys_vendor", vendor),
                ("product_name", product),
            ])
        };
        assert_eq!(of("10\n", "LENOVO\n", "20XWCTO1WW\n"), "laptop");
        assert_eq!(of("31\n", "HP\n", "HP ENVY x360\n"), "laptop");
        assert_eq!(of("3\n", "ASUS\n", "System Product Name\n"), "desktop");
        assert_eq!(
            of("35\n", "Intel(R) Client Systems\n", "NUC10\n"),
            "desktop"
        );
        assert_eq!(of("23\n", "Dell Inc.\n", "PowerEdge R740\n"), "server");
        // A virtual machine, whatever it says about its case.
        assert_eq!(of("1\n", "QEMU\n", "Standard PC (Q35)\n"), "server");
        assert_eq!(
            of("3\n", "Microsoft Corporation\n", "Virtual Machine\n"),
            "server"
        );
        assert_eq!(of("1\n", "Amazon EC2\n", "t4g.nano\n"), "server");
        // Not known: nothing is said, and nothing of the text goes out.
        assert_eq!(of("2\n", "Somebody\n", "Something\n"), "");
        assert_eq!(of("999\n", "", ""), "");
        assert_eq!(of("ten", "", ""), "");
        assert_eq!(word(&[]), "");
    }
}
