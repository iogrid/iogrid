//! What a build is made with, as this Mac finds it just before the customer's command
//! begins. The order says what he wanted; this says what he got. It is no part of what
//! this Mac signs.

use serde_json::{json, Map, Value};

/// More devices are not named. An image has about twenty.
const MOST_DEVICES: usize = 100;
/// The names under which the customer reads what [`SCRIPT`] prints.
const FACTS: [&str; 5] = ["macos", "macos_build", "xcode", "xcode_build", "ios_sdk"];

/// Asks for all of it, what matters most first: the time for it is limited. What does not
/// answer is left out.
pub(crate) const SCRIPT: &str = r#"printf 'macos %s\n' "$(sw_vers -productVersion)"
printf 'macos_build %s\n' "$(sw_vers -buildVersion)"
xcodebuild -version | sed -n 's/^Xcode /xcode /p; s/^Build version /xcode_build /p'
printf 'ios_sdk %s\n' "$(xcrun --sdk iphoneos --show-sdk-version)"
xcrun simctl list devices available"#;

/// See above. The final report has it as `measured`.
#[derive(Debug, Default)]
pub(crate) struct Measured {
    facts: Map<String, Value>,
    devices: Vec<Value>,
    /// The system of the devices that come next in the list.
    system: String,
}

impl Measured {
    /// Something that this program knows by itself.
    pub(crate) fn set(&mut self, name: &str, value: &str) {
        if !value.is_empty() {
            self.facts.insert(name.into(), value.into());
        }
    }

    /// Read a line of [`SCRIPT`]. `simctl` writes `-- iOS 26.5 --` and below that
    /// `    iPhone 17 (<its id>) (Shutdown)`.
    pub(crate) fn read(&mut self, line: &[u8]) {
        let line = String::from_utf8_lossy(line);
        let line = line.trim_end();
        let system = line.strip_prefix("-- ").and_then(|l| l.strip_suffix(" --"));
        if let Some(system) = system {
            self.system = system.into();
        } else if let Some(device) = line.strip_prefix("    ") {
            // A name may have brackets of its own.
            let name = device.rsplitn(3, " (").nth(2);
            if let Some(name) = name.filter(|_| self.devices.len() < MOST_DEVICES) {
                self.devices
                    .push(json!({ "name": name, "os": self.system }));
            }
        } else if let Some((name, value)) = line.split_once(' ') {
            if FACTS.contains(&name) {
                self.set(name, value);
            }
        }
    }

    /// Nothing, if this Mac did not come so far.
    pub(crate) fn report(self) -> Option<Value> {
        let mut all = self.facts;
        if !self.devices.is_empty() {
            all.insert("simulators".into(), self.devices.into());
        }
        (!all.is_empty()).then(|| all.into())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn what_the_programs_of_apple_print_is_read() {
        let mut m = Measured::default();
        let printed = "macos 26.5\nmacos_build 25F71\nxcode 26.5\nxcode_build 17F42\n\
                       ios_sdk \nother 1\n== Devices ==\n-- iOS 26.5 --\n    \
                       iPhone 17 Pro (0A1B-2C) (Shutdown) \n    \
                       iPad Pro 13-inch (M4) (0A1B-2D) (Booted)\n-- watchOS 26.5 --\n    \
                       Apple Watch Ultra 3 (49mm) (0A1B-2E) (Shutdown)\n    odd\n";
        for line in printed.lines() {
            m.read(line.as_bytes());
        }
        m.set("commit", "");
        m.set("image", "one");
        let device = |name: &str, os: &str| json!({ "name": name, "os": os });
        assert_eq!(
            m.report(),
            Some(json!({
                "macos": "26.5",
                "macos_build": "25F71",
                "xcode": "26.5",
                "xcode_build": "17F42",
                "image": "one",
                "simulators": [
                    device("iPhone 17 Pro", "iOS 26.5"),
                    device("iPad Pro 13-inch (M4)", "iOS 26.5"),
                    device("Apple Watch Ultra 3 (49mm)", "watchOS 26.5"),
                ],
            }))
        );
        assert_eq!(Measured::default().report(), None);
        let mut many = Measured::default();
        for _ in 0..1000 {
            many.read(b"    iPhone (1) (2)");
        }
        let all = many.report().unwrap();
        assert_eq!(all["simulators"].as_array().unwrap().len(), MOST_DEVICES);
    }
}
