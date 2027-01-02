//! Customers of the work that this computer does for others (docs/contracts/direct-v1.md): their door opens the same
//! tunnel, and behind it is one desk and nothing else. Who they are and what they may ask there is not decided here
//! ([`Customers`]), only that nobody among them goes past that desk ([`OnlyTheDesk`]).

use std::io;
use std::net::{SocketAddr, SocketAddrV4};
use std::sync::Arc;

use iogrid_routing::egress::EgressError;

use crate::outside::{Dial, Found, Outside};
use crate::packet::HOME;

/// The one place that is open to a customer.
pub const DESK: SocketAddrV4 = SocketAddrV4::new(HOME, 80);

/// Who knows the customers of this computer. The engine asks on its own thread: an answer must not wait for anything.
pub trait Customers: Send + Sync {
    /// The pass of a `meet`, and the WireGuard key that its sender says it has. None: nobody is let in.
    fn admit(&self, pass: &str, from: &[u8; 32]) -> Option<Arc<dyn Customer>>;
}

/// One customer, from being let in until the tunnel ends. After the line to our server was away there is a new one for
/// the same key.
pub trait Customer: Send + Sync {
    /// What this one may reach. The desk answers `connect(198.18.111.1:80)`, everything else is `PermissionDenied`; the
    /// engine asks it for nothing else.
    fn outside(&self) -> Arc<dyn Outside>;

    /// Asked once a second. False ends the tunnel.
    fn goes_on(&self) -> bool;

    /// The pass says that this computer belongs to whoever comes. Such a door may stand in the same house, so it hears
    /// this computer's addresses in there; everybody else hears only what any website sees.
    fn is_own(&self) -> bool {
        false
    }
}

/// Whatever lies behind it, a customer gets to the desk and to nothing else: to no address in this home, to none in the
/// internet, and no name is looked up for them.
pub struct OnlyTheDesk(pub Arc<dyn Outside>);

impl Outside for OnlyTheDesk {
    fn connect(&self, to: SocketAddrV4) -> Dial<'_> {
        if to == DESK {
            return self.0.connect(to);
        }
        Box::pin(async { Err(io::ErrorKind::PermissionDenied.into()) })
    }

    fn datagram(&self, _: &[u8], _: SocketAddrV4) -> Option<SocketAddr> {
        None
    }

    fn addresses<'a>(&'a self, _: &'a str) -> Found<'a> {
        Box::pin(async { Err(EgressError::Blocked("only_the_desk")) })
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::net::Ipv4Addr;

    /// A desk that was written badly: it lets everybody through to everywhere.
    struct LetsAll;

    impl Outside for LetsAll {
        fn connect(&self, _: SocketAddrV4) -> Dial<'_> {
            Box::pin(async {
                let desk = tokio::net::TcpListener::bind("127.0.0.1:0").await?;
                tokio::net::TcpStream::connect(desk.local_addr()?).await
            })
        }

        fn datagram(&self, _: &[u8], to: SocketAddrV4) -> Option<SocketAddr> {
            Some(to.into())
        }

        fn addresses<'a>(&'a self, _: &'a str) -> Found<'a> {
            Box::pin(async { Ok(vec![Ipv4Addr::new(192, 168, 1, 1)]) })
        }
    }

    #[tokio::test]
    async fn a_customer_reaches_the_desk_and_nothing_else() {
        let one = OnlyTheDesk(Arc::new(LetsAll));
        assert!(one.connect(DESK).await.is_ok());
        for to in [
            "198.18.111.1:443",
            "198.18.111.1:8080",
            "198.18.111.2:80",
            "192.168.1.1:80",
            "127.0.0.1:80",
            "93.184.215.14:443",
        ] {
            let no = one.connect(to.parse().unwrap()).await;
            assert_eq!(
                no.unwrap_err().kind(),
                io::ErrorKind::PermissionDenied,
                "{to}"
            );
        }
        assert!(one.datagram(&[], DESK).is_none());
        assert!(one
            .datagram(&[], "93.184.215.14:443".parse().unwrap())
            .is_none());
        assert!(one.addresses("example.com").await.is_err());
    }
}
