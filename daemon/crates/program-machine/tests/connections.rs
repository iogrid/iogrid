//! What the machine says on its lines, with a program that is not locked in.
#![cfg(target_os = "linux")]

use std::fs::File;
use std::io::{Read, Write};
use std::net::{Ipv4Addr, Shutdown, SocketAddrV4, TcpListener, TcpStream};
use std::os::unix::net::{UnixListener, UnixStream};
use std::sync::Arc;
use std::time::{Duration, Instant};

use iogrid_program_machine::stand_in::{StandIn, Tart};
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
        let it = StandIn::listen(socket, folder.path().join("files"), path, LEASE).unwrap();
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

impl Drop for Machine {
    fn drop(&mut self) {
        if !std::thread::panicking() {
            assert!(!self.it.tart().has_crashed(), "the machine closed a line");
        }
    }
}

/// A way to a port, on a line of its own or on one that is free.
fn way(to: &TcpListener, way: u64) -> Ask {
    let port = to.local_addr().unwrap().port();
    Ask::Connect { port, way }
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
    // There is one program for one machine. Whoever asks for a second one can go on to ask for something else.
    let mut again = machine.start(&["/bin/program"]);
    assert!(matches!(said(&mut again), Say::No(No::Here(_))));
    let port = TcpListener::bind("127.0.0.1:0").unwrap();
    again.write_all(&words(&way(&port, 1)).unwrap()).unwrap();
    assert_eq!(said(&mut again), Say::Open);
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
        // It waits for whoever has asked to switch it off, and not for ever.
        assert!(!machine.it.is_off());
        assert!(machine.is_off());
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
fn a_way_to_a_port_goes_both_ways_and_ends_on_both_sides() {
    let machine = Machine::with(STAYS);
    let port = TcpListener::bind("127.0.0.1:0").unwrap();
    let mut stream = machine.ask(&way(&port, 1));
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
    // Only then is the way over for the machine too, and the line is there for the next one.
    stream.write_all(&frame(Kind::Bye, b"")).unwrap();
    assert_eq!(next(&mut stream).0, Kind::Bye);
    stream.write_all(&words(&way(&port, 2)).unwrap()).unwrap();
    let (mut program, _) = port.accept().unwrap();
    assert_eq!(said(&mut stream), Say::Open);
    program.write_all(b"second").unwrap();
    assert_eq!(next(&mut stream), (Kind::Data, b"second".to_vec()));
    assert_eq!(machine.it.tart().lines(), 1);
}

#[test]
fn a_customer_who_goes_away_is_gone_for_the_program() {
    let machine = Machine::with(STAYS);
    let port = TcpListener::bind("127.0.0.1:0").unwrap();
    let mut stream = machine.ask(&way(&port, 1));
    let (mut program, _) = port.accept().unwrap();
    assert_eq!(said(&mut stream), Say::Open);
    stream.write_all(&frame(Kind::Bye, b"")).unwrap();
    assert_eq!(program.read(&mut [0; 1]).unwrap(), 0);
    ends(&mut stream);
    // A port that is taken, but nobody listens there.
    let (inet, kind) = (net::AddressFamily::INET, net::SocketType::STREAM);
    let nobody = net::socket(inet, kind, None).unwrap();
    net::bind(&nobody, &SocketAddrV4::new(Ipv4Addr::LOCALHOST, 0)).unwrap();
    let nobody = TcpListener::from(nobody);
    stream.write_all(&words(&way(&nobody, 2)).unwrap()).unwrap();
    assert!(matches!(said(&mut stream), Say::No(No::Start(_))));
    // That needs no last word.
    stream.write_all(&words(&way(&port, 3)).unwrap()).unwrap();
    assert_eq!(said(&mut stream), Say::Open);
}

/// Its queue is full, so the kernel lets everybody else knock again: after one second, after three, after seven.
#[test]
fn who_comes_to_a_busy_program_waits_for_it() {
    let machine = Machine::with(STAYS);
    let (inet, kind) = (net::AddressFamily::INET, net::SocketType::STREAM);
    let busy = net::socket(inet, kind, None).unwrap();
    net::bind(&busy, &SocketAddrV4::new(Ipv4Addr::LOCALHOST, 0)).unwrap();
    net::listen(&busy, 0).unwrap();
    let busy = TcpListener::from(busy);
    let there = busy.local_addr().unwrap();
    let first = TcpStream::connect(there).unwrap();
    let mut stream = machine.ask(&way(&busy, 1));
    std::thread::sleep(Duration::from_secs(6));
    drop(busy.accept().unwrap());
    drop(first);
    assert_eq!(said(&mut stream), Say::Open);
    busy.accept().unwrap();

    // One that never has time is not one that is not there.
    let _first = TcpStream::connect(there).unwrap();
    let mut stream = machine.ask(&way(&busy, 2));
    let Say::No(No::Start(why)) = said(&mut stream) else {
        panic!("it has opened");
    };
    assert!(why.contains("timed out"), "{why}");
}

/// Reads on until the machine has said its last word about a way.
fn ends(from: &mut UnixStream) {
    while next(from).0 != Kind::Bye {}
}

#[test]
fn a_program_that_breaks_off_ends_the_way_and_not_the_line() {
    let machine = Machine::with(STAYS);
    let port = TcpListener::bind("127.0.0.1:0").unwrap();
    let mut stream = machine.ask(&way(&port, 1));
    for n in 2..20 {
        let (program, _) = port.accept().unwrap();
        assert_eq!(said(&mut stream), Say::Open);
        // Closed with something unread, it is a reset for the machine.
        stream.write_all(&frame(Kind::Data, b"unread")).unwrap();
        program.peek(&mut [0; 1]).unwrap();
        drop(program);
        // Still on its way when the program is gone.
        for _ in 0..n {
            stream.write_all(&frame(Kind::Data, &[b'x'; 999])).unwrap();
        }
        stream.write_all(&frame(Kind::Bye, b"")).unwrap();
        ends(&mut stream);
        stream.write_all(&words(&way(&port, n)).unwrap()).unwrap();
    }
    assert_eq!(machine.it.tart().lines(), 1);
}

/// iogridd was killed. Tart tells the machine nothing of that, so its silence has to do.
#[test]
fn a_machine_whose_iogridd_is_gone_ends_by_itself_and_closes_nothing_before() {
    let machine = Machine::with(STAYS);
    let mut run = machine.start(&["/bin/program"]);
    assert_eq!(said(&mut run), Say::Runs);
    let port = TcpListener::bind("127.0.0.1:0").unwrap();
    // One line is free, on one a way is open, and on one the program does not stop answering.
    let [mut free, open, long] = [1, 2, 3].map(|n| {
        let mut line = machine.ask(&way(&port, n));
        assert_eq!(said(&mut line), Say::Open);
        (line, port.accept().unwrap().0)
    });
    free.0.write_all(&frame(Kind::Bye, b"")).unwrap();
    ends(&mut free.0);
    let (its, mut program) = long;
    let answers = std::thread::spawn(move || while program.write_all(&[b'x'; 1 << 14]).is_ok() {});

    let began = Instant::now();
    drop((run, free, open, its));
    while began.elapsed() < LEASE * 3 / 4 {
        assert!(!machine.it.is_off());
        std::thread::sleep(LEASE / 50);
    }
    assert!(machine.is_off());
    assert!(began.elapsed() < LEASE * 2);
    answers.join().unwrap();
    assert_eq!(machine.it.tart().lines(), 4);
}

#[test]
fn a_program_that_reads_nothing_holds_no_line_when_its_visitor_has_left() {
    let machine = Machine::with(STAYS);
    let mut run = machine.start(&["/bin/program"]);
    assert_eq!(said(&mut run), Say::Runs);
    let port = TcpListener::bind("127.0.0.1:0").unwrap();
    let mut stream = machine.ask(&way(&port, 7));
    let (_program, _) = port.accept().unwrap();
    assert_eq!(said(&mut stream), Say::Open);
    let sends = std::thread::spawn(move || {
        for _ in 0..1000 {
            let much = frame(Kind::Data, &[b'x'; 16 << 10]);
            stream.write_all(&much).unwrap();
        }
        stream.write_all(&frame(Kind::Bye, b"")).unwrap();
        ends(&mut stream);
        stream
    });
    std::thread::sleep(Duration::from_millis(500));
    assert!(!sends.is_finished(), "it was not blocked");
    // Another one, and one that nobody knows.
    for tell in [Tell::Leave(8), Tell::Leave(7)] {
        assert!(!sends.is_finished());
        run.write_all(&words(&tell).unwrap()).unwrap();
    }
    let mut stream = sends.join().unwrap();
    stream.write_all(&words(&way(&port, 8)).unwrap()).unwrap();
    assert_eq!(said(&mut stream), Say::Open);
    assert!(!machine.it.is_off());
}

/// Nobody but iogridd speaks there. To close a line would end Tart in the middle, and to keep it would hold it for
/// ever.
#[test]
fn nonsense_switches_the_machine_off() {
    for nonsense in [&b"GET / HTTP/1.1\r\n\r\n"[..], b"w\0\0\0\x02{}"] {
        let machine = Machine::with(STAYS);
        let mut run = machine.start(&["/bin/program"]);
        assert_eq!(said(&mut run), Say::Runs);
        let path = machine.folder.path().join("control.sock");
        let mut stream = UnixStream::connect(&path).unwrap();
        assert_eq!(said(&mut stream), Say::Hello);
        stream.write_all(nonsense).unwrap();
        assert_eq!(stream.read(&mut [0; 64]).unwrap(), 0);
        assert!(machine.is_off());
    }
}

/// The stand-in is no better than what it stands for, or nobody would see here what a real Mac does.
#[test]
fn tart_ends_when_a_machine_closes_a_line_and_tells_no_machine_that_somebody_has_left() {
    let folder = tempfile::tempdir().unwrap();
    let path = folder.path().join("control.sock");
    let (comes, accepts) = std::sync::mpsc::channel();
    let tart = Tart::listen(UnixListener::bind(&path).unwrap(), move || {
        let (ours, its) = UnixStream::pair()?;
        comes.send(its).map_err(std::io::Error::other)?;
        Ok(ours)
    })
    .unwrap();
    let line = || {
        let ours = UnixStream::connect(&path).unwrap();
        (ours, accepts.recv().unwrap())
    };
    let (mut ours, mut its) = line();
    ours.write_all(b"last").unwrap();
    drop(ours);
    let mut heard = [0; 4];
    its.read_exact(&mut heard).unwrap();
    its.set_read_timeout(Some(Duration::from_millis(300)))
        .unwrap();
    let nothing = its.read(&mut heard).unwrap_err();
    assert_eq!(nothing.kind(), std::io::ErrorKind::WouldBlock);
    assert_eq!((tart.lines(), tart.has_crashed()), (1, false));

    // Even before the first byte.
    let (mut other, _its) = line();
    let (_, closes) = line();
    drop(closes);
    assert_eq!(other.read(&mut heard).unwrap(), 0);
    assert!(tart.has_crashed());
    assert!(UnixStream::connect(&path).is_err());
}
