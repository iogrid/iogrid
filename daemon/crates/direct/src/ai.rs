//! Questions to an AI model on this computer. They are charged by their amount, so this end reads them: it
//! lets in only what it can count, and has the model say what it has used.

use std::convert::Infallible;
use std::sync::Arc;

use bytes::Bytes;
use http_body_util::{BodyExt, Empty, Full, Limited};
use hyper::body::Incoming;
use hyper::header::{self, HeaderName, HeaderValue};
use hyper::{Method, Request, Response, StatusCode};
use hyper_util::rt::TokioIo;
use iogrid_workload_program::Body;
use serde_json::{json, Map, Value};
use tokio::io::{AsyncRead, AsyncWrite};

use crate::count::{chat_units, speech_units, Counted, NoCredit, Rule};
use crate::session::Session;
use crate::Port;

const CHAT: &str = "/v1/chat/completions";
const SPEECH: &str = "/v1/audio/speech";

/// The number of a call, from the other end.
const CALL: HeaderName = HeaderName::from_static("iogrid-call");
/// Where this computer says that an answer is its own and not the model's.
const SAY: HeaderName = HeaderName::from_static("iogrid-direct");

/// The most of a question, as at the service.
const QUESTION: usize = 8 << 20;
/// Tokens of an answer when the customer names no limit.
const USUAL: u64 = 4096;

pub(crate) async fn serve<S>(session: Arc<Session>, door: Arc<dyn Port>, stream: S)
where
    S: AsyncRead + AsyncWrite + Unpin + Send + 'static,
{
    let answer = hyper::service::service_fn(move |r| {
        let (session, door) = (session.clone(), door.clone());
        async move { Ok::<_, Infallible>(answer(&session, door.as_ref(), r).await) }
    });
    let _ = hyper::server::conn::http1::Builder::new()
        .keep_alive(false)
        .serve_connection(TokioIo::new(stream), answer)
        .await;
}

/// An answer of this computer. The other end does not show it to its customer: it asks the service.
fn own(status: StatusCode, say: &'static str) -> Response<Body> {
    let mut r = Response::new(Empty::new().map_err(|e| match e {}).boxed());
    *r.status_mut() = status;
    r.headers_mut().insert(SAY, HeaderValue::from_static(say));
    r
}

async fn answer(session: &Session, door: &dyn Port, r: Request<Incoming>) -> Response<Body> {
    let path = r.uri().path().to_owned();
    if r.method() != Method::POST || (path != CHAT && path != SPEECH) {
        return own(StatusCode::NOT_FOUND, "path");
    }
    let call = r
        .headers()
        .get(CALL)
        .and_then(|c| c.to_str().ok()?.parse().ok());
    let Some(call) = call else {
        return own(StatusCode::BAD_REQUEST, "call");
    };
    let Ok(body) = Limited::new(r.into_body(), QUESTION).collect().await else {
        return own(StatusCode::PAYLOAD_TOO_LARGE, "size");
    };
    let body = body.to_bytes();
    let Ok(Value::Object(mut question)) = serde_json::from_slice(&body) else {
        return own(StatusCode::BAD_REQUEST, "question");
    };
    let (most, rule) = if path == SPEECH {
        let units = speech_units(question.get("input").and_then(Value::as_str).unwrap_or(""));
        (units, Rule::Speech { units })
    } else {
        let asked = body.len() as u64;
        let stream = question.get("stream").and_then(Value::as_bool);
        let rule = Rule::Chat {
            stream: stream.unwrap_or(false),
            asked,
        };
        (chat_units(asked, tokens(&question)), rule)
    };
    let mut call = match session.tally.begin(call, most) {
        Ok(call) if path == CHAT || call.most == most => call,
        Ok(_) | Err(NoCredit) => return own(StatusCode::PAYMENT_REQUIRED, "credit"),
    };
    if let Rule::Chat { stream, asked } = rule {
        let Some(tokens) = afford(call.most, asked, tokens(&question)) else {
            return own(StatusCode::PAYMENT_REQUIRED, "credit");
        };
        limit(&mut question, stream, tokens);
    }
    let question = Bytes::from(Value::Object(question).to_string());
    let request = Request::post(path)
        .header(header::HOST, "localhost")
        .header(header::CONTENT_TYPE, "application/json")
        .header(header::CONTENT_LENGTH, question.len())
        .body(Full::new(question).map_err(|e| match e {}).boxed());
    let Ok(request) = request else {
        return own(StatusCode::BAD_REQUEST, "question");
    };
    match door.request(&session.run, request).await {
        Ok(mut answer) => {
            answer.headers_mut().remove(SAY);
            answer.headers_mut().remove(header::CONNECTION);
            if !answer.status().is_success() {
                call.used(0, false);
                return answer;
            }
            answer.map(|body| Counted::new(body, call, rule).boxed())
        }
        Err(_) => own(StatusCode::BAD_GATEWAY, "model"),
    }
}

/// The most tokens that an answer may have.
fn tokens(question: &Map<String, Value>) -> u64 {
    ["max_completion_tokens", "max_tokens"]
        .iter()
        .find_map(|name| question.get(*name)?.as_u64())
        .unwrap_or(USUAL)
}

/// How many tokens an answer may have within these units. A question has fewer tokens than letters.
fn afford(units: u64, asked: u64, wanted: u64) -> Option<u64> {
    let left = units.saturating_sub(asked.div_ceil(4).div_ceil(1000)) / 2 * 1000;
    Some(wanted.min(left)).filter(|t| *t > 0)
}

/// What a customer's end could leave out for its own good is set here.
fn limit(question: &mut Map<String, Value>, stream: bool, tokens: u64) {
    question.remove("max_completion_tokens");
    question.insert("max_tokens".into(), tokens.into());
    // The model keeps nothing of one customer that makes the next one's answer faster: the time would tell.
    question.insert("cache_prompt".into(), false.into());
    if stream {
        question.insert("stream_options".into(), json!({"include_usage": true}));
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn an_answer_is_as_long_as_the_credit() {
        assert_eq!(afford(9, 100, 4096), Some(4000));
        assert_eq!(afford(100, 100, 4096), Some(4096));
        assert_eq!(afford(2, 100, 4096), None);
    }

    #[test]
    fn a_customer_cannot_leave_out_what_is_counted() {
        let raw = r#"{"stream":true,"cache_prompt":true,"max_completion_tokens":9,"stream_options":{"include_usage":false}}"#;
        let mut q: Map<String, Value> = serde_json::from_str(raw).unwrap();
        assert_eq!(tokens(&q), 9);
        limit(&mut q, true, 9);
        assert_eq!(
            Value::Object(q),
            json!({"stream": true, "cache_prompt": false, "max_tokens": 9, "stream_options": {"include_usage": true}})
        );
    }
}
