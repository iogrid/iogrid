//! The line to our server: it introduces devices, and brings what the two ends say about their addresses
//! (docs/contracts/vpn-way-v1.md, sections 2 and 3). No packet of the tunnel goes by it.

use std::cell::Cell;
use std::rc::Rc;
use std::sync::Arc;
use std::time::Duration;

use bytes::Bytes;
use futures::{SinkExt, StreamExt};
use iogrid_routing::beside_vpn;
use rand::Rng;
use serde::Deserialize;
use tokio::sync::{mpsc, Notify};
use tokio::time::Instant;
use tokio_tungstenite::tungstenite::client::IntoClientRequest;
use tokio_tungstenite::tungstenite::http::header::{
    HeaderValue, AUTHORIZATION, SEC_WEBSOCKET_PROTOCOL,
};
use tokio_tungstenite::tungstenite::http::StatusCode;
use tokio_tungstenite::tungstenite::protocol::WebSocketConfig;
use tokio_tungstenite::tungstenite::{Error, Message};

pub const PROTOCOL: &str = "iogrid-vpn-1";
const PING: Duration = Duration::from_secs(15);
const SILENT: Duration = Duration::from_secs(40);
const CONNECT: Duration = Duration::from_secs(15);
const LONGEST_WAIT: Duration = Duration::from_secs(30);
/// While our server has no such way, because it is not switched on there.
const NOT_THERE: Duration = Duration::from_secs(300);
/// Bytes that wait for the line to our server. More would only make everything late.
const MOST_WAIT: usize = 256 << 10;
/// The most in one message.
pub const MESSAGE: usize = 64 << 10;

#[derive(Debug, Deserialize)]
#[serde(tag = "t", rename_all = "lowercase")]
pub enum FromServer {
    Welcome {
        #[serde(default)]
        stun: Vec<String>,
        /// The devices of this account. One that is missing has been removed.
        #[serde(default)]
        devices: Option<Vec<String>>,
        /// The guests who may be here.
        #[serde(default)]
        guests: Vec<String>,
        /// Whether guests are brought to a home like this one.
        #[serde(default)]
        shares: bool,
        #[serde(default)]
        why: String,
    },
    /// A device of this account wants to come in, or a guest.
    Meet(Meet),
    Gone {
        conn: u32,
    },
    /// The owner has removed it: it is out at once, however it comes in.
    Removed {
        device: String,
    },
    /// The owner has said no to guests on our website.
    Stop,
    /// Something newer than this program.
    #[serde(other)]
    Other,
}

#[derive(Debug, Deserialize)]
pub struct Meet {
    pub conn: u32,
    pub key: String,
    pub psk: String,
    pub device: String,
    #[serde(default)]
    pub name: String,
    #[serde(default)]
    pub guest: bool,
    /// The pass of a customer's door, whole: it is checked here once more.
    #[serde(default)]
    pub pass: String,
    /// The address from which our server hears somebody who is not the owner.
    #[serde(default)]
    pub at: String,
}

pub enum Event {
    Said(FromServer),
    /// Packets of one introduction: its number and what follows.
    Packets(Bytes),
    Lost,
}

/// The end of the line that the engine writes to.
#[derive(Clone)]
pub struct Line {
    to: mpsc::UnboundedSender<Message>,
    waiting: Rc<Cell<usize>>,
}

impl Line {
    pub fn is_full(&self) -> bool {
        self.waiting.get() >= MOST_WAIT
    }

    /// Whole packets, or nothing when the line is full.
    pub fn packets(&self, message: Vec<u8>) {
        if !self.is_full() {
            self.waiting.set(self.waiting.get() + message.len());
            let _ = self.to.send(Message::Binary(message.into()));
        }
    }

    pub fn say(&self, words: &serde_json::Value) {
        let _ = self.to.send(Message::Text(words.to_string().into()));
    }
}

/// Whoever comes in with these can be told apart by our server.
pub struct Access {
    pub server: String,
    pub credential: Arc<dyn Fn() -> Option<String> + Send + Sync>,
    /// The first words, made for each line.
    pub hello: Box<dyn Fn() -> serde_json::Value>,
}

/// Keeps the line open. `line` is set while it is.
pub async fn keep(
    access: Access,
    line: Rc<std::cell::RefCell<Option<Line>>>,
    events: mpsc::UnboundedSender<Event>,
    wake: Rc<Notify>,
) {
    let mut wait = Duration::from_millis(500);
    loop {
        let began = Instant::now();
        let ended = once(&access, &line, &events, &wake).await;
        if line.borrow_mut().take().is_some() {
            let _ = events.send(Event::Lost);
        }
        let mut not_there = false;
        match ended {
            Ok(()) => tracing::debug!("the line for the VPN has ended"),
            Err(error) => {
                not_there = matches!(error.downcast_ref(), Some(Error::Http(r)) if r.status() == StatusCode::NOT_FOUND);
                tracing::debug!(%error, "no line for the VPN");
            }
        }
        if began.elapsed() > LONGEST_WAIT {
            wait = Duration::from_millis(500);
        }
        // Not all homes at the same moment after our server was away.
        let part = rand::thread_rng().gen_range(0.5..1.0);
        let now = if not_there { NOT_THERE } else { wait };
        tokio::time::sleep(now.mul_f64(part)).await;
        wait = (2 * wait).min(LONGEST_WAIT);
    }
}

type Failed = Box<dyn std::error::Error + Send + Sync>;

async fn once(
    access: &Access,
    line: &Rc<std::cell::RefCell<Option<Line>>>,
    events: &mpsc::UnboundedSender<Event>,
    wake: &Rc<Notify>,
) -> Result<(), Failed> {
    let credential = (access.credential)().ok_or("this computer is not connected yet")?;
    let address = format!("{}/v1/vpn/way", access.server.trim_end_matches('/'));
    let address = match address.split_once("://") {
        Some(("https", rest)) => format!("wss://{rest}"),
        Some(("http", rest)) => format!("ws://{rest}"),
        _ => return Err("the server's address is none".into()),
    };
    let mut request = address.into_client_request()?;
    let bearer = HeaderValue::from_str(&format!("Bearer {credential}"))?;
    let headers = request.headers_mut();
    headers.insert(AUTHORIZATION, bearer);
    headers.insert(SEC_WEBSOCKET_PROTOCOL, HeaderValue::from_static(PROTOCOL));
    let uri = request.uri();
    let host = uri.host().ok_or("the server's address has no name")?;
    let host = host.trim_matches(['[', ']']).to_owned();
    let port = uri.port_u16().unwrap_or(match uri.scheme_str() {
        Some("ws") => 80,
        _ => 443,
    });
    let socket = async {
        let tcp = beside_vpn::connect((host, port)).await?;
        tcp.set_nodelay(true)?;
        // The system would take in megabytes, and everything behind them would be late.
        let _ = socket2::SockRef::from(&tcp).set_send_buffer_size(MOST_WAIT);
        let config = WebSocketConfig::default()
            .max_message_size(Some(2 * MESSAGE))
            .max_frame_size(Some(2 * MESSAGE));
        tokio_tungstenite::client_async_tls_with_config(request, tcp, Some(config), None).await
    };
    let (socket, _) = tokio::time::timeout(CONNECT, socket).await??;
    let (mut out, mut inn) = socket.split();
    let (to, mut from) = mpsc::unbounded_channel();
    let waiting = Rc::new(Cell::new(0));
    let ours = Line {
        to,
        waiting: waiting.clone(),
    };
    ours.say(&(access.hello)());

    let writes = async {
        let mut ping = tokio::time::interval_at(Instant::now() + PING, PING);
        loop {
            tokio::select! {
                message = from.recv() => {
                    let Some(message) = message else {
                        return Ok::<(), Error>(());
                    };
                    let length = message.len();
                    let packets = message.is_binary();
                    out.send(message).await?;
                    if packets {
                        let was_full = waiting.get() >= MOST_WAIT;
                        waiting.set(waiting.get() - length);
                        if was_full {
                            wake.notify_one();
                        }
                    }
                }
                _ = ping.tick() => out.send(Message::Ping(Bytes::new())).await?,
            }
        }
    };
    let reads = async {
        loop {
            let next = tokio::time::timeout(SILENT, inn.next()).await;
            let Some(message) = next.map_err(|_| Error::ConnectionClosed)? else {
                return Ok::<(), Error>(());
            };
            match message? {
                Message::Text(text) => match serde_json::from_str(&text) {
                    Ok(said) => {
                        if matches!(said, FromServer::Welcome { .. }) {
                            *line.borrow_mut() = Some(ours.clone());
                        }
                        let _ = events.send(Event::Said(said));
                    }
                    Err(error) => tracing::debug!(%error, "our server said something else"),
                },
                Message::Binary(packets) => {
                    let _ = events.send(Event::Packets(packets));
                }
                Message::Close(_) => return Ok(()),
                _ => {}
            }
        }
    };
    tokio::select! {
        r = writes => r?,
        r = reads => r?,
    }
    Ok(())
}

/// The packets in one message, behind the number of the introduction.
pub fn packets(message: &[u8]) -> Option<(u32, impl Iterator<Item = &[u8]>)> {
    let (conn, mut rest) = message.split_first_chunk::<4>()?;
    let packets = std::iter::from_fn(move || {
        let (length, after) = rest.split_first_chunk::<2>()?;
        let (packet, after) = after.split_at_checked(usize::from(u16::from_be_bytes(*length)))?;
        rest = after;
        Some(packet)
    });
    Some((u32::from_be_bytes(*conn), packets))
}

/// One more packet for a message.
pub fn put(message: &mut Vec<u8>, conn: u32, packet: &[u8]) {
    if message.is_empty() {
        message.extend(conn.to_be_bytes());
    }
    message.extend((packet.len() as u16).to_be_bytes());
    message.extend(packet);
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn messages_with_packets() {
        let mut message = Vec::new();
        for p in [&b"one"[..], b"", b"three"] {
            put(&mut message, 0x0102_0304, p);
        }
        assert_eq!(message[..7], [1, 2, 3, 4, 0, 3, b'o']);
        let (conn, all) = packets(&message).unwrap();
        assert_eq!(conn, 0x0102_0304);
        assert_eq!(all.collect::<Vec<_>>(), [&b"one"[..], b"", b"three"]);
        // One that is cut ends before the piece that is not whole.
        let (_, all) = packets(&message[..message.len() - 1]).unwrap();
        assert_eq!(all.count(), 2);
        assert!(packets(&[1, 2, 3]).is_none());
    }

    #[test]
    fn words_of_a_newer_server_are_no_error() {
        let said: FromServer = serde_json::from_str(r#"{"t":"news","x":1}"#).unwrap();
        assert!(matches!(said, FromServer::Other));
        let said = r#"{"t":"meet","conn":7,"key":"a","psk":"b","device":"d","new":[]}"#;
        assert!(matches!(
            serde_json::from_str(said).unwrap(),
            FromServer::Meet(Meet {
                conn: 7,
                guest: false,
                ..
            })
        ));
    }
}
