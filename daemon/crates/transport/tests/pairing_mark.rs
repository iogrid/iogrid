//! The mark of the computer on the wire: a coordinator that knows it gets it, and one from before it still pairs.

use std::io::{Read, Write};
use std::net::TcpListener;
use std::sync::{Arc, Mutex};

use iogrid_transport::identity::{IdentityError, PairingClient, PairingRequest, PairingResponse};
use iogrid_transport::same_computer::ComputerMark;
use serde_json::{json, Value};

const PAIRED: (u16, &str) = (
    200,
    r#"{"cert_pem":"c","provider_id":"p","server_ca_pem":"a"}"#,
);
/// What a coordinator from before the mark says to it (DisallowUnknownFields).
const OLD: (u16, &str) = (
    400,
    r#"{"error":"malformed json: json: unknown field \"computer_mark\""}"#,
);

/// Answers one request after the other with these, and keeps their bodies.
fn coordinator(answers: Vec<(u16, &'static str)>) -> (PairingClient, Arc<Mutex<Vec<Value>>>) {
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let pair_endpoint = format!("http://{}/pair", listener.local_addr().unwrap());
    let bodies = Arc::new(Mutex::new(Vec::new()));
    let heard = bodies.clone();
    std::thread::spawn(move || {
        for (status, answer) in answers {
            let (mut stream, _) = listener.accept().unwrap();
            let mut got = Vec::new();
            let body = loop {
                let mut part = [0; 4096];
                let n = stream.read(&mut part).unwrap();
                got.extend_from_slice(&part[..n]);
                let text = String::from_utf8_lossy(&got).into_owned();
                if let Some((_, body)) = text.split_once("\r\n\r\n") {
                    if let Ok(body) = serde_json::from_str(body) {
                        break body;
                    }
                }
                assert_ne!(n, 0, "the request ends too early");
            };
            heard.lock().unwrap().push(body);
            write!(
                stream,
                "HTTP/1.1 {status} X\r\ncontent-length: {}\r\nconnection: close\r\n\r\n{answer}",
                answer.len()
            )
            .unwrap();
        }
    });
    (PairingClient { pair_endpoint }, bodies)
}

fn request(mark: &str) -> PairingRequest {
    let computer_mark: ComputerMark = serde_json::from_value(json!(mark)).unwrap();
    PairingRequest {
        pairing_token: "code".into(),
        csr_pem: "csr".into(),
        computer_mark,
        ..Default::default()
    }
}

fn marks(bodies: &Mutex<Vec<Value>>) -> Vec<Option<String>> {
    let bodies = bodies.lock().unwrap();
    assert!(bodies.iter().all(|b| b["pairing_token"] == "code"));
    let mark = |b: &Value| b.get("computer_mark").map(|m| m.as_str().unwrap().into());
    bodies.iter().map(mark).collect()
}

fn refused(answer: Result<PairingResponse, IdentityError>) -> (u16, String, bool) {
    match answer {
        Err(IdentityError::Refused {
            status,
            reason,
            after_silence,
        }) => (status, reason, after_silence),
        other => panic!("{other:?}"),
    }
}

#[tokio::test]
async fn the_mark_goes_with_the_code() {
    let (client, bodies) = coordinator(vec![PAIRED]);
    let answer = client.pair(&request("ab12")).await.unwrap();
    assert_eq!(answer.provider_id, "p");
    assert_eq!(marks(&bodies), [Some("ab12".to_string())]);
}

#[tokio::test]
async fn a_computer_without_a_mark_sends_what_it_always_sent() {
    let (client, bodies) = coordinator(vec![PAIRED]);
    client.pair(&request("")).await.unwrap();
    assert_eq!(marks(&bodies), [None]);
}

#[tokio::test]
async fn a_coordinator_from_before_pairs_it_without() {
    let (client, bodies) = coordinator(vec![OLD, PAIRED]);
    let answer = client.pair(&request("ab12")).await.unwrap();
    assert_eq!(answer.provider_id, "p");
    assert_eq!(marks(&bodies), [Some("ab12".to_string()), None]);
}

#[tokio::test]
async fn the_question_before_has_it_too() {
    const MAY: (u16, &str) = (200, "{}");
    let (client, bodies) = coordinator(vec![OLD, MAY]);
    client.check(&request("ab12")).await.unwrap();
    assert_eq!(marks(&bodies), [Some("ab12".to_string()), None]);
    let asked = |b: &Value| b["check"] == true;
    assert!(bodies.lock().unwrap().iter().all(asked));

    const STOPPED: (u16, &str) = (412, r#"{"error":"this machine was suspended"}"#);
    let (client, bodies) = coordinator(vec![STOPPED]);
    match client.check(&request("ab12")).await {
        Err(IdentityError::Refused { status: 412, .. }) => {}
        other => panic!("{other:?}"),
    }
    assert_eq!(marks(&bodies), [Some("ab12".to_string())]);
}

#[tokio::test]
async fn a_refusal_stays_a_refusal() {
    const BAD: (u16, &str) = (400, r#"{"error":"the code is no code"}"#);
    let (client, bodies) = coordinator(vec![BAD, BAD]);
    let (status, reason, late) = refused(client.pair(&request("ab12")).await);
    assert_eq!(
        (status, reason.as_str(), late),
        (400, "the code is no code", false)
    );
    assert_eq!(marks(&bodies).len(), 2, "once with it and once without");

    const TAKEN: (u16, &str) = (409, r#"{"error":"it is in another account"}"#);
    let (client, bodies) = coordinator(vec![TAKEN]);
    assert_eq!(refused(client.pair(&request("ab12")).await).0, 409);
    assert_eq!(marks(&bodies).len(), 1);
}
