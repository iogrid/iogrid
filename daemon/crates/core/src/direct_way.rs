//! The direct way to the programs on this computer (docs/adr/0016). It is off until the owner switches it on, for a
//! customer then learns the address of this computer on the internet.
#![cfg_attr(
    not(any(target_os = "linux", all(target_os = "macos", target_arch = "aarch64"))),
    allow(dead_code)
)]

use std::sync::Arc;

use iogrid_direct::{Config, Home, Port};
use iogrid_workload_program::Door;

/// The door for the line, with the direct way beside it if that is on. Without one everything goes over the line as
/// before, so a fault here is no reason to serve nobody.
pub(crate) fn beside<P: Port>(on: bool, door: Arc<P>) -> Arc<dyn Door> {
    if !on {
        return door;
    }
    match Home::start(door.clone(), Config::default()) {
        Ok(home) => home.beside(),
        Err(e) => {
            tracing::warn!(error = %e, "there is no direct way to the programs here, they are served over the line");
            door
        }
    }
}

#[cfg(test)]
mod tests {
    use async_trait::async_trait;
    use bytes::Bytes;
    use http_body_util::{BodyExt, Empty};
    use hyper::{Request, Response};
    use iogrid_workload_program::{Body, RunId, Stream, Trouble};

    use super::*;

    struct Nothing;

    #[async_trait]
    impl Door for Nothing {
        async fn request(&self, _: &RunId, _: Request<Body>) -> Result<Response<Body>, Trouble> {
            Err(Trouble::Gone)
        }
    }

    #[async_trait]
    impl Port for Nothing {
        async fn connect(&self, _: &RunId) -> Result<Box<dyn Stream>, Trouble> {
            Err(Trouble::Gone)
        }
    }

    #[tokio::test]
    async fn it_is_there_only_when_it_is_on() {
        let run = RunId::try_from("0123456789abcdef0123456789abcdef".to_owned()).unwrap();
        let nothing = || -> Body { Empty::<Bytes>::new().map_err(|e| match e {}).boxed() };
        let off = beside(false, Arc::new(Nothing));
        assert!(off.direct(&run, nothing()).await.is_none());
        let on = beside(true, Arc::new(Nothing));
        let answer = on.direct(&run, nothing()).await.unwrap();
        assert_eq!(answer.status(), 400); // nobody has introduced himself
        assert!(on.request(&run, Request::new(nothing())).await.is_err());
    }
}
