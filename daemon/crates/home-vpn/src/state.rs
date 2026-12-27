//! What this home remembers: the key of each device that has ever come in, and the port. Our server introduces the
//! devices; if it ever brought another key for one that is known, somebody else would stand behind the name.

use std::collections::BTreeMap;
use std::path::PathBuf;

use base64::prelude::{Engine as _, BASE64_STANDARD};
use serde::{Deserialize, Serialize};

const MOST: usize = 500;

#[derive(Debug, Default, Serialize, Deserialize)]
pub struct State {
    #[serde(skip)]
    path: PathBuf,
    #[serde(default)]
    pub port: u16,
    #[serde(default)]
    devices: BTreeMap<String, String>,
}

impl State {
    pub fn open(path: PathBuf) -> Self {
        let mut state = match std::fs::read(&path) {
            Ok(text) => serde_json::from_slice(&text).unwrap_or_else(|error| {
                // Nobody would be known any more, so it must not pass in silence.
                tracing::warn!(%error, "the file with the VPN's devices cannot be read: beginning anew");
                Self::default()
            }),
            Err(_) => Self::default(),
        };
        state.path = path;
        state
    }

    /// The first key of a device is remembered; after that no other one counts.
    pub fn is_known(&mut self, device: &str, key: &[u8; 32]) -> bool {
        let key = BASE64_STANDARD.encode(key);
        if let Some(known) = self.devices.get(device) {
            return *known == key;
        }
        if self.devices.len() >= MOST {
            return false;
        }
        self.devices.insert(device.into(), key);
        self.save();
        true
    }

    /// Forgets the devices that are not here any more, so that they take no place.
    pub fn keep(&mut self, is_here: impl Fn(&str) -> bool) {
        let before = self.devices.len();
        self.devices.retain(|device, _| is_here(device));
        if self.devices.len() != before {
            self.save();
        }
    }

    pub fn set_port(&mut self, port: u16) {
        if self.port != port {
            self.port = port;
            self.save();
        }
    }

    fn save(&self) {
        let write = || {
            let new = self.path.with_extension("new");
            std::fs::write(&new, serde_json::to_vec_pretty(self)?)?;
            std::fs::rename(&new, &self.path)
        };
        if let Err(error) = write() {
            tracing::warn!(%error, "the file with the VPN's devices cannot be written");
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_first_key_of_a_device_stays() {
        let folder = std::env::temp_dir().join(format!("home-vpn-{}", std::process::id()));
        std::fs::create_dir_all(&folder).unwrap();
        let path = folder.join("devices.json");
        let mut s = State::open(path.clone());
        assert!(s.is_known("phone", &[1; 32]) && s.is_known("phone", &[1; 32]));
        s.set_port(4711);
        let mut again = State::open(path);
        assert_eq!(again.port, 4711);
        assert!(!again.is_known("phone", &[2; 32]));
        assert!(again.is_known("phone", &[1; 32]) && again.is_known("laptop", &[2; 32]));
        std::fs::remove_dir_all(folder).unwrap();
    }

    #[test]
    fn a_device_that_is_removed_takes_no_place() {
        let folder = std::env::temp_dir().join(format!("home-vpn-places-{}", std::process::id()));
        std::fs::create_dir_all(&folder).unwrap();
        let path = folder.join("devices.json");
        let mut s = State::open(path.clone());
        for i in 0..2 * MOST {
            assert!(s.is_known(&format!("phone {i}"), &[1; 32]), "{i}");
            s.keep(|device| device == format!("phone {i}"));
        }
        assert_eq!(State::open(path).devices.len(), 1);
        std::fs::remove_dir_all(folder).unwrap();
    }
}
