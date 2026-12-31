//! A connection that does not look like a VPN (docs/adr/0028).
//!
//! Some networks throw WireGuard away. They know it by its first bytes and by the
//! lengths of its first messages, which are always the same. A phone that wants it
//! sends each message in a disguise: whoever does not know the public key of this exit
//! sees bytes without a pattern, in changing lengths. It protects nothing: that is what
//! WireGuard does, inside, as always.
//!
//! The phone has the same in Go, and both have the tests with the same bytes:
//! `mobile/ios/vendor/wireguard-apple-swift6/Sources/WireGuardKitGo/entry/disguise.go`.
//!
//! - The mask is BLAKE2s of a key that both ends know (from the public key of the exit),
//!   the last 16 bytes of the packet, and a counter. These last bytes look like chance
//!   themselves: the seal of WireGuard, or the filling.
//! - Of a packet with traffic only the 16 bytes at its head are masked, because the rest
//!   is encrypted already. Of the other messages all of it is.
//! - Behind the message there is filling of a length by chance, which stands in the second
//!   byte, where WireGuard has a zero. A large packet gets none, so that it still fits.

use blake2::{Blake2s256, Digest};
use rand::Rng;

/// Before the public key of the exit, in the key of the mask.
const LABEL: &[u8] = b"ioGrid disguise 1";
/// The kind, three zeros, the number of the connection and the counter of a packet with traffic.
const HEAD: usize = 16;
/// At the end of the packet: what the mask is made from.
const SAMPLE: usize = 16;
/// The shortest message of WireGuard is one with nothing in it.
const SHORTEST: usize = HEAD + SAMPLE;
/// The kind of a packet with traffic, or with nothing. 1 to 3 are the messages before.
const DATA: u8 = 4;
/// A packet does not grow over this by filling.
const FILLED: usize = 1200;

#[derive(Clone)]
pub(crate) struct Disguise([u8; 32]);

/// WireGuard as it is: a kind from 1 to 4, and three zeros.
pub(crate) fn is_plain(packet: &[u8]) -> bool {
    matches!(packet, [1..=DATA, 0, 0, 0, ..])
}

impl Disguise {
    pub(crate) fn of(exit: &[u8; 32]) -> Self {
        let mut hash = Blake2s256::new();
        hash.update(LABEL);
        hash.update(exit);
        Self(hash.finalize().into())
    }

    /// Takes the disguise away. The length of the message, or nothing: then it is none of ours.
    pub(crate) fn open(&self, packet: &mut [u8]) -> Option<usize> {
        let end = packet.len();
        if end < SHORTEST {
            return None;
        }
        let (masked, sample) = packet.split_at_mut(end - SAMPLE);
        let first = self.mask(sample, 0);
        let kind = masked[0] ^ first[0];
        let filling = masked[1] ^ first[1];
        let zeros = (masked[2] ^ first[2]) | (masked[3] ^ first[3]);
        let filled = usize::from(filling);
        if !(1..=DATA).contains(&kind) || zeros != 0 || end < SHORTEST + filled {
            return None;
        }
        if kind == DATA {
            xor(&mut masked[..HEAD], &first);
        } else if filled < SAMPLE {
            return None;
        } else {
            self.cover(masked, sample);
        }
        packet[1] = 0;
        Some(end - filled)
    }

    #[cfg(test)]
    pub(crate) fn close(&self, message: &[u8]) -> Vec<u8> {
        self.close_within(message, usize::MAX)
    }

    /// Puts a message of WireGuard into its disguise. The packet is no longer than `most`: an answer to somebody who has not shown yet that the address
    /// is their own must not be longer than the question, or a stranger could send more to an address than they send us.
    pub(crate) fn close_within(&self, message: &[u8], most: usize) -> Vec<u8> {
        let mut chance = rand::thread_rng();
        let is_data = message[0] == DATA;
        let filled: u8 = match message.len() {
            _ if !is_data => {
                let room = most.saturating_sub(message.len()).clamp(SAMPLE, 136);
                chance.gen_range(SAMPLE as u8..=room as u8)
            }
            length if length + 63 <= FILLED => chance.gen_range(0..=63),
            _ => 0,
        };
        let mut filling = [0; 136];
        let filling = &mut filling[..usize::from(filled)];
        chance.fill(&mut *filling);
        self.close_with(message, filling)
    }

    fn close_with(&self, message: &[u8], filling: &[u8]) -> Vec<u8> {
        let mut packet = Vec::with_capacity(message.len() + filling.len());
        packet.extend_from_slice(message);
        packet.extend_from_slice(filling);
        packet[1] = filling.len() as u8;
        let end = packet.len();
        let (masked, sample) = packet.split_at_mut(end - SAMPLE);
        if message[0] == DATA {
            xor(&mut masked[..HEAD], &self.mask(sample, 0));
        } else {
            self.cover(masked, sample);
        }
        packet
    }

    fn cover(&self, masked: &mut [u8], sample: &[u8]) {
        for (count, part) in masked.chunks_mut(32).enumerate() {
            xor(part, &self.mask(sample, count as u8));
        }
    }

    fn mask(&self, sample: &[u8], count: u8) -> [u8; 32] {
        let mut hash = Blake2s256::new();
        hash.update(self.0);
        hash.update(sample);
        hash.update([count]);
        hash.finalize().into()
    }
}

fn xor(bytes: &mut [u8], mask: &[u8; 32]) {
    for (byte, m) in bytes.iter_mut().zip(mask) {
        *byte ^= m;
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn message(kind: u8, length: usize) -> Vec<u8> {
        let mut m: Vec<u8> = (0..length).map(|i| (i * 7 + 3) as u8).collect();
        m[..4].copy_from_slice(&[kind, 0, 0, 0]);
        m
    }

    #[test]
    fn what_goes_in_comes_out() {
        let disguise = Disguise::of(&[9; 32]);
        // The three messages before the traffic with their lengths, an empty packet and full ones.
        for (kind, length) in [
            (1, 148),
            (2, 92),
            (3, 64),
            (4, 32),
            (4, 1137),
            (4, 1138),
            (4, 1452),
        ] {
            let message = message(kind, length);
            assert!(is_plain(&message));
            for _ in 0..500 {
                let mut packet = disguise.close(&message);
                assert!(!is_plain(&packet));
                assert!(packet.len() <= FILLED.max(length));
                assert!(kind == DATA || packet.len() >= length + SAMPLE);
                let n = disguise.open(&mut packet).expect("ours");
                assert_eq!(packet[..n], message);
            }
        }
    }

    #[test]
    fn an_answer_is_no_longer_than_the_question() {
        let disguise = Disguise::of(&[9; 32]);
        // The shortest question that gets a cookie: a second word with the least filling.
        let cookie = message(3, 64);
        for asked in [92 + SAMPLE, 148 + SAMPLE, 148 + 136] {
            let mut longest = 0;
            for _ in 0..500 {
                let mut packet = disguise.close_within(&cookie, asked);
                longest = longest.max(packet.len());
                let n = disguise.open(&mut packet).expect("ours");
                assert_eq!(packet[..n], cookie);
            }
            assert!(longest <= asked, "{longest} for {asked}");
        }
    }

    #[test]
    fn it_has_no_pattern() {
        let disguise = Disguise::of(&[9; 32]);
        let first_word = message(1, 148);
        let packets: Vec<_> = (0..4000).map(|_| disguise.close(&first_word)).collect();
        // Each bit of the first 148 bytes is as often 0 as 1, and the lengths are many.
        for at in 0..148 * 8 {
            let ones = packets.iter().filter(|p| p[at / 8] >> (at % 8) & 1 == 1);
            let ones = ones.count();
            assert!(
                (1700..2300).contains(&ones),
                "bit {at} is set in {ones} of 4000"
            );
        }
        let mut lengths: Vec<_> = packets.iter().map(Vec::len).collect();
        lengths.sort_unstable();
        lengths.dedup();
        assert!(lengths.len() > 100, "{} lengths", lengths.len());
    }

    #[test]
    fn what_is_not_ours_stays_outside() {
        let disguise = Disguise::of(&[9; 32]);
        let mut chance = rand::thread_rng();
        for length in 0..300 {
            let mut bytes = vec![0u8; length];
            chance.fill(&mut bytes[..]);
            // One in four million looks like ours, and WireGuard throws that away.
            if let Some(n) = disguise.open(&mut bytes) {
                assert!(n >= SHORTEST && n <= length);
            }
        }
        // Disguised for another exit.
        let mut other = Disguise::of(&[8; 32]).close(&message(1, 148));
        assert_eq!(disguise.open(&mut other), None);
        // It says that it is almost all filling.
        let mut packet = message(4, 40);
        packet[1] = 200;
        let sample = packet[24..].to_vec();
        xor(&mut packet[..HEAD], &disguise.mask(&sample, 0));
        assert_eq!(disguise.open(&mut packet), None);
    }

    /// The same bytes stand in the test of the phone (`disguise_test.go`).
    #[test]
    fn the_phone_makes_the_same() {
        let exit: Vec<u8> = (0..32).collect();
        let disguise = Disguise::of(&exit.try_into().unwrap());
        let filling: Vec<u8> = (100..120).collect();
        let sum = |packet: Vec<u8>| -> String {
            let hash = Blake2s256::digest(packet);
            hash.iter().take(8).map(|b| format!("{b:02x}")).collect()
        };
        assert_eq!(
            [
                sum(disguise.close_with(&message(1, 148), &filling)),
                sum(disguise.close_with(&message(4, 32), &filling[..5])),
                sum(disguise.close_with(&message(4, 1400), &[])),
            ],
            ["b9c03b13a248f516", "a5268b6553963de6", "5139431a84b7c5b3"]
        );
    }
}
