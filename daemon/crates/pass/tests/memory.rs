//! Where the private key of a room lies in the memory of this program. The test reads all of it, as somebody would
//! who looks for the key. It is the only test of this file, so that no other one runs beside it.
#![cfg(target_os = "linux")]

use std::fs::{read_to_string, File};
use std::os::unix::fs::FileExt;
use std::sync::mpsc::{channel, Receiver, Sender};
use std::sync::Mutex;
use std::thread;
use std::time::Duration;

use async_trait::async_trait;
use base64::engine::general_purpose::URL_SAFE_NO_PAD as B64;
use base64::Engine;
use hpke::{Deserializable, OpModeS, Serializable};
use iogrid_pass::{keep, Ask, Keys, No, Office, Room};
use ring::signature::{Ed25519KeyPair, KeyPair};

const ORDER: &str = "0123456789abcdef0123456789abcdef";
const RUN: &str = "00112233445566778899aabbccddeeff";
const MASK: u8 = 0x5a;

struct Area {
    from: u64,
    to: u64,
    /// The lines about it in /proc/self/smaps.
    words: String,
}

/// All memory that this program can write.
fn areas() -> Vec<Area> {
    let mut all: Vec<Area> = Vec::new();
    for line in read_to_string("/proc/self/smaps").unwrap().lines() {
        let first = line.split_whitespace().next().unwrap_or_default();
        if let Some((from, to)) = first.split_once('-') {
            let at = |s| u64::from_str_radix(s, 16).unwrap();
            all.push(Area {
                from: at(from),
                to: at(to),
                words: String::new(),
            });
        }
        let area = all.last_mut().unwrap();
        area.words.push_str(line);
        area.words.push('\n');
    }
    all.retain(|a| a.words.split_whitespace().nth(1).unwrap().starts_with("rw"));
    all
}

/// The places where the key stands. `masked` has each byte changed, so that the search does not find itself. It
/// looks for the 30 bytes in the middle: X25519 works on a copy with other bits in the first and the last byte,
/// and that copy is as good as the key.
fn places(masked: &[u8; 32]) -> Vec<u64> {
    let memory = File::open("/proc/self/mem").unwrap();
    let mut found = Vec::new();
    let mut part = vec![0; 1 << 20];
    for area in areas() {
        let mut at = area.from;
        loop {
            let size = part.len().min(usize::try_from(area.to - at).unwrap());
            let Ok(got) = memory.read_at(&mut part[..size], at) else {
                break;
            };
            for (i, bytes) in part[..got].windows(30).enumerate() {
                if bytes.iter().zip(&masked[1..]).all(|(a, b)| a ^ MASK == *b) {
                    found.push(at + i as u64 - 1);
                }
            }
            part[..got].fill(0);
            at += got as u64;
            if at == area.to || got < 30 {
                break;
            }
            at -= 29;
        }
    }
    found
}

fn sha256(what: &[u8]) -> Vec<u8> {
    let sum = ring::digest::digest(&ring::digest::SHA256, what);
    sum.as_ref().to_vec()
}

/// Signs passes with a key of its own.
struct Signs {
    key: Ed25519KeyPair,
    given: Mutex<String>,
}

impl Signs {
    fn id(&self) -> (String, String) {
        let x = B64.encode(self.key.public_key());
        let id = sha256(format!(r#"{{"crv":"Ed25519","kty":"OKP","x":"{x}"}}"#).as_bytes());
        (B64.encode(id), x)
    }
}

#[async_trait]
impl Office for Signs {
    async fn keys(&self) -> Result<Keys, No> {
        let (id, x) = self.id();
        let key = format!(r#"{{"kty":"OKP","crv":"Ed25519","use":"sig","kid":"{id}","x":"{x}"}}"#);
        Ok(Keys::read(&format!(r#"{{"keys":[{key}]}}"#)).unwrap())
    }
    async fn challenge(&self, _: &str) -> Result<[u8; 32], No> {
        unreachable!("this room proves nothing")
    }
    async fn pass(&self, run: &str, ask: &Ask) -> Result<String, No> {
        let head = format!(
            r#"{{"alg":"EdDSA","kid":"{}","typ":"iogrid-pass+jwt"}}"#,
            self.id().0
        );
        let body = serde_json::json!({
            "iss": "iogrid", "jti": run, "iat": 1_800_000_000, "exp": 1_800_000_600, "order": ORDER, "run": run,
            "level": "standard", "checked": false, "version": ask.version, "room": ask.room,
        });
        let signed = format!("{}.{}", B64.encode(head), B64.encode(body.to_string()));
        let signature = self.key.sign(signed.as_bytes());
        let text = format!("{signed}.{}", B64.encode(signature.as_ref()));
        text.clone_into(&mut self.given.lock().unwrap());
        Ok(text)
    }
}

/// What a customer does.
fn close_for(room: &Room, pass: &str, content: &[u8]) -> Vec<u8> {
    use hpke::{aead::AesGcm256, kdf::HkdfSha256, kem::X25519HkdfSha256, Kem};
    let which = sha256(pass.as_bytes());
    let info = [b"iogrid envelope 1 room\0", RUN.as_bytes(), &which].concat();
    let public = <X25519HkdfSha256 as Kem>::PublicKey::from_bytes(&room.public()).unwrap();
    let (encapsulated, mut context) =
        hpke::setup_sender::<AesGcm256, HkdfSha256, X25519HkdfSha256>(
            &OpModeS::Base,
            &public,
            &info,
        )
        .unwrap();
    let head = [&b"IOGRIDR1"[..], &which, &encapsulated.to_bytes()].concat();
    [head, context.seal(content, &[1]).unwrap()].concat()
}

/// The life of a room, in a thread of its own. Where it says something it stands still until it hears something,
/// so its stack stays as the room has left it.
fn live(says: &Sender<()>, hears: &Receiver<()>) {
    let stop = || {
        says.send(()).unwrap();
        hears.recv().unwrap();
    };
    let room = Room::new(ORDER, RUN, "0.1.10").unwrap();
    stop();

    let office = Signs {
        key: Ed25519KeyPair::from_seed_unchecked(&[1; 32]).unwrap(),
        given: Mutex::default(),
    };
    let runtime = tokio::runtime::Builder::new_current_thread()
        .enable_time()
        .build()
        .unwrap();
    runtime.block_on(async {
        let a_moment = Duration::from_millis(100);
        let _ = tokio::time::timeout(a_moment, keep(&room, &office, None)).await;
    });
    let closed = close_for(&room, &office.given.lock().unwrap(), b"words");
    let mut words = Vec::new();
    room.open(&closed[..], &mut words).unwrap();
    assert_eq!(words, b"words");
    stop();

    room.close();
    stop();
}

#[test]
fn the_key_lies_in_one_locked_page_and_is_gone_afterwards() {
    let before: Vec<u64> = areas().iter().map(|a| a.from).collect();
    let (says, heard) = channel();
    let (go_on, hears) = channel();
    let life = thread::spawn(move || live(&says, &hears));
    let wait = || heard.recv_timeout(Duration::from_secs(60)).unwrap();

    wait();
    let page = areas()
        .into_iter()
        .find(|a| {
            a.words.contains("\nLocked:") && !a.words.contains("\nLocked:                0 kB")
        })
        .expect("no page is locked");
    assert!(!before.contains(&page.from), "it was there before");
    let flags = page
        .words
        .lines()
        .find(|l| l.starts_with("VmFlags:"))
        .unwrap();
    for flag in ["lo", "dd", "dc"] {
        // Locked, not in a core dump, not in a child.
        assert!(
            flags.split_whitespace().any(|f| f == flag),
            "{flag} is not in {flags}"
        );
    }
    let mut masked = [0; 32];
    File::open("/proc/self/mem")
        .unwrap()
        .read_exact_at(&mut masked, page.from)
        .unwrap();
    masked.iter_mut().for_each(|b| *b ^= MASK);
    assert_ne!(masked, [MASK; 32], "there is no key in the page");
    assert_eq!(
        places(&masked),
        [page.from],
        "the key lies somewhere else, too, when it is new"
    );

    go_on.send(()).unwrap();
    wait();
    assert_eq!(
        places(&masked),
        [page.from],
        "the key lies somewhere else, too, after an envelope was opened"
    );

    go_on.send(()).unwrap();
    wait();
    assert_eq!(places(&masked), [0; 0], "the key is still there");
    go_on.send(()).unwrap();
    life.join().unwrap();
}
