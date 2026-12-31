//! Two places on one Mac: ours for our own models, and the virtual machines for customers' own programs. The
//! image of an order says which one it is for; from then on its run stays there.

use std::collections::HashSet;
use std::sync::Arc;
use std::time::Duration;

use async_trait::async_trait;
use iogrid_workload_program::{Exit, Log, Offer, Order, Place, RunId, Stream, Trouble};
use parking_lot::Mutex;

/// Both of them. A Mac without virtual machines has only the first.
pub struct Both {
    ai: Arc<dyn Place>,
    programs: Option<Arc<dyn Place>>,
    /// The runs that are with `ai`.
    runs: Mutex<HashSet<RunId>>,
    /// Why the machines could give nothing the last time.
    why_none: Mutex<Option<String>>,
}

impl Both {
    /// `ai` gets the orders for our own models, `programs` all others.
    pub fn new(ai: Arc<dyn Place>, programs: Option<Arc<dyn Place>>) -> Self {
        Self {
            ai,
            programs,
            runs: Mutex::default(),
            why_none: Mutex::default(),
        }
    }

    /// Why no customer's program could come when this Mac was asked the last time, for its owner. The service
    /// hears only what the Mac has.
    pub fn why_no_programs(&self) -> Option<String> {
        self.why_none.lock().clone()
    }

    fn of(&self, run: &RunId) -> Result<&Arc<dyn Place>, Trouble> {
        if self.runs.lock().contains(run) {
            return Ok(&self.ai);
        }
        self.programs.as_ref().ok_or(Trouble::Gone)
    }
}

#[async_trait]
impl Place for Both {
    fn name(&self) -> &'static str {
        match &self.programs {
            Some(programs) => programs.name(),
            None => self.ai.name(),
        }
    }

    /// What the machines can give, and the models. Why it is nothing the machines know better.
    async fn offer(&self) -> Result<Offer, String> {
        let ai = self.ai.offer().await;
        let Some(programs) = &self.programs else {
            return ai;
        };
        let offer = programs.offer().await;
        *self.why_none.lock() = offer.as_ref().err().cloned();
        match (offer, ai) {
            (Ok(offer), Ok(ai)) => Ok(Offer { ai: ai.ai, ..offer }),
            (Err(_), Ok(ai)) => Ok(ai),
            (other, Err(_)) => other,
        }
    }

    async fn tidy(&self) {
        if let Some(programs) = &self.programs {
            programs.tidy().await;
        }
    }

    async fn prepare(&self, order: &Order) -> Result<(), Trouble> {
        if order.own_ai().is_some() {
            self.runs.lock().insert(order.run_id.clone());
        }
        match self.of(&order.run_id) {
            Ok(place) => place.prepare(order).await,
            Err(_) => Err(Trouble::Here(
                "this Mac runs only ioGrid's own models".into(),
            )),
        }
    }

    async fn start(&self, order: &Order) -> Result<(), Trouble> {
        self.of(&order.run_id)?.start(order).await
    }

    async fn connect(&self, run: &RunId, port: u16) -> Result<Box<dyn Stream>, Trouble> {
        self.of(run)?.connect(run, port).await
    }

    async fn ended(&self, run: &RunId) -> Result<Exit, Trouble> {
        self.of(run)?.ended(run).await
    }

    async fn log(&self, run: &RunId, from: u64) -> Result<Log, Trouble> {
        self.of(run)?.log(run, from).await
    }

    async fn stop(&self, run: &RunId, grace: Duration) -> Result<(), Trouble> {
        match self.of(run) {
            Ok(place) => place.stop(run, grace).await,
            Err(_) => Ok(()),
        }
    }

    async fn clean(&self, run: &RunId) -> Result<(), Trouble> {
        if let Ok(place) = self.of(run) {
            place.clean(run).await?;
        }
        self.runs.lock().remove(run);
        Ok(())
    }

    async fn leftovers(&self) -> Result<Vec<RunId>, Trouble> {
        let ours = self.ai.leftovers().await?;
        self.runs.lock().extend(ours.iter().cloned());
        let theirs = match &self.programs {
            Some(programs) => programs.leftovers().await?,
            None => Vec::new(),
        };
        Ok([ours, theirs].concat())
    }
}

#[cfg(test)]
mod tests {
    use bytes::Bytes;
    use iogrid_workload_program::{Processor, OWN_AI};

    use super::*;

    /// One that writes down who was asked for what.
    struct Named(&'static str, Result<Offer, String>, Mutex<Vec<String>>);

    impl Named {
        fn new(name: &'static str, offer: Result<Offer, String>) -> Arc<Self> {
            Arc::new(Self(name, offer, Mutex::default()))
        }
        fn heard(&self, what: &str) {
            self.2.lock().push(what.into());
        }
    }

    #[async_trait]
    impl Place for Named {
        fn name(&self) -> &'static str {
            self.0
        }
        async fn offer(&self) -> Result<Offer, String> {
            self.1.clone()
        }
        async fn prepare(&self, _: &Order) -> Result<(), Trouble> {
            self.heard("prepare");
            Ok(())
        }
        async fn start(&self, _: &Order) -> Result<(), Trouble> {
            self.heard("start");
            Ok(())
        }
        async fn connect(&self, _: &RunId, _: u16) -> Result<Box<dyn Stream>, Trouble> {
            self.heard("connect");
            Ok(Box::new(tokio::io::empty()))
        }
        async fn ended(&self, _: &RunId) -> Result<Exit, Trouble> {
            Err(Trouble::Gone)
        }
        async fn log(&self, _: &RunId, next: u64) -> Result<Log, Trouble> {
            let bytes = Bytes::from_static(self.0.as_bytes());
            Ok(Log { bytes, next })
        }
        async fn stop(&self, _: &RunId, _: Duration) -> Result<(), Trouble> {
            self.heard("stop");
            Ok(())
        }
        async fn clean(&self, _: &RunId) -> Result<(), Trouble> {
            self.heard("clean");
            Ok(())
        }
        async fn tidy(&self) {
            self.heard("tidy");
        }
        async fn leftovers(&self) -> Result<Vec<RunId>, Trouble> {
            Ok(vec![run(if self.0 == "native" { 8 } else { 9 })])
        }
    }

    fn run(n: u8) -> RunId {
        RunId::try_from(format!("{n:032x}")).unwrap()
    }

    fn order(n: u8, image: &str) -> Order {
        serde_json::from_value(serde_json::json!({
            "run_id": run(n), "program_id": run(1), "copy": 1, "image": image, "image_mib": 1, "processor": "arm64",
            "cpus": 1, "memory_mib": 512, "card_memory_mib": 0, "ends_after_secs": 0, "port": 8080, "ready": "/health",
        }))
        .unwrap()
    }

    fn offer(cpus: u32, ai: &[&str]) -> Offer {
        Offer {
            processor: Processor::Arm64,
            cpus,
            memory_mib: cpus * 1024,
            card_memory_mib: 0,
            disk_mib: 0,
            internet: cpus > 0,
            ai: ai.iter().map(|m| (*m).into()).collect(),
            only_ends: false,
        }
    }

    #[tokio::test]
    async fn each_order_goes_to_its_own_place() {
        let (ai, tart) = (
            Named::new("native", Ok(offer(0, &["zonos3-mini"]))),
            Named::new("tart", Ok(offer(2, &[]))),
        );
        let both = Both::new(ai.clone(), Some(tart.clone()));
        both.tidy().await;
        assert_eq!(std::mem::take(&mut *tart.2.lock()), ["tidy"]);
        let (ours, theirs) = (
            order(2, &format!("{OWN_AI}zonos3-mini")),
            order(3, "docker.io/x/y"),
        );
        for o in [&ours, &theirs] {
            both.prepare(o).await.unwrap();
            both.start(o).await.unwrap();
            both.connect(&o.run_id, 8080).await.unwrap();
            both.stop(&o.run_id, Duration::ZERO).await.unwrap();
        }
        assert_eq!(both.log(&run(2), 0).await.unwrap().bytes, "native");
        assert_eq!(both.log(&run(3), 0).await.unwrap().bytes, "tart");
        for o in [&ours, &theirs] {
            both.clean(&o.run_id).await.unwrap();
        }
        let all = ["prepare", "start", "connect", "stop", "clean"];
        assert_eq!(*ai.2.lock(), all);
        assert_eq!(*tart.2.lock(), all);
        // What an earlier start has left is cleaned where it is.
        assert_eq!(both.leftovers().await.unwrap(), [run(8), run(9)]);
        both.clean(&run(8)).await.unwrap();
        both.clean(&run(9)).await.unwrap();
        assert!(ai.2.lock().len() == 6 && tart.2.lock().len() == 6);
    }

    #[tokio::test]
    async fn what_a_mac_offers() {
        let no = |why: &str| Err::<Offer, _>(why.to_string());
        for (ai, tart, both) in [
            (
                Ok(offer(0, &["zonos3-mini"])),
                Some(Ok(offer(2, &[]))),
                Ok(offer(2, &["zonos3-mini"])),
            ),
            (
                Ok(offer(0, &["zonos3-mini"])),
                Some(no("a build")),
                Ok(offer(0, &["zonos3-mini"])),
            ),
            (
                no("nothing here"),
                Some(Ok(offer(2, &[]))),
                Ok(offer(2, &[])),
            ),
            (no("nothing here"), Some(no("a build")), no("a build")),
            (no("nothing here"), None, no("nothing here")),
        ] {
            let tart = tart.map(|t| Named::new("tart", t) as Arc<dyn Place>);
            let place = Both::new(Named::new("native", ai), tart);
            assert_eq!(place.offer().await, both);
        }
    }

    #[tokio::test]
    async fn a_mac_without_machines_takes_no_program_of_a_customer() {
        let both = Both::new(Named::new("native", Ok(offer(0, &["zonos3-mini"]))), None);
        let order = order(3, "docker.io/x/y");
        assert!(matches!(both.prepare(&order).await, Err(Trouble::Here(_))));
        assert!(matches!(both.start(&order).await, Err(Trouble::Gone)));
        both.stop(&order.run_id, Duration::ZERO).await.unwrap();
        both.clean(&order.run_id).await.unwrap();
    }
}
