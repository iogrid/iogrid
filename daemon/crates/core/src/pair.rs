//! Pairing: this machine gets an identity that belongs to somebody's account.
//!
//! `iogridd pair` does it with a code from a command line, and [`crate::connect`] with one
//! that comes through the browser of this machine.

use std::path::Path;

use anyhow::{Context, Result};
use base64::engine::general_purpose::URL_SAFE_NO_PAD;
use base64::Engine as _;

use crate::DaemonConfig;

/// CSR + keypair the daemon presents at pairing time.
///
/// The PEM-encoded private key stays on disk (`key.pem` in the state folder); only
/// the CSR PEM travels over the wire to providers-svc. Without this the
/// daemon used to ship a placeholder string as the private key — see
/// #235.
pub struct LocalPairingKey {
    /// What travels to the server.
    pub csr_pem: String,
    /// What stays here.
    pub key_pem: String,
    /// It was made just now and is not on the disk yet.
    pub new: bool,
}

/// Reuse the daemon's persisted ECDSA-P256 keypair if `state_dir/key.pem`
/// exists + is non-empty; otherwise mint a fresh one.
///
/// The CSR's subject CommonName is intentionally a placeholder
/// ("daemon-pair-pending"): providers-svc rewrites the issued
/// certificate's CN to the real provider id (it does not echo the CSR's
/// subject back).
///
/// Why reuse — refs #502. providers-svc dedupes pair calls by the
/// daemon's SubjectPublicKey: re-pairing from the same host MUST present
/// the same SPKI so the coordinator recognises the row and refreshes it
/// in-place (preserving `provider_id`) instead of minting a fresh UUID
/// row that orphans every existing workload assignment / earnings entry.
/// macOS hostnames drift (Bonjour `-2`/`-3` suffixes, cold-boot
/// `localhost`, user-driven renames), so the OS-hostname-based
/// `display_name` dedupe alone is not enough — the SPKI is the stable
/// identity anchor. Wiping the state folder (uninstall + reinstall) mints a
/// new one; then `computer_mark` tells providers-svc that it is the same
/// computer (iogrid_transport::same_computer).
pub fn load_or_mint_pairing_key(state_dir: &Path) -> Result<LocalPairingKey> {
    let key_path = state_dir.join("key.pem");
    let pem = match std::fs::read_to_string(&key_path) {
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => String::new(),
        // Somebody else's key, say root's: a new one would take its place.
        read => read.with_context(|| format!("read the key {}", key_path.display()))?,
    };
    let new = pem.trim().is_empty();
    let key_pair = if new {
        rcgen::KeyPair::generate_for(&rcgen::PKCS_ECDSA_P256_SHA256)
            .context("rcgen: generate ECDSA P-256 keypair")?
    } else {
        rcgen::KeyPair::from_pem(&pem)
            .with_context(|| format!("rcgen: load existing key.pem at {}", key_path.display()))?
    };
    let mut params = rcgen::CertificateParams::new(Vec::<String>::new())
        .context("rcgen: create CertificateParams")?;
    params.distinguished_name = rcgen::DistinguishedName::new();
    params
        .distinguished_name
        .push(rcgen::DnType::CommonName, "daemon-pair-pending");
    let csr = params
        .serialize_request(&key_pair)
        .context("rcgen: serialize CSR")?;
    Ok(LocalPairingKey {
        csr_pem: csr.pem().context("rcgen: encode CSR PEM")?,
        key_pem: key_pair.serialize_pem(),
        new,
    })
}

/// The account of which a code says that it is: `<random>.<label in base64>`, see
/// `newPairingToken` in providers-svc. The server knows a code by the hash of all of it, so
/// this counts only once it has taken the code.
fn account_in(code: &str) -> String {
    let label = code.split_once('.').map(|(_, label)| label);
    let label = label.and_then(|l| URL_SAFE_NO_PAD.decode(l).ok());
    let label = label.and_then(|l| String::from_utf8(l).ok());
    let label = label.filter(|l| l.len() <= 100 && !l.contains(char::is_control));
    label.unwrap_or_default()
}

/// Pair this machine and return the line for the person. With `check` only ask
/// if the server would accept.
pub async fn run_pair(
    state_dir: &Path,
    code: &str,
    coordinator_url: Option<&str>,
    change_account: bool,
    check: bool,
) -> Result<String> {
    use iogrid_transport::identity::{
        local_display_name, write_private, IdentityBundle, IdentityError, PairingClient,
        PairingRequest,
    };
    use iogrid_transport::same_computer::ComputerMark;
    let mut cfg = DaemonConfig::read(state_dir)?;
    if let Some(u) = coordinator_url {
        cfg.coordinator_url = u.trim_end_matches('/').to_string();
    }
    let local = load_or_mint_pairing_key(state_dir).context("load or mint local keypair")?;
    let client = PairingClient {
        pair_endpoint: format!("{}/api/v1/providers/pair", cfg.coordinator_url),
    };
    let request = PairingRequest {
        pairing_token: code.to_string(),
        csr_pem: local.csr_pem,
        // The label of the machine on the website; the key says which one it
        // is. Empty: the server makes a label.
        display_name: local_display_name(),
        provider_id: cfg.provider_id.clone(),
        change_account,
        computer_mark: ComputerMark::of_this_computer().await,
    };
    if check {
        client.check(&request).await?;
        return Ok("the server accepts this code".into());
    }

    // The key is on the disk before the server learns of it. If the answer gets
    // lost, the same command finds the same key and gets the same machine.
    let key_path = state_dir.join("key.pem");
    let new_folder = !state_dir.exists();
    if local.new {
        write_private(&key_path, local.key_pem.as_bytes()).context("store the new key")?;
    }
    let answer = match client.pair(&request).await {
        Ok(answer) => answer,
        Err(e) => {
            // Refused at once: no machine has this key, so it leaves nothing behind.
            let at_once = matches!(
                e,
                IdentityError::Refused {
                    after_silence: false,
                    ..
                }
            );
            if local.new && at_once {
                let _ = std::fs::remove_file(&key_path);
                if new_folder {
                    let _ = std::fs::remove_dir(state_dir);
                }
            }
            return Err(e.into());
        }
    };
    // Another id is another machine for everybody, and it may be another person's. Their own
    // devices go out through it when they have said so themselves. Not only a change of the
    // account brings one: a machine that its owner took out of the account may join any.
    if cfg.provider_id != answer.provider_id {
        iogrid_line::own_devices::choose(state_dir, false)
            .context("take back the yes to the devices of the owner before")?;
        crate::sharing::no(state_dir)
            .context("take back the yes of the owner before to people at the VPN")?;
    }
    // Nor has another one answered what the Mac asked the one before. Before its first account nobody was asked: then
    // it is his own word, with the command that installs it.
    if !cfg.provider_id.is_empty() && cfg.provider_id != answer.provider_id {
        cfg.asked_about_models = false;
    }
    // In another account it is another machine, and what the customers of the old owner
    // trust must not sign for the new one. Without the old id nobody knows whose it was.
    if change_account && cfg.provider_id != answer.provider_id {
        match std::fs::remove_file(state_dir.join(iogrid_workload_ios::KEY_FILE)) {
            Err(e) if e.kind() != std::io::ErrorKind::NotFound => {
                return Err(e).context("delete the key for the results of iOS builds");
            }
            _ => {}
        }
    }
    cfg.provider_id = answer.provider_id.clone();
    cfg.account = account_in(code);
    cfg.save()?;
    IdentityBundle {
        cert_pem: answer.cert_pem.into_bytes(),
        key_pem: local.key_pem.into_bytes(),
    }
    .save(state_dir)
    .context("persist identity bundle")?;
    Ok(format!("paired: provider_id={}", answer.provider_id))
}

/// `iogridd pair` ends with this when the machine is in another account.
pub const EXIT_OTHER_ACCOUNT: i32 = 5;

/// What a person reads when the pairing fails, and the exit code for the
/// installers.
pub fn refusal(e: &anyhow::Error) -> (String, i32) {
    use iogrid_transport::identity::IdentityError::{NoAnswer, Refused};
    match e.downcast_ref() {
        Some(Refused {
            status: 403,
            reason,
            ..
        }) => (
            format!("The server refused: {reason}. A code works for one machine and for some minutes. Get a new command at https://iogrid.org/onboard"),
            1,
        ),
        Some(Refused {
            status: 409,
            reason,
            ..
        }) => (
            format!("The server refused: {reason}. With --change-account it moves to the account that the code comes from."),
            EXIT_OTHER_ACCOUNT,
        ),
        Some(Refused {
            status: 412,
            reason,
            ..
        }) => (
            format!("The server refused: {reason}. A new code does not change that."),
            1,
        ),
        Some(Refused { reason, .. }) => (format!("The server refused: {reason}"), 1),
        Some(NoAnswer(_)) => (
            format!("Pairing failed, {e}. Run the same command again, with the same code: nothing gets lost by that."),
            1,
        ),
        _ => (format!("Pairing failed: {e:#}"), 1),
    }
}

#[cfg(test)]
pub(crate) mod tests {
    /// Our service, which takes the code `good` only.
    pub(crate) async fn service() -> String {
        use axum::http::StatusCode;
        use axum::{routing::post, Json, Router};
        let pair = |body: String| async move {
            let code: serde_json::Value = serde_json::from_str(&body).unwrap();
            if !code.to_string().contains("good") {
                let no = serde_json::json!({ "error": "this code is not valid" });
                return (StatusCode::FORBIDDEN, Json(no));
            }
            let yes = serde_json::json!({
                "provider_id": "11111111-2222-3333-4444-555555555555",
                "cert_pem": "-----BEGIN CERTIFICATE-----\nx\n-----END CERTIFICATE-----\n",
                "server_ca_pem": "",
            });
            (StatusCode::OK, Json(yes))
        };
        let app = Router::new().route("/api/v1/providers/pair", post(pair));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let address = listener.local_addr().unwrap();
        tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        format!("http://{address}")
    }
}
