//! A port that the owner's router opens because it was asked, by whichever of PCP (RFC 6887), NAT-PMP
//! (RFC 6886) and UPnP it speaks. With it even an end behind the strictest router can come in. It is open only
//! while somebody is connected; the port answers nobody who has not proven himself.

use std::net::SocketAddr;
use std::num::NonZeroU16;

use tokio::sync::watch;

pub(crate) struct Router {
    client: Option<portmapper::Client>,
    port: Option<NonZeroU16>,
    opened: watch::Receiver<Option<SocketAddr>>,
}

impl Router {
    /// `asks` is the owner's yes.
    pub(crate) fn new(port: Option<u16>, asks: bool) -> Self {
        let (to, opened) = watch::channel(None);
        let port = port.and_then(NonZeroU16::new);
        let client = (asks && port.is_some())
            .then(|| portmapper::Client::new(portmapper::Config::default()));
        if let Some(client) = &client {
            let mut from = client.watch_external_address();
            tokio::spawn(async move {
                loop {
                    let address = from.borrow_and_update().map(SocketAddr::V4);
                    if to.send(address).is_err() || from.changed().await.is_err() {
                        return;
                    }
                }
            });
        }
        Self {
            client,
            port,
            opened,
        }
    }

    /// For a network that is made up: its router has opened this port.
    #[cfg(feature = "made-up")]
    pub(crate) fn made_up(address: Option<SocketAddr>) -> Self {
        Self {
            client: None,
            port: None,
            opened: watch::channel(address).1,
        }
    }

    /// Asks for the port, and keeps it.
    pub(crate) fn open(&self) {
        if let (Some(client), Some(port)) = (&self.client, self.port) {
            client.update_local_port(port);
            client.procure_mapping();
        }
    }

    /// Gives it back.
    pub(crate) fn close(&self) {
        if let Some(client) = &self.client {
            client.deactivate();
        }
    }

    pub(crate) fn opened(&self) -> watch::Receiver<Option<SocketAddr>> {
        self.opened.clone()
    }
}
