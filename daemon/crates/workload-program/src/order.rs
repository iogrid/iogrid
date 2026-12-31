//! What the service orders, and what this computer says: the words of docs/contracts/programs-v1.md. The
//! tests of the service read the same `vectors.json`.

use std::collections::BTreeMap;
use std::fmt;
use std::time::Duration;

use serde::{Deserialize, Serialize};
use serde_json::{json, Value};

/// Something of a customer that stands in no log: his arguments and the values of his settings.
#[derive(Clone, Default, PartialEq, Eq, Deserialize)]
#[serde(transparent)]
pub struct Hidden<T>(pub T);

impl<T> fmt::Debug for Hidden<T> {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str("(hidden)")
    }
}

/// The id of a run: 32 hex digits, so that it may be the name of a folder, a machine or a group.
#[derive(Debug, Clone, PartialEq, Eq, Hash, PartialOrd, Ord, Serialize, Deserialize)]
#[serde(try_from = "String", into = "String")]
pub struct RunId(String);

impl RunId {
    /// The digits.
    pub fn as_str(&self) -> &str {
        &self.0
    }
}

impl TryFrom<String> for RunId {
    type Error = &'static str;
    fn try_from(s: String) -> Result<Self, Self::Error> {
        let hex = |b: u8| b.is_ascii_digit() || (b'a'..=b'f').contains(&b);
        if s.len() == 32 && s.bytes().all(hex) {
            Ok(Self(s))
        } else {
            Err("the id of a run has 32 hex digits")
        }
    }
}

impl From<RunId> for String {
    fn from(id: RunId) -> Self {
        id.0
    }
}

impl fmt::Display for RunId {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.0)
    }
}

/// For which processors an image is made.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Processor {
    /// Intel and AMD.
    Amd64,
    /// Apple and other ARM processors with 64 bits.
    Arm64,
}

impl Processor {
    /// That of this computer; `None` for one that no program is made for.
    pub fn of_this_computer() -> Option<Self> {
        match std::env::consts::ARCH {
            "x86_64" => Some(Self::Amd64),
            "aarch64" => Some(Self::Arm64),
            _ => None,
        }
    }

    /// The word in orders and in the poll.
    pub fn word(self) -> &'static str {
        match self {
            Self::Amd64 => "amd64",
            Self::Arm64 => "arm64",
        }
    }
}

/// One run: one copy of a customer's program, on this computer.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub struct Order {
    /// One copy on one computer.
    pub run_id: RunId,
    /// The program that it belongs to.
    pub program_id: String,
    /// Which copy, from 1.
    pub copy: u32,
    /// With its digest: `name@sha256:...`.
    pub image: String,
    /// What the image takes, as the registry says; 0 if that is not known.
    #[serde(default)]
    pub image_mib: u32,
    /// For which the image is made.
    pub processor: Processor,
    /// Processors that it may use.
    pub cpus: u32,
    /// All of its memory. A program that wants more is ended.
    pub memory_mib: u32,
    /// The least memory of its graphics card; 0: it gets no card.
    pub card_memory_mib: u32,
    /// From ready on; 0: it stays until it is stopped.
    pub ends_after_secs: u32,
    /// Where it takes HTTP; 0: nowhere.
    pub port: u16,
    /// The path that answers with 2xx once it is ready; empty: as soon as the port is open.
    #[serde(default)]
    pub ready: String,
    /// Without it the program has no network at all.
    #[serde(default)]
    pub internet: bool,
    /// Instead of the arguments of the image, if there are any.
    #[serde(default)]
    pub arguments: Hidden<Vec<String>>,
    /// Its environment, on top of that of the image.
    #[serde(default)]
    pub settings: Hidden<BTreeMap<String, String>>,
}

/// How the image of an order for one of our own models begins, which a Mac runs without a place for customers'
/// code (docs/adr/0019); the name of the model follows. No registry has this name.
pub const OWN_AI: &str = "iogrid.org/ai/";

impl Order {
    /// The model, if the order is for one of ours.
    pub fn own_ai(&self) -> Option<&str> {
        self.image.strip_prefix(OWN_AI)
    }

    /// How long it may run once it is ready; `None`: it stays.
    pub fn ends_after(&self) -> Option<Duration> {
        (self.ends_after_secs > 0).then(|| Duration::from_secs(self.ends_after_secs.into()))
    }
}

/// What this computer can give to one more program now. What runs here already, and what the owner and the
/// system need, is taken off before.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub struct Offer {
    /// That of this computer.
    pub processor: Processor,
    /// 0 when it can take none.
    pub cpus: u32,
    /// Memory for one more program.
    pub memory_mib: u32,
    /// The memory of a graphics card that nobody uses. One card is never for two programs.
    pub card_memory_mib: u32,
    /// Space for an image and what the program writes.
    pub disk_mib: u32,
    /// The owner has said yes to the use of his line.
    pub internet: bool,
    /// Our own models that it could begin with now, see [`OWN_AI`]. The numbers above say nothing about them.
    #[serde(default)]
    pub ai: Vec<String>,
    /// Only a program that ends by itself within an hour. Other work of this computer waits for its end.
    #[serde(default)]
    pub only_ends: bool,
}

/// How far this program protects the owner and a customer's program from each other: no way from an image into the
/// home, no words of the customer in the log here, no swap and no crash dump. The queue gives a customer's program to
/// nobody who says less than it asks for (docs/contracts/programs-v1.md, 3). A new protection that a customer has to
/// have raises it.
const GUARD: u32 = 1;

impl Offer {
    /// The question of the poll. A computer that does not run programs never asks it, so it never gets one. `runs`
    /// are the attempts that have not ended here.
    pub fn query(&self, runs: &[String]) -> String {
        let mut query = format!(
            "protocol=2&platforms=program&processor={}&program_cpus={}&program_memory_mib={}&\
             program_card_memory_mib={}&program_disk_mib={}&program_internet={}&program_guard={GUARD}",
            self.processor.word(),
            self.cpus,
            self.memory_mib,
            self.card_memory_mib,
            self.disk_mib,
            self.internet
        );
        if !self.ai.is_empty() {
            query += "&ai=";
            query += &self.ai.join(",");
        }
        if self.only_ends {
            query += "&program_stays=false";
        }
        query += "&runs=";
        query += &runs.join(",");
        query
    }
}

/// How far a run is.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Stage {
    /// Its image is fetched.
    Fetching,
    /// It runs, and is not ready yet.
    Starting,
    /// Requests may come. From here on it is charged.
    Ready,
}

/// Why a run ended otherwise than by itself.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Failure {
    /// The image cannot be fetched, or is for other processors.
    Image,
    /// It cannot be started: the image has no such command.
    Start,
    /// It was not ready in time.
    Ready,
    /// It wanted more memory than it has.
    Memory,
    /// Its time was over. That is no fault.
    Time,
    /// The owner needs his computer, or this one has a problem. The copy goes to another one.
    Owner,
}

/// How a run ended.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum End {
    /// By itself, with this exit code.
    Exited(i32),
    /// Because of something.
    Failed(Failure),
    /// The service told so.
    Stopped,
}

/// The body of a report to `.../assigned-workloads/{attempt}/status`.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Report {
    /// On the way.
    Stage(Stage),
    /// The last one.
    End(End),
}

impl Report {
    /// As the service reads it.
    pub fn body(&self) -> Value {
        match *self {
            Self::Stage(stage) => json!({"status": "running", "stage": stage}),
            Self::End(End::Exited(0)) => json!({"status": "succeeded", "exit_code": 0}),
            Self::End(End::Exited(code)) => {
                json!({"status": "failed", "exit_code": code, "failure": "program"})
            }
            Self::End(End::Failed(Failure::Time)) => {
                json!({"status": "timed_out", "exit_code": -1, "failure": "time"})
            }
            Self::End(End::Failed(failure)) => {
                json!({"status": "failed", "exit_code": -1, "failure": failure})
            }
            Self::End(End::Stopped) => json!({"status": "cancelled", "exit_code": -1}),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn vectors(part: &str) -> Vec<Value> {
        let all: Value = serde_json::from_str(include_str!(
            "../../../../docs/contracts/programs-v1/vectors.json"
        ))
        .unwrap();
        let part = all[part].as_array().unwrap().clone();
        assert!(!part.is_empty());
        part
    }

    #[test]
    fn an_order_is_read_as_the_service_writes_it() {
        for v in vectors("assignments") {
            let mut said = v["assignment"].clone();
            // These come with every order.
            said["attempt_id"] = json!("a");
            said["native_allowed"] = json!(false);
            let order: Order = serde_json::from_value(said).unwrap();
            let want = &v["assignment"];
            assert_eq!(order.run_id.as_str(), v["run"]);
            assert_eq!(order.program_id, want["program_id"]);
            assert_eq!(order.copy, want["copy"]);
            assert_eq!(order.image, want["image"]);
            assert_eq!(order.image_mib, want["image_mib"]);
            assert_eq!(order.processor.word(), want["processor"]);
            assert_eq!(order.cpus, want["cpus"]);
            assert_eq!(order.memory_mib, want["memory_mib"]);
            assert_eq!(order.card_memory_mib, want["card_memory_mib"]);
            assert_eq!(order.port, want["port"]);
            assert_eq!(order.ready, want["ready"]);
            assert_eq!(order.internet, want["internet"]);
            assert_eq!(json!(order.arguments.0), want["arguments"]);
            let settings = want.get("settings").cloned().unwrap_or(json!({}));
            assert_eq!(json!(order.settings.0), settings);
            let ends = order.ends_after().map_or(0, |d| d.as_secs());
            assert_eq!(ends, want["ends_after_secs"]);

            let shown = format!("{order:?}");
            for hidden in ["--fast", "small", "hello"] {
                assert!(!shown.contains(hidden), "{shown}");
            }
        }
    }

    #[test]
    fn a_run_has_a_name_that_is_no_path() {
        for bad in [
            "",
            "..",
            "0123456789ABCDEF0123456789ABCDEF",
            "../../../../../etc/../etc/passwd",
        ] {
            assert!(RunId::try_from(bad.to_string()).is_err(), "{bad}");
        }
    }

    #[test]
    fn the_poll_says_what_this_computer_can_give() {
        for v in vectors("polls") {
            let offer: Offer = serde_json::from_value(v["offer"].clone()).unwrap();
            let runs: Vec<String> = serde_json::from_value(v["runs"].clone()).unwrap();
            assert_eq!(offer.query(&runs), v["query"]);
        }
    }

    #[test]
    fn reports_are_those_of_the_contract() {
        for v in vectors("reports") {
            let report = if let Some(stage) = v.get("stage") {
                Report::Stage(serde_json::from_value(stage.clone()).unwrap())
            } else {
                Report::End(match (v["end"].get("exit_code"), v["end"].get("failure")) {
                    (Some(code), None) => End::Exited(code.as_i64().unwrap() as i32),
                    (None, Some(why)) => End::Failed(serde_json::from_value(why.clone()).unwrap()),
                    _ => End::Stopped,
                })
            };
            assert_eq!(report.body(), v["body"]);
        }
    }
}
