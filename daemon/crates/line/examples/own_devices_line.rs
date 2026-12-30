//! This computer's end of the VPN through one's own home, for the test of the service
//! (coordinator/services/build-gateway/internal/vpn): the real door and the real guard behind a line that is
//! made up. It has the shape of docs/contracts/line-v1.md without its WebSocket: this program connects
//! outwards, and on that connection the service asks and this program answers, over HTTP/2.
//!
//! ```text
//! own_devices_line <service host:port> <state folder> <website host:port>
//! ```
//!
//! The home around it is made up as well: `web.example` and 93.184.216.34 are the website that the test
//! runs, `inside.example` is a name that leads to the router, and `turns.example` one that is public when it
//! is looked up first and leads to the router ever after. With `internet` in place of the website the guard
//! is the one that owners have, in the real internet, and the service has to answer
//! `/api/v1/providers/address`.

use std::io;
use std::net::{IpAddr, Ipv4Addr, SocketAddr};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;

use async_trait::async_trait;
use http_body_util::{BodyExt, Empty};
use hyper::{Request, Response};
use hyper_util::rt::{TokioExecutor, TokioIo};
use iogrid_line::own_devices;
use iogrid_routing::egress::{Network, Seen};
use iogrid_routing::EgressGuard;
use iogrid_workload_program::{Body, Door, RunId};
use tokio::net::TcpStream;
use tokio::sync::watch;

const PUBLIC: Ipv4Addr = Ipv4Addr::new(93, 184, 216, 34);
const HERE: Ipv4Addr = Ipv4Addr::new(192, 168, 1, 9);
const ROUTER: Ipv4Addr = Ipv4Addr::new(192, 168, 1, 1);

struct MadeUpHome {
    website: SocketAddr,
    turned: AtomicBool,
}

#[async_trait]
impl Network for MadeUpHome {
    async fn resolve(&self, target: &str) -> io::Result<Vec<SocketAddr>> {
        let (host, port) = target.rsplit_once(':').ok_or(io::ErrorKind::InvalidInput)?;
        let port = port.parse().map_err(io::Error::other)?;
        let ip = match host {
            "web.example" => PUBLIC.into(),
            "turns.example" if !self.turned.swap(true, Ordering::SeqCst) => PUBLIC.into(),
            "inside.example" | "turns.example" => ROUTER.into(),
            _ => host
                .trim_matches(['[', ']'])
                .parse::<IpAddr>()
                .map_err(|_| io::ErrorKind::NotFound)?,
        };
        Ok(vec![(ip, port).into()])
    }

    async fn dial(&self, addr: SocketAddr) -> io::Result<TcpStream> {
        // The guard has let it through, so anything but the website is a fault of the guard.
        if addr.ip() != PUBLIC {
            println!("GUARD LET {addr} THROUGH");
            return Err(io::ErrorKind::ConnectionRefused.into());
        }
        TcpStream::connect(self.website).await
    }

    fn interfaces(&self) -> io::Result<Vec<(Ipv4Addr, u8)>> {
        Ok(vec![(HERE, 24)])
    }

    fn source(&self, _: Ipv4Addr) -> io::Result<Ipv4Addr> {
        Ok(HERE)
    }

    fn interface_of(&self, _: Ipv4Addr) -> Option<String> {
        None
    }

    async fn ask_outside(&self) -> io::Result<Seen> {
        Ok(Seen {
            addresses: vec![Ipv4Addr::new(93, 184, 215, 14)],
            server: Ipv4Addr::new(93, 184, 220, 1),
            way: HERE,
        })
    }
}

/// Takes the way of the line off a request and gives the rest to the door (line-v1, section 5).
async fn answer(
    door: Arc<dyn Door>,
    request: Request<hyper::body::Incoming>,
) -> Result<Response<Body>, hyper::http::Error> {
    let gone = || {
        Response::builder()
            .status(404)
            .header("iogrid-line", "no-run")
            .body(Empty::new().map_err(|e| match e {}).boxed())
    };
    let path = request.uri().path().strip_prefix("/v1/runs/");
    let Some((run, path)) = path.and_then(|p| p.split_once("/http/")) else {
        return gone();
    };
    let Ok(run) = RunId::try_from(run.to_string()) else {
        return gone();
    };
    let path = format!("/{path}");
    let (mut head, body) = request.into_parts();
    head.uri = path.parse()?;
    let request = Request::from_parts(head, body.map_err(Into::into).boxed());
    door.request(&run, request).await.or_else(|_| gone())
}

/// One line. It ends when the service or `end` says so.
async fn line(service: String, door: Arc<dyn Door>, mut end: watch::Receiver<bool>) {
    let Ok(socket) = TcpStream::connect(&service).await else {
        println!("no line");
        return;
    };
    let serves = hyper::service::service_fn(move |r| answer(door.clone(), r));
    let connection = hyper::server::conn::http2::Builder::new(TokioExecutor::new())
        .max_concurrent_streams(128)
        .serve_connection(TokioIo::new(socket), serves);
    println!("line");
    tokio::select! {
        _ = connection => {}
        _ = end.wait_for(|end| *end) => {}
    }
    println!("line over");
}

#[tokio::main]
async fn main() {
    let mut arguments = std::env::args().skip(1);
    let mut next = |what: &str| {
        arguments
            .next()
            .unwrap_or_else(|| panic!("{what} is missing"))
    };
    let (service, folder) = (next("the service"), next("the state folder"));
    let guard = match next("the website").as_str() {
        "internet" => EgressGuard::new(&format!("http://{}", next("the coordinator")), None),
        website => EgressGuard::with_network(
            Arc::new(MadeUpHome {
                website: website.parse().expect("host:port of the website"),
                turned: AtomicBool::new(false),
            }),
            None,
        ),
    };
    let guard = Arc::new(guard);
    let paused = std::path::PathBuf::from(&folder).join("paused");
    let keeps = own_devices::keep(
        folder.into(),
        guard.clone(),
        move || paused.exists(),
        None,
        move |door, end| line(service.clone(), door, end),
    );
    tokio::join!(guard.keep_current(), keeps);
}
