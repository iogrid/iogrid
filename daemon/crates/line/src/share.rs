//! The line of a computer is one for all of it, and a second one would end the first. So customers' programs do not open
//! it: they get a [`Share`] of it, and [`own_devices::keep`](crate::own_devices::keep) holds it for everybody.

use std::sync::Arc;

use async_trait::async_trait;
use hyper::{Request, Response};
use iogrid_workload_program::{Body, Door, RunId, Trouble};
use parking_lot::RwLock;
use tokio::sync::watch;

use crate::own_devices::Others;
use crate::Helping;

/// The line as customers' programs see it.
#[derive(Clone)]
pub struct Share {
    door: Arc<Later>,
    want: watch::Sender<bool>,
    stands: watch::Receiver<bool>,
}

/// The door of the programs, while there are some.
#[derive(Default)]
struct Later(RwLock<Option<Arc<dyn Door>>>);

#[async_trait]
impl Door for Later {
    async fn request(
        &self,
        run: &RunId,
        request: Request<Body>,
    ) -> Result<Response<Body>, Trouble> {
        let door = self.0.read().clone();
        match door {
            Some(door) => door.request(run, request).await,
            None => Err(Trouble::Gone),
        }
    }
}

impl Share {
    /// `stands` says whether the line stands, and `help` where this computer helps with signing in. The second half
    /// is for whoever holds the line.
    pub fn new(
        stands: watch::Receiver<bool>,
        help: Option<watch::Receiver<Option<Helping>>>,
    ) -> (Self, Others) {
        let door = Arc::new(Later::default());
        let (want, wanted) = watch::channel(false);
        let others = Others {
            door: door.clone(),
            want: wanted,
            help,
        };
        (Self { door, want, stands }, others)
    }

    /// Whether the line stands. Only then a program may be asked for.
    pub fn stands(&self) -> watch::Receiver<bool> {
        self.stands.clone()
    }

    /// Wants the line and lets the requests for programs in at the door, until `end` is true.
    pub async fn serves(&self, door: Arc<dyn Door>, mut end: watch::Receiver<bool>) {
        /// Also when the programs break off in the middle, nobody wants the line for them any more.
        struct Ends<'a>(&'a Share);
        impl Drop for Ends<'_> {
            fn drop(&mut self) {
                self.0.want.send_replace(false);
                *self.0.door.0.write() = None;
            }
        }
        *self.door.0.write() = Some(door);
        self.want.send_replace(true);
        let _ends = Ends(self);
        // An error: whoever could have said it is gone.
        let _ = end.wait_for(|end| *end).await;
    }
}

#[cfg(test)]
mod tests {
    use http_body_util::{BodyExt, Empty};

    use super::*;

    struct Program;

    #[async_trait]
    impl Door for Program {
        async fn request(&self, _: &RunId, _: Request<Body>) -> Result<Response<Body>, Trouble> {
            Err(Trouble::Start("it is this one".into()))
        }
    }

    #[tokio::test]
    async fn programs_have_the_line_while_they_run() {
        let (share, mut others) = Share::new(watch::channel(false).1, None);
        let door = others.door.clone();
        let asks = || async {
            let run = RunId::try_from("0".repeat(32)).unwrap();
            let nothing = Empty::new().map_err(|e| match e {}).boxed();
            door.request(&run, Request::new(nothing)).await.unwrap_err()
        };
        assert!(!*others.want.borrow() && matches!(asks().await, Trouble::Gone));
        let (end, ends) = watch::channel(false);
        let programs = tokio::spawn(async move {
            share.serves(Arc::new(Program), ends).await;
            share
        });
        others.want.wait_for(|want| *want).await.unwrap();
        assert!(matches!(asks().await, Trouble::Start(_)));
        end.send_replace(true);
        let share = programs.await.unwrap();
        assert!(!*others.want.borrow() && matches!(asks().await, Trouble::Gone));

        // They break off, and nobody has said the end.
        let (_end, ends) = watch::channel(false);
        let programs = tokio::spawn(async move { share.serves(Arc::new(Program), ends).await });
        others.want.wait_for(|want| *want).await.unwrap();
        programs.abort();
        assert!(programs.await.is_err());
        assert!(!*others.want.borrow() && matches!(asks().await, Trouble::Gone));
    }
}
