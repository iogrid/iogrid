//! Questions of the person's own iPhone, which come over the same line as the requests to programs
//! (docs/contracts/sign-in-help-v1.md, section 7). What they mean is known to `iogrid-sign-in-help`.

use async_trait::async_trait;
use bytes::Bytes;
use http_body_util::{BodyExt, Full, Limited};
use hyper::header::{HeaderValue, CONTENT_TYPE};
use hyper::{Request, Response, StatusCode};
use iogrid_workload_program::Body;
use tokio::sync::watch;

use crate::Place;

/// The most that is read of a question. It may have 1 KB, and one that has more is told so.
const MOST: usize = 2 << 10;

/// What an iPhone wants.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Wish {
    /// To be let in.
    Join,
    /// An answer.
    Ask,
    /// To be let in at any Mac that helps other people (docs/contracts/sign-in-help-find-v1.md).
    LetIn,
}

/// That this computer helps, as its hello says it.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Helping {
    /// Where.
    pub place: Place,
    /// Whether other people than its own person too.
    pub others: bool,
}

/// What this computer says to it. It has no `Debug`.
pub struct Said {
    /// Of HTTP.
    pub status: u16,
    /// `application/json`, or bytes that only that iPhone can read.
    pub is_json: bool,
    /// All of it.
    pub body: Vec<u8>,
}

/// Helps the person of this computer with signing in.
#[async_trait]
pub trait Helps: Send + Sync + 'static {
    /// Where it is to be found, and `None` while it is switched off. A new line is opened with each change.
    fn place(&self) -> watch::Receiver<Option<Helping>>;
    /// Answers one question. `place` is the one that was asked for: it may be wrong.
    async fn answer(&self, wish: Wish, place: &str, question: &[u8]) -> Said;
}

/// Takes `/v1/help/<place>/join`, `/ask` or `/let-in` apart.
pub(crate) fn target<B>(request: &Request<B>) -> Option<(Wish, String)> {
    let rest = request.uri().path().strip_prefix("/v1/help/")?;
    let (place, wish) = rest.split_once('/')?;
    let wish = match wish {
        "join" => Wish::Join,
        "ask" => Wish::Ask,
        "let-in" => Wish::LetIn,
        _ => return None,
    };
    (request.method() == hyper::Method::POST).then(|| (wish, place.to_owned()))
}

pub(crate) async fn answer<B>(helps: &dyn Helps, wish: Wish, place: &str, body: B) -> Response<Body>
where
    B: hyper::body::Body<Data = Bytes> + Send,
    B::Error: Into<Box<dyn std::error::Error + Send + Sync>>,
{
    // What is too long or breaks off is as good as nothing, and nothing is no question.
    let question = Limited::new(body, MOST).collect().await;
    let question = question.map(|q| q.to_bytes()).unwrap_or_default();
    let said = helps.answer(wish, place, &question).await;
    let body = Full::new(Bytes::from(said.body)).map_err(|e| match e {});
    let mut answer = Response::new(body.boxed());
    *answer.status_mut() =
        StatusCode::from_u16(said.status).unwrap_or(StatusCode::INTERNAL_SERVER_ERROR);
    let kind = if said.is_json {
        "application/json"
    } else {
        "application/octet-stream"
    };
    answer
        .headers_mut()
        .insert(CONTENT_TYPE, HeaderValue::from_static(kind));
    answer
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_path_is_taken_apart() {
        let v: serde_json::Value = serde_json::from_str(include_str!(
            "../../../../docs/contracts/line-v1/vectors.json"
        ))
        .unwrap();
        let ask = |method: &str, path: &str| {
            let request = Request::builder().method(method).uri(path).body(());
            target(&request.unwrap())
        };
        let paths = v["help_paths"].as_array().unwrap();
        assert_eq!(paths.len(), 3);
        for p in paths {
            let text = |name: &str| p[name].as_str().unwrap();
            let wish = match text("wish") {
                "join" => Wish::Join,
                "ask" => Wish::Ask,
                _ => Wish::LetIn,
            };
            let line = text("line");
            assert_eq!(ask("POST", line), Some((wish, text("help").into())));
            assert_eq!(ask("GET", line), None);
            for wrong in [format!("{line}/"), format!("/{line}"), line.to_uppercase()] {
                assert_eq!(ask("POST", &wrong), None, "{wrong}");
            }
        }
        for wrong in ["/", "/v1/help/", "/v1/help/a", "/v1/help/a/b/ask"] {
            assert_eq!(ask("POST", wrong), None, "{wrong}");
        }
    }
}
