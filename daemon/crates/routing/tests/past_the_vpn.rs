//! What `beside_vpn` is for, tried for real: on a Windows where ioGrid's VPN is on, in the place of `iogridd.exe` and under
//! its account. `vpn/test/on-windows.ps1` runs it there, and compares the addresses that it says with the computer's own.
#![cfg(windows)]

use std::net::Ipv4Addr;
use std::time::Duration;

use iogrid_routing::beside_vpn::{self, Stays};
use iogrid_routing::egress::EgressGuard;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::UdpSocket;
use tokio::time::timeout;

const WEBSITE: &str = "www.cloudflare.com";
const PAGE: &str = "/cdn-cgi/trace";

/// Whose address the page names.
fn ip(page: &str) -> &str {
    let line = page.lines().find_map(|l| l.strip_prefix("ip="));
    line.unwrap_or("none")
}

#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs a Windows with ioGrid's VPN"]
async fn iogridd_goes_past_the_vpn() {
    beside_vpn::begin().await.unwrap();

    let guard = EgressGuard::new("https://api.iogrid.org", None);
    guard.share(true);
    guard.refresh().await;
    println!("SAW guard {:?}", guard.own_addresses());

    let there = guard.connect(&format!("{WEBSITE}:80")).await;
    let mut there = there.expect("a connection of a customer");
    let asks = format!("GET {PAGE} HTTP/1.1\r\nHost: {WEBSITE}\r\nConnection: close\r\n\r\n");
    there.write_all(asks.as_bytes()).await.unwrap();
    let mut page = String::new();
    there.read_to_string(&mut page).await.unwrap();
    println!("SAW customer {}", ip(&page));

    let http = reqwest::Client::builder().proxy(beside_vpn::proxy().unwrap());
    let page = http
        .build()
        .unwrap()
        .get(format!("https://{WEBSITE}{PAGE}"));
    let page = page.send().await.expect("our server's client");
    println!("SAW client {}", ip(&page.text().await.unwrap()));

    // The name server says who asks: whoami.cloudflare, TXT, CH.
    let socket = UdpSocket::bind((Ipv4Addr::UNSPECIFIED, 0)).await.unwrap();
    Stays::default().outside(&socket);
    let question = b"\x12\x34\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00\x06whoami\x0acloudflare\x00\x00\x10\x00\x03";
    socket.send_to(question, "1.1.1.1:53").await.unwrap();
    let mut answer = [0; 512];
    let n = timeout(Duration::from_secs(5), socket.recv(&mut answer)).await;
    let answer = &answer[..n.expect("an answer over UDP").unwrap()];
    let address = answer.rsplit(|b| !b.is_ascii_digit() && *b != b'.').next();
    println!("SAW udp {}", String::from_utf8_lossy(address.unwrap()));
}
