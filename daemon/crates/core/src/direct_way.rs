//! The direct way to the programs on this computer (docs/adr/0016). It is off until the owner says how it may be, for
//! on a direct connection a customer learns the address of this computer on the internet.
#![cfg_attr(
    not(any(target_os = "linux", all(target_os = "macos", target_arch = "aarch64"))),
    allow(dead_code)
)]

use std::sync::Arc;

use iogrid_direct::{Config, Home, Port};
use iogrid_workload_program::Door;
use serde::{Deserialize, Serialize};

/// How customers may reach the programs on this computer.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize, clap::ValueEnum)]
#[serde(rename_all = "lowercase")]
pub enum DirectWay {
    /// As before: through ioGrid's servers, which take each request and pass it on
    #[default]
    Off,
    /// Encrypted from the customer to this computer, always over ioGrid's servers. No customer learns your address
    Hidden,
    /// Encrypted the same way, and without ioGrid's servers in between where the routers let it. It is quicker, and
    /// the customers learn the address of your internet connection
    On,
}

/// The door for the line, with the direct way beside it if that is on. Without one everything goes over the line as
/// before, so a fault here is no reason to serve nobody.
pub(crate) fn beside<P: Port>(way: DirectWay, door: Arc<P>) -> Arc<dyn Door> {
    let config = match way {
        DirectWay::Off => return door,
        DirectWay::Hidden => Config {
            ask_router: false,
            hidden: true,
        },
        DirectWay::On => Config::default(),
    };
    match Home::start(door.clone(), config) {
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
        let off = beside(DirectWay::Off, Arc::new(Nothing));
        assert!(off.direct(&run, nothing()).await.is_none());
        for way in [DirectWay::Hidden, DirectWay::On] {
            let on = beside(way, Arc::new(Nothing));
            let answer = on.direct(&run, nothing()).await.unwrap();
            assert_eq!(answer.status(), 400); // nobody has introduced himself
            assert!(on.request(&run, Request::new(nothing())).await.is_err());
        }
    }

    /// What the owner has chosen reaches the end that keeps it.
    #[tokio::test]
    async fn a_hidden_computer_says_so() {
        let run = RunId::try_from("0123456789abcdef0123456789abcdef".to_owned()).unwrap();
        for (way, says) in [(DirectWay::Hidden, true), (DirectWay::On, false)] {
            let (word, (up, body)) = (br#"{"t":"open","cert":"YQ=="}"#, open_body());
            let record = [&[0, 0, word.len() as u8][..], word].concat();
            up.send(record.into()).unwrap();
            let answer = beside(way, Arc::new(Nothing)).direct(&run, body).await;
            let first = answer.unwrap().into_body().frame().await.unwrap().unwrap();
            let ready = String::from_utf8_lossy(first.data_ref().unwrap()).into_owned();
            assert!(ready.contains("ready"), "{ready}");
            assert_eq!(ready.contains(r#""hidden":true"#), says, "{way:?}: {ready}");
        }
    }

    /// A body that stays open.
    fn open_body() -> (tokio::sync::mpsc::UnboundedSender<Bytes>, Body) {
        let (up, mut from) = tokio::sync::mpsc::unbounded_channel::<Bytes>();
        let frames = futures::stream::poll_fn(move |cx| {
            from.poll_recv(cx)
                .map(|b| b.map(|b| Ok(hyper::body::Frame::data(b))))
        });
        (up, http_body_util::StreamBody::new(frames).boxed())
    }
}
