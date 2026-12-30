//! A place that is made up. Nothing is locked in here and no image is fetched: it is for tests, of the line and
//! of the worker, and is in no release.
//!
//! The program in it answers every request with 200, the method, the path and the body, in one text; with 503
//! on every path until it is ready. What the image is called decides the rest:
//!
//! * `missing`: the image cannot be fetched
//! * `broken`: it does not start
//! * `short`: it ends by itself with the code 3, a moment after it was started
//! * `greedy`: the same, because it wanted more memory
//!
//! For the door for AI it answers two paths as a model does: `POST /v1/chat/completions` with the last message
//! as the answer, also as a stream, and `POST /v1/audio/transcriptions` with a sound of 14 seconds.
//!
//! `/headers/<n>` has n KB of headers in its answer, as HTTP/2 counts them, in pieces of 4 KB.

use std::collections::HashMap;
use std::convert::Infallible;
use std::sync::atomic::{AtomicU32, Ordering::SeqCst};
use std::sync::Arc;
use std::time::Duration;

use async_trait::async_trait;
use bytes::{BufMut, Bytes, BytesMut};
use http_body_util::{BodyExt, Full};
use hyper::body::Incoming;
use hyper::{Request, Response};
use hyper_util::rt::TokioIo;
use parking_lot::Mutex;
use serde_json::{json, Value};
use tokio::sync::watch;
use tokio::time::Instant;

use crate::order::{Offer, Order, Processor, RunId};
use crate::place::{Exit, Log, Place, Stream, Trouble};

/// See the top of this file.
#[derive(Debug)]
pub struct MadeUp {
    /// How long a program takes from its start until it is ready.
    pub ready_after: Duration,
    /// ioGrid's own models that it could begin with.
    pub ai: Vec<String>,
    /// How often it was told to tidy up.
    pub tidied: AtomicU32,
    runs: Mutex<HashMap<RunId, Run>>,
}

#[derive(Debug, Clone)]
struct Run {
    port: u16,
    ready_at: Instant,
    log: Arc<Mutex<BytesMut>>,
    /// `Some` when it is over.
    exit: watch::Sender<Option<Exit>>,
}

impl MadeUp {
    /// An empty place.
    pub fn new(ready_after: Duration) -> Self {
        Self {
            ready_after,
            ai: Vec::new(),
            tidied: AtomicU32::default(),
            runs: Mutex::new(HashMap::new()),
        }
    }

    fn run(&self, id: &RunId) -> Result<Run, Trouble> {
        self.runs.lock().get(id).cloned().ok_or(Trouble::Gone)
    }
}

fn end(run: &Run, exit: Exit) {
    run.exit.send_if_modified(|e| {
        let first = e.is_none();
        if first {
            *e = Some(exit);
        }
        first
    });
}

#[async_trait]
impl Place for MadeUp {
    fn name(&self) -> &'static str {
        "made up"
    }

    async fn offer(&self) -> Result<Offer, String> {
        Ok(Offer {
            processor: Processor::Amd64,
            cpus: 4,
            memory_mib: 8192,
            card_memory_mib: 0,
            disk_mib: 20_000,
            internet: true,
            ai: self.ai.clone(),
            only_ends: false,
        })
    }

    async fn tidy(&self) {
        self.tidied.fetch_add(1, SeqCst);
    }

    async fn prepare(&self, order: &Order) -> Result<(), Trouble> {
        if order.image.contains("missing") {
            return Err(Trouble::Image("the registry does not know it".into()));
        }
        assert!(!order.image.contains("fault"), "a fault of ours");
        Ok(())
    }

    async fn start(&self, order: &Order) -> Result<(), Trouble> {
        if order.image.contains("broken") {
            return Err(Trouble::Start("there is no such command".into()));
        }
        let run = Run {
            port: order.port,
            ready_at: Instant::now() + self.ready_after,
            log: Arc::default(),
            exit: watch::Sender::new(None),
        };
        run.log.lock().put_slice(b"started\n");
        let memory = order.image.contains("greedy");
        if memory || order.image.contains("short") {
            let (run, after) = (run.clone(), self.ready_after);
            tokio::spawn(async move {
                tokio::time::sleep(after).await;
                let code = if memory { 137 } else { 3 };
                end(&run, Exit { code, memory });
            });
        }
        self.runs.lock().insert(order.run_id.clone(), run);
        Ok(())
    }

    async fn connect(&self, run: &RunId, port: u16) -> Result<Box<dyn Stream>, Trouble> {
        let run = self.run(run)?;
        if run.exit.borrow().is_some() {
            return Err(Trouble::Gone);
        }
        if port != run.port {
            return Err(Trouble::Here("nothing listens there".into()));
        }
        let (ours, its) = tokio::io::duplex(64 << 10);
        let mut over = run.exit.subscribe();
        tokio::spawn(async move {
            let answer = hyper::service::service_fn(move |r| answer(run.clone(), r));
            let serve = hyper::server::conn::http1::Builder::new()
                .serve_connection(TokioIo::new(its), answer);
            // A program that ends cuts what is open.
            tokio::select! {
                _ = serve => {}
                _ = over.wait_for(Option::is_some) => {}
            }
        });
        Ok(Box::new(ours))
    }

    async fn ended(&self, run: &RunId) -> Result<Exit, Trouble> {
        let mut over = self.run(run)?.exit.subscribe();
        let exit = over.wait_for(Option::is_some).await;
        exit.ok().and_then(|e| *e).ok_or(Trouble::Gone)
    }

    async fn log(&self, run: &RunId, from: u64) -> Result<Log, Trouble> {
        let run = self.run(run)?;
        let all = run.log.lock().clone().freeze();
        let from = usize::try_from(from).unwrap_or(usize::MAX).min(all.len());
        Ok(Log {
            bytes: all.slice(from..),
            next: all.len() as u64,
        })
    }

    async fn stop(&self, run: &RunId, _grace: Duration) -> Result<(), Trouble> {
        if let Ok(run) = self.run(run) {
            let code = 143;
            end(
                &run,
                Exit {
                    code,
                    memory: false,
                },
            );
        }
        Ok(())
    }

    async fn clean(&self, run: &RunId) -> Result<(), Trouble> {
        self.stop(run, Duration::ZERO).await?;
        self.runs.lock().remove(run);
        Ok(())
    }

    async fn leftovers(&self) -> Result<Vec<RunId>, Trouble> {
        Ok(self.runs.lock().keys().cloned().collect())
    }
}

async fn answer(run: Run, r: Request<Incoming>) -> Result<Response<Full<Bytes>>, Infallible> {
    let ready = Instant::now() >= run.ready_at;
    let path = r.uri().path().to_owned();
    let mut text = BytesMut::from(format!("{} {}\n", r.method(), r.uri()).as_bytes());
    run.log.lock().put_slice(&text);
    let body = r.into_body().collect().await;
    let body = body.map(|b| b.to_bytes()).unwrap_or_default();
    let mut answer = match path.as_str() {
        "/v1/chat/completions" => Response::new(Full::new(as_a_chat(&body).into())),
        "/v1/audio/transcriptions" => Response::new(Full::new(as_a_transcript().into())),
        _ => {
            text.put(body);
            Response::new(Full::new(text.freeze()))
        }
    };
    let large = path.strip_prefix("/headers/").map(str::parse::<usize>);
    for _ in 0..large.and_then(Result::ok).unwrap_or(0) / 4 {
        let value = "x".repeat(4096 - 32 - "x-large".len());
        let headers = answer.headers_mut();
        headers.append("x-large", value.parse().expect("only letters"));
    }
    if !ready {
        *answer.status_mut() = hyper::StatusCode::SERVICE_UNAVAILABLE;
    }
    Ok(answer)
}

/// As the server of llama.cpp answers. The question has 1,200 tokens and the answer 300, whatever they are.
fn as_a_chat(body: &[u8]) -> String {
    let question: Value = serde_json::from_slice(body).unwrap_or_default();
    let words = question["messages"]
        .as_array()
        .and_then(|m| m.last()?["content"].as_str())
        .unwrap_or_default();
    let usage = json!({"prompt_tokens": 1200, "completion_tokens": 300, "total_tokens": 1500});
    let mut whole = json!({"id": "made-up", "object": "chat.completion", "created": 1, "model": question["model"]});
    if question["stream"] != true {
        let message = json!({"role": "assistant", "content": words});
        whole["choices"] = json!([{"index": 0, "message": message, "finish_reason": "stop"}]);
        whole["usage"] = usage;
        return whole.to_string();
    }
    whole["object"] = json!("chat.completion.chunk");
    let mut events = String::new();
    for word in words.split_inclusive(' ') {
        whole["choices"] = json!([{"index": 0, "delta": {"content": word}, "finish_reason": null}]);
        events += &format!("data: {whole}\n\n");
    }
    whole["choices"] = json!([]);
    whole["usage"] = usage;
    events + &format!("data: {whole}\n\ndata: [DONE]\n\n")
}

fn as_a_transcript() -> String {
    let word = |word, start, end| json!({"word": word, "start": start, "end": end});
    json!({
        "task": "transcribe", "language": "en", "duration": 14.0, "text": "hello there",
        "words": [word("hello", 0.2, 0.6), word("there", 0.7, 1.1)],
        "segments": [{"id": 0, "start": 0.2, "end": 1.1, "text": "hello there"}],
    })
    .to_string()
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::place::is_ready;
    use crate::{Body, Door, OpenDoor};

    fn order(image: &str, run: char) -> Order {
        serde_json::from_value(serde_json::json!({
            "run_id": run.to_string().repeat(32), "program_id": "p", "copy": 1, "image": image, "processor": "amd64",
            "cpus": 1, "memory_mib": 512, "card_memory_mib": 0, "ends_after_secs": 0, "port": 8080, "ready": "/health",
        }))
        .unwrap()
    }

    fn body(text: &'static str) -> Body {
        Full::new(Bytes::from(text)).map_err(|e| match e {}).boxed()
    }

    #[tokio::test(start_paused = true)]
    async fn a_run_from_its_start_to_its_end() {
        let place = Arc::new(MadeUp::new(Duration::from_secs(2)));
        let order = order("web", 'a');
        let run = &order.run_id;
        assert!(matches!(
            is_ready(place.as_ref(), &order).await,
            Err(Trouble::Gone)
        ));
        place.prepare(&order).await.unwrap();
        place.start(&order).await.unwrap();
        assert!(!is_ready(place.as_ref(), &order).await.unwrap());
        tokio::time::sleep(Duration::from_secs(3)).await;
        assert!(is_ready(place.as_ref(), &order).await.unwrap());

        let door = OpenDoor {
            place: place.clone(),
            port: Box::new(|_| Some(8080)),
        };
        let ask = Request::post("/a?b=c").body(body("hello")).unwrap();
        let answer = door.request(run, ask).await.unwrap();
        let text = answer.into_body().collect().await.unwrap().to_bytes();
        assert_eq!(text, "POST /a?b=c\nhello");

        let question = r#"{"model": "m", "stream": true, "messages": [{"role": "user", "content": "one two"}]}"#;
        let ask = Request::post("/v1/chat/completions")
            .body(body(question))
            .unwrap();
        let answer = door.request(run, ask).await.unwrap();
        let text = answer.into_body().collect().await.unwrap().to_bytes();
        let text = String::from_utf8(text.to_vec()).unwrap();
        assert!(
            text.contains(r#""delta":{"content":"two"}"#) && text.ends_with("data: [DONE]\n\n"),
            "{text}"
        );

        let first = place.log(run, 0).await.unwrap();
        assert!(first.bytes.starts_with(b"started\n"));
        let rest = place.log(run, first.next).await.unwrap();
        assert_eq!(
            rest,
            Log {
                bytes: Bytes::new(),
                next: first.next
            }
        );

        place.stop(run, Duration::from_secs(10)).await.unwrap();
        assert_eq!(place.ended(run).await.unwrap().code, 143);
        let late = Request::get("/").body(body("")).unwrap();
        assert!(matches!(door.request(run, late).await, Err(Trouble::Gone)));
        assert_eq!(place.leftovers().await.unwrap(), std::slice::from_ref(run));
        for _ in 0..2 {
            place.clean(run).await.unwrap();
        }
        assert!(place.leftovers().await.unwrap().is_empty());
    }

    #[tokio::test(start_paused = true)]
    async fn what_goes_wrong_has_its_reason() {
        let place = MadeUp::new(Duration::from_secs(1));
        let missing = place.prepare(&order("missing", 'a')).await;
        assert!(matches!(missing, Err(Trouble::Image(_))));
        let broken = place.start(&order("broken", 'b')).await;
        assert!(matches!(broken, Err(Trouble::Start(_))));
        for (image, run, code, memory) in [("short", 'c', 3, false), ("greedy", 'd', 137, true)] {
            let order = order(image, run);
            place.start(&order).await.unwrap();
            let exit = place.ended(&order.run_id).await.unwrap();
            assert_eq!(exit, Exit { code, memory });
        }
    }
}
