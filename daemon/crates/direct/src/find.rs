//! Finds a direct way: ICE (RFC 8445), with the other end in control. It begins each round, and both ends try
//! all pairs of their addresses at the same time, so that each opens its own router for the other.

use std::collections::HashSet;
use std::net::{IpAddr, SocketAddr};
use std::sync::Arc;
use std::time::{Duration, Instant};

use is::stun::{StunMessage, StunPacket};
use is::{Candidate, CandidateKind, IceAgent, IceAgentEvent, IceCreds, Protocol};
use tokio::sync::{mpsc, watch};
use tokio::time::{sleep_until, Instant as Later};

use crate::addresses::may_be_asked;
use crate::records::Pipe;
use crate::socket::Socket;
use crate::stun::ask;
use crate::words::{Message, AT, TRY};

/// How long a round looks for a way, and how long it goes on after the last sign of the other end.
const WITHIN: Duration = Duration::from_secs(12);
const SILENT: Duration = Duration::from_secs(20);
/// The time between two checks to different addresses (RFC 8445, 14.2: at least 5 ms).
const BETWEEN: Duration = Duration::from_millis(20);
/// How many addresses of the other end are tried.
const MOST: usize = 16;

/// What a round needs.
pub(crate) struct Finder {
    pub(crate) socket: Arc<Socket>,
    /// STUN servers, as host:port.
    pub(crate) servers: Vec<String>,
    /// The address at which the router passes on to us because it was asked to.
    pub(crate) opened: watch::Receiver<Option<SocketAddr>>,
}

/// The addresses that have proven themselves in one session. They may talk to QUIC as long as it lives.
#[derive(Debug)]
pub(crate) struct Proven {
    socket: Arc<Socket>,
    all: HashSet<SocketAddr>,
}

impl Proven {
    pub(crate) fn new(socket: Arc<Socket>) -> Self {
        Self {
            socket,
            all: HashSet::new(),
        }
    }

    fn add(&mut self, who: SocketAddr) {
        // Each came with the password of a round. More than these come from a router that changes ports.
        if self.all.len() < 256 && self.all.insert(who) {
            self.socket.let_in(who);
        }
    }
}

impl Drop for Proven {
    fn drop(&mut self) {
        for who in &self.all {
            self.socket.shut_out(who);
        }
    }
}

struct Forget<'a>(&'a Socket, &'a str);

impl Drop for Forget<'_> {
    fn drop(&mut self) {
        self.0.post.forget(self.1);
    }
}

/// One round. `begin` is the `try` of the other end; its addresses come one by one.
pub(crate) async fn round(
    finder: Finder,
    begin: Message,
    mut theirs: mpsc::Receiver<String>,
    pipe: Pipe,
    proven: Arc<parking_lot::Mutex<Proven>>,
) {
    let Finder {
        socket,
        servers,
        mut opened,
    } = finder;
    let ours = IceCreds::new();
    let mut stun = socket.post.round(&ours.ufrag);
    let _forget = Forget(&socket, &ours.ufrag);
    let mut agent = IceAgent::new(ours.clone());
    agent.set_timing_advance(BETWEEN);
    agent.set_controlling(false);
    agent.set_remote_credentials(IceCreds {
        ufrag: begin.user,
        pass: begin.password,
    });
    pipe.say(&Message {
        round: begin.round,
        user: ours.ufrag.clone(),
        password: ours.pass.clone(),
        ..Message::new(TRY)
    });
    let tell = |candidate: Result<Candidate, is::IceError>| {
        if let Ok(candidate) = candidate {
            pipe.say(&Message {
                round: begin.round,
                candidate: candidate.to_sdp_string(),
                ..Message::new(AT)
            });
        }
    };

    let hosts = socket.hosts();
    for at in &hosts {
        if let Ok(candidate) = Candidate::host(*at, "udp") {
            agent.add_local_candidate(candidate.clone());
            tell(Ok(candidate));
        }
    }
    // How the internet sees us, and the port that the router has opened. These are told and not tried from:
    // a packet from there leaves through the same socket as one from the address inside.
    let base = |v4: bool| hosts.iter().find(|h| h.is_ipv4() == v4).copied();
    let tell_seen = |seen: SocketAddr| {
        if let Some(base) = base(seen.is_ipv4()).filter(|_| !hosts.contains(&seen)) {
            tell(Candidate::server_reflexive(seen, base, "udp"));
        }
    };
    let (to_seen, mut seen) = mpsc::channel(8);
    let mut asking = tokio::task::JoinSet::new();
    for server in servers {
        let (socket, to_seen) = (socket.clone(), to_seen.clone());
        let (has4, has6) = (base(true).is_some(), base(false).is_some());
        asking.spawn(async move {
            let Ok(found) = tokio::net::lookup_host(server).await else {
                return;
            };
            let found: Vec<SocketAddr> = found.collect();
            let one = |v4: bool| found.iter().find(|a| a.is_ipv4() == v4).copied();
            let ask = |server: Option<SocketAddr>| {
                let (socket, to_seen) = (&socket, &to_seen);
                async move {
                    if let Some(address) = ask(socket, server?).await {
                        let _ = to_seen.send(address).await;
                    }
                    Some(())
                }
            };
            tokio::join!(
                ask(one(true).filter(|_| has4)),
                ask(one(false).filter(|_| has6))
            );
        });
    }
    let mut told = HashSet::new();
    if let Some(at) = *opened.borrow_and_update() {
        told.insert(at);
        tell_seen(at);
    }

    let began = Instant::now();
    let mut heard = None;
    let (mut tried, mut opens) = (0, true);
    agent.handle_timeout(Instant::now());
    loop {
        while let Some(t) = agent.poll_transmit() {
            socket.send(source(&t.source), t.destination, &t.contents);
        }
        while let Some(event) = agent.poll_event() {
            if let IceAgentEvent::DiscoveredRecv { source, .. } = event {
                proven.lock().add(source);
            }
        }
        let now = Instant::now();
        let end = heard.map_or(began + WITHIN, |h: Instant| h + SILENT);
        if now >= end {
            return;
        }
        let next = agent.poll_timeout().map_or(end, |t| t.min(end));
        tokio::select! {
            Some(m) = stun.recv() => {
                if let Ok(message) = StunMessage::parse(&m.packet) {
                    let packet = StunPacket { proto: Protocol::Udp, source: m.from, destination: m.to, message };
                    if agent.handle_packet(Instant::now(), packet) {
                        heard = Some(Instant::now());
                    }
                }
            }
            Some(theirs) = theirs.recv(), if tried < MOST => {
                if let Some(candidate) = read(&theirs) {
                    tried += 1;
                    agent.add_remote_candidate(candidate);
                }
            }
            Some(at) = seen.recv() => {
                if told.insert(at) {
                    tell_seen(at);
                }
            }
            changed = opened.changed(), if opens => match changed {
                Ok(()) => {
                    let at = *opened.borrow_and_update();
                    if let Some(at) = at.filter(|at| told.insert(*at)) {
                        tell_seen(at);
                    }
                }
                Err(_) => opens = false,
            },
            () = sleep_until(Later::from_std(next)) => {}
        }
        agent.handle_timeout(Instant::now());
    }
}

fn source(from: &SocketAddr) -> Option<IpAddr> {
    Some(from.ip()).filter(|ip| !ip.is_unspecified())
}

/// Reads an address of the other end, if a check may go there.
fn read(text: &str) -> Option<Candidate> {
    let candidate = Candidate::from_sdp_string(text).ok()?;
    let ok = candidate.proto() == Protocol::Udp
        && candidate.kind() != CandidateKind::Relayed
        // RFC 8445, 5.1.2. The sum for a pair of higher ones is no number of the library any more.
        && (1..1 << 31).contains(&candidate.prio())
        && may_be_asked(&candidate.addr());
    ok.then_some(candidate)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn only_addresses_to_which_a_check_may_go() {
        let good = "candidate:1 1 udp 2130706431 192.0.2.9 4000 typ host";
        assert_eq!(
            read(good).unwrap().addr(),
            "192.0.2.9:4000".parse().unwrap()
        );
        for bad in [
            "candidate:1 1 udp 2130706431 127.0.0.1 4000 typ host",
            "candidate:1 1 tcp 2130706431 192.0.2.9 4000 typ host tcptype passive",
            "candidate:1 1 udp 2130706431 home.example 4000 typ host",
            "candidate:1 1 udp 4294967295 192.0.2.9 4000 typ host",
            "candidate:1 1 udp 0 192.0.2.9 4000 typ host",
            "nothing",
        ] {
            assert!(read(bad).is_none(), "{bad}");
        }
    }
}
