//! Who is at the other end. Each end makes a key for this one connection, the service tells each the other's
//! certificate, and TLS 1.3 takes that one and no other.

use std::sync::Arc;

use rcgen::{CertificateParams, DistinguishedName, KeyPair, PKCS_ECDSA_P256_SHA256};
use ring::rand::SystemRandom;
use ring::signature::{EcdsaKeyPair, ECDSA_P256_SHA256_ASN1_SIGNING};
use rustls::client::danger::HandshakeSignatureValid;
use rustls::crypto::{ring::default_provider, verify_tls13_signature, CryptoProvider};
use rustls::pki_types::{CertificateDer, PrivatePkcs8KeyDer, UnixTime};
use rustls::server::danger::{ClientCertVerified, ClientCertVerifier};
use rustls::{
    CertificateError, DigitallySignedStruct, DistinguishedName as Name, Error, SignatureScheme,
};

/// The protocol, as both ends name it in the handshake.
pub(crate) const PROTOCOL: &[u8] = b"iogrid-direct-1";

/// The key of this computer for one connection.
pub(crate) struct Key {
    pub(crate) cert: CertificateDer<'static>,
    pair: KeyPair,
    signs: EcdsaKeyPair,
}

impl Key {
    pub(crate) fn new() -> Result<Self, Box<dyn std::error::Error + Send + Sync>> {
        let pair = KeyPair::generate_for(&PKCS_ECDSA_P256_SHA256)?;
        let mut params = CertificateParams::new(Vec::<String>::new())?;
        params.distinguished_name = DistinguishedName::new(); // it says nothing about this computer
        params.not_before = rcgen::date_time_ymd(1970, 1, 1);
        params.not_after = rcgen::date_time_ymd(2100, 1, 1);
        let cert = params.self_signed(&pair)?.der().clone();
        let signs = EcdsaKeyPair::from_pkcs8(
            &ECDSA_P256_SHA256_ASN1_SIGNING,
            &pair.serialize_der(),
            &SystemRandom::new(),
        )
        .map_err(|e| e.to_string())?;
        Ok(Self { cert, pair, signs })
    }

    /// Signs a statement, as ECDSA with SHA-256.
    pub(crate) fn sign(&self, what: &[u8]) -> Vec<u8> {
        let signature = self.signs.sign(&SystemRandom::new(), what);
        signature.map_or_else(|_| Vec::new(), |s| s.as_ref().to_vec())
    }

    /// The TLS of this end for a connection with the owner of `other`.
    pub(crate) fn tls(
        &self,
        other: CertificateDer<'static>,
    ) -> Result<rustls::ServerConfig, Error> {
        let provider = Arc::new(default_provider());
        let only = Only {
            cert: other,
            provider: provider.clone(),
        };
        let mut tls = rustls::ServerConfig::builder_with_provider(provider)
            .with_protocol_versions(&[&rustls::version::TLS13])?
            .with_client_cert_verifier(Arc::new(only))
            .with_single_cert(
                vec![self.cert.clone()],
                PrivatePkcs8KeyDer::from(self.pair.serialize_der()).into(),
            )?;
        tls.alpn_protocols = vec![PROTOCOL.to_vec()];
        // A ticket would let somebody in without showing his certificate again.
        tls.send_tls13_tickets = 0;
        Ok(tls)
    }
}

/// Whether the owner of a certificate has signed this.
pub(crate) fn has_signed(cert: &[u8], what: &[u8], signature: &[u8]) -> bool {
    let cert = CertificateDer::from(cert);
    webpki::EndEntityCert::try_from(&cert).is_ok_and(|c| {
        c.verify_signature(webpki::ring::ECDSA_P256_SHA256, what, signature)
            .is_ok()
    })
}

/// Lets in the one certificate that the service has named.
#[derive(Debug)]
struct Only {
    cert: CertificateDer<'static>,
    provider: Arc<CryptoProvider>,
}

impl ClientCertVerifier for Only {
    fn root_hint_subjects(&self) -> &[Name] {
        &[]
    }

    fn verify_client_cert(
        &self,
        end_entity: &CertificateDer<'_>,
        _: &[CertificateDer<'_>],
        _: UnixTime,
    ) -> Result<ClientCertVerified, Error> {
        if end_entity.as_ref() == self.cert.as_ref() {
            Ok(ClientCertVerified::assertion())
        } else {
            Err(CertificateError::ApplicationVerificationFailure.into())
        }
    }

    fn verify_tls12_signature(
        &self,
        _: &[u8],
        _: &CertificateDer<'_>,
        _: &DigitallySignedStruct,
    ) -> Result<HandshakeSignatureValid, Error> {
        Err(Error::General("TLS 1.3 only".into()))
    }

    fn verify_tls13_signature(
        &self,
        message: &[u8],
        cert: &CertificateDer<'_>,
        signature: &DigitallySignedStruct,
    ) -> Result<HandshakeSignatureValid, Error> {
        let known = &self.provider.signature_verification_algorithms;
        verify_tls13_signature(message, cert, signature, known)
    }

    fn supported_verify_schemes(&self) -> Vec<SignatureScheme> {
        self.provider
            .signature_verification_algorithms
            .supported_schemes()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// Whoever carries the bytes cannot step in between: this end lets in the certificate that was named, no other
    /// one, and nobody without one.
    #[test]
    fn this_end_speaks_with_one_other() {
        let (tool, other) = (Key::new().unwrap(), Key::new().unwrap());
        let only = Only {
            cert: tool.cert.clone(),
            provider: Arc::new(default_provider()),
        };
        let lets_in = |key: &Key| {
            let shown = only.verify_client_cert(&key.cert, &[], UnixTime::now());
            shown.is_ok()
        };
        assert!(lets_in(&tool) && !lets_in(&other));
        assert!(only.offer_client_auth() && only.client_auth_mandatory());
    }

    #[test]
    fn a_signature_is_of_one_key_and_one_text() {
        let (one, two) = (Key::new().unwrap(), Key::new().unwrap());
        let signature = one.sign(b"three units");
        assert!(has_signed(&one.cert, b"three units", &signature));
        assert!(!has_signed(&one.cert, b"four units", &signature));
        assert!(!has_signed(&two.cert, b"three units", &signature));
        assert!(!has_signed(b"no certificate", b"three units", &signature));
    }
}
