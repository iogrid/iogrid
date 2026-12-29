//! Opening an envelope: contract, section 6. HPKE does the work; here are its head and its pieces.

use std::io::{BufRead, ErrorKind, Read, Write};

use hpke::aead::{AeadCtxR, AesGcm256};
use hpke::kdf::HkdfSha256;
use hpke::kem::X25519HkdfSha256;
use hpke::{Deserializable, Kem, OpModeR, OpModeS, Serializable};
use zeroize::Zeroizing;

use crate::secret::burn;
use crate::Error;

pub(crate) type PrivateKey = <X25519HkdfSha256 as Kem>::PrivateKey;
pub(crate) type PublicKey = <X25519HkdfSha256 as Kem>::PublicKey;
type EncappedKey = <X25519HkdfSha256 as Kem>::EncappedKey;
pub(crate) type Context = AeadCtxR<AesGcm256, HkdfSha256, X25519HkdfSha256>;

/// For whom an envelope is closed.
pub(crate) struct Kind {
    pub(crate) mark: &'static [u8; 8],
    pub(crate) info: &'static [u8],
}

pub(crate) const ROOM: Kind = Kind {
    mark: b"IOGRIDR1",
    info: b"iogrid envelope 1 room\0",
};
/// The key of an order. It is a kind of its own, so that it never comes out as content: a program may print that.
pub(crate) const KEY: Kind = Kind {
    mark: b"IOGRIDK1",
    info: b"iogrid envelope 1 key\0",
};
pub(crate) const ORDER: Kind = Kind {
    mark: b"IOGRIDO1",
    info: b"iogrid envelope 1 order\0",
};

/// How much content a piece holds, and how much longer it is when it is closed.
pub(crate) const PIECE: usize = 16384;
pub(crate) const TAG: usize = 16;

pub(crate) fn public_of(key: &PrivateKey) -> [u8; 32] {
    bytes_of(&X25519HkdfSha256::sk_to_pk(key))
}

pub(crate) fn bytes_of(key: &PublicKey) -> [u8; 32] {
    let mut out = [0; 32];
    key.write_exact(&mut out);
    out
}

/// Closes `content` in one piece for a public key, without additional data. Returns the encapsulated key and the
/// closed bytes. `None`: with this public key everybody would know the secret.
///
/// This is no envelope of a room: `info` has to say what it is, and for whom.
pub fn close(public: &[u8; 32], info: &[u8], content: &[u8]) -> Option<([u8; 32], Vec<u8>)> {
    let public = PublicKey::from_bytes(public).ok()?;
    let begun = hpke::setup_sender::<AesGcm256, HkdfSha256, X25519HkdfSha256>(
        &OpModeS::Base,
        &public,
        info,
    );
    let (key, mut context) = begun.ok()?;
    let closed = context.seal(content, &[]).ok();
    drop(context);
    burn();
    let mut encapsulated = [0; 32];
    key.write_exact(&mut encapsulated);
    Some((encapsulated, closed?))
}

/// The first 72 bytes.
pub(crate) struct Head {
    mark: [u8; 8],
    /// For which key: the SHA-256 of the pass, or the public key of an order.
    pub(crate) which: [u8; 32],
    encapsulated: [u8; 32],
}

impl Head {
    pub(crate) fn read(from: &mut impl Read) -> Result<Self, Error> {
        let mut raw = [0; 72];
        from.read_exact(&mut raw).map_err(|e| match e.kind() {
            ErrorKind::UnexpectedEof => Error::Changed,
            _ => Error::Io(e),
        })?;
        let mut head = Self {
            mark: [0; 8],
            which: [0; 32],
            encapsulated: [0; 32],
        };
        head.mark.copy_from_slice(&raw[..8]);
        head.which.copy_from_slice(&raw[8..40]);
        head.encapsulated.copy_from_slice(&raw[40..]);
        Ok(head)
    }

    pub(crate) fn is(&self, kind: &Kind) -> bool {
        &self.mark == kind.mark
    }

    /// Begins to open. `id` is that of the run, or of the order.
    pub(crate) fn begin(&self, key: &PrivateKey, kind: &Kind, id: &str) -> Result<Context, Error> {
        let encapsulated =
            EncappedKey::from_bytes(&self.encapsulated).map_err(|_| Error::Changed)?;
        let info = [kind.info, id.as_bytes(), &self.which].concat();
        hpke::setup_receiver(&OpModeR::Base, key, &encapsulated, &info).map_err(|_| Error::Changed)
    }
}

/// Opens the pieces one after the other. What `to` has got counts only when this returns `Ok`: before that the end
/// can be missing.
pub(crate) fn pieces(
    mut context: Context,
    from: &mut impl BufRead,
    to: &mut impl Write,
    go_on: impl Fn() -> bool,
) -> Result<u64, Error> {
    let mut closed = Vec::with_capacity(PIECE + TAG);
    let mut all = 0;
    loop {
        closed.clear();
        from.by_ref()
            .take((PIECE + TAG) as u64)
            .read_to_end(&mut closed)?;
        let last = ended(from)?;
        if !go_on() {
            return Err(Error::Closed);
        }
        let open = context.open(&closed, &[u8::from(last)]);
        let open = Zeroizing::new(open.map_err(|_| Error::Changed)?);
        if open.is_empty() && all > 0 {
            return Err(Error::Changed);
        }
        to.write_all(&open)?;
        all += open.len() as u64;
        if last {
            to.flush()?;
            return Ok(all);
        }
    }
}

fn ended(from: &mut impl BufRead) -> Result<bool, Error> {
    loop {
        match from.fill_buf() {
            Ok(rest) => return Ok(rest.is_empty()),
            Err(e) if e.kind() == ErrorKind::Interrupted => {}
            Err(e) => return Err(e.into()),
        }
    }
}
