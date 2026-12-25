//! The signed statement about what a build has returned (ADR 0003, "Signed results").
//!
//! The customer gets the files through a server. With the public key of this Mac, which
//! reaches him on another way, he can check that they are what was made here, and from
//! which source, without believing that server.
//!
//! The statement says only what this program knows by itself: what the service ordered,
//! what the source was before the first command of the customer ran, and the checksums of
//! the bytes that this program has handed over. A build has no say in it, except for the
//! names and the content of its files.
//!
//! Its form is a standard: an in-toto statement with SLSA provenance, in a DSSE envelope.

use std::io::{self, Write};
use std::path::Path;

use base64::engine::general_purpose::{STANDARD, STANDARD_NO_PAD};
use base64::Engine;
use chrono::{DateTime, SecondsFormat, Utc};
use ed25519_dalek::{Signer as _, SigningKey, VerifyingKey};
use serde_json::{json, Value};
use sha2::{Digest, Sha256};
use uuid::Uuid;

use crate::api::{Assignment, Source};
use crate::images::Record;
use crate::platform::Platform;

/// The file in the state folder with the 32 bytes of the key, in base64, and in the next
/// line when it was made. It never leaves this Mac: whoever has it can sign as this Mac.
pub const KEY_FILE: &str = "signing.key";

/// It is a part of what is signed, so that the signature is good for nothing else.
const PAYLOAD_TYPE: &str = "application/vnd.in-toto+json";
/// Where it is written what the parameters mean, before the name of the type.
const BUILD_TYPES: &str = "https://github.com/iogrid/iogrid/blob/main/docs/adr/\
                           0003-ios-build-delivery.md#";
const BUILDER: &str = "https://github.com/iogrid/iogrid/tree/main/daemon";
/// The samples do not change with each release.
const VERSION: &str = if cfg!(test) {
    "1.2.3"
} else {
    env!("CARGO_PKG_VERSION")
};

/// What was built and whether it worked. Files of a failed build have a type of their own,
/// because whoever does not know the exit code would take them for results: he has to refuse
/// the statement. So has a build for Android, which has no Xcode.
fn build_type(platform: Platform, failed: bool) -> String {
    let name = match (platform, failed) {
        (Platform::Ios, false) => "ios-build-v1",
        (Platform::Ios, true) => "ios-build-that-failed-v1",
        (Platform::Android, false) => "android-build-v1",
        (Platform::Android, true) => "android-build-that-failed-v1",
    };
    format!("{BUILD_TYPES}{name}")
}

/// A file that the service has taken.
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct File {
    pub(crate) name: String,
    pub(crate) size: u64,
    /// In hex.
    pub(crate) sha256: String,
}

/// How a command has failed whose files come back all the same.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) struct Failed {
    pub(crate) exit_code: i32,
    /// The word that the customer reads as `failure`.
    pub(crate) word: &'static str,
}

/// What a build was, apart from its order and its image.
#[derive(Debug, Default)]
pub(crate) struct Made {
    /// The commit that was checked out, or the SHA-256 of the archive that was unpacked.
    /// Empty until it is there.
    pub(crate) source: String,
    pub(crate) began: DateTime<Utc>,
    pub(crate) ended: DateTime<Utc>,
    /// Its results, or if it has `failed` the files for that case.
    pub(crate) files: Vec<File>,
    pub(crate) failed: Option<Failed>,
}

impl Made {
    /// What the files are, for the log.
    pub(crate) fn what(&self) -> &'static str {
        match self.failed {
            None => "the results",
            Some(_) => "the files of the failed build",
        }
    }
}

/// A statement as the service gets it.
pub(crate) struct Signed {
    pub(crate) envelope: Value,
    /// The fingerprint of the key.
    pub(crate) key: String,
}

/// The public key as the owner passes it on: a PEM block, its fingerprint as SSH writes
/// it, and when it was made. A key that is not there yet is made.
pub fn public_key(state_dir: &Path) -> Result<String, String> {
    let (key, made) = read_key(state_dir)?;
    Ok(written(&key.verifying_key()) + &made)
}

/// The fingerprint of the key and when it was made, if there is one.
pub fn key_in_use(state_dir: &Path) -> Option<String> {
    let file = state_dir.join(KEY_FILE);
    if !file.exists() {
        return None;
    }
    let said = match read_key(state_dir) {
        Ok((key, made)) => fingerprint(&key.verifying_key()) + &made.replace("\n#", ","),
        Err(why) => why,
    };
    Some(said)
}

fn written(key: &VerifyingKey) -> String {
    // SubjectPublicKeyInfo of an Ed25519 key (RFC 8410): this, and the 32 bytes.
    let mut spki = b"\x30\x2a\x30\x05\x06\x03\x2b\x65\x70\x03\x21\x00".to_vec();
    spki.extend_from_slice(key.as_bytes());
    format!(
        "-----BEGIN PUBLIC KEY-----\n{}\n-----END PUBLIC KEY-----\n# {}",
        STANDARD.encode(spki),
        fingerprint(key)
    )
}

/// As `ssh-keygen -l` shows it.
fn fingerprint(key: &VerifyingKey) -> String {
    let mut all = Sha256::new();
    for part in [&b"ssh-ed25519"[..], key.as_bytes()] {
        all.update((part.len() as u32).to_be_bytes());
        all.update(part);
    }
    format!("SHA256:{}", STANDARD_NO_PAD.encode(all.finalize()))
}

/// The key of this Mac. It is read for each build, so that a change of the account, which
/// deletes it, counts at once. One that cannot be read is never replaced: customers know
/// it, and would take the new one for a forgery. One that is gone cannot come back; then
/// the log says that there is a new one.
pub(crate) fn key(state_dir: &Path) -> Result<SigningKey, String> {
    read_key(state_dir).map(|(key, _)| key)
}

/// The key, and what else its file says, from the end of the first line on.
fn read_key(state_dir: &Path) -> Result<(SigningKey, String), String> {
    let file = state_dir.join(KEY_FILE);
    let wrong = |why: &dyn std::fmt::Display| format!("{}: {why}", file.display());
    let mut is_new = false;
    let text = match std::fs::read_to_string(&file) {
        Err(e) if e.kind() == io::ErrorKind::NotFound => {
            is_new = make_key(&file).map_err(|e| wrong(&e))?;
            std::fs::read_to_string(&file)
        }
        read => read,
    };
    let text = text.map_err(|e| wrong(&e))?;
    let (key, rest) = text.split_at(text.find('\n').unwrap_or(text.len()));
    let bytes = STANDARD.decode(key.trim());
    let bytes = bytes.ok().and_then(|b| <[u8; 32]>::try_from(b).ok());
    let bytes = bytes.ok_or_else(|| wrong(&"this is no key of iogridd"))?;
    let key = SigningKey::from_bytes(&bytes);
    if is_new {
        tracing::warn!(
            key = fingerprint(&key.verifying_key()),
            "there was no key for the results of builds, so this Mac has made a new one. \
             Customers who know an older key of this Mac refuse its results until its owner \
             has given them this one: iogridd signing-key"
        );
    }
    Ok((key, rest.trim_end().into()))
}

/// Never over a key that is there: two builds can want the first one at the same time.
/// Says whether this one is the key now.
fn make_key(file: &Path) -> io::Result<bool> {
    let mut bytes = [0; 32];
    getrandom::getrandom(&mut bytes)?;
    let new = file.with_extension(format!("key.tmp.{}", Uuid::new_v4().simple()));
    let mut options = std::fs::OpenOptions::new();
    options.write(true).create_new(true);
    #[cfg(unix)]
    std::os::unix::fs::OpenOptionsExt::mode(&mut options, 0o600);
    let made = options.open(&new).and_then(|mut f| {
        let now = Utc::now().to_rfc3339_opts(SecondsFormat::Secs, true);
        writeln!(f, "{}\n# made {now}", STANDARD.encode(bytes))?;
        f.sync_all()?;
        match std::fs::hard_link(&new, file) {
            Err(e) if e.kind() == io::ErrorKind::AlreadyExists => Ok(false),
            linked => linked.map(|()| true),
        }
    });
    let _ = std::fs::remove_file(&new);
    made
}

/// The signed statement about a build.
pub(crate) fn signed(key: &SigningKey, a: &Assignment, image: &Record, made: &Made) -> Signed {
    Signed {
        envelope: envelope(key, statement(a, image, made).to_string().as_bytes()),
        key: fingerprint(&key.verifying_key()),
    }
}

fn envelope(key: &SigningKey, payload: &[u8]) -> Value {
    let (kind, length) = (PAYLOAD_TYPE.len(), payload.len());
    let mut all = format!("DSSEv1 {kind} {PAYLOAD_TYPE} {length} ").into_bytes();
    all.extend_from_slice(payload);
    json!({
        "payloadType": PAYLOAD_TYPE,
        "payload": STANDARD.encode(payload),
        "signatures": [{
            "keyid": fingerprint(&key.verifying_key()),
            "sig": STANDARD.encode(key.sign(&all).to_bytes()),
        }],
    })
}

fn statement(a: &Assignment, image: &Record, made: &Made) -> Value {
    let time = |t: DateTime<Utc>| t.to_rfc3339_opts(SecondsFormat::Secs, true);
    let subject = |f: &File| {
        json!({
            "name": f.name,
            "digest": { "sha256": f.sha256 },
            "annotations": { "size": f.size },
        })
    };
    let (source, fetched) = match a.source {
        Source::Git => (
            json!({ "kind": "git", "repository": a.repo_url, "ref": a.git_ref }),
            json!({
                "name": "source",
                "uri": format!("git+{}", a.repo_url),
                "digest": { "gitCommit": made.source },
            }),
        ),
        Source::Upload => (
            json!({ "kind": "upload" }),
            json!({ "name": "source", "digest": { "sha256": made.source } }),
        ),
    };
    let mut order = json!({
        "source": source,
        "command": a.build_command,
        "env": a.env,
        // Never their values.
        "secrets": a.secrets.keys().collect::<Vec<_>>(),
        "results": a.artifact_paths,
        "timeout_secs": a.timeout_secs,
    });
    match a.platform {
        Platform::Ios => order["xcode"] = a.xcode_version.as_str().into(),
        platform => order["platform"] = platform.word().into(),
    }
    if !a.artifact_paths_on_failure.is_empty() {
        order["results_on_failure"] = json!(a.artifact_paths_on_failure);
    }
    if !a.nonce.is_empty() {
        order["nonce"] = a.nonce.as_str().into();
    }
    let mut metadata = json!({
        "invocationId": format!("{}/{}", a.build_id, a.attempt_id),
        "startedOn": time(made.began),
        "finishedOn": time(made.ended),
    });
    if let Some(failed) = made.failed {
        // SLSA wants the name of the vendor before a field that is not its own.
        metadata["iogrid_exit_code"] = failed.exit_code.into();
        metadata["iogrid_failure"] = failed.word.into();
    }
    json!({
        "_type": "https://in-toto.io/Statement/v1",
        "subject": made.files.iter().map(subject).collect::<Vec<_>>(),
        "predicateType": "https://slsa.dev/provenance/v1",
        "predicate": {
            "buildDefinition": {
                "buildType": build_type(a.platform, made.failed.is_some()),
                "externalParameters": order,
                "internalParameters": { "image": about(a, image) },
                "resolvedDependencies": [fetched, came_from(a.platform, image)],
            },
            "runDetails": {
                "builder": {
                    "id": BUILDER,
                    "version": { "iogridd": VERSION },
                },
                "metadata": metadata,
            },
        },
    })
}

/// The image for Android is made on this Mac, always.
fn made_here(platform: Platform, r: &Record) -> bool {
    platform == Platform::Android || r.made_here()
}

fn about(a: &Assignment, r: &Record) -> Value {
    let made_here = made_here(a.platform, r);
    let mut about = json!({ "name": a.image(), "made_on_this_mac": made_here });
    if a.platform == Platform::Android {
        return about;
    }
    about["xcode"] = r.xcode.as_str().into();
    about["macos"] = r.macos.as_str().into();
    if made_here {
        about["xcode_build"] = r.build.as_str().into();
        about["ios_simulator"] = r.runtime.as_str().into();
    }
    about
}

/// The published image that it is, or that it was made from.
fn came_from(platform: Platform, r: &Record) -> Value {
    let name = if made_here(platform, r) {
        "base image"
    } else {
        "image"
    };
    let mut from = json!({ "name": name, "uri": format!("oci://{}", r.from) });
    if let Some((_, sum)) = r.from.split_once("@sha256:") {
        from["digest"] = json!({ "sha256": sum });
    }
    from
}

#[cfg(test)]
mod tests {
    use super::*;

    /// The tests of `cmd/iogrid` and of the build-gateway read the same file.
    const SAMPLES: &str = include_str!("../testdata/statements.json");

    fn assignment(source: Source) -> Assignment {
        let mut a = Assignment {
            build_id: "b-0123456789abcdef".into(),
            attempt_id: "11111111-2222-4333-8444-555555555555".parse().unwrap(),
            build_command: "make \"App\" && echo 'ü'\nls".into(),
            tart_image: "ghcr.io/cirruslabs/macos-tahoe-xcode:26.5".into(),
            source,
            env: [("COLOUR".to_string(), "blue".to_string())].into(),
            artifact_paths: vec!["build/**/*.ipa".into()],
            timeout_secs: 3600,
            xcode_version: "26.5".into(),
            // Only one of the two samples has it, as only some orders have.
            nonce: match source {
                Source::Git => String::new(),
                Source::Upload => "SAMPLE-OF-A-NONCE-1".into(),
            },
            ..Assignment::default()
        };
        let secrets = [("TOKEN".to_string(), "s3cret-value".to_string())];
        a.secrets = secrets.into_iter().collect();
        if source == Source::Git {
            a.repo_url = "https://github.com/example/app.git".into();
            a.git_ref = "main".into();
        }
        a
    }

    fn sum(content: &str) -> String {
        let sum = Sha256::digest(content);
        sum.iter().map(|b| format!("{b:02x}")).collect()
    }

    /// The customer compares this with what he has ordered.
    #[test]
    fn it_says_which_xcode_is_in_the_image() {
        for xcode in ["16.2", "26.5"] {
            let image = Record {
                xcode: xcode.into(),
                ..Record::default()
            };
            let payload = sample(&assignment(Source::Git), &image, None)["payload"].take();
            let payload = STANDARD.decode(payload.as_str().unwrap()).unwrap();
            let said: Value = serde_json::from_slice(&payload).unwrap();
            let build = &said["predicate"]["buildDefinition"];
            assert_eq!(build["internalParameters"]["image"]["xcode"], xcode);
            assert_eq!(build["externalParameters"]["xcode"], "26.5");
        }
    }

    /// Nothing about a build for Android may look as if an Xcode had been in it.
    #[test]
    fn it_says_for_which_platform_the_build_was() {
        let mut a = assignment(Source::Git);
        let said = |a: &Assignment| statement(a, &Record::default(), &Made::default());
        let iphone = said(&a);
        a.platform = Platform::Android;
        a.image = "iogrid-android:1".into();
        let android = said(&a);
        let order = "/predicate/buildDefinition/externalParameters/platform";
        assert_eq!(iphone.pointer(order), None);
        assert_eq!(android.pointer(order), Some(&json!("android")));
        let image = "/predicate/buildDefinition/internalParameters/image";
        let made_here = json!({ "name": "iogrid-android:1", "made_on_this_mac": true });
        assert_eq!(android.pointer(image), Some(&made_here));
        assert!(iphone.to_string().contains("#ios-build-v1"), "{iphone}");
        let android = android.to_string();
        assert!(android.contains("#android-build-v1"), "{android}");
        assert!(!android.contains("xcode"), "{android}");
    }

    fn sample(a: &Assignment, image: &Record, failed: Option<Failed>) -> Value {
        let file = |name: &str, content: &str| File {
            name: name.into(),
            size: content.len() as u64,
            sha256: sum(content),
        };
        let commit = "0123456789abcdef0123456789abcdef01234567";
        let made = Made {
            source: match a.source {
                Source::Git => commit.to_string(),
                Source::Upload => sum("the source"),
            },
            began: "2026-12-24T10:00:00Z".parse().unwrap(),
            ended: "2026-12-24T10:05:07.9Z".parse().unwrap(),
            files: match failed {
                None => vec![file("App.ipa", "the app"), file("Log.zip", "the log")],
                Some(_) => vec![file("Shot.png", "a picture"), file("run.log", "it broke")],
            },
            failed,
        };
        let text = statement(a, image, &made).to_string();
        assert!(text.contains("TOKEN") && !text.contains("s3cret-value"));
        // A key that everybody knows, for the tests only.
        envelope(&SigningKey::from_bytes(&[7; 32]), text.as_bytes())
    }

    #[test]
    fn the_samples_are_what_this_program_signs() {
        let from = format!("ghcr.io/cirruslabs/macos@sha256:{}", sum("an image"));
        let ready = Record {
            xcode: "26.5".into(),
            macos: "26".into(),
            from,
            ..Record::default()
        };
        let made_here = Record {
            build: "17F42".into(),
            runtime: "iOS 26.5 (23F77)".into(),
            ..ready.clone()
        };
        let upload = assignment(Source::Upload);
        let mut wants_files = upload.clone();
        wants_files.artifact_paths_on_failure = vec!["build/*.log".into(), "*.png".into()];
        let failed = Failed {
            exit_code: 65,
            word: "command",
        };
        let android = Assignment {
            platform: Platform::Android,
            image: "iogrid-android:1".into(),
            memory_mib: 6144,
            tart_image: String::new(),
            xcode_version: String::new(),
            artifact_paths: vec!["app/build/outputs/**/*.apk".into()],
            ..assignment(Source::Git)
        };
        let mut android_wants_files = android.clone();
        android_wants_files.artifact_paths_on_failure = vec!["**/build/reports/**".into()];
        let debian = Record {
            platform: Platform::Android,
            recipe: 1,
            from: format!("ghcr.io/cirruslabs/debian@sha256:{}", sum("a base")),
            ..Record::default()
        };
        let now = json!({
            "public_key": written(&SigningKey::from_bytes(&[7; 32]).verifying_key()),
            "git": sample(&assignment(Source::Git), &ready, None),
            "upload": sample(&upload, &made_here, None),
            "failed": sample(&wants_files, &made_here, Some(failed)),
            "android": sample(&android, &debian, None),
            "android_failed": sample(&android_wants_files, &debian, Some(failed)),
        });
        let samples: Value = serde_json::from_str(SAMPLES).unwrap();
        assert!(now == samples, "now it is\n{now:#}");
    }

    #[test]
    fn a_key_is_made_once_and_for_its_owner_only() {
        let dir = tempfile::tempdir().unwrap();
        let keys: Vec<String> = std::thread::scope(|s| {
            let asked: Vec<_> = (0..8)
                .map(|_| s.spawn(|| public_key(dir.path()).unwrap()))
                .collect();
            asked.into_iter().map(|a| a.join().unwrap()).collect()
        });
        assert!(keys.iter().all(|k| *k == keys[0]), "{keys:?}");
        let there = std::fs::read_dir(dir.path()).unwrap();
        let there: Vec<_> = there.map(|e| e.unwrap().file_name()).collect();
        assert_eq!(there, [KEY_FILE]);
        let file = dir.path().join(KEY_FILE);
        #[cfg(unix)]
        {
            let mode = std::os::unix::fs::PermissionsExt::mode(
                &std::fs::metadata(&file).unwrap().permissions(),
            );
            assert_eq!(mode & 0o777, 0o600);
        }

        // Of several who want to make it one alone has made it, and only that one says so.
        assert!(!make_key(&file).unwrap());
        assert_eq!(public_key(dir.path()).unwrap(), keys[0]);
        assert!(make_key(&dir.path().join("another")).unwrap());

        // Without its key a Mac is another one, but nobody gets a new key by accident.
        std::fs::write(&file, "half a k").unwrap();
        assert!(public_key(dir.path()).unwrap_err().contains("no key"));
        assert_eq!(std::fs::read_to_string(&file).unwrap(), "half a k");
        assert!(key_in_use(dir.path()).unwrap().contains("no key"));
        std::fs::remove_file(&file).unwrap();
        assert_eq!(key_in_use(dir.path()), None);
        assert!(!file.exists());
        assert_ne!(public_key(dir.path()).unwrap(), keys[0]);
    }

    /// What `run` returns, and what its thread writes into the log meanwhile.
    fn heard<T>(run: impl FnOnce() -> T) -> (T, String) {
        #[derive(Clone, Default)]
        struct Log(std::sync::Arc<std::sync::Mutex<Vec<u8>>>);
        impl Write for Log {
            fn write(&mut self, some: &[u8]) -> io::Result<usize> {
                self.0.lock().unwrap().write(some)
            }
            fn flush(&mut self) -> io::Result<()> {
                Ok(())
            }
        }
        // As long as there is one subscriber only, tracing asks the thread that comes to a
        // line first whether it is wanted, and keeps the answer for all threads. That may be
        // a test which listens to nothing. With a second one it asks them all.
        static SECOND: std::sync::OnceLock<tracing::Dispatch> = std::sync::OnceLock::new();
        SECOND.get_or_init(|| tracing::Dispatch::new(tracing::subscriber::NoSubscriber::default()));
        let log = Log::default();
        let to = log.clone();
        let said = tracing_subscriber::fmt()
            .with_ansi(false)
            .with_writer(move || to.clone())
            .finish();
        let returned = tracing::subscriber::with_default(said, run);
        let log = String::from_utf8(log.0.lock().unwrap().clone()).unwrap();
        (returned, log)
    }

    #[test]
    fn a_line_that_another_thread_came_to_first_is_heard() {
        let line = || tracing::warn!("a line");
        let ((), log) = heard(|| {
            std::thread::scope(|other| drop(other.spawn(line)));
            line();
        });
        assert_eq!(log.matches("a line").count(), 1, "{log}");
    }

    /// Customers refuse a key that they do not know. So its owner has to see that there is
    /// a new one, and since when.
    #[test]
    fn a_new_key_is_not_silent() {
        let dir = tempfile::tempdir().unwrap();
        let ask = || {
            let (shown, log) = heard(|| public_key(dir.path()));
            (shown.unwrap(), log)
        };
        let (first, log) = ask();
        let in_use = key_in_use(dir.path()).unwrap();
        let (key, made) = in_use.split_once(", made ").unwrap();
        assert!(log.contains(key) && log.contains("a new one"), "{log}");
        assert!(
            first.ends_with(&format!("\n# {key}\n# made {made}")),
            "{first}"
        );
        let made: DateTime<Utc> = made.parse().unwrap();
        assert!((Utc::now() - made).num_seconds().abs() < 60, "{made}");
        let secret = std::fs::read_to_string(dir.path().join(KEY_FILE)).unwrap();
        let secret = secret.lines().next().unwrap();
        assert!(!log.contains(secret) && !first.contains(secret));

        assert_eq!(ask(), (first.clone(), String::new()), "it is still there");
        std::fs::remove_file(dir.path().join(KEY_FILE)).unwrap();
        let (second, log) = ask();
        assert_ne!(first, second);
        assert!(log.contains("a new one"), "{log}");
    }
}
