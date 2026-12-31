//! Our own signature, for the systems where no Apple says whose a program is (docs/adr/0029).
//!
//! Each version has one small list ([`LIST`]): the version, and for each system the name, the size
//! and the SHA-256 of its program. Beside it lies one Ed25519 signature over exactly its bytes
//! ([`SIGNATURE`]). The public halves of the keys are in this program, so whoever can put files
//! under our address, or stands in the line, can bring nothing in.
//!
//! The version stands in the list because a right signature under an old version stays right for
//! ever: under the address of a newer one it would be the way back to a fault that is repaired.

use std::fs::File;
use std::io::{self, Read};
use std::path::Path;

use base64::engine::general_purpose::STANDARD;
use base64::Engine;
use ring::digest::{Context, SHA256};
use ring::signature::{UnparsedPublicKey, ED25519};
use serde::Deserialize;

use crate::Version;

/// The list, beside the programs of its version.
pub const LIST: &str = "iogridd.json";
/// The signature, in base64.
pub const SIGNATURE: &str = "iogridd.json.sig";
/// Neither of the two is longer than this.
pub const LONGEST: u64 = 64 * 1024;

/// Two places, so that a second key can be in every program before the first one goes: 32 bytes
/// in base64 each, given to the build. Without any the program takes no update.
const KEYS: [Option<&str>; 2] = [
    option_env!("IOGRID_UPDATE_KEY"),
    option_env!("IOGRID_UPDATE_KEY_NEXT"),
];

/// Who may sign a version.
#[derive(Debug, Clone, Default)]
pub struct Keys(Vec<Vec<u8>>);

impl Keys {
    /// Those that this program was built with.
    pub fn of_this_build() -> Self {
        Self::of(KEYS.into_iter().flatten())
    }

    /// What is empty or not a key is none.
    pub fn of<'a>(keys: impl IntoIterator<Item = &'a str>) -> Self {
        let keys = keys.into_iter().map(|key| STANDARD.decode(key.trim()));
        Self(keys.flatten().filter(|key| key.len() == 32).collect())
    }

    /// Nobody may: this program does not update itself.
    pub fn is_empty(&self) -> bool {
        self.0.is_empty()
    }

    /// The program of `version` for `system` ([`system`]), if we have signed this list. Else why
    /// not.
    pub fn program(
        &self,
        list: &[u8],
        signature: &[u8],
        version: Version,
        system: &str,
    ) -> Result<Listed, String> {
        let signature = STANDARD.decode(signature.trim_ascii()).unwrap_or_default();
        let signed = |key: &Vec<u8>| {
            let key = UnparsedPublicKey::new(&ED25519, key);
            key.verify(list, &signature).is_ok()
        };
        if !self.0.iter().any(signed) {
            return Err("its list is not signed by us".into());
        }
        let list: List = serde_json::from_slice(list)
            .map_err(|e| format!("this program does not understand its list: {e}"))?;
        if list.version != version {
            return Err(format!("its list is that of {}", list.version));
        }
        let its = list.files.into_iter().find(|it| it.system == system);
        its.ok_or_else(|| format!("there is no program for {system} in its list"))
    }
}

/// A newer list may say more.
#[derive(Debug, Deserialize)]
struct List {
    version: Version,
    files: Vec<Listed>,
}

/// A program in the list.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub struct Listed {
    /// For which system.
    pub system: String,
    /// Its name under the address of its version.
    pub name: String,
    /// So many bytes.
    pub size: u64,
    /// Their SHA-256, in small letters.
    pub sha256: String,
}

impl Listed {
    /// Whether this file is that program. Else why not.
    pub fn is(&self, file: &Path) -> io::Result<Result<(), String>> {
        let mut file = File::open(file)?;
        let size = file.metadata()?.len();
        if size != self.size {
            return Ok(Err(format!(
                "it has {size} bytes, and its list says {}",
                self.size
            )));
        }
        let mut sum = Context::new(&SHA256);
        let mut some = vec![0; 128 * 1024];
        loop {
            match file.read(&mut some)? {
                0 => break,
                n => sum.update(&some[..n]),
            }
        }
        let sum = sum.finish();
        let sum: String = sum.as_ref().iter().map(|b| format!("{b:02x}")).collect();
        Ok(if sum == self.sha256 {
            Ok(())
        } else {
            Err("its SHA-256 is not the one in its list".into())
        })
    }
}

/// For which system this program was built, as the list says it: `linux-amd64`,
/// `linux-musl-arm64`, `windows-amd64`.
pub fn system() -> String {
    let libc = if cfg!(target_env = "musl") {
        "musl-"
    } else {
        ""
    };
    let arch = match std::env::consts::ARCH {
        "x86_64" => "amd64",
        "aarch64" => "arm64",
        other => other,
    };
    format!("{}-{libc}{arch}", std::env::consts::OS)
}

#[cfg(test)]
mod tests {
    use ring::signature::{Ed25519KeyPair, KeyPair};

    use super::*;

    const SYSTEM: &str = "linux-amd64";

    fn key() -> Ed25519KeyPair {
        Ed25519KeyPair::from_pkcs8(
            Ed25519KeyPair::generate_pkcs8(&ring::rand::SystemRandom::new())
                .unwrap()
                .as_ref(),
        )
        .unwrap()
    }

    fn public(key: &Ed25519KeyPair) -> String {
        STANDARD.encode(key.public_key())
    }

    fn sign(key: &Ed25519KeyPair, list: &str) -> String {
        STANDARD.encode(key.sign(list.as_bytes())) + "\n"
    }

    fn list(version: &str) -> String {
        let of = |system: &str| {
            let sha256 = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad";
            format!(
                "{{\"system\":\"{system}\",\"name\":\"iogridd-{system}\",\"size\":3,\
                 \"sha256\":\"{sha256}\"}}"
            )
        };
        let files = [of("linux-arm64"), of(SYSTEM), of("windows-amd64")].join(",");
        format!("{{\"version\":\"{version}\",\"later\":1,\"files\":[{files}]}}\n")
    }

    fn version(text: &str) -> Version {
        text.parse().unwrap()
    }

    #[test]
    fn it_takes_what_either_key_has_signed() {
        let (one, next) = (key(), key());
        let list = list("0.1.8");
        for of in [&one, &next] {
            let keys = Keys::of([&*public(&one), &*public(&next)]);
            let signature = sign(of, &list);
            let its = keys.program(
                list.as_bytes(),
                signature.as_bytes(),
                version("0.1.8"),
                SYSTEM,
            );
            let its = its.unwrap();
            assert_eq!((&*its.name, its.size), ("iogridd-linux-amd64", 3));
        }
    }

    #[test]
    fn it_refuses_what_is_not_ours() {
        let (ours, theirs) = (key(), key());
        let keys = Keys::of([&*public(&ours)]);
        let refused = |list: &str, signature: &str, system: &str| {
            let (list, signature) = (list.as_bytes(), signature.as_bytes());
            let no = keys.program(list, signature, version("0.1.8"), system);
            no.unwrap_err()
        };
        let right = list("0.1.8");
        let signature = sign(&ours, &right);
        let not_ours = "its list is not signed by us";
        assert_eq!(refused(&right, &sign(&theirs, &right), SYSTEM), not_ours);
        for nonsense in ["", "\n", "nonsense", &signature[..20]] {
            assert_eq!(refused(&right, nonsense, SYSTEM), not_ours);
        }
        // One byte more, or another number in it.
        assert_eq!(refused(&format!("{right} "), &signature, SYSTEM), not_ours);
        let larger = right.replace(":3,", ":4,");
        assert_eq!(refused(&larger, &signature, SYSTEM), not_ours);

        // Signed by us, and still not what this machine should get.
        let old = list("0.1.6");
        assert_eq!(
            refused(&old, &sign(&ours, &old), SYSTEM),
            "its list is that of 0.1.6"
        );
        assert_eq!(
            refused(&right, &signature, "linux-riscv64"),
            "there is no program for linux-riscv64 in its list"
        );
        let other = "{\"what\":\"another thing\"}";
        let why = refused(other, &sign(&ours, other), SYSTEM);
        assert!(why.starts_with("this program does not understand"), "{why}");
    }

    #[test]
    fn without_a_key_nobody_may() {
        let ours = key();
        let list = list("0.1.8");
        let signature = sign(&ours, &list);
        for none in [
            Keys::default(),
            Keys::of([]),
            Keys::of([""]),
            Keys::of(["", "bm90IGEga2V5"]),
        ] {
            assert!(none.is_empty());
            let no = none.program(
                list.as_bytes(),
                signature.as_bytes(),
                version("0.1.8"),
                SYSTEM,
            );
            assert!(no.is_err());
        }
        assert!(!Keys::of([&*public(&ours), ""]).is_empty());
    }

    #[test]
    fn a_file_is_what_the_list_says() {
        let folder = tempfile::tempdir().unwrap();
        let file = folder.path().join("iogridd");
        let its = Listed {
            system: SYSTEM.into(),
            name: "iogridd-linux-amd64".into(),
            size: 3,
            sha256: "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad".into(),
        };
        for (content, right) in [
            ("abc", true),
            ("abd", false),
            ("abcd", false),
            ("ab", false),
        ] {
            std::fs::write(&file, content).unwrap();
            assert_eq!(its.is(&file).unwrap().is_ok(), right, "{content}");
        }
        assert!(its.is(&folder.path().join("none")).is_err());
    }
}
