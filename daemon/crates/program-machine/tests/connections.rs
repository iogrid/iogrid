//! What the machine says on its connections, with a program that is not locked in.
#![cfg(target_os = "linux")]

use std::fs::File;
use std::io::{Read, Write};
use std::net::{Ipv4Addr, Shutdown, SocketAddrV4, TcpListener};
use std::os::unix::net::{UnixListener, UnixStream};
use std::path::Path;
use std::sync::Arc;
use std::time::{Duration, Instant};

use iogrid_program_machine::stand_in::StandIn;
use iogrid_program_machine::{
    frame, read_head, words, Ask, Kind, No, Say, Start, Tell, HEAD, LONGEST,
};
use rustix::net;

/// Long enough for all that is not about it.
const LEASE: Duration = Duration::from_secs(3);

struct Machine {
    folder: tempfile::TempDir,
    it: Arc<StandIn>,
}

impl Machine {
    /// One with an archive in which one layer holds this script.
    fn with(script: &str) -> Self {
        let folder = tempfile::tempdir().unwrap();
        let mut layer = tar::Builder::new(Vec::new());
        let add = |to: &mut tar::Builder<Vec<u8>>, name: &str, mode, bytes: &[u8]| {
            let mut head = tar::Header::new_gnu();
            head.set_size(bytes.len() as u64);
            head.set_mode(mode);
            to.append_data(&mut head, name, bytes).unwrap();
        };
        add(&mut layer, "bin/program", 0o755, script.as_bytes());
        let mut archive = tar::Builder::new(Vec::new());
        let layer = layer.into_inner().unwrap();
        add(&mut archive, "blobs/sha256/aa", 0o644, &layer);
        let path = folder.path().join("image");
        let mut file = File::create(&path).unwrap();
        file.write_all(&archive.into_inner().unwrap()).unwrap();
        let socket = UnixListener::bind(folder.path().join("control.sock")).unwrap();
        let it = StandIn::listen(socket, folder.path().join("files"), path, LEASE);
        Self { folder, it }
    }

    fn ask(&self, ask: &Ask) -> UnixStream {
        let mut stream = UnixStream::connect(self.folder.path().join("control.sock")).unwrap();
        let limit = Some(Duration::from_secs(20));
        stream.set_read_timeout(limit).unwrap();
        assert_eq!(said(&mut stream), Say::Hello);
        stream.write_all(&words(ask).unwrap()).unwrap();
        stream
    }

    fn start(&self, args: &[&str]) -> UnixStream {
        self.ask(&Ask::Start(Box::new(Start {
            layers: vec!["sha256:aa".into()],
            args: args.iter().map(|a| a.to_string()).collect(),
            env: vec!["WORD=from the customer".into(), "PATH=/usr/bin:/bin".into()],
            cwd: "/work".into(),
            ..Start::default()
        })))
    }

    fn is_off(&self) -> bool {
        let began = Instant::now();
        while began.elapsed() < Duration::from_secs(20) {
            if self.it.is_off() {
                return true;
            }
            std::thread::sleep(Duration::from_millis(10));
        }
        false
    }
}

fn next(from: &mut UnixStream) -> (Kind, Vec<u8>) {
    let mut head = [0; HEAD];
    from.read_exact(&mut head).unwrap();
    let (kind, length) = read_head(head, LONGEST).unwrap();
    let mut bytes = vec![0; length];
    from.read_exact(&mut bytes).unwrap();
    (kind, bytes)
}

fn said(from: &mut UnixStream) -> Say {
    let (kind, bytes) = next(from);
    assert_eq!(kind, Kind::Words, "{bytes:?}");
    serde_json::from_slice(&bytes).unwrap()
}

/// What the program writes, and then its end.
fn all(from: &mut UnixStream) -> (String, Say) {
    let mut log = Vec::new();
    loop {
        match next(from) {
            (Kind::Data, bytes) => log.extend(bytes),
            (Kind::Words, bytes) => {
                let end = serde_json::from_slice(&bytes).unwrap();
                return (String::from_utf8(log).unwrap(), end);
            }
            other => panic!("{other:?}"),
        }
    }
}

const ENDS: &str = "#!/bin/sh\necho \"$WORD $1\"; echo wrong >&2; basename \"$PWD\"; exit 7\n";
const STAYS: &str = "#!/bin/sh\ntrap '' TERM\necho up\nwhile :; do sleep 0.05; done\n";

#[test]
fn a_program_runs_and_its_end_is_told() {
    let machine = Machine::with(ENDS);
    let mut stream = machine.start(&["/bin/program", "one"]);
    assert_eq!(said(&mut stream), Say::Runs);
    let (log, end) = all(&mut stream);
    assert_eq!(log, "from the customer one\nwrong\nwork\n");
    let ended = Say::Ended {
        code: 7,
        memory: false,
    };
    assert_eq!(end, ended);
    // There is one program for one machine.
    let mut again = machine.start(&["/bin/program"]);
    assert!(matches!(said(&mut again), Say::No(No::Here(_))));
    assert!(!machine.it.is_off());
    // Whoever has started it says that he is gone.
    stream.write_all(&frame(Kind::Bye, b"")).unwrap();
    assert!(machine.is_off());
}

#[test]
fn what_cannot_start_says_why() {
    for (args, layer) in [(&["/not/there"][..], "aa"), (&["/bin/program"][..], "bb")] {
        let machine = Machine::with(ENDS);
        let mut stream = machine.ask(&Ask::Start(Box::new(Start {
            layers: vec![format!("sha256:{layer}")],
            args: args.iter().map(|a| a.to_string()).collect(),
            ..Start::default()
        })));
        let no = said(&mut stream);
        match layer {
            "aa" => assert!(matches!(no, Say::No(No::Start(_))), "{no:?}"),
            _ => assert!(matches!(no, Say::No(No::Here(_))), "{no:?}"),
        }
    }
}

#[test]
fn a_program_that_does_not_want_to_end_is_ended() {
    let machine = Machine::with(STAYS);
    let mut stream = machine.start(&["/bin/program"]);
    assert_eq!(said(&mut stream), Say::Runs);
    assert_eq!(next(&mut stream), (Kind::Data, b"up\n".to_vec()));
    let began = Instant::now();
    let stop = words(&Tell::Stop(300)).unwrap();
    stream.write_all(&stop).unwrap();
    let (_, end) = all(&mut stream);
    let ended = Say::Ended {
        code: 137,
        memory: false,
    };
    assert_eq!(end, ended);
    assert!(began.elapsed() >= Duration::from_millis(300));
}

#[test]
fn the_machine_goes_off_with_its_first_connection() {
    let machine = Machine::with(STAYS);
    let mut stream = machine.start(&["/bin/program"]);
    assert_eq!(said(&mut stream), Say::Runs);
    drop(stream);
    assert!(machine.is_off());
}

#[test]
fn the_machine_goes_off_when_nobody_wants_it_any_more() {
    let machine = Machine::with(STAYS);
    let mut stream = machine.start(&["/bin/program"]);
    assert_eq!(said(&mut stream), Say::Runs);
    let began = Instant::now();
    while began.elapsed() < LEASE + LEASE / 2 {
        stream.write_all(&words(&Tell::Here).unwrap()).unwrap();
        std::thread::sleep(LEASE / 10);
    }
    assert!(!machine.it.is_off());
    assert!(machine.is_off());
    assert!(began.elapsed() > LEASE * 2);
}

#[test]
fn a_connection_to_a_port_goes_both_ways_and_ends_on_both_sides() {
    let machine = Machine::with(STAYS);
    let port = TcpListener::bind("127.0.0.1:0").unwrap();
    let number = port.local_addr().unwrap().port();
    let mut stream = machine.ask(&Ask::Connect(number));
    let (mut program, _) = port.accept().unwrap();
    assert_eq!(said(&mut stream), Say::Open);
    stream.write_all(&frame(Kind::Data, b"GET")).unwrap();
    stream.write_all(&frame(Kind::End, b"")).unwrap();
    let mut asked = String::new();
    program.read_to_string(&mut asked).unwrap();
    assert_eq!(asked, "GET");
    // More than one frame, and it still comes although the other side has nothing more to say.
    let much: Vec<u8> = (0..1_000_000u32).map(|n| n as u8).collect();
    let writes = {
        let much = much.clone();
        std::thread::spawn(move || {
            program.write_all(&much).unwrap();
            program.shutdown(Shutdown::Both).unwrap();
        })
    };
    let mut came = Vec::new();
    while came.len() < much.len() {
        let (kind, bytes) = next(&mut stream);
        assert_eq!(kind, Kind::Data);
        came.extend(bytes);
    }
    assert!(came == much);
    assert_eq!(next(&mut stream).0, Kind::End);
    writes.join().unwrap();
    // Only then is the connection over for the machine too.
    stream.write_all(&frame(Kind::Bye, b"")).unwrap();
    assert_eq!(stream.read(&mut [0; 1]).unwrap(), 0);
}

#[test]
fn a_customer_who_goes_away_is_gone_for_the_program() {
    let machine = Machine::with(STAYS);
    let port = TcpListener::bind("127.0.0.1:0").unwrap();
    let number = port.local_addr().unwrap().port();
    let mut stream = machine.ask(&Ask::Connect(number));
    let (mut program, _) = port.accept().unwrap();
    assert_eq!(said(&mut stream), Say::Open);
    stream.write_all(&frame(Kind::Bye, b"")).unwrap();
    assert_eq!(program.read(&mut [0; 1]).unwrap(), 0);
    // A port that is taken, but nobody listens there.
    let (inet, stream) = (net::AddressFamily::INET, net::SocketType::STREAM);
    let nobody = net::socket(inet, stream, None).unwrap();
    net::bind(&nobody, &SocketAddrV4::new(Ipv4Addr::LOCALHOST, 0)).unwrap();
    let nobody = TcpListener::from(nobody);
    let number = nobody.local_addr().unwrap().port();
    let mut nobody = machine.ask(&Ask::Connect(number));
    assert!(matches!(said(&mut nobody), Say::No(No::Start(_))));
    assert!(!machine.it.is_off(), "only the first one is its life");
}

#[test]
fn nonsense_ends_only_its_own_connection() {
    let machine = Machine::with(STAYS);
    let path = machine.folder.path().join("control.sock");
    for nonsense in [&b"GET / HTTP/1.1\r\n\r\n"[..], b"w\0\0\0\x02{}"] {
        let mut stream = UnixStream::connect(&path).unwrap();
        assert_eq!(said(&mut stream), Say::Hello);
        stream.write_all(nonsense).unwrap();
        // A reset is an end as well.
        let _ = stream.read(&mut [0; 64]);
    }
    assert!(!machine.it.is_off());
    let mut stream = machine.start(&["/bin/program"]);
    assert_eq!(said(&mut stream), Say::Runs);
    assert!(Path::new(&path).exists());
}
