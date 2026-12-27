//! The pipe to the service: a request on the line whose body and answer stay open. Both have records in them,
//! a word or a packet each (docs/contracts/direct-v1.md, section 3).

use std::future::Future;
use std::pin::Pin;
use std::task::{Context, Poll};

use bytes::{Buf, BufMut, Bytes, BytesMut};
use hyper::body::{Body, Frame};
use iogrid_workload_program::BodyError;
use tokio::sync::{mpsc, oneshot};

use crate::words::{Message, MAX_PACKET, MAX_TEXT};

const WORD: u8 = 0;
const PACKET: u8 = 1;
const HEAD: usize = 3;

/// One record: its kind, the length of its content, its content.
fn record(kind: u8, content: &[u8]) -> Bytes {
    let mut b = BytesMut::with_capacity(HEAD + content.len());
    b.put_u8(kind);
    b.put_u16(content.len() as u16); // both ends keep to 8 KB
    b.put_slice(content);
    b.freeze()
}

/// What came.
#[derive(Debug, PartialEq, Eq)]
pub(crate) enum Came {
    Word(Bytes),
    Packet(Bytes),
}

/// Takes records out of the pieces in which they come.
#[derive(Default)]
pub(crate) struct Records(BytesMut);

impl Records {
    pub(crate) fn add(&mut self, piece: &[u8]) {
        self.0.extend_from_slice(piece);
    }

    /// The next whole one. `Err` for what is not in the contract.
    pub(crate) fn next(&mut self) -> Result<Option<Came>, ()> {
        if self.0.len() < HEAD {
            return Ok(None);
        }
        let (kind, length) = (
            self.0[0],
            usize::from(u16::from_be_bytes([self.0[1], self.0[2]])),
        );
        let most = match kind {
            WORD => MAX_TEXT,
            PACKET => MAX_PACKET,
            _ => return Err(()),
        };
        if length > most {
            return Err(());
        }
        if self.0.len() < HEAD + length {
            return Ok(None);
        }
        self.0.advance(HEAD);
        let content = self.0.split_to(length).freeze();
        Ok(Some(if kind == WORD {
            Came::Word(content)
        } else {
            Came::Packet(content)
        }))
    }
}

/// How many packets wait for the line, about a third of a megabyte. More are dropped, as a router does: QUIC
/// sends them again and sends slower.
const WAITING: usize = 256;

/// The end into which this computer speaks.
#[derive(Clone, Debug)]
pub(crate) struct Pipe {
    words: mpsc::Sender<Bytes>,
    packets: mpsc::Sender<Bytes>,
}

impl Pipe {
    /// `lives` is dropped with the answer, when the line has gone away; and the answer ends when the other
    /// half of `until` is dropped.
    pub(crate) fn new(lives: oneshot::Sender<()>, until: oneshot::Receiver<()>) -> (Self, Answer) {
        let (words, from_words) = mpsc::channel(WAITING);
        let (packets, from_packets) = mpsc::channel(WAITING);
        let answer = Answer {
            words: from_words,
            packets: from_packets,
            until,
            _lives: lives,
        };
        (Self { words, packets }, answer)
    }

    pub(crate) fn say(&self, word: &Message) {
        let _ = self.words.try_send(record(WORD, &word.write()));
    }

    pub(crate) fn carry(&self, packet: &[u8]) {
        if packet.len() <= MAX_PACKET {
            let _ = self.packets.try_send(record(PACKET, packet));
        }
    }
}

/// How much goes out at once when much is waiting.
const BATCH: usize = 32 << 10;

/// The body of the answer.
pub(crate) struct Answer {
    words: mpsc::Receiver<Bytes>,
    packets: mpsc::Receiver<Bytes>,
    until: oneshot::Receiver<()>,
    _lives: oneshot::Sender<()>,
}

impl Body for Answer {
    type Data = Bytes;
    type Error = BodyError;

    fn poll_frame(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Bytes>, BodyError>>> {
        if let Poll::Ready(Some(word)) = self.words.poll_recv(cx) {
            return Poll::Ready(Some(Ok(Frame::data(word))));
        }
        let first = match self.packets.poll_recv(cx) {
            Poll::Ready(Some(first)) => first,
            Poll::Ready(None) => return Poll::Ready(None),
            Poll::Pending => return Pin::new(&mut self.until).poll(cx).map(|_| None),
        };
        let Ok(second) = self.packets.try_recv() else {
            return Poll::Ready(Some(Ok(Frame::data(first))));
        };
        let mut many = BytesMut::with_capacity(BATCH);
        many.put(first);
        many.put(second);
        while many.len() < BATCH - MAX_PACKET {
            let Ok(more) = self.packets.try_recv() else {
                break;
            };
            many.put(more);
        }
        Poll::Ready(Some(Ok(Frame::data(many.freeze()))))
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use http_body_util::BodyExt;

    #[tokio::test]
    async fn records_come_out_as_they_went_in() {
        let ((lives, _gone), (_reader, until)) = (oneshot::channel(), oneshot::channel());
        let (pipe, mut answer) = Pipe::new(lives, until);
        pipe.carry(b"one");
        pipe.carry(&[7; MAX_PACKET + 1]);
        pipe.carry(b"two");
        pipe.say(&Message::new("again"));
        drop(pipe);
        let mut records = Records::default();
        while let Some(piece) = answer.frame().await {
            // Pieces end anywhere.
            for byte in piece.unwrap().into_data().unwrap() {
                records.add(&[byte]);
            }
        }
        let mut next = || records.next().unwrap();
        assert_eq!(next(), Some(Came::Word(r#"{"t":"again"}"#.into())));
        assert_eq!(next(), Some(Came::Packet("one".into())));
        assert_eq!(next(), Some(Came::Packet("two".into())));
        assert_eq!(next(), None);
    }

    #[test]
    fn what_is_too_long_or_unknown_ends_it() {
        for head in [[1, 0xff, 0xff], [0, 0x20, 1], [2, 0, 0]] {
            let mut records = Records::default();
            records.add(&head);
            assert_eq!(records.next(), Err(()));
        }
    }
}
