//! What this computer says to the service about programs, and what it hears: the present question, reports and
//! logs (docs/contracts/programs-v1.md, section 4).

use std::collections::HashSet;
use std::time::Duration;

use reqwest::header::RETRY_AFTER;
use reqwest::RequestBuilder;
use serde::Deserialize;
use serde_json::{json, Value};

use crate::order::Order;

/// Limit for one call. The service keeps the question open for some seconds.
const REQUEST: Duration = Duration::from_secs(15);
const PAUSE: Duration = Duration::from_secs(5);
const LONGEST_PAUSE: Duration = Duration::from_secs(60);

/// The way to the service.
#[derive(Debug, Clone)]
pub struct Service {
    http: reqwest::Client,
    url: String,
}

/// What it says to a report.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum Said {
    /// It has it.
    Taken,
    /// The run is not of this computer any more, or it is over.
    Over,
    /// Say it again after this time.
    Later(Duration),
}

/// What it says to the question.
#[derive(Debug, Default)]
pub(crate) struct Answer {
    pub(crate) orders: Vec<Told>,
    /// All attempts that it counts on here. `None`: it has said nothing about them.
    pub(crate) active: Option<HashSet<String>>,
}

/// One order.
#[derive(Debug)]
pub(crate) struct Told {
    pub(crate) attempt: String,
    /// `None`: this program does not understand it.
    pub(crate) order: Option<Order>,
}

#[derive(Default, Deserialize)]
#[serde(default)]
struct Body {
    assignments: Option<Vec<Value>>,
    active: Option<HashSet<String>>,
}

impl Told {
    fn read(mut value: Value) -> Option<Self> {
        let attempt = value["attempt_id"].as_str()?.to_string();
        // It becomes a part of an address.
        let good = |b: u8| b.is_ascii_alphanumeric() || b == b'-';
        if attempt.is_empty() || attempt.len() > 64 || !attempt.bytes().all(good) {
            return None;
        }
        let is_program = value["platform"] == "program";
        if let Some(words) = value.as_object_mut() {
            // Go writes a list or a map without anything in it as null.
            words.retain(|_, v| !v.is_null());
        }
        // The error is in no log: it may quote a setting.
        let order = serde_json::from_value(value).ok().filter(|_| is_program);
        Some(Self { attempt, order })
    }
}

impl Service {
    /// `http` brings the credential of this computer.
    pub fn new(http: reqwest::Client, base_url: &str, provider_id: &str) -> Self {
        let base = base_url.trim_end_matches('/');
        Self {
            http,
            url: format!("{base}/v1/providers/{provider_id}/assigned-workloads"),
        }
    }

    pub(crate) async fn ask(&self, query: &str) -> Result<Answer, String> {
        let ask = self
            .http
            .get(format!("{}?{query}", self.url))
            .timeout(REQUEST);
        // Without the address: nothing of the answer is in these errors.
        let words = |e: reqwest::Error| e.without_url().to_string();
        let answer = ask
            .send()
            .await
            .and_then(reqwest::Response::error_for_status)
            .map_err(words)?;
        let body: Body = answer.json().await.map_err(words)?;
        let orders = body.assignments.unwrap_or_default().into_iter();
        Ok(Answer {
            orders: orders.filter_map(Told::read).collect(),
            active: body.active,
        })
    }

    pub(crate) async fn report(&self, attempt: &str, body: &Value) -> Said {
        say(self
            .http
            .post(format!("{}/{attempt}/status", self.url))
            .json(body))
        .await
    }

    /// `from` is how much text of this run went before: a part that comes twice is kept once.
    pub(crate) async fn log(&self, attempt: &str, from: u64, text: &str) -> Said {
        let body = json!({"stream": "stdout", "from": from, "text": text});
        say(self
            .http
            .post(format!("{}/{attempt}/logs", self.url))
            .json(&body))
        .await
    }
}

async fn say(request: RequestBuilder) -> Said {
    let Ok(answer) = request.timeout(REQUEST).send().await else {
        return Said::Later(PAUSE);
    };
    match answer.status().as_u16() {
        200..=299 => Said::Taken,
        // Away for a moment, too much at once, or a credential that is being renewed.
        401 | 408 | 429 | 500.. => {
            let after = answer
                .headers()
                .get(RETRY_AFTER)
                .and_then(|v| v.to_str().ok()?.parse().ok());
            Said::Later(
                after
                    .map_or(PAUSE, Duration::from_secs)
                    .clamp(PAUSE, LONGEST_PAUSE),
            )
        }
        _ => Said::Over,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn an_order_with_empty_lists_is_read() {
        let mut said = json!({
            "attempt_id": "a-1", "platform": "program", "run_id": "a".repeat(32), "program_id": "p", "copy": 1,
            "image": "i", "processor": "amd64", "cpus": 1, "memory_mib": 512, "card_memory_mib": 0,
            "ends_after_secs": 0, "port": 80, "ready": "", "arguments": null, "settings": null,
        });
        let told = Told::read(said.clone()).unwrap();
        assert_eq!(told.attempt, "a-1");
        assert!(told.order.unwrap().settings.0.is_empty());

        said["platform"] = json!("ios");
        assert!(Told::read(said.clone()).unwrap().order.is_none());
        said["platform"] = json!("program");
        said["run_id"] = json!("../..");
        assert!(Told::read(said.clone()).unwrap().order.is_none());
        for bad in [json!(null), json!(""), json!("a/../b"), json!(7)] {
            said["attempt_id"] = bad;
            assert!(Told::read(said.clone()).is_none());
        }
    }
}
