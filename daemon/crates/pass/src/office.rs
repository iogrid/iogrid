//! Where a room asks for its pass: contract, section 5.

use std::time::Duration;

use async_trait::async_trait;
use serde::{Deserialize, Serialize};

use crate::{decode_key, Keys};

/// Limit for one call.
const REQUEST: Duration = Duration::from_secs(15);
/// The refusals that end a room. Whatever else comes, also from something between us, is no answer.
const FINAL: [&str; 5] = [
    "bad_ask",
    "proof_refused",
    "no_run",
    "other_room",
    "room_over",
];

/// The question for a pass.
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
pub struct Ask {
    /// The public key of the room.
    pub room: String,
    /// The version of this program.
    pub version: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub proof: Option<AskProof>,
}

/// What the hardware or the system of this computer says about it.
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
pub struct AskProof {
    pub kind: String,
    pub challenge: String,
    pub evidence: String,
}

/// There is no pass.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum No {
    /// Not now. Ask again.
    Later(String),
    /// Never for this room. It is the code of the contract.
    Never(String),
}

#[async_trait]
pub trait Office: Send + Sync {
    /// The public keys that sign passes.
    async fn keys(&self) -> Result<Keys, No>;
    /// 32 random bytes that a proof has to cover.
    async fn challenge(&self, run: &str) -> Result<[u8; 32], No>;
    async fn pass(&self, run: &str, ask: &Ask) -> Result<String, No>;
}

/// ioGrid's service.
#[derive(Debug, Clone)]
pub struct Service {
    http: reqwest::Client,
    base: String,
    provider: String,
}

#[derive(Deserialize)]
struct Refused {
    code: String,
}

#[derive(Deserialize)]
struct Challenge {
    challenge: String,
}

#[derive(Deserialize)]
struct Given {
    pass: String,
}

impl Service {
    /// `http` brings the credential of this computer.
    pub fn new(http: reqwest::Client, base_url: &str, provider_id: &str) -> Self {
        Self {
            http,
            base: base_url.trim_end_matches('/').into(),
            provider: provider_id.into(),
        }
    }

    fn room(&self, run: &str, what: &str) -> String {
        format!(
            "{}/api/v1/providers/{}/rooms/{run}/{what}",
            self.base, self.provider
        )
    }
}

async fn send(request: reqwest::RequestBuilder) -> Result<String, No> {
    // Without the address: it names the computer.
    let later = |e: reqwest::Error| No::Later(e.without_url().to_string());
    let answer = request.timeout(REQUEST).send().await.map_err(later)?;
    let status = answer.status();
    let body = answer.text().await.map_err(later)?;
    if status.is_success() {
        return Ok(body);
    }
    match serde_json::from_str::<Refused>(&body) {
        Ok(refused) if status.is_client_error() && FINAL.contains(&refused.code.as_str()) => {
            Err(No::Never(refused.code))
        }
        _ => Err(No::Later(status.to_string())),
    }
}

fn read<T: serde::de::DeserializeOwned>(body: &str) -> Result<T, No> {
    // Without the error of the parser: it may quote the answer.
    serde_json::from_str(body).map_err(|_| No::Later("an answer that is none".into()))
}

#[async_trait]
impl Office for Service {
    async fn keys(&self) -> Result<Keys, No> {
        let body = send(self.http.get(format!("{}/v1/rooms/keys", self.base))).await?;
        Keys::read(&body).ok_or_else(|| No::Later("no key in the answer".into()))
    }

    async fn challenge(&self, run: &str) -> Result<[u8; 32], No> {
        let body = send(self.http.post(self.room(run, "challenge"))).await?;
        let answer: Challenge = read(&body)?;
        decode_key(&answer.challenge).ok_or_else(|| No::Later("no challenge in the answer".into()))
    }

    async fn pass(&self, run: &str, ask: &Ask) -> Result<String, No> {
        let body = send(self.http.post(self.room(run, "pass")).json(ask)).await?;
        read::<Given>(&body).map(|given| given.pass)
    }
}

#[cfg(test)]
mod tests {
    use axum::http::StatusCode;
    use axum::routing::{get, post};
    use axum::Router;
    use serde_json::json;

    use super::*;
    use crate::encode;
    use crate::vectors::vectors;

    async fn serve(routes: Router) -> Service {
        let door = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}/", door.local_addr().unwrap());
        tokio::spawn(async move { axum::serve(door, routes).await.unwrap() });
        Service::new(reqwest::Client::new(), &base, "a-computer")
    }

    #[tokio::test]
    async fn it_asks_as_the_contract_says() {
        let keys = vectors()["keys"].to_string();
        let routes = Router::new()
            .route("/v1/rooms/keys", get(|| async { keys }))
            .route(
                "/api/v1/providers/a-computer/rooms/a-run/challenge",
                post(|| async { json!({"challenge": encode(&[7; 32])}).to_string() }),
            )
            .route(
                "/api/v1/providers/a-computer/rooms/a-run/pass",
                post(|body: String| async move {
                    let asked: serde_json::Value = serde_json::from_str(&body).unwrap();
                    json!({"pass": asked.to_string()}).to_string()
                }),
            );
        let service = serve(routes).await;
        assert!(service.keys().await.is_ok());
        assert_eq!(service.challenge("a-run").await, Ok([7; 32]));
        let mut ask = Ask {
            room: "a-key".into(),
            version: "0.1.10".into(),
            proof: None,
        };
        let heard = service.pass("a-run", &ask).await.unwrap();
        let heard: serde_json::Value = serde_json::from_str(&heard).unwrap();
        assert_eq!(heard, json!({"room": "a-key", "version": "0.1.10"}));
        ask.proof = Some(AskProof {
            kind: "made-up".into(),
            challenge: "c".into(),
            evidence: "e".into(),
        });
        let heard = service.pass("a-run", &ask).await.unwrap();
        let heard: serde_json::Value = serde_json::from_str(&heard).unwrap();
        let proof = json!({"kind": "made-up", "challenge": "c", "evidence": "e"});
        assert_eq!(heard["proof"], proof);
    }

    #[tokio::test]
    async fn only_a_refusal_of_the_contract_is_final() {
        for (status, body, last) in [
            (404, r#"{"code":"no_run","message":"x"}"#, true),
            (410, r#"{"code":"room_over","message":"x"}"#, true),
            (404, "404 page not found", false),
            (409, r#"{"code":"other_room","message":"x"}"#, true),
            (409, r#"{"code":"old_challenge","message":"x"}"#, false),
            (401, r#"{"code":"unauthenticated","message":"x"}"#, false),
            (503, r#"{"code":"no_run","message":"x"}"#, false),
            (200, "{}", false),
        ] {
            let answer = move || async move { (StatusCode::from_u16(status).unwrap(), body) };
            let service = serve(Router::new().fallback(answer)).await;
            let no = service.challenge("a-run").await.unwrap_err();
            assert_eq!(matches!(no, No::Never(_)), last, "{status} {body}: {no:?}");
        }
        let nobody = Service::new(reqwest::Client::new(), "http://127.0.0.1:1", "a-computer");
        let Err(No::Later(why)) = nobody.challenge("a-run").await else {
            panic!("nobody has answered, and it is final");
        };
        assert!(!why.contains("a-computer"), "{why}");
    }
}
