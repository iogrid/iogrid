//! A network that is made up, for tests. Each packet goes to one program on this computer that plays the
//! routers and the internet, with the address in front that it is for; packets that come have the address that
//! they are from. Four bytes of IPv4 and two of the port.

use std::io::{self, IoSliceMut};
use std::net::{Ipv4Addr, SocketAddr, SocketAddrV4};
use std::task::{ready, Context, Poll};

use parking_lot::Mutex;
use quinn::udp::{RecvMeta, Transmit};
use tokio::io::ReadBuf;
use tokio::net::UdpSocket;

const HEAD: usize = 6;

/// The end of this computer in that network.
pub struct Net {
    pub(crate) io: UdpSocket,
    pub(crate) address: SocketAddrV4,
    buf: Mutex<Vec<u8>>,
}

impl Net {
    /// `internet` is where the program is that plays it, and `address` is ours in there.
    pub async fn new(internet: SocketAddr, address: SocketAddrV4) -> io::Result<Self> {
        let io = UdpSocket::bind((Ipv4Addr::LOCALHOST, 0)).await?;
        io.connect(internet).await?;
        io.send(&[]).await?; // says where we are
        Ok(Self {
            io,
            address,
            buf: Mutex::new(vec![0; 2048]),
        })
    }

    pub(crate) fn try_send(&self, transmit: &Transmit<'_>) -> io::Result<()> {
        let SocketAddr::V4(to) = transmit.destination else {
            return Ok(());
        };
        let mut packet = Vec::with_capacity(HEAD + transmit.contents.len());
        packet.extend_from_slice(&to.ip().octets());
        packet.extend_from_slice(&to.port().to_be_bytes());
        packet.extend_from_slice(transmit.contents);
        self.io.try_send(&packet).map(|_| ())
    }

    pub(crate) fn poll_recv(
        &self,
        cx: &mut Context<'_>,
        bufs: &mut [IoSliceMut<'_>],
        meta: &mut [RecvMeta],
    ) -> Poll<io::Result<usize>> {
        let mut buf = self.buf.lock();
        let mut read = ReadBuf::new(&mut buf);
        ready!(self.io.poll_recv(cx, &mut read))?;
        let packet = read.filled();
        let Some((head, content)) = packet.split_first_chunk::<HEAD>() else {
            meta[0].len = 0;
            return Poll::Ready(Ok(1));
        };
        let [a, b, c, d, high, low] = *head;
        bufs[0][..content.len()].copy_from_slice(content);
        meta[0] = RecvMeta::default();
        meta[0].addr = (Ipv4Addr::new(a, b, c, d), u16::from_be_bytes([high, low])).into();
        meta[0].len = content.len();
        meta[0].stride = content.len().max(1);
        meta[0].dst_ip = Some((*self.address.ip()).into());
        Poll::Ready(Ok(1))
    }
}
