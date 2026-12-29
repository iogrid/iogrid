//! No value, key, nonce or place gets into a log, an error or what `Debug` prints. The test reads all that is
//! written while the service works, at the level at which every library says everything. It is the only one of this
//! file: `tracing` remembers for the whole process whether anybody listens.
//!
//! The iPhone here is written after the text of the contract, and knows nothing of the crate.

use std::io::Write;
use std::sync::Arc;

use async_trait::async_trait;
use iogrid_pass::{decode, encode};
use iogrid_sign_in_help::{words, Help, No, ThisMac, FILE};
use parking_lot::Mutex;
use ring::hmac;
use ring::signature::{Ed25519KeyPair, KeyPair};
use serde_json::{json, Value};
use zeroize::Zeroizing;

const VALUES: &str = r#"{"one_time_password":"bWFkZS11cC1wYXNzd29yZA==","machine_id":"bWFkZS11cC1tYWNoaW5l","serial_number":"MADEUP000001","version":1,"time":1800000000}"#;

struct MadeUp(Mutex<Option<No>>);

#[async_trait]
impl ThisMac for MadeUp {
    async fn values(&self) -> Result<Zeroizing<Vec<u8>>, No> {
        match *self.0.lock() {
            Some(no) => Err(no),
            None => Ok(Zeroizing::new(VALUES.into())),
        }
    }
}

struct IPhone {
    key: Ed25519KeyPair,
    place: String,
    /// All that must be nowhere.
    secrets: Vec<Vec<u8>>,
}

impl IPhone {
    fn new() -> Self {
        let seed: [u8; 32] = rand::random();
        Self {
            key: Ed25519KeyPair::from_seed_unchecked(&seed).unwrap(),
            place: String::new(),
            secrets: vec![seed.into()],
        }
    }

    fn public(&self) -> &[u8] {
        self.key.public_key().as_ref()
    }

    fn reads(&mut self, code: &str) -> String {
        let parts: Vec<&str> = code.split(':').collect();
        assert_eq!((parts.len(), parts[0], parts[1]), (5, "iogrid-help", "1"));
        self.place = parts[2].into();
        let (mac, secret) = (decode(parts[3]).unwrap(), decode(parts[4]).unwrap());
        let place = parts[2].as_bytes();
        let over = [b"iogrid sign-in help 1 join\0", place, &mac, self.public()].concat();
        let proof = hmac::sign(&hmac::Key::new(hmac::HMAC_SHA256, &secret), &over);
        let body = json!({"v": 1, "phone": encode(self.public()), "proof": encode(proof.as_ref())});
        self.secrets
            .extend([mac, secret, self.public().into(), proof.as_ref().into()]);
        body.to_string()
    }

    fn asks(&mut self, change: impl FnOnce(&mut Value)) -> String {
        let time = u64::try_from(chrono::Utc::now().timestamp()).unwrap();
        let (nonce, fresh): ([u8; 16], [u8; 32]) = (rand::random(), rand::random());
        let begins = b"iogrid sign-in help 1 ask\0";
        let place = self.place.as_bytes();
        let over = [begins, place, &time.to_be_bytes(), &nonce, &fresh].concat();
        let sig = self.key.sign(&over);
        let mut body = json!({
            "v": 1, "phone": encode(self.public()), "time": time, "nonce": encode(&nonce), "fresh": encode(&fresh),
            "sig": encode(sig.as_ref()),
        });
        change(&mut body);
        self.secrets
            .extend([nonce.into(), fresh.into(), sig.as_ref().into()]);
        body.to_string()
    }
}

#[derive(Clone, Default)]
struct Log(Arc<Mutex<Vec<u8>>>);

impl Write for Log {
    fn write(&mut self, piece: &[u8]) -> std::io::Result<usize> {
        self.0.lock().extend_from_slice(piece);
        Ok(piece.len())
    }
    fn flush(&mut self) -> std::io::Result<()> {
        Ok(())
    }
}

/// As a log could have it: base64, hex, the list of its bytes, or raw.
fn forms(bytes: &[u8]) -> [String; 4] {
    let hex: String = bytes.iter().map(|b| format!("{b:02x}")).collect();
    let list = format!("{bytes:?}");
    [
        encode(bytes),
        hex,
        list.trim_matches(['[', ']']).into(),
        String::from_utf8_lossy(bytes).into(),
    ]
}

#[tokio::test]
async fn nothing_of_it_stands_in_a_log_or_an_error() {
    let log = Log::default();
    let writes = log.clone();
    tracing_subscriber::fmt()
        .with_max_level(tracing::Level::TRACE)
        .with_ansi(false)
        .with_writer(move || writes.clone())
        .init();

    let dir = tempfile::tempdir().unwrap();
    let file = dir.path().join(FILE);
    let mac = Arc::new(MadeUp(Mutex::new(None)));
    let open = || Help::open(dir.path(), mac.clone(), || false);
    let help = open();
    let mut said = Vec::new();
    let mut phone = IPhone::new();
    assert!(!help.see().on);
    help.switch(true).unwrap();

    // Let in, answered, and refused in each way.
    let joins = phone.reads(&help.invite().unwrap());
    let place = phone.place.clone();
    said.push(help.join(&place, b"{}").unwrap_err().body());
    let other = joins.replace("\"proof\":\"", "\"proof\":\"AA");
    said.push(help.join(&place, other.as_bytes()).unwrap_err().body());
    help.join(&place, joins.as_bytes()).unwrap();
    said.push(help.join(&place, joins.as_bytes()).unwrap_err().body());
    let good = phone.asks(|_| {});
    let answer = help.ask(&place, good.as_bytes()).await.unwrap();
    phone.secrets.push(answer[8..40].into());
    let mut refused = vec![(good, No::Failed)];
    for (name, value, no) in [
        ("time", json!(1), No::NotLetIn),
        ("nonce", json!("AAAA"), No::Failed),
        ("phone", json!("AAAA"), No::Failed),
        ("v", json!(2), No::Failed),
    ] {
        refused.push((phone.asks(|body| body[name] = value), no));
    }
    // Where a parser would quote what it has read.
    let secrets: Vec<String> = phone.secrets.iter().map(|s| encode(s)).collect();
    for secret in &secrets {
        for name in ["v", "time"] {
            refused.push((phone.asks(|body| body[name] = json!(secret)), No::Failed));
        }
        refused.push((
            json!({"v": 1, "phone": [secret], "proof": {secret: 1}}).to_string(),
            No::Failed,
        ));
        refused.push((format!("{{\"{secret}"), No::Failed));
    }
    for (body, want) in refused {
        let no = help.ask(&place, body.as_bytes()).await.unwrap_err();
        assert_eq!(no, want, "{body}");
        said.push(format!("{no:?} {}", no.body()));
        if want == No::Failed {
            said.push(help.join(&place, body.as_bytes()).unwrap_err().body());
        }
    }
    for no in [No::Macos, No::Failed] {
        *mac.0.lock() = Some(no);
        let body = phone.asks(|_| {});
        assert_eq!(help.ask(&place, body.as_bytes()).await, Err(no));
    }
    said.push(format!("{:?}", help.place()));
    said.push(words(dir.path()));

    // Files that are half right.
    let text = std::fs::read_to_string(&file).unwrap();
    let kept: Value = serde_json::from_str(&text).unwrap();
    let seed = kept["key"].as_str().unwrap();
    phone.secrets.push(decode(seed).unwrap());
    for (name, value) in [
        ("phones", json!(seed)),
        ("key", json!({"a": seed})),
        ("key", json!(&seed[1..])),
        ("place", json!(place.to_uppercase())),
        ("helped", json!(place)),
        ("phones", json!([{"key": seed, "day": 1}])),
    ] {
        let mut wrong = kept.clone();
        wrong[name] = value;
        std::fs::write(&file, wrong.to_string()).unwrap();
        assert!(!open().see().on, "{name}");
        said.push(words(dir.path()));
    }
    help.switch(false).unwrap();

    let log = String::from_utf8_lossy(&log.0.lock()).into_owned();
    for word in ["switched on", "switched off", "cannot be read"] {
        assert!(log.contains(word), "nobody has listened: {log}");
    }
    let all = format!("{log}\n{}", said.join("\n"));
    let mut never: Vec<String> = phone.secrets.iter().flat_map(|s| forms(s)).collect();
    never.extend([place.to_uppercase(), place]);
    let values: Value = serde_json::from_str(VALUES).unwrap();
    let strings = values
        .as_object()
        .unwrap()
        .values()
        .filter_map(Value::as_str);
    never.extend(strings.map(String::from));
    assert!(never.len() > 100);
    for secret in never {
        assert!(!all.contains(&secret), "{secret} is in: {all}");
    }
}
