//! Questions to an AI model on this computer. They are charged by their amount, so this end reads them: it
//! lets in only what it can count, and has the model say what it has used.

use std::collections::BTreeMap;
use std::convert::Infallible;
use std::sync::Arc;
use std::time::Duration;

use bytes::{Bytes, BytesMut};
use http_body_util::{BodyExt, Empty, Full, Limited};
use hyper::body::{Body as _, Incoming};
use hyper::header::{self, HeaderName, HeaderValue};
use hyper::{Method, Request, Response, StatusCode};
use hyper_util::rt::{TokioIo, TokioTimer};
use iogrid_workload_program::{Body, RunId};
use serde::Deserialize;
use serde_json::value::{to_raw_value, RawValue};
use tokio::io::{AsyncRead, AsyncWrite};
use tokio::sync::Semaphore;

use crate::count::{chat_units, of_whole, speech_units, Asked, Call, Counted, Events, Rule};
use crate::session::Session;
use crate::Port;

const CHAT: &str = "/v1/chat/completions";
const SPEECH: &str = "/v1/audio/speech";

/// The number of a call, from the other end.
const CALL: HeaderName = HeaderName::from_static("iogrid-call");
/// Where this computer says that an answer is its own and not the model's.
const SAY: HeaderName = HeaderName::from_static("iogrid-direct");

/// The most of a question and of an answer in one piece, as at the service.
const MOST: usize = 8 << 20;
/// The memory of this computer for all questions at a time, in KB. The door of the service has the same.
pub(crate) const ROOM: usize = 160 << 10;
/// How long a question may be on its way.
const ARRIVES: Duration = Duration::from_secs(60);
/// Tokens of an answer when the customer names no limit.
const USUAL: u64 = 4096;

/// The fields of a chat that go on to the model. Those with false are taken and left out, for they say nothing
/// about the answer or are set here. The service has the same list (`chatFields` in build-gateway).
const CHAT_FIELDS: [(&str, bool); 27] = [
    ("messages", true),
    ("model", true),
    ("temperature", true),
    ("top_p", true),
    ("stop", true),
    ("seed", true),
    ("frequency_penalty", true),
    ("presence_penalty", true),
    ("response_format", true),
    ("tools", true),
    ("tool_choice", true),
    ("parallel_tool_calls", true),
    ("reasoning_effort", true),
    ("logprobs", true),
    ("top_logprobs", true),
    ("logit_bias", true),
    ("stream", true),
    ("stream_options", false),
    ("max_tokens", false),
    ("max_completion_tokens", false),
    ("n", false),
    ("user", false),
    ("metadata", false),
    ("store", false),
    ("service_tier", false),
    ("safety_identifier", false),
    ("prompt_cache_key", false),
];
const SPEECH_FIELDS: [(&str, bool); 5] = [
    ("model", true),
    ("input", true),
    ("voice", true),
    ("response_format", true),
    ("speed", true),
];

pub(crate) async fn serve<S>(session: Arc<Session>, door: Arc<dyn Port>, stream: S)
where
    S: AsyncRead + AsyncWrite + Unpin + Send + 'static,
{
    let answer = hyper::service::service_fn(move |r| {
        let (session, door) = (session.clone(), door.clone());
        async move {
            let answer = answer(&session, door.as_ref(), r).await;
            Ok::<_, Infallible>(answer.unwrap_or_else(|(status, say)| own(status, say)))
        }
    });
    let _ = hyper::server::conn::http1::Builder::new()
        .timer(TokioTimer::new())
        .header_read_timeout(ARRIVES)
        .keep_alive(false)
        .serve_connection(TokioIo::new(stream), answer)
        .await;
}

/// The headers of an answer that a customer gets, as at the door of the service.
const PASSED: [HeaderName; 6] = [
    header::CONTENT_TYPE,
    header::CONTENT_LENGTH,
    header::TRANSFER_ENCODING,
    HeaderName::from_static("iogrid-compute-ms"),
    HeaderName::from_static("iogrid-first-sound-ms"),
    HeaderName::from_static("iogrid-computed-on"),
];

/// An answer of this computer, and why. The other end does not show it to its customer: it asks the service.
type Own = (StatusCode, &'static str);

fn own(status: StatusCode, say: &'static str) -> Response<Body> {
    let mut r = Response::new(Empty::new().map_err(|e| match e {}).boxed());
    *r.status_mut() = status;
    r.headers_mut().insert(SAY, HeaderValue::from_static(say));
    r
}

const NO_CREDIT: Own = (StatusCode::PAYMENT_REQUIRED, "credit");
const NO_QUESTION: Own = (StatusCode::BAD_REQUEST, "question");
const NO_ROOM: Own = (StatusCode::SERVICE_UNAVAILABLE, "room");
const NO_ANSWER: Own = (StatusCode::BAD_GATEWAY, "model");
const TOO_LONG: Own = (StatusCode::PAYLOAD_TOO_LARGE, "size");

async fn answer(
    session: &Session,
    door: &dyn Port,
    r: Request<Incoming>,
) -> Result<Response<Body>, Own> {
    let path = r.uri().path().to_owned();
    if r.method() != Method::POST || (path != CHAT && path != SPEECH) {
        return Err((StatusCode::NOT_FOUND, "path"));
    }
    let number = |name| r.headers().get(name)?.to_str().ok()?.parse::<u64>().ok();
    let call = number(CALL).ok_or((StatusCode::BAD_REQUEST, "call"))?;
    let length = number(header::CONTENT_LENGTH).ok_or((StatusCode::LENGTH_REQUIRED, "size"))?;
    if length > MOST as u64 {
        return Err(TOO_LONG);
    }
    // First the credit, then the room, and only then the question.
    let mut call = session
        .tally
        .begin(call, chat_units(length / 4, 1))
        .map_err(|_| NO_CREDIT)?;
    call.hold(room(&session.room, length)?);
    let body = Limited::new(r.into_body(), MOST).collect();
    let body = tokio::time::timeout(ARRIVES, body)
        .await
        .map_err(|_| (StatusCode::REQUEST_TIMEOUT, "slow"))?
        .map_err(|_| TOO_LONG)?
        .to_bytes();

    let question = read(&body, &path).ok_or(NO_QUESTION)?;
    let request = match &question {
        Question::Speech { units, fields } => {
            if call.may_use(*units) < *units {
                return Err(NO_CREDIT);
            }
            to_model(fields)
        }
        Question::Chat { asked, fields, .. } => {
            let may = call.may_use(asked.most());
            let tokens = afford(may, *asked).ok_or(NO_CREDIT)?;
            to_model(&limit(fields, question.streams(), tokens).ok_or(NO_QUESTION)?)
        }
    };
    let request = Request::post(&path)
        .header(header::HOST, "localhost")
        .header(header::CONTENT_TYPE, "application/json")
        .header(header::CONTENT_LENGTH, request.len())
        .body(Full::new(request).map_err(|e| match e {}).boxed())
        .map_err(|_| NO_QUESTION)?;
    let run: &RunId = &session.run;
    let answer = door.request(run, request).await.map_err(|_| NO_ANSWER)?;
    let (mut head, body) = answer.into_parts();
    // The customer gets what the model says, and nothing about this computer: an error can name its folders. A 400 is
    // about the question itself.
    if !head.status.is_success() && head.status != StatusCode::BAD_REQUEST {
        return Err(NO_ANSWER);
    }
    head.headers = PASSED
        .iter()
        .filter_map(|name| Some((name.clone(), head.headers.get(name)?.clone())))
        .collect();
    if !head.status.is_success() {
        return Ok(Response::from_parts(head, body)); // `call` ends here, with nothing used
    }
    let rule = match question {
        Question::Speech { units, .. } => Rule::Known(units),
        Question::Chat { asked, stream, .. } if stream => Rule::Stream(Events::new(asked)),
        Question::Chat { asked, .. } => {
            // It is ready before its first byte is sent. Read here, it is counted before it is given.
            let whole = whole(body, &mut call, &session.room).await?;
            let units = of_whole(&whole, asked).ok_or(NO_ANSWER)?;
            head.headers.remove(header::TRANSFER_ENCODING);
            head.headers
                .insert(header::CONTENT_LENGTH, whole.len().into());
            let body = Full::new(whole).map_err(|e| match e {}).boxed();
            let counted = Counted::new(body, call, Rule::Known(units));
            return Ok(Response::from_parts(head, counted.boxed()));
        }
    };
    let counted = Counted::new(body, call, rule);
    Ok(Response::from_parts(head, counted.boxed()))
}

/// A part of the memory for all questions.
fn room(of: &Arc<Semaphore>, bytes: u64) -> Result<tokio::sync::OwnedSemaphorePermit, Own> {
    let kb = u32::try_from(bytes.div_ceil(1024)).map_err(|_| TOO_LONG)?;
    of.clone().try_acquire_many_owned(kb).map_err(|_| NO_ROOM)
}

/// An answer in one piece. One that is longer than this end can hold is not given.
async fn whole(mut body: Body, call: &mut Call, of: &Arc<Semaphore>) -> Result<Bytes, Own> {
    let mut all = BytesMut::new();
    while let Some(frame) = body.frame().await {
        let frame = frame.map_err(|_| NO_ANSWER)?;
        let Some(piece) = frame.data_ref() else {
            continue;
        };
        if all.len() + piece.len() > MOST {
            return Err(NO_ANSWER);
        }
        call.hold(room(of, piece.len() as u64)?);
        all.extend_from_slice(piece);
        if body.is_end_stream() {
            break;
        }
    }
    Ok(all.freeze())
}

type Fields<'a> = BTreeMap<&'a str, &'a RawValue>;

enum Question<'a> {
    Chat {
        asked: Asked,
        stream: bool,
        fields: Fields<'a>,
    },
    Speech {
        units: u64,
        fields: Fields<'a>,
    },
}

impl Question<'_> {
    fn streams(&self) -> bool {
        matches!(self, Self::Chat { stream: true, .. })
    }
}

/// Reads a question. One that the service would refuse is none: the other end asks there and gets the reason.
fn read<'a>(body: &'a [u8], path: &str) -> Option<Question<'a>> {
    let all: Fields<'a> = serde_json::from_slice(body).ok()?;
    let known: &[(&str, bool)] = if path == SPEECH {
        &SPEECH_FIELDS
    } else {
        &CHAT_FIELDS
    };
    let mut fields = Fields::new();
    for (name, value) in &all {
        let (_, passes) = known.iter().find(|(n, _)| n == name)?;
        if *passes && value.get() != "null" {
            fields.insert(name, value);
        }
    }
    let number = |name: &str| -> Option<Option<u64>> {
        all.get(name)
            .map_or(Some(None), |raw| serde_json::from_str(raw.get()).ok())
    };
    if path == SPEECH {
        let input: String = serde_json::from_str(fields.get("input")?.get()).ok()?;
        let units = speech_units(&input);
        return Some(Question::Speech { units, fields });
    }
    if number("n")?.is_some_and(|n| n != 1) || !is_only_text(fields.get("messages")?.get()) {
        return None;
    }
    let tokens = number("max_completion_tokens")?.or(number("max_tokens")?);
    let tokens = tokens.unwrap_or(USUAL);
    let stream = fields.get("stream").map_or(Some(false), |raw| {
        serde_json::from_str::<bool>(raw.get()).ok()
    })?;
    Some(Question::Chat {
        asked: Asked {
            letters: body.len() as u64,
            tokens: Some(tokens).filter(|t| *t > 0)?,
        },
        stream,
        fields,
    })
}

/// Whether the messages are texts. A picture may be an address somewhere, and nobody at this computer's end wants
/// a model to go there.
fn is_only_text(messages: &str) -> bool {
    #[derive(Deserialize)]
    struct Message<'a> {
        #[serde(borrow, default)]
        content: Option<&'a RawValue>,
    }
    #[derive(Deserialize)]
    struct Part {
        #[serde(rename = "type")]
        kind: String,
    }
    let Ok(messages) = serde_json::from_str::<Vec<Message>>(messages) else {
        return false;
    };
    let is_text = |content: &RawValue| {
        serde_json::from_str::<Option<String>>(content.get()).is_ok()
            || serde_json::from_str::<Vec<Part>>(content.get())
                .is_ok_and(|parts| parts.iter().all(|p| p.kind == "text"))
    };
    !messages.is_empty() && messages.iter().all(|m| m.content.is_none_or(is_text))
}

/// How many tokens an answer may have within these units. The question is counted by the usual four letters to a
/// token.
fn afford(units: u64, asked: Asked) -> Option<u64> {
    let left = units.saturating_sub((asked.letters / 4).div_ceil(1000)) / 2 * 1000;
    Some(asked.tokens.min(left)).filter(|t| *t > 0)
}

/// What a customer's end could leave out for its own good is set here.
fn limit(
    fields: &Fields<'_>,
    stream: bool,
    tokens: u64,
) -> Option<BTreeMap<String, Box<RawValue>>> {
    let mut all: BTreeMap<String, Box<RawValue>> = fields
        .iter()
        .map(|(name, value)| ((*name).to_owned(), (*value).to_owned()))
        .collect();
    all.insert("max_tokens".into(), to_raw_value(&tokens).ok()?);
    // The model keeps nothing of one customer that makes the next one's answer faster: the time would tell.
    all.insert("cache_prompt".into(), to_raw_value(&false).ok()?);
    if stream {
        let count = BTreeMap::from([("include_usage", true)]);
        all.insert("stream_options".into(), to_raw_value(&count).ok()?);
    }
    Some(all)
}

fn to_model(fields: &impl serde::Serialize) -> Bytes {
    serde_json::to_vec(fields).unwrap_or_default().into() // it was JSON before
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::keys::Key;
    use crate::session::transport;
    use crate::socket::Socket;
    use crate::Rate;
    use iogrid_workload_program::{Door, Stream, Trouble};
    use serde_json::{json, Value};
    use tokio::io::{AsyncReadExt, AsyncWriteExt};

    /// It answers with this status and tells more than anybody wants to know, or it is not there.
    struct Model(Option<StatusCode>);

    #[async_trait::async_trait]
    impl Door for Model {
        async fn request(&self, _: &RunId, _: Request<Body>) -> Result<Response<Body>, Trouble> {
            let said = Full::new(Bytes::from_static(b"in /folder")).map_err(|e| match e {});
            let mut answer = Response::new(said.boxed());
            *answer.status_mut() = self.0.ok_or(Trouble::Gone)?;
            for (name, value) in [("server", "computer"), ("iogrid-compute-ms", "7")] {
                let value = HeaderValue::from_static(value);
                answer.headers_mut().insert(name, value);
            }
            Ok(answer)
        }
    }

    #[async_trait::async_trait]
    impl Port for Model {
        async fn connect(&self, _: &RunId) -> Result<Box<dyn Stream>, Trouble> {
            Err(Trouble::Gone)
        }
    }

    /// What a home with so many KB for all questions says to one of 100 KB whose last byte never comes.
    async fn half_a_question(room: usize) -> String {
        said(room, Model(None), 102_400, "{").await
    }

    /// What a home says to a question of this length.
    async fn said(room: usize, model: Model, length: usize, question: &str) -> String {
        let session = Session::new(
            RunId::try_from("0123456789abcdef0123456789abcdef".to_owned()).unwrap(),
            Key::new().unwrap().cert.to_vec(),
            true,
            Socket::open(false).unwrap(),
            transport(Rate::Measured),
            Arc::new(Semaphore::new(room)),
        )
        .unwrap();
        session.tally.budget(100);
        let (mut customer, home) = tokio::io::duplex(1 << 20);
        let served = tokio::spawn(serve(Arc::new(session), Arc::new(model), home));
        let head = format!(
            "POST {CHAT} HTTP/1.1\r\nHost: home\r\nIogrid-Call: 1\r\nContent-Length: {length}\r\n\r\n{question}"
        );
        customer.write_all(head.as_bytes()).await.unwrap();
        let mut said = String::new();
        let answer = customer.read_to_string(&mut said);
        let _ = tokio::time::timeout(2 * ARRIVES, answer).await;
        served.abort();
        said
    }

    /// A question has its part of the memory before it comes, and does not hold it for ever.
    #[tokio::test(start_paused = true)]
    async fn half_a_question_does_not_stay() {
        let said = half_a_question(99).await;
        assert!(said.contains("iogrid-direct: room"), "{said}");
        let said = half_a_question(100).await;
        assert!(said.contains("iogrid-direct: slow"), "{said}");
    }

    /// The owner has privacy too: no word about the computer in an answer, and no text of its own faults.
    #[tokio::test]
    async fn an_answer_says_nothing_about_this_computer() {
        let question = r#"{"model":"m","messages":[{"role":"user","content":"hello"}]}"#;
        for (status, passes) in [(400, true), (500, false), (404, false), (302, false)] {
            let model = Model(StatusCode::from_u16(status).ok());
            let said = said(999, model, question.len(), question).await;
            assert!(!said.contains("computer"), "{status}: {said}");
            assert_eq!(said.contains("/folder"), passes, "{status}: {said}");
            assert_eq!(
                said.contains("iogrid-compute-ms: 7"),
                passes,
                "{status}: {said}"
            );
            assert_eq!(
                said.contains("iogrid-direct: model"),
                !passes,
                "{status}: {said}"
            );
        }
    }

    fn chat(more: Value) -> Option<Value> {
        let mut q = json!({"model": "m", "messages": [{"role": "user", "content": "hello"}]});
        for (name, value) in more.as_object().unwrap() {
            q[name] = value.clone();
        }
        let raw = q.to_string();
        match read(raw.as_bytes(), CHAT)? {
            Question::Chat {
                asked,
                stream,
                fields,
            } => serde_json::from_slice(&to_model(&limit(&fields, stream, asked.tokens)?)).ok(),
            Question::Speech { .. } => None,
        }
    }

    #[test]
    fn an_answer_is_as_long_as_the_credit() {
        let asked = |letters, tokens| Asked { letters, tokens };
        assert_eq!(afford(9, asked(100, 4096)), Some(4000));
        assert_eq!(afford(100, asked(100, 4096)), Some(4096));
        assert_eq!(afford(2, asked(100, 4096)), None);
    }

    #[test]
    fn a_customer_cannot_leave_out_what_is_counted() {
        let q = chat(json!({
            "stream": true, "max_tokens": 90, "max_completion_tokens": 9, "n": 1, "user": "somebody",
            "stream_options": {"include_usage": false}, "top_p": 0.5, "stop": null,
        }));
        assert_eq!(
            q.unwrap(),
            json!({
                "model": "m", "messages": [{"role": "user", "content": "hello"}], "stream": true, "top_p": 0.5,
                "cache_prompt": false, "max_tokens": 9, "stream_options": {"include_usage": true},
            })
        );
        assert_eq!(chat(json!({})).unwrap()["max_tokens"], USUAL);
    }

    /// A model server has more fields than OpenAI's API, and some of them give more than is counted.
    #[test]
    fn what_the_service_refuses_is_refused_here() {
        for more in [
            json!({"n": 2}),
            json!({"n_predict": 100_000}),
            json!({"id_slot": 1}),
            json!({"cache_prompt": true}),
            json!({"max_tokens": 0}),
            json!({"max_tokens": -1}),
            json!({"max_tokens": "many"}),
            json!({"stream": "yes"}),
            json!({"messages": []}),
            json!({"messages": "hello"}),
            json!({"messages": [{"role": "user", "content": [{"type": "image_url", "image_url": {"url": "http://192.168.1.1/"}}]}]}),
        ] {
            assert_eq!(chat(more.clone()), None, "{more}");
        }
        let parts = json!([{"role": "user", "content": [{"type": "text", "text": "a"}]}, {"role": "assistant", "content": null}]);
        assert!(chat(json!({"messages": parts})).is_some());
        assert!(read(br#"{"input": "a", "voice": "v"}"#, SPEECH).is_some());
        assert!(read(br#"{"input": "a", "voice": "v", "file": "/etc"}"#, SPEECH).is_none());
        assert!(read(br#"{"voice": "v"}"#, SPEECH).is_none());
    }
}
