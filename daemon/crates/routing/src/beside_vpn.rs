//! ioGrid's VPN (`vpn/`) leads everything on a computer into its tunnel, except what iogridd sends: customers want this
//! home, not the place where its owner goes out now. On a Mac the VPN's rules turn iogridd's packets round. Windows has
//! nothing like that: there the VPN only lets iogridd past, and iogridd chooses its card itself. So this does something
//! only in the service on Windows, and only while the tunnel takes the traffic. At all other times the system chooses.

use std::io;
use std::net::Ipv4Addr;
#[cfg(windows)]
use std::net::SocketAddr;

use tokio::net::{TcpStream, ToSocketAddrs, UdpSocket};

/// Some address of the internet: all of them go into the tunnel.
const OUTSIDE: Ipv4Addr = Ipv4Addr::new(1, 1, 1, 1);

/// The number of the card that leads outside and its address, if `to` would go into the tunnel now.
fn card(to: Ipv4Addr) -> Option<(u32, Ipv4Addr)> {
    #[cfg(windows)]
    return DOOR.get().and_then(|_| windows::beside(to));
    #[cfg(not(windows))]
    {
        let _ = to;
        None
    }
}

/// The address to bind a socket to before it sends to `to`.
pub fn from(to: Ipv4Addr) -> Ipv4Addr {
    card(to).map_or(Ipv4Addr::UNSPECIFIED, |(_, own)| own)
}

/// The address of this computer at the card that leads outside, while the tunnel takes the traffic.
pub fn own_address() -> Option<Ipv4Addr> {
    card(OUTSIDE).map(|(_, own)| own)
}

/// `TcpStream::connect`, past the tunnel.
pub async fn connect(to: impl ToSocketAddrs) -> io::Result<TcpStream> {
    #[cfg(windows)]
    if DOOR.get().is_some() {
        let mut last = io::Error::new(io::ErrorKind::NotFound, "the name has no address");
        for to in tokio::net::lookup_host(to).await? {
            match connect_to_one(to).await {
                Ok(there) => return Ok(there),
                Err(e) => last = e,
            }
        }
        return Err(last);
    }
    TcpStream::connect(to).await
}

#[cfg(windows)]
async fn connect_to_one(to: SocketAddr) -> io::Result<TcpStream> {
    // The VPN has no IPv6, so that does not go into the tunnel.
    if let SocketAddr::V4(v4) = to {
        if let Some((_, own)) = card(*v4.ip()) {
            let socket = tokio::net::TcpSocket::new_v4()?;
            socket.bind((own, 0).into())?;
            return socket.connect(to).await;
        }
    }
    TcpStream::connect(to).await
}

/// For a UDP socket that stays open while the VPN comes and goes.
#[derive(Debug, Default)]
pub struct Stays(#[cfg(windows)] std::sync::atomic::AtomicU32);

impl Stays {
    /// Before each send: `socket` sends past the tunnel, whatever has changed since the last time.
    pub fn outside(&self, socket: &UdpSocket) {
        #[cfg(windows)]
        {
            let now = card_of_this_second();
            if self.0.swap(now, std::sync::atomic::Ordering::Relaxed) != now {
                windows::send_at(socket, now);
            }
        }
        #[cfg(not(windows))]
        let _ = socket;
    }
}

/// The number of the card that leads outside, or 0. The system is asked at most once in a second.
#[cfg(windows)]
fn card_of_this_second() -> u32 {
    use std::sync::{Mutex, PoisonError};
    use std::time::{Duration, Instant};
    static SEEN: Mutex<Option<(Instant, u32)>> = Mutex::new(None);
    if DOOR.get().is_none() {
        return 0;
    }
    let mut seen = SEEN.lock().unwrap_or_else(PoisonError::into_inner);
    match *seen {
        Some((when, card)) if when.elapsed() < Duration::from_secs(1) => card,
        _ => {
            let now = card(OUTSIDE).map_or(0, |(number, _)| number);
            *seen = Some((Instant::now(), now));
            now
        }
    }
}

/// Where [`door`] stands, with the word for it. Set only in the service: the VPN does not let the same program past in the
/// hands of a person.
#[cfg(windows)]
static DOOR: std::sync::OnceLock<String> = std::sync::OnceLock::new();

/// From now on this process goes past the tunnel. To be called in the service, before anything else.
///
/// # Errors
///
/// This computer does not let it listen for itself.
#[cfg(windows)]
pub async fn begin() -> io::Result<()> {
    let word = word();
    let listener = tokio::net::TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).await?;
    let _ = DOOR.set(format!("http://iogridd:{word}@{}", listener.local_addr()?));
    tokio::spawn(door(listener, word));
    Ok(())
}

/// For a client of `reqwest`, which cannot be told its card: while the tunnel takes the traffic it connects through [`door`].
#[cfg(windows)]
pub fn proxy() -> Option<reqwest::Proxy> {
    let door = DOOR.get()?;
    // Whoever has named a proxy for this computer wants it to be used, and `reqwest` takes only one of the two.
    if ["HTTPS_PROXY", "ALL_PROXY"].map(std::env::var_os) != [None, None] {
        return None;
    }
    Some(reqwest::Proxy::custom(move |to| {
        (to.scheme() == "https" && own_address().is_some()).then_some(door.as_str())
    }))
}

#[cfg(any(windows, test))]
fn word() -> String {
    hex(&rand::random::<[u8; 16]>())
}

#[cfg(any(windows, test))]
fn hex(bytes: &[u8]) -> String {
    bytes.iter().map(|b| format!("{b:02x}")).collect()
}

/// An HTTP proxy (CONNECT) for this process alone: another program of this computer would get past the tunnel with it.
#[cfg(any(windows, test))]
async fn door(listener: tokio::net::TcpListener, word: String) {
    use base64::Engine as _;
    let word = base64::engine::general_purpose::STANDARD.encode(format!("iogridd:{word}"));
    let word: std::sync::Arc<str> = format!("Basic {word}").into();
    loop {
        match listener.accept().await {
            Ok((who, _)) => drop(tokio::spawn(through(who, word.clone()))),
            Err(_) => tokio::time::sleep(std::time::Duration::from_secs(1)).await,
        }
    }
}

#[cfg(any(windows, test))]
async fn through(who: TcpStream, word: std::sync::Arc<str>) -> io::Result<()> {
    use tokio::io::{AsyncBufReadExt, AsyncReadExt, AsyncWriteExt};
    const LIMIT: std::time::Duration = std::time::Duration::from_secs(20);
    let mut who = tokio::io::BufReader::new(who);
    let asked = async {
        let (mut to, mut knows) = (None, false);
        let mut lines = (&mut who).take(8 << 10).lines();
        while let Some(line) = lines.next_line().await?.filter(|line| !line.is_empty()) {
            if to.is_none() {
                let name = line.strip_prefix("CONNECT ");
                let name = name.and_then(|n| n.split(' ').next());
                to = Some(name.unwrap_or_default().to_owned());
            } else if let Some((name, value)) = line.split_once(':') {
                knows |= name.eq_ignore_ascii_case("proxy-authorization") && value.trim() == &*word;
            }
        }
        Ok::<_, io::Error>(to.filter(|_| knows))
    };
    let Some(to) = tokio::time::timeout(LIMIT, asked).await?? else {
        return who
            .write_all(b"HTTP/1.1 407 Proxy Authentication Required\r\n\r\n")
            .await;
    };
    let there = tokio::time::timeout(LIMIT, connect(to)).await;
    let Ok(Ok(mut there)) = there else {
        return who.write_all(b"HTTP/1.1 502 Bad Gateway\r\n\r\n").await;
    };
    who.write_all(b"HTTP/1.1 200 OK\r\n\r\n").await?;
    tokio::io::copy_bidirectional(&mut who, &mut there).await?;
    Ok(())
}

#[cfg(windows)]
mod windows {
    #![allow(unsafe_code)]

    use std::mem::zeroed;
    use std::net::Ipv4Addr;
    use std::os::windows::io::AsRawSocket;
    use std::ptr::{from_ref, null, null_mut};

    use windows_sys::Win32::Foundation::NO_ERROR;
    use windows_sys::Win32::NetworkManagement::IpHelper::{
        ConvertInterfaceAliasToLuid, FreeMibTable, GetBestRoute2, GetIpForwardTable2,
        GetIpInterfaceEntry, InitializeIpInterfaceEntry, MIB_IPFORWARD_ROW2,
    };
    use windows_sys::Win32::NetworkManagement::Ndis::NET_LUID_LH;
    use windows_sys::Win32::Networking::WinSock::{
        setsockopt, AF_INET, IPPROTO_IP, IP_UNICAST_IF, SOCKADDR_INET,
    };

    /// The name of the VPN's card: `vpn/computer/tunnel_windows.go`.
    const VPN: &str = "ioGrid VPN";

    /// The card that leads outside, if `to` goes to the card of the VPN now.
    pub fn beside(to: Ipv4Addr) -> Option<(u32, Ipv4Addr)> {
        let vpn = of_the_vpn()?;
        if way(None, to)?.card != vpn {
            return None;
        }
        let way = way(Some(outside(vpn)?), to)?;
        Some((way.number, way.from))
    }

    /// `socket` sends at the card with this number, or with 0 where the system chooses.
    pub fn send_at(socket: &impl AsRawSocket, number: u32) {
        // IPv4 wants it as the network writes it; IPv6 would not.
        let number = number.to_be();
        let value = from_ref(&number).cast();
        // SAFETY: the socket is open, and the option is a number of four bytes.
        unsafe {
            let socket = usize::try_from(socket.as_raw_socket()).unwrap_or_default();
            setsockopt(socket, IPPROTO_IP, IP_UNICAST_IF, value, 4);
        }
    }

    /// A card, by the number that it keeps (LUID).
    type Card = u64;

    struct Way {
        card: Card,
        number: u32,
        from: Ipv4Addr,
    }

    fn of_the_vpn() -> Option<Card> {
        let name: Vec<u16> = VPN.encode_utf16().chain([0]).collect();
        let mut card = NET_LUID_LH { Value: 0 };
        // SAFETY: the name ends with a zero, and the system writes one LUID.
        unsafe {
            let known = ConvertInterfaceAliasToLuid(name.as_ptr(), &mut card) == NO_ERROR;
            known.then_some(card.Value)
        }
    }

    /// How packets go to `to`: as the system chooses, or at this card.
    fn way(at: Option<Card>, to: Ipv4Addr) -> Option<Way> {
        let at = at.map(|card| NET_LUID_LH { Value: card });
        // SAFETY: all of these are plain numbers, for which zero is valid. The system reads the address, which is one of
        // IPv4 as its family says, and writes one route and one address of the same family.
        unsafe {
            let (mut there, mut from): (SOCKADDR_INET, SOCKADDR_INET) = (zeroed(), zeroed());
            there.Ipv4.sin_family = AF_INET;
            there.Ipv4.sin_addr.S_un.S_addr = u32::from(to).to_be();
            let mut route: MIB_IPFORWARD_ROW2 = zeroed();
            let at = at.as_ref().map_or(null(), from_ref);
            let code = GetBestRoute2(at, 0, null(), &there, 0, &mut route, &mut from);
            (code == NO_ERROR).then(|| Way {
                card: route.InterfaceLuid.Value,
                number: route.InterfaceIndex,
                from: u32::from_be(from.Ipv4.sin_addr.S_un.S_addr).into(),
            })
        }
    }

    /// The card that would lead to the internet without the VPN.
    fn outside(vpn: Card) -> Option<Card> {
        let mut table = null_mut();
        // SAFETY: the system gives a table with as many routes as it says, and takes it back at the end.
        unsafe {
            if GetIpForwardTable2(AF_INET, &mut table) != NO_ERROR {
                return None;
            }
            let many = usize::try_from((*table).NumEntries).unwrap_or_default();
            let routes = (&raw const (*table).Table).cast();
            let routes: &[MIB_IPFORWARD_ROW2] = std::slice::from_raw_parts(routes, many);
            let best = routes
                .iter()
                .filter(|r| r.DestinationPrefix.PrefixLength == 0)
                .filter(|r| r.InterfaceLuid.Value != vpn)
                .filter_map(|r| {
                    let all = r.Metric.saturating_add(costs(r.InterfaceLuid)?);
                    Some((all, r.InterfaceLuid.Value))
                })
                .min();
            FreeMibTable(table.cast());
            best.map(|(_, card)| card)
        }
    }

    /// What a card adds to the metric of its routes, if it is connected.
    fn costs(card: NET_LUID_LH) -> Option<u32> {
        // SAFETY: the system fills the one row that is asked for.
        unsafe {
            let mut row = zeroed();
            InitializeIpInterfaceEntry(&mut row);
            row.Family = AF_INET;
            row.InterfaceLuid = card;
            (GetIpInterfaceEntry(&mut row) == NO_ERROR && row.Connected != 0).then_some(row.Metric)
        }
    }
}

#[cfg(test)]
mod tests {
    use tokio::io::{AsyncReadExt, AsyncWriteExt};
    use tokio::net::TcpListener;

    use super::*;

    /// What the door says to `head`, and what comes back of what is sent through it then.
    async fn through_the_door(at: std::net::SocketAddr, head: &str) -> (String, String) {
        let mut who = TcpStream::connect(at).await.unwrap();
        who.write_all(head.as_bytes()).await.unwrap();
        let mut said = [0; 12];
        who.read_exact(&mut said).await.unwrap();
        let _ = who.write_all(b"over there").await;
        let _ = who.shutdown().await;
        let mut rest = String::new();
        let _ = who.read_to_string(&mut rest).await;
        (String::from_utf8_lossy(&said).into(), rest)
    }

    #[tokio::test]
    async fn the_door_is_for_whoever_knows_the_word() {
        let echo = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let there = echo.local_addr().unwrap();
        tokio::spawn(async move {
            while let Ok((mut who, _)) = echo.accept().await {
                let (mut from, mut to) = who.split();
                let _ = tokio::io::copy(&mut from, &mut to).await;
            }
        });
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let at = listener.local_addr().unwrap();
        tokio::spawn(door(listener, "secret".into()));

        // "iogridd:secret", as `reqwest` sends it.
        let word = "proxy-authorization: Basic aW9ncmlkZDpzZWNyZXQ=";
        let asks = format!("CONNECT {there} HTTP/1.1\r\nHost: {there}\r\n");
        let (said, rest) = through_the_door(at, &format!("{asks}{word}\r\n\r\n")).await;
        assert_eq!(said, "HTTP/1.1 200");
        assert!(rest.ends_with("over there"), "{rest}");

        for no in [
            format!("{asks}\r\n"),
            format!("{asks}{}\r\n\r\n", word.replace("aW9n", "aW9m")),
            format!("GET / HTTP/1.1\r\nHost: {there}\r\n\r\n"),
        ] {
            let (said, rest) = through_the_door(at, &no).await;
            assert_eq!(said, "HTTP/1.1 407", "{no}");
            assert!(!rest.contains("over there"));
        }
        let (said, _) = through_the_door(
            at,
            &format!("CONNECT 127.0.0.1:1 HTTP/1.1\r\n{word}\r\n\r\n"),
        )
        .await;
        assert_eq!(said, "HTTP/1.1 502");
    }

    /// What [`proxy`] relies on: `reqwest` sends the word, and connects through the door.
    #[tokio::test]
    async fn a_client_goes_through_the_door() {
        let there = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let to = there.local_addr().unwrap();
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let at = format!("http://iogridd:secret@{}", listener.local_addr().unwrap());
        tokio::spawn(door(listener, "secret".into()));
        let http = reqwest::Client::builder()
            .proxy(reqwest::Proxy::custom(move |_| Some(at.clone())))
            .build()
            .unwrap();
        let asks = tokio::spawn(http.get(format!("https://{to}/")).send());
        let (mut who, _) = there.accept().await.unwrap();
        assert_eq!(who.read_u8().await.unwrap(), 0x16, "the begin of TLS");
        asks.abort();
    }

    #[test]
    fn nobody_guesses_the_word() {
        assert_eq!(word().len(), 32);
        assert_ne!(word(), word());
    }

    #[tokio::test]
    async fn without_the_vpn_the_system_chooses() {
        assert_eq!(from(OUTSIDE), Ipv4Addr::UNSPECIFIED);
        assert_eq!(own_address(), None);
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        connect(listener.local_addr().unwrap()).await.unwrap();
    }
}
