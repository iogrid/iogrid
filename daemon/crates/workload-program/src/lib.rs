//! A customer's own program on this computer (docs/adr/0014, docs/contracts/programs-v1.md).
//!
//! * [`order`]: what the service says and what this computer answers.
//! * [`place`]: the [`Place`] in which a program is locked. Each system has its own: gVisor and KVM on
//!   Linux, WSL containers on Windows, Tart on a Mac. The order never says which.
//! * [`Door`]: how a request comes to a run. The line (`iogrid-line`) asks it.
//! * `made_up`: a place for tests, with the feature of that name.
//! * [`poll`] and [`worker`]: ask the service for programs, run them in a place, and say how it is with them.
//! * `fetch`: brings an image here, for each place that has none that does it.
//! * `gvisor`, `host` and `socket`: the place on Linux, the service of root that has it, and the way there.
//! * `mac`: the place on a Mac.

#[cfg(unix)]
// The place on a Mac uses less of it than the one on Linux.
#[cfg_attr(not(target_os = "linux"), allow(dead_code))]
mod fetch;
#[cfg(target_os = "linux")]
pub mod gvisor;
#[cfg(target_os = "linux")]
pub mod host;
#[cfg(unix)]
#[cfg_attr(not(target_os = "linux"), allow(dead_code))]
mod limits;
#[cfg(unix)]
pub mod mac;
#[cfg(any(test, feature = "made-up"))]
pub mod made_up;
pub mod order;
pub mod place;
pub mod poll;
#[cfg(target_os = "linux")]
pub mod socket;
pub mod worker;

pub use order::{End, Failure, Hidden, Offer, Order, Processor, Report, RunId, Stage, OWN_AI};
pub use place::{Exit, Log, OpenDoor, Place, PortOf, Stream, Trouble};

use async_trait::async_trait;
use bytes::Bytes;
use http_body_util::combinators::BoxBody;
use hyper::{Request, Response};

/// The error of a body that broke off.
pub type BodyError = Box<dyn std::error::Error + Send + Sync>;
/// A body in either direction.
pub type Body = BoxBody<Bytes, BodyError>;

/// Lets requests in to the programs that run here.
#[async_trait]
pub trait Door: Send + Sync + 'static {
    /// The answer of the customer's program to one request. It returns as soon as the answer begins. The
    /// path of the request is the one for the program. [`Trouble::Gone`] for a run that is not here or not
    /// ready.
    async fn request(&self, run: &RunId, request: Request<Body>)
        -> Result<Response<Body>, Trouble>;
}
