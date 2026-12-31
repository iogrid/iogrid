//! How a Mac gets a new version of iogridd without its owner (docs/adr/0012). What is the same on
//! every system stands in `iogrid-update`; launchd starts the job of root ([`crate::update_host`])
//! when iogridd has written what it wants, and with the Mac.

use std::path::{Path, PathBuf};

pub use iogrid_update::{said, want, Said, Step, Version, Wish, PROGRAM, WISH};

use crate::service::PUBLIC;

/// Where root says how far it is.
pub fn said_file() -> PathBuf {
    Path::new(PUBLIC).join("update.json")
}
