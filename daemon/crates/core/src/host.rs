//! What this machine is: for the website of its owner, and to decide how many
//! builds it can carry.

use serde::Serialize;

/// The facts about a machine that change rarely. The service calls them `HostInfo`
/// (`proto/iogrid/providers/v1/registration.proto`).
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
pub struct HostFacts {
    /// `macos`, `linux` or `windows`.
    pub platform: String,
    /// `arm64` or `amd64`.
    pub architecture: String,
    /// The system as its maker calls it, with the version.
    pub os_version: String,
    /// The version of this program.
    pub daemon_version: String,
    /// Built-in memory in MiB.
    pub total_memory_mib: u64,
    /// Name of the processor.
    pub cpu_model: String,
    /// Processors that programs see.
    pub cpu_logical_cores: u32,
    /// Which model it is, as `model.rs` finds it; empty and not sent if it does not say so.
    #[serde(skip_serializing_if = "String::is_empty")]
    pub model: String,
}

impl HostFacts {
    /// Look at this machine.
    pub fn read() -> Self {
        let mut system = sysinfo::System::new();
        system.refresh_memory();
        system.refresh_cpu_all();
        let cpus = system.cpus();
        Self {
            platform: std::env::consts::OS.into(),
            architecture: match std::env::consts::ARCH {
                "aarch64" => "arm64".into(),
                "x86_64" => "amd64".into(),
                other => other.into(),
            },
            os_version: sysinfo::System::long_os_version().unwrap_or_default(),
            daemon_version: env!("CARGO_PKG_VERSION").into(),
            total_memory_mib: system.total_memory() / (1 << 20),
            cpu_model: cpus
                .first()
                .map(|c| c.brand().trim().to_string())
                .unwrap_or_default(),
            cpu_logical_cores: u32::try_from(cpus.len()).unwrap_or(u32::MAX),
            model: crate::model::read(),
        }
    }

    pub(crate) fn for_builds(&self) -> iogrid_workload_ios::Host {
        iogrid_workload_ios::Host {
            // A machine with 16 GB may report a little less.
            memory_gb: self.total_memory_mib.div_ceil(1024),
            cpus: self.cpu_logical_cores as usize,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn this_machine_has_all_facts() {
        let host = HostFacts::read();
        assert!(["macos", "linux", "windows"].contains(&host.platform.as_str()));
        assert!(["arm64", "amd64"].contains(&host.architecture.as_str()));
        assert!(!host.os_version.is_empty());
        assert_eq!(host.daemon_version, env!("CARGO_PKG_VERSION"));
        assert!(host.total_memory_mib > 256, "{host:?}");
        assert!(host.cpu_logical_cores > 0, "{host:?}");
    }

    #[test]
    fn a_mac_with_16_gb_counts_as_one() {
        let mut host = HostFacts::read();
        for (mib, gb) in [(8 * 1024, 8), (16 * 1024, 16), (16 * 1024 - 200, 16)] {
            host.total_memory_mib = mib;
            assert_eq!(host.for_builds().memory_gb, gb);
        }
    }
}
