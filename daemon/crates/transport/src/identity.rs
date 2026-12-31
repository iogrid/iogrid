//! Daemon identity — cert + key bundle on disk, plus the one-shot pairing
//! flow that exchanges an enrolment token for a freshly-minted mTLS cert.
//!
//! On first run the daemon has no cert. The user pastes (or the installer
//! provides) a pairing token; the daemon POSTs that token to the
//! coordinator's `/api/v1/providers/pair` endpoint, receives a PEM cert +
//! key pair, and writes them to disk with 0600 permissions.
//!
//! This module exposes:
//!
//! * [`IdentityBundle::load`] — read cert.pem + key.pem from disk.
//! * [`IdentityBundle::save`] — atomically write them.
//! * [`PairingClient`] — issue the pair RPC.

use std::path::{Path, PathBuf};

use serde::{Deserialize, Serialize};
use thiserror::Error;

use crate::same_computer::ComputerMark;

/// Identity errors.
#[derive(Debug, Error)]
pub enum IdentityError {
    /// I/O failure while reading or writing the on-disk bundle.
    #[error("{path} cannot be read or written: {source}")]
    Io {
        /// Path that was being read/written.
        path: PathBuf,
        /// Underlying I/O error.
        #[source]
        source: std::io::Error,
    },
    /// Bundle is empty or malformed.
    #[error("identity bundle malformed: {0}")]
    Malformed(String),
    /// The coordinator did not answer, or not in a way that makes sense. It
    /// may have paired this machine all the same.
    #[error("no answer from the server: {0}")]
    NoAnswer(String),
    /// The coordinator refuses to pair this machine and says why.
    #[error("{reason}")]
    Refused {
        /// HTTP status, see `connectCodeToHTTP` in providers-svc.
        status: u16,
        /// The reason, for the person at the machine.
        reason: String,
        /// An earlier try got no answer, so the coordinator may have paired
        /// this machine all the same.
        after_silence: bool,
    },
}

/// PEM-encoded cert + key bundle.
#[derive(Debug, Clone)]
pub struct IdentityBundle {
    /// PEM bytes of the leaf certificate.
    pub cert_pem: Vec<u8>,
    /// PEM bytes of the private key.
    pub key_pem: Vec<u8>,
}

impl IdentityBundle {
    /// Load cert + key from `dir/cert.pem` and `dir/key.pem`.
    pub fn load(dir: &Path) -> Result<Self, IdentityError> {
        let cert_path = dir.join("cert.pem");
        let key_path = dir.join("key.pem");
        let cert_pem = std::fs::read(&cert_path).map_err(|source| IdentityError::Io {
            path: cert_path.clone(),
            source,
        })?;
        let key_pem = std::fs::read(&key_path).map_err(|source| IdentityError::Io {
            path: key_path.clone(),
            source,
        })?;
        if cert_pem.is_empty() || key_pem.is_empty() {
            return Err(IdentityError::Malformed("empty PEM file".into()));
        }
        if !cert_pem.starts_with(b"-----BEGIN") {
            return Err(IdentityError::Malformed(
                "cert.pem does not start with -----BEGIN".into(),
            ));
        }
        if !key_pem.starts_with(b"-----BEGIN") {
            return Err(IdentityError::Malformed(
                "key.pem does not start with -----BEGIN".into(),
            ));
        }
        Ok(Self { cert_pem, key_pem })
    }

    /// Write cert + key to `dir/cert.pem` and `dir/key.pem`, see
    /// [`write_private`].
    pub fn save(&self, dir: &Path) -> Result<(), IdentityError> {
        write_private(&dir.join("cert.pem"), &self.cert_pem)?;
        write_private(&dir.join("key.pem"), &self.key_pem)
    }

    /// Write the pairing-derived UI-bridge bearer token to
    /// `dir/bearer.txt` with 0600 permissions on Unix. The token is the
    /// opaque string the supervisor generated via
    /// `BridgeState::generate_bearer()` at pair time; the same value is
    /// returned to the web client in `PairResponse.bearer_token`.
    ///
    /// Stored alongside cert.pem / key.pem so a daemon restart can
    /// re-arm `BridgeState::set_bearer_token(Some(load_bearer()?))`
    /// without re-pairing. iogrid#438.
    pub fn save_bearer(dir: &Path, bearer: &str) -> Result<(), IdentityError> {
        write_private(&dir.join("bearer.txt"), bearer.as_bytes())
    }

    /// Load the pairing-derived UI-bridge bearer token from
    /// `dir/bearer.txt`. Returns `Ok(None)` if the file doesn't exist
    /// (legacy daemons pre-#438 won't have one — the supervisor falls
    /// back to pre-pair pass-through enforcement in that case).
    /// Returns `Err` only on real I/O failure (permissions, disk
    /// corruption).
    pub fn load_bearer(dir: &Path) -> Result<Option<String>, IdentityError> {
        let bearer_path = dir.join("bearer.txt");
        match std::fs::read_to_string(&bearer_path) {
            Ok(s) => {
                let trimmed = s.trim().to_string();
                if trimmed.is_empty() {
                    return Ok(None);
                }
                Ok(Some(trimmed))
            }
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(None),
            Err(source) => Err(IdentityError::Io {
                path: bearer_path,
                source,
            }),
        }
    }
}

/// The credential this host sends to the coordinator with every request, as
/// `Authorization: Bearer <token>`: the provider id, signed with the private
/// key in `dir/key.pem`. The coordinator holds the public half since pairing.
///
/// Format and checks: `coordinator/shared/providerauth`. The token does not
/// expire, so callers may build it once and keep it.
pub fn provider_token(dir: &Path, provider_id: &str) -> Result<String, IdentityError> {
    let path = dir.join("key.pem");
    let pem = std::fs::read(&path).map_err(|source| IdentityError::Io { path, source })?;
    let bad = |why: String| IdentityError::Malformed(format!("key.pem: {why}"));
    let key = rustls_pemfile::private_key(&mut &pem[..])
        .map_err(|e| bad(e.to_string()))?
        .ok_or_else(|| bad("no private key in it".into()))?;
    let key = rustls::crypto::ring::sign::any_ecdsa_type(&key).map_err(|e| bad(e.to_string()))?;
    let signer = key
        .choose_scheme(&[rustls::SignatureScheme::ECDSA_NISTP256_SHA256])
        .ok_or_else(|| bad("not an ECDSA P-256 key".into()))?;
    let signature = signer
        .sign(format!("iogrid-provider-token:v1:{provider_id}").as_bytes())
        .map_err(|e| bad(e.to_string()))?;
    let hex: String = signature.iter().map(|b| format!("{b:02x}")).collect();
    Ok(format!("iogridp1.{provider_id}.{hex}"))
}

/// Write a file of the state folder that nobody but its owner may read, and
/// make the folder if it is missing. The file is there whole or not at all, a
/// file that holds `data` already is not written again, and on Unix it has the
/// mode 0600 from its first moment on. On Windows the folder's rights count.
/// What root writes in the place of a file of somebody else belongs to him too.
pub fn write_private(path: &Path, data: &[u8]) -> Result<(), IdentityError> {
    let io = |path: &Path| {
        let path = path.to_path_buf();
        move |source| IdentityError::Io { path, source }
    };
    if std::fs::read(path).is_ok_and(|old| old == data) {
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            std::fs::set_permissions(path, std::fs::Permissions::from_mode(0o600))
                .map_err(io(path))?;
        }
        return Ok(());
    }
    if let Some(dir) = path.parent() {
        std::fs::create_dir_all(dir).map_err(io(dir))?;
    }
    let tmp = path.with_extension(format!("tmp.{}", std::process::id()));
    let _ = std::fs::remove_file(&tmp);
    let before = std::fs::symlink_metadata(path).ok();
    let written = write_new(&tmp, data, before.as_ref()).and_then(|()| std::fs::rename(&tmp, path));
    if written.is_err() {
        let _ = std::fs::remove_file(&tmp);
    }
    written.map_err(io(path))
}

/// Create a file that is not there yet, for its owner only, down to the disk. `before` is the
/// one whose place it takes.
#[cfg_attr(not(unix), allow(unused_variables))]
fn write_new(path: &Path, data: &[u8], before: Option<&std::fs::Metadata>) -> std::io::Result<()> {
    use std::io::Write;
    let mut options = std::fs::OpenOptions::new();
    options.write(true).create_new(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        options.mode(0o600);
    }
    let mut file = options.open(path)?;
    file.write_all(data)?;
    #[cfg(unix)]
    if let Some(before) = before {
        use std::os::unix::fs::{fchown, MetadataExt};
        let new = file.metadata()?;
        if new.uid() == 0 && before.uid() != 0 {
            fchown(&file, Some(before.uid()), Some(before.gid()))?;
        }
    }
    file.sync_all()
}

/// Pairing-request body — POST'd to `coordinator/api/v1/providers/pair`.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct PairingRequest {
    /// One-time pairing token displayed in the web UI during signup.
    pub pairing_token: String,
    /// CSR (PKCS#10 PEM) the daemon generated.
    pub csr_pem: String,
    /// Human-friendly display name the operator sees in /admin/providers
    /// and /provide. Populated from the OS hostname (`gethostname(3)` on
    /// Unix, `GetComputerNameExW` on Windows) at pairing time so the
    /// coordinator does not have to fall back to `provider-<short-id>`.
    ///
    /// It does not say which machine this is: the key does, and after that
    /// `computer_mark`.
    ///
    /// `#[serde(default, skip_serializing_if = "String::is_empty")]` so
    /// older daemons (or test harnesses) that ship an empty string get
    /// the legacy server-side fallback rather than a confusing empty
    /// `display_name`. The server-side handler treats empty as "I don't
    /// know my hostname; please derive one for me".
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub display_name: String,
    /// The id that this machine has already. The coordinator does not take it
    /// out of the account it is in, unless `change_account` says so.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub provider_id: String,
    /// The person wants the machine in the account of the code.
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub change_account: bool,
    /// By this the coordinator knows a computer of the same account again
    /// that was set up anew and has a new key.
    #[serde(default, skip_serializing_if = "ComputerMark::is_none")]
    pub computer_mark: ComputerMark,
}

/// Read the OS hostname and normalise it for use as a provider
/// display-name. Returns an empty string when the OS lookup fails —
/// callers MUST treat that as "let the coordinator derive a fallback".
///
/// Normalisation:
///   * Strip a trailing `.local` (macOS bonjour suffix) so paired Macs
///     show as `Studio-Mac-mini-2` rather than `Studio-Mac-mini-2.local`.
///   * Trim ASCII whitespace.
///   * Truncate to 64 chars (DB column is unconstrained TEXT, but the
///     operator-visible chrome looks bad past ~64 chars).
///
/// The function is infallible from the caller's point of view: failure
/// to read the hostname is reported as `""`, never as a panic. The
/// daemon's pair flow is too important to crash on a missing hostname.
pub fn local_display_name() -> String {
    let raw = match hostname::get() {
        Ok(os) => os.to_string_lossy().into_owned(),
        Err(_) => return String::new(),
    };
    let trimmed = raw.trim();
    let stripped = trimmed
        .strip_suffix(".local")
        .or_else(|| trimmed.strip_suffix(".lan"))
        .unwrap_or(trimmed);
    let bounded: String = stripped.chars().take(64).collect();
    bounded
}

/// Pairing-response body returned by the coordinator.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct PairingResponse {
    /// Signed leaf cert.
    pub cert_pem: String,
    /// Provider id assigned by the coordinator.
    pub provider_id: String,
    /// Issued CA chain for the coordinator's leaf.
    pub server_ca_pem: String,
}

/// Pairing client — the supervisor calls this once on first boot.
pub struct PairingClient {
    /// URL of the coordinator's pairing endpoint (no auth required — the
    /// pairing token is the authenticator).
    pub pair_endpoint: String,
}

/// How often a pairing is tried when no answer comes. Asking again is safe: the
/// coordinator gives the same machine to the same code and key.
const PAIRING_TRIES: u32 = 3;
/// The one of macOS itself: a name alone could be another program.
const CURL: &str = if cfg!(target_os = "macos") {
    "/usr/bin/curl"
} else {
    "curl"
};

impl PairingClient {
    /// Send the request until there is an answer.
    pub async fn pair(&self, req: &PairingRequest) -> Result<PairingResponse, IdentityError> {
        let body = self.ask(serde_json::to_value(req)).await?;
        serde_json::from_slice(&body)
            .map_err(|e| IdentityError::NoAnswer(format!("unexpected answer: {e}")))
    }

    /// Ask if [`PairingClient::pair`] would be accepted. This changes nothing.
    pub async fn check(&self, req: &PairingRequest) -> Result<(), IdentityError> {
        let mut req = serde_json::to_value(req);
        if let Ok(serde_json::Value::Object(fields)) = &mut req {
            fields.insert("check".into(), true.into());
        }
        self.ask(req).await.map(|_| ())
    }

    async fn ask(
        &self,
        req: serde_json::Result<serde_json::Value>,
    ) -> Result<Vec<u8>, IdentityError> {
        let mut req = req.map_err(|e| IdentityError::Malformed(e.to_string()))?;
        let mut tries = 1;
        loop {
            match self.post(&req.to_string()).await {
                // A coordinator from before the mark takes no field that it does not know, and the
                // code is not used then. Without the mark it answers as it always did.
                Err(IdentityError::Refused { status: 400, .. }) if without_mark(&mut req) => {}
                Err(IdentityError::NoAnswer(why)) if tries < PAIRING_TRIES => {
                    tracing::debug!(why, "no answer to the pairing, asking again");
                    tries += 1;
                    tokio::time::sleep(std::time::Duration::from_secs(2)).await;
                }
                Err(IdentityError::Refused { status, reason, .. }) => {
                    return Err(IdentityError::Refused {
                        status,
                        reason,
                        after_silence: tries > 1,
                    });
                }
                answer => return answer,
            }
        }
    }

    /// One HTTP request. [`CURL`] is on every macOS, Windows and Linux that the
    /// installer runs on. The code goes to it over its standard input.
    async fn post(&self, body: &str) -> Result<Vec<u8>, IdentityError> {
        use tokio::io::AsyncWriteExt;
        let no_answer = |why: String| IdentityError::NoAnswer(why);
        let mut child = tokio::process::Command::new(CURL)
            .args(["-sSL", "--connect-timeout", "15", "--max-time", "60"])
            .args(["-X", "POST", "-H", "content-type: application/json"])
            .args(["--data-binary", "@-", "-w", "\n%{http_code}"])
            .arg(&self.pair_endpoint)
            .stdin(std::process::Stdio::piped())
            .stdout(std::process::Stdio::piped())
            .stderr(std::process::Stdio::piped())
            .spawn()
            .map_err(|e| no_answer(format!("curl does not start: {e}")))?;
        if let Some(mut stdin) = child.stdin.take() {
            // A curl that has ended already says below why.
            let _ = stdin.write_all(body.as_bytes()).await;
        }
        let out = child
            .wait_with_output()
            .await
            .map_err(|e| no_answer(format!("curl: {e}")))?;
        if !out.status.success() {
            return Err(no_answer(
                String::from_utf8_lossy(&out.stderr).trim().to_string(),
            ));
        }
        let end = out.stdout.iter().rposition(|b| *b == b'\n').unwrap_or(0);
        let status = String::from_utf8_lossy(&out.stdout[end..]).trim().parse();
        let answer = &out.stdout[..end];
        match status.unwrap_or(0) {
            200..=299 => Ok(answer.to_vec()),
            // Too slow and too many are no decision about this machine.
            status @ 400..=499 if ![408, 425, 429].contains(&status) => {
                Err(IdentityError::Refused {
                    status,
                    reason: reason_in(answer),
                    after_silence: false,
                })
            }
            status => Err(no_answer(format!("HTTP {status}: {}", reason_in(answer)))),
        }
    }
}

/// Takes the mark out of a request; false if there is none in it.
fn without_mark(req: &mut serde_json::Value) -> bool {
    let fields = req.as_object_mut();
    fields.is_some_and(|f| f.remove("computer_mark").is_some())
}

/// The text of `{"error": "..."}`, or else the start of what came.
fn reason_in(answer: &[u8]) -> String {
    #[derive(Deserialize)]
    struct Refusal {
        error: String,
    }
    match serde_json::from_slice::<Refusal>(answer) {
        Ok(refusal) => refusal.error,
        Err(_) => String::from_utf8_lossy(answer).chars().take(200).collect(),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn load_then_save_round_trip() {
        let dir = tempfile::tempdir().unwrap();
        let b = IdentityBundle {
            cert_pem: b"-----BEGIN CERTIFICATE-----\nfake\n-----END CERTIFICATE-----\n".to_vec(),
            key_pem: b"-----BEGIN PRIVATE KEY-----\nfake\n-----END PRIVATE KEY-----\n".to_vec(),
        };
        b.save(dir.path()).unwrap();
        let r = IdentityBundle::load(dir.path()).unwrap();
        assert_eq!(r.cert_pem, b.cert_pem);
        assert_eq!(r.key_pem, b.key_pem);
    }

    #[cfg(unix)]
    #[test]
    fn a_secret_file_is_never_readable_by_others() {
        use std::os::unix::fs::{MetadataExt, PermissionsExt};
        let dir = tempfile::tempdir().unwrap();
        // write_new makes the file; nothing comes between that and its mode.
        let new = dir.path().join("new");
        write_new(&new, b"secret", None).unwrap();
        assert_eq!(std::fs::metadata(&new).unwrap().mode() & 0o777, 0o600);

        let key = dir.path().join("state/key.pem");
        write_private(&key, b"one").unwrap();
        assert_eq!(std::fs::metadata(&key).unwrap().mode() & 0o777, 0o600);
        // The same content again: the same file, and a wrong mode is put right.
        std::fs::set_permissions(&key, std::fs::Permissions::from_mode(0o644)).unwrap();
        let before = std::fs::metadata(&key).unwrap().ino();
        write_private(&key, b"one").unwrap();
        let after = std::fs::metadata(&key).unwrap();
        assert_eq!((after.ino(), after.mode() & 0o777), (before, 0o600));
        write_private(&key, b"two").unwrap();
        assert_eq!(std::fs::read(&key).unwrap(), b"two");
        assert_eq!(
            std::fs::read_dir(key.parent().unwrap()).unwrap().count(),
            1,
            "nothing is left beside it"
        );
    }

    #[test]
    fn load_rejects_missing() {
        let dir = tempfile::tempdir().unwrap();
        let err = IdentityBundle::load(dir.path()).unwrap_err();
        assert!(matches!(err, IdentityError::Io { .. }));
    }

    #[test]
    fn load_rejects_garbage_pem() {
        let dir = tempfile::tempdir().unwrap();
        std::fs::write(dir.path().join("cert.pem"), b"not a pem").unwrap();
        std::fs::write(dir.path().join("key.pem"), b"not a pem either").unwrap();
        let err = IdentityBundle::load(dir.path()).unwrap_err();
        assert!(matches!(err, IdentityError::Malformed(_)));
    }

    #[test]
    fn provider_token_needs_a_usable_key() {
        let dir = tempfile::tempdir().unwrap();
        let err = provider_token(dir.path(), "p").unwrap_err();
        assert!(matches!(err, IdentityError::Io { .. }));
        for pem in [
            "",
            "not a pem",
            "-----BEGIN PRIVATE KEY-----\nZmFrZQ==\n-----END PRIVATE KEY-----\n",
        ] {
            std::fs::write(dir.path().join("key.pem"), pem).unwrap();
            let err = provider_token(dir.path(), "p").unwrap_err();
            assert!(matches!(err, IdentityError::Malformed(_)), "{pem:?}: {err}");
        }
    }

    #[test]
    fn pairing_request_skips_empty_display_name_on_wire() {
        // Older daemons must round-trip through serde without emitting a
        // `"display_name":""` field — the server-side fallback (`provider-
        // <short-id>`) only triggers when the JSON field is absent.
        let req = PairingRequest {
            pairing_token: "tok".into(),
            csr_pem: "csr".into(),
            ..PairingRequest::default()
        };
        let json = serde_json::to_string(&req).unwrap();
        assert!(
            !json.contains("display_name"),
            "empty display_name must be skipped on the wire; got {json}"
        );
    }

    #[test]
    fn pairing_request_serializes_populated_display_name() {
        // The happy path: a daemon with a known hostname ships it so the
        // coordinator can use it as both the operator-visible label AND
        // the dedupe key for re-pair.
        let req = PairingRequest {
            pairing_token: "tok".into(),
            csr_pem: "csr".into(),
            display_name: "Studio-Mac-mini-2".into(),
            ..PairingRequest::default()
        };
        let json = serde_json::to_string(&req).unwrap();
        assert!(
            json.contains("\"display_name\":\"Studio-Mac-mini-2\""),
            "populated display_name must round-trip; got {json}"
        );
    }

    #[test]
    fn pairing_request_accepts_missing_display_name_field() {
        // Server-side / replay path: a payload from an older daemon (no
        // display_name field at all) must still deserialize cleanly with
        // the field defaulted to "".
        let body = br#"{"pairing_token":"tok","csr_pem":"csr"}"#;
        let req: PairingRequest = serde_json::from_slice(body).unwrap();
        assert_eq!(req.display_name, "");
        assert_eq!(req.pairing_token, "tok");
    }

    #[test]
    fn local_display_name_returns_non_empty_or_empty_on_supported_oses() {
        // Cannot assert a specific hostname (test runs anywhere), but the
        // helper must never panic and must NOT return whitespace-padded
        // garbage. On any sane CI/dev box the OS hostname is set, so we
        // tolerate either a populated value (the common case) or "" (the
        // documented infallible-failure path).
        let h = local_display_name();
        assert_eq!(
            h,
            h.trim(),
            "local_display_name returned untrimmed value: {h:?}"
        );
        assert!(
            h.chars().count() <= 64,
            "local_display_name returned >64 chars: {h:?}"
        );
        if !h.is_empty() {
            assert!(
                !h.ends_with(".local"),
                ".local suffix must be stripped: {h:?}"
            );
            assert!(!h.ends_with(".lan"), ".lan suffix must be stripped: {h:?}");
        }
    }

    // ----- bearer.txt persistence (iogrid#438) -----

    #[test]
    fn bearer_save_load_round_trip() {
        let dir = tempfile::tempdir().unwrap();
        // Before save: no file → load returns Ok(None).
        let loaded = IdentityBundle::load_bearer(dir.path()).unwrap();
        assert_eq!(loaded, None);

        // Save a token + load it back.
        IdentityBundle::save_bearer(dir.path(), "tok-abc-123").unwrap();
        let loaded = IdentityBundle::load_bearer(dir.path()).unwrap();
        assert_eq!(loaded.as_deref(), Some("tok-abc-123"));
    }

    #[test]
    fn bearer_load_strips_trailing_whitespace() {
        let dir = tempfile::tempdir().unwrap();
        // Simulate a token written with a trailing newline (the common
        // case if an operator manually populated the file with
        // `echo TOKEN > bearer.txt`).
        std::fs::write(dir.path().join("bearer.txt"), "tok-xyz\n").unwrap();
        let loaded = IdentityBundle::load_bearer(dir.path()).unwrap();
        assert_eq!(loaded.as_deref(), Some("tok-xyz"));
    }

    #[test]
    fn bearer_load_returns_none_on_empty_file() {
        let dir = tempfile::tempdir().unwrap();
        std::fs::write(dir.path().join("bearer.txt"), "   \n\n").unwrap();
        let loaded = IdentityBundle::load_bearer(dir.path()).unwrap();
        assert_eq!(loaded, None);
    }

    #[cfg(unix)]
    #[test]
    fn bearer_save_sets_0600_permissions() {
        use std::os::unix::fs::PermissionsExt;
        let dir = tempfile::tempdir().unwrap();
        IdentityBundle::save_bearer(dir.path(), "tok-secret").unwrap();
        let meta = std::fs::metadata(dir.path().join("bearer.txt")).unwrap();
        let mode = meta.permissions().mode() & 0o777;
        assert_eq!(mode, 0o600, "expected 0600, got {mode:o}");
    }
}
