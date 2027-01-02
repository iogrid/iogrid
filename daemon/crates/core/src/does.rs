//! What this machine does for others and for its owner, for the programs that show it beside the clock: the menu of a Mac
//! (`installer/macos/statusbar`) and the sign of the VPN on Linux (`vpn/app/others_linux.go`). Both warn when it is not what
//! the person has seen there the last time, because any program in his account can have changed it. So whatever an owner
//! can switch on has a name here, and words there.

#[cfg(target_os = "linux")]
use std::{path::Path, sync::Arc};

use serde::{Deserialize, Serialize};

use crate::{sharing, DaemonConfig};

/// The names stay for ever: an older menu reads them too.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(default)]
pub(crate) struct Does {
    iphone: bool,
    android: bool,
    connection: bool,
    /// ioGrid's AI models.
    programs: bool,
    /// Customers' programs beside them.
    programs_of_others: bool,
    /// Help with signing in, and whether for other people too. Only a Mac has that.
    pub(crate) help: bool,
    pub(crate) help_others: bool,
    /// People at the VPN go out through this home.
    share_internet: bool,
    own_devices: bool,
}

impl Does {
    /// What the owner has switched on, whether it goes on right now or not.
    pub(crate) fn of(config: &DaemonConfig) -> Self {
        Self {
            iphone: config.ios_runner != iogrid_workload_ios::RunnerChoice::Off,
            android: config.android_builds,
            connection: config.share_connection,
            programs: config.programs,
            programs_of_others: config.programs && config.programs_of_others,
            help: false,
            help_others: false,
            share_internet: sharing::chosen(&config.state_dir),
            own_devices: iogrid_line::own_devices::chosen(&config.state_dir),
        }
    }
}

/// It reads what the owner has chosen each time. Where that cannot be read it says nothing at all: "all is off" would be a
/// change, and a menu warns of that.
#[cfg(target_os = "linux")]
pub(crate) fn whenever_asked(state_dir: &Path) -> iogrid_ui_bridge::DoesFn {
    let state_dir = state_dir.to_path_buf();
    Arc::new(move || {
        let config = DaemonConfig::read(&state_dir).ok();
        serde_json::json!(config.map(|config| Does::of(&config)))
    })
}
