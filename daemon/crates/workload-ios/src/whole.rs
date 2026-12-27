//! All of this Mac for something that is no virtual machine: ioGrid's own programs for AI, which run natively
//! (docs/adr/0019). They have all of it or nothing, and they go when a build, a phone or the making of an image
//! needs it.

use std::sync::Arc;

use tokio::sync::watch;

use crate::build_poller::InRoom;
use crate::images::Lock;
use crate::Runner;

/// This Mac, beside its builds and phones.
#[derive(Clone)]
pub struct WholeMac(Arc<Runner>);

/// All of it, as long as this value is there.
pub struct Whole {
    runner: Arc<Runner>,
    /// A build or a phone waits for its place.
    wanted: watch::Receiver<bool>,
    _room: InRoom,
    /// As each virtual machine has it: until it is free, nobody makes an image, in no program of this Mac.
    _vm: Lock,
}

impl WholeMac {
    /// The Mac of this runner.
    pub fn beside(runner: &Arc<Runner>) -> Self {
        Self(Arc::clone(runner))
    }

    /// Whether [`WholeMac::enter`] would give it now.
    pub fn is_free(&self) -> bool {
        self.0.why_none().is_none() && self.0.tart.images.job().is_none() && self.0.room.is_empty()
    }

    /// Takes it, or gives `None` while something else has a part of it.
    pub fn enter(&self) -> Option<Whole> {
        if !self.is_free() {
            return None;
        }
        let vm = self.0.tart.images.place_for_a_build().ok()?;
        let (room, wanted) = self.0.room.try_all()?;
        Some(Whole {
            runner: Arc::clone(&self.0),
            wanted,
            _room: room,
            _vm: vm,
        })
    }
}

impl Whole {
    /// Returns when something that comes first waits for it.
    pub async fn leaves(&self) {
        let images = &self.runner.tart.images;
        let image = async {
            while images.job().is_none() {
                tokio::time::sleep(images.limits.pause).await;
            }
        };
        let mut wanted = self.wanted.clone();
        tokio::select! {
            _ = wanted.wait_for(|w| *w) => {}
            () = image => {}
        }
    }
}
