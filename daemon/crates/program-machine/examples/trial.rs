//! Tries the real machine in an emulator, against docs/contracts/programs-v1.md, section 8, points 1 to 5.
//! `tests/emulator.sh` starts it. Each line that is tried begins with GOOD or BAD.
//!
//! What it does not show is what only a Mac has: Apple's own start of the machine, `tart run`, and Softnet.

#[cfg(target_os = "linux")]
fn main() -> std::process::ExitCode {
    trial::main()
}

#[cfg(not(target_os = "linux"))]
fn main() {}

#[cfg(target_os = "linux")]
mod trial {
    use std::fs::{self, File};
    use std::io::{self, Read, Write};
    use std::os::unix::fs::MetadataExt;
    use std::os::unix::net::{UnixListener, UnixStream};
    use std::path::{Path, PathBuf};
    use std::process::{Child, Command, ExitCode, Stdio};
    use std::sync::atomic::{AtomicU64, AtomicUsize, Ordering::SeqCst};
    use std::sync::{Arc, Barrier, Mutex, PoisonError};
    use std::thread::{self, sleep};
    use std::time::{Duration, Instant};

    use iogrid_program_machine::stand_in::Tart;
    use iogrid_program_machine::{
        frame, read_head, words, Ask, Kind, No, Say, Start, Tell, BEAT, HEAD, LEASE, LONGEST, PORT,
    };

    static GOOD: AtomicUsize = AtomicUsize::new(0);
    static BAD: AtomicUsize = AtomicUsize::new(0);

    fn tried(what: &str, good: bool, saw: &dyn std::fmt::Debug) {
        if good {
            GOOD.fetch_add(1, SeqCst);
            println!("GOOD  {what}");
        } else {
            BAD.fetch_add(1, SeqCst);
            println!("BAD   {what}: {saw:?}");
        }
    }

    /// What the program of a customer writes, and what must be on no disk in the clear.
    const SECRET: &str = "a-word-that-only-the-customer-knows";
    const MIB: usize = 1 << 20;

    /// Where everything lies that the script has brought.
    struct Tools {
        machine: PathBuf,
        busybox: PathBuf,
        vsock: PathBuf,
        firmware: PathBuf,
        work: PathBuf,
    }

    /// One machine that runs.
    struct Machine {
        folder: PathBuf,
        processes: Vec<Child>,
        began: Instant,
        /// It ends when the machine closes a line, and tells it nothing when this side does.
        tart: Arc<Tart>,
        /// The lines on which a way is over.
        idle: Mutex<Vec<UnixStream>>,
        ways: AtomicU64,
    }

    impl Drop for Machine {
        fn drop(&mut self) {
            for process in &mut self.processes {
                let _ = process.kill();
                let _ = process.wait();
            }
        }
    }

    struct Size {
        memory_mib: u32,
        cpus: u32,
        disk_mib: u64,
        console: bool,
    }

    const SMALL: Size = Size {
        memory_mib: 512,
        cpus: 1,
        disk_mib: 512,
        console: true,
    };

    impl Machine {
        fn new(tools: &Tools, name: &str, size: &Size) -> io::Result<Self> {
            let folder = tools.work.join(name);
            fs::create_dir_all(&folder)?;
            let at = |name: &str| folder.join(name).display().to_string();
            File::create(at("data"))?.set_len(size.disk_mib << 20)?;
            let quiet = || File::create(at("words"));
            let mut vsock = Command::new(&tools.vsock);
            vsock.arg("--vm").arg(format!(
                "guest-cid=4,tx-buffer-size={},socket={},uds-path={}",
                std::env::var("BUFFER").unwrap_or("65536".into()),
                at("vhost.sock"),
                at("vsock")
            ));
            let vsock = vsock.stdout(quiet()?).stderr(quiet()?).spawn()?;
            while !Path::new(&at("vhost.sock")).exists() {
                sleep(Duration::from_millis(20));
            }
            // As the place on a Mac gives it: the order, and beside it what the machine needs itself.
            let memory = size.memory_mib + 192 + size.memory_mib / 16;
            let mut qemu = Command::new("qemu-system-aarch64");
            qemu.args(["-machine", "virt,memory-backend=mem", "-cpu", "cortex-a72"])
                .args(["-accel", "tcg,thread=multi", "-display", "none"])
                .args(["-monitor", "none", "-no-reboot"])
                .args(["-smp", &size.cpus.to_string(), "-m", &format!("{memory}M")])
                .arg("-object")
                .arg(format!(
                    "memory-backend-memfd,id=mem,size={memory}M,share=on"
                ))
                .arg("-bios")
                .arg(&tools.firmware);
            for (id, file, how) in [
                ("start", tools.machine.display().to_string(), "readonly=on"),
                (
                    "image",
                    tools.work.join("image").display().to_string(),
                    "readonly=on",
                ),
                ("data", at("data"), "discard=unmap"),
            ] {
                qemu.arg("-drive")
                    .arg(format!("if=none,id={id},format=raw,file={file},{how}"));
                let first = if id == "start" { ",bootindex=0" } else { "" };
                qemu.arg("-device")
                    .arg(format!("virtio-blk-pci,drive={id}{first}"));
            }
            // A card is there, as with Tart, and something behind it that would answer.
            qemu.args(["-netdev", "user,id=net"])
                .args(["-device", "virtio-net-pci,netdev=net,romfile="])
                .arg("-chardev")
                .arg(format!("socket,id=vsock,path={}", at("vhost.sock")))
                .args(["-device", "vhost-user-vsock-pci,chardev=vsock"])
                .arg("-serial")
                .arg(if size.console {
                    format!("file:{}", at("console"))
                } else {
                    "none".into()
                });
            let qemu = qemu
                .stdin(Stdio::null())
                .stdout(File::create(at("qemu"))?)
                .stderr(File::create(at("qemu.errors"))?)
                .spawn()?;
            let helper = folder.join("vsock");
            let socket = UnixListener::bind(folder.join("control.sock"))?;
            Ok(Self {
                folder,
                processes: vec![qemu, vsock],
                began: Instant::now(),
                tart: Tart::listen(socket, move || dial(&helper))?,
                idle: Mutex::default(),
                ways: AtomicU64::new(0),
            })
        }

        /// A line to the machine, as soon as it listens.
        fn ask(&mut self, ask: &Ask) -> io::Result<UnixStream> {
            let end = Instant::now() + Duration::from_secs(240);
            loop {
                if let Some(ended) = self.processes[0].try_wait()? {
                    let why = fs::read_to_string(self.folder.join("qemu.errors"))?;
                    return Err(io::Error::other(format!("QEMU: {ended}: {why}")));
                }
                match self.line() {
                    Ok(mut stream) => {
                        stream.write_all(&words(ask)?)?;
                        return Ok(stream);
                    }
                    Err(e) if Instant::now() > end => return Err(e),
                    Err(_) => sleep(Duration::from_millis(250)),
                }
            }
        }

        /// One that is free, or a new one.
        fn line(&self) -> io::Result<UnixStream> {
            let mut idle = self.idle.lock().unwrap_or_else(PoisonError::into_inner);
            if let Some(line) = idle.pop() {
                return Ok(line);
            }
            drop(idle);
            let mut line = UnixStream::connect(self.folder.join("control.sock"))?;
            line.set_read_timeout(Some(Duration::from_secs(120)))?;
            match said(&mut line)? {
                Say::Hello => Ok(line),
                other => Err(io::Error::other(format!("{other:?}"))),
            }
        }

        fn connect(&self, port: u16) -> Ask {
            let way = self.ways.fetch_add(1, SeqCst);
            Ask::Connect { port, way }
        }

        /// The visitor has left. When the machine has said its last word too, the line is free.
        fn is_over(&self, mut line: UnixStream) -> io::Result<()> {
            line.write_all(&frame(Kind::Bye, b""))?;
            while next(&mut line)?.0 != Kind::Bye {}
            let mut idle = self.idle.lock().unwrap_or_else(PoisonError::into_inner);
            idle.push(line);
            Ok(())
        }

        /// Starts this script of a shell, and says that it is wanted for as long as this runs.
        fn start(&mut self, script: &str, user: &str, size: &Size) -> io::Result<UnixStream> {
            let mut stream = self.order(&order(&["/bin/sh", "-c", script], user, size))?;
            match said(&mut stream)? {
                Say::Runs => Ok(stream),
                other => Err(io::Error::other(format!("{other:?}"))),
            }
        }

        fn order(&mut self, start: &Start) -> io::Result<UnixStream> {
            let stream = self.ask(&Ask::Start(Box::new(start.clone())))?;
            let mut beats = stream.try_clone()?;
            thread::spawn(move || {
                while words(&Tell::Here).is_ok_and(|w| beats.write_all(&w).is_ok()) {
                    sleep(BEAT);
                }
            });
            Ok(stream)
        }

        /// The answer to one request over HTTP/1.0.
        fn http(&mut self, request: &[u8]) -> io::Result<Vec<u8>> {
            let ask = self.connect(8080);
            let mut stream = self.ask(&ask)?;
            match said(&mut stream)? {
                Say::Open => {}
                other => return Err(io::Error::other(format!("{other:?}"))),
            }
            let mut to = stream.try_clone()?;
            let request = request.to_vec();
            let asks = thread::spawn(move || -> io::Result<()> {
                for part in request.chunks(LONGEST) {
                    to.write_all(&frame(Kind::Data, part))?;
                }
                Ok(())
            });
            let mut answer = Vec::new();
            loop {
                match next(&mut stream) {
                    Ok((Kind::Data, bytes)) => answer.extend(bytes),
                    Ok((Kind::End, _)) => break,
                    other => {
                        let came = answer.len();
                        return Err(io::Error::other(format!("{other:?} after {came} bytes")));
                    }
                }
            }
            let _ = asks.join();
            self.is_over(stream)?;
            let head = answer.windows(4).position(|w| w == b"\r\n\r\n");
            Ok(answer.split_off(head.map_or(0, |at| at + 4)))
        }

        fn is_off_within(&mut self, time: Duration) -> bool {
            let end = Instant::now() + time;
            while Instant::now() < end {
                if self.processes[0].try_wait().is_ok_and(|e| e.is_some()) {
                    return true;
                }
                sleep(Duration::from_millis(100));
            }
            false
        }

        /// Whether these bytes are on the disk of the run.
        fn has_on_its_disk(&self, word: &str) -> io::Result<bool> {
            has(&self.folder.join("data"), word)
        }
    }

    /// As Tart does it through macOS: one with nobody at the other end is none.
    fn dial(helper: &Path) -> io::Result<UnixStream> {
        let mut line = UnixStream::connect(helper)?;
        line.set_read_timeout(Some(Duration::from_secs(20)))?;
        line.write_all(format!("CONNECT {PORT}\n").as_bytes())?;
        // "OK 8080", the word of the helper.
        let mut byte = [0];
        while byte != *b"\n" {
            line.read_exact(&mut byte)?;
        }
        line.set_read_timeout(None)?;
        Ok(line)
    }

    fn has(file: &Path, word: &str) -> io::Result<bool> {
        let mut file = File::open(file)?;
        let (mut piece, mut kept) = (vec![0; 4 * MIB], Vec::<u8>::new());
        loop {
            let n = file.read(&mut piece)?;
            if n == 0 {
                return Ok(false);
            }
            kept.extend(&piece[..n]);
            if kept.windows(word.len()).any(|w| w == word.as_bytes()) {
                return Ok(true);
            }
            kept.drain(..kept.len().saturating_sub(word.len()));
        }
    }

    /// For the data of a program: one that its image does not have, one behind a link that leads far up, one it has.
    const FOLDERS: [&str; 3] = ["/var/lib/its/data", "/up/data", "/www"];

    fn order(args: &[&str], user: &str, size: &Size) -> Start {
        Start {
            layers: vec!["sha256:aa".into(), "sha256:bb".into()],
            args: args.iter().map(|a| a.to_string()).collect(),
            env: vec!["PATH=/bin".into(), format!("KEY={SECRET}")],
            cwd: "/work/deep".into(),
            folders: FOLDERS.map(String::from).into(),
            user: user.into(),
            stop_signal: "SIGTERM".into(),
            memory_mib: size.memory_mib,
        }
    }

    fn next(from: &mut UnixStream) -> io::Result<(Kind, Vec<u8>)> {
        let mut head = [0; HEAD];
        from.read_exact(&mut head)?;
        let (kind, length) = read_head(head, LONGEST)?;
        let mut bytes = vec![0; length];
        from.read_exact(&mut bytes)?;
        Ok((kind, bytes))
    }

    fn said(from: &mut UnixStream) -> io::Result<Say> {
        match next(from)? {
            (Kind::Words, bytes) => Ok(serde_json::from_slice(&bytes)?),
            (kind, _) => Err(io::Error::other(format!("{kind:?}"))),
        }
    }

    /// What the program writes until this line, or until its end.
    fn read_until(from: &mut UnixStream, line: &str) -> io::Result<(String, Option<Say>)> {
        let mut log = Vec::new();
        loop {
            match next(from)? {
                (Kind::Data, bytes) => log.extend(bytes),
                (Kind::Words, bytes) => {
                    let end = serde_json::from_slice(&bytes)?;
                    return Ok((String::from_utf8_lossy(&log).into(), Some(end)));
                }
                (kind, _) => return Err(io::Error::other(format!("{kind:?}"))),
            }
            let text = String::from_utf8_lossy(&log);
            if !line.is_empty() && text.lines().any(|l| l == line) {
                return Ok((text.into(), None));
            }
        }
    }

    /// Two layers: a small system, and what lies over it.
    fn image(tools: &Tools) -> io::Result<()> {
        let layer = |files: &[(&str, u32, &[u8])], links: &[(&str, &str)]| -> io::Result<Vec<u8>> {
            let gzip = flate2::write::GzEncoder::new(Vec::new(), flate2::Compression::fast());
            let mut layer = tar::Builder::new(gzip);
            for (name, mode, bytes) in files {
                let mut head = tar::Header::new_gnu();
                head.set_size(bytes.len() as u64);
                head.set_mode(*mode);
                layer.append_data(&mut head, name, *bytes)?;
            }
            for (link, to) in links {
                let mut head = tar::Header::new_gnu();
                head.set_entry_type(tar::EntryType::Symlink);
                head.set_size(0);
                layer.append_link(&mut head, link, to)?;
            }
            layer.into_inner()?.finish()
        };
        let busybox = fs::read(&tools.busybox)?;
        let people = b"root:x:0:0:root:/root:/bin/sh\nweb:x:101:102:web:/work:/bin/sh\n";
        let sum = b"#!/bin/sh\nprintf 'Content-Type: text/plain\\r\\n\\r\\n'\nsha256sum\n";
        let names: Vec<String> = "sh cat chroot dd df echo free grep head hostname httpd id ip kill ls mknod \
                                  mount nproc ps seq setsid sha256sum sleep sync tail touch tr uname unshare wc \
                                  wget"
            .split(' ')
            .filter(|n| !n.is_empty())
            .map(|n| format!("bin/{n}"))
            .collect();
        let names: Vec<_> = names.iter().map(|n| (n.as_str(), "/bin/busybox")).collect();
        let low = layer(
            &[
                ("bin/busybox", 0o755, &busybox),
                ("etc/passwd", 0o644, people),
                ("etc/group", 0o644, b"root:x:0:\nweb:x:102:\nlogs:x:7:web\n"),
                ("www/index.html", 0o644, b"below"),
                ("gone", 0o644, b"below"),
            ],
            &names,
        )?;
        let high = layer(
            &[
                ("www/index.html", 0o644, b"it runs"),
                ("www/cgi-bin/sum", 0o755, sum),
                (".wh.gone", 0o644, b""),
            ],
            &[("up", "../../../../../../../www")],
        )?;
        let mut archive = tar::Builder::new(File::create(tools.work.join("image"))?);
        for (name, bytes) in [("aa", low), ("bb", high)] {
            let mut head = tar::Header::new_gnu();
            head.set_size(bytes.len() as u64);
            archive.append_data(&mut head, format!("blobs/sha256/{name}"), bytes.as_slice())?;
        }
        let file = archive.into_inner()?;
        // A disk has whole blocks.
        file.set_len(file.metadata()?.len().next_multiple_of(4096))
    }

    /// What a shell writes about the files with which it began. Not within `$( )`: for that it has a pipe itself.
    const ITS_FILES: &str = "echo its files; ls -l /proc/$$/fd; echo no more files\n";

    /// Each of them leads into the machine, or can do more than write to the log: only these three, and no line to
    /// the Mac, no disk and no word of the machine.
    fn begins_with_its_own_files(who: &str, log: &str) {
        let lines = log.lines().map(str::trim);
        let lines = lines.skip_while(|l| *l != "its files").skip(1);
        let lines = lines.take_while(|l| *l != "no more files");
        let files: Vec<&str> = lines
            .filter_map(|l| {
                let (about, to) = l.split_once(" -> ")?;
                // Two pipes are two numbers.
                let to = to.split(":[").next()?;
                let number = about.split_whitespace().last()?;
                Some([number, to])
            })
            .flatten()
            .collect();
        tried(
            &format!("1: {who} begins with no file but its input and its log"),
            files == ["0", "/dev/null", "1", "pipe", "2", "pipe"],
            &files,
        );
    }

    /// What a program sees that looks around, and a customer who uses it.
    fn a_program_is_used(tools: &Tools) -> io::Result<()> {
        let size = Size {
            memory_mib: 640,
            cpus: 2,
            disk_mib: 1024,
            console: true,
        };
        let look = r#"
            echo "kernel $(uname -r) on $(uname -m), host $(hostname)"
            echo "id $(id)"
            echo "in $PWD, home $HOME, processors $(nproc)"
            grep -E '^(CapBnd|CapEff|NoNewPrivs)' /proc/self/status
            echo "cards $(ls /sys/class/net | tr '\n' ' ')"
            echo "drivers $(cat /proc/modules | wc -l) $(grep -c net /proc/modules)"
            echo "processes $(ls /proc | grep -c '^[0-9]')"
            echo "devices $(ls /dev | tr '\n' ' ')"
            echo "disk $(df -m / | tail -1)"
            echo "files $(ulimit -n) core $(ulimit -c)"
            [ -e /gone ] || echo "the upper layer counts"
            try() { echo "tried $1: $(eval "$2" 2>&1 && echo OPEN)" | tr '\n' ' '; echo; }
            try disk 'mknod /work/disk b 254 0'
            try mount 'mount -t tmpfs none /work'
            try users 'unshare -U true'
            try network 'unshare -n true'
            try core '(echo x >/proc/sys/kernel/core_pattern)'
            try sysrq '(echo c >/proc/sysrq-trigger)'
            try group '(echo max >/sys/fs/cgroup/memory.max)'
            try machine 'ls /proc/1/root/tools'
            wget -T 5 -q -O - http://10.0.2.2/ 2>&1 | head -1
            wget -T 5 -q -O - http://1.1.1.1/ 2>&1 | head -1
            dd if=/dev/urandom of=/www/big bs=1M count=64 2>/dev/null
            echo "big $(sha256sum </www/big)"
            for n in 1 2 3 4; do echo "$KEY" >>/work/secret; done
            sync
            # The kernel keeps a signal from the first process that this one does not expect, as in every container.
            trap 'echo it says goodbye; exit 3' TERM
            httpd -f -p 8080 -h /www &
            nc -ll -p 9090 -e sleep 1000 &
            echo looked
            wait
        "#;
        let mut machine = Machine::new(tools, "used", &size)?;
        let mut stream = machine.start(&[ITS_FILES, look].concat(), "", &size)?;
        println!(
            "      from the start to a program that runs: {:.1} s, emulated",
            machine.began.elapsed().as_secs_f32()
        );
        let (log, _) = read_until(&mut stream, "looked")?;
        begins_with_its_own_files("root", &log);
        let line = |name: &str| {
            let line = log.lines().find(|l| l.trim_start().starts_with(name));
            line.unwrap_or_default().trim().to_string()
        };
        let has = |what: &str, name: &str, want: &str| {
            let line = line(name);
            tried(what, line.contains(want), &line);
        };
        has("1: a kernel of its own", "kernel", "cloud-arm64 on aarch64");
        has("1: its own name", "kernel", "host program");
        has("1: root only of its image", "id", "uid=0(root) gid=0(root)");
        has(
            "1: only the rights of the place on Linux",
            "CapBnd",
            "00000000000405fb",
        );
        has("1: the same for what it does", "CapEff", "00000000000405fb");
        has("1: it gets no more rights", "NoNewPrivs", "1");
        let processes = line("processes");
        let number = processes.split(' ').nth(1).and_then(|n| n.parse().ok());
        tried(
            "1: it sees only its own processes",
            number.is_some_and(|n: u32| (1..8).contains(&n)),
            &processes,
        );
        let devices = line("devices");
        tried(
            "1: no disk among its devices",
            !devices.contains("vd") && !devices.contains("dm-") && devices.contains("null"),
            &devices,
        );
        // With the word of the kernel, so that a trial that went wrong itself does not count.
        for (name, no) in [
            ("disk", "Operation not permitted"),
            ("mount", "permi"),
            ("users", "No space left on device"),
            ("network", "Operation not permitted"),
            ("core", "Read-only file system"),
            ("sysrq", "Read-only file system"),
            ("group", "Read-only file system"),
            ("machine", "No such file or directory"),
        ] {
            let line = line(&format!("tried {name}:"));
            let good = line.contains(no) && !line.contains("OPEN");
            tried(&format!("1: it does not get at this: {name}"), good, &line);
        }
        has("2: only its own loopback", "cards", "cards lo");
        let cards = line("cards");
        tried("2: and no other card", cards == "cards lo", &cards);
        let drivers = line("drivers");
        tried(
            "2: the machine has no driver for a card",
            drivers.ends_with(" 0"),
            &drivers,
        );
        let away = log.matches("Network is unreachable").count();
        tried("2: no way to the outside", away == 2, &log);
        has("3: the processors of the order", "in ", "processors 2");
        has("3: open files, no core dump", "files", "files 65536 core 0");
        println!("      {}", line("disk"));
        has(
            "the folder in which it begins",
            "in ",
            "in /work/deep, home /root",
        );
        has("the layers lie one over the other", "the upper", "counts");

        let mut page = Vec::new();
        for _ in 0..200 {
            // It listens a moment after its last line.
            match machine.http(b"GET /index.html HTTP/1.0\r\n\r\n") {
                Ok(answer) => {
                    page = answer;
                    break;
                }
                Err(_) => sleep(Duration::from_millis(100)),
            }
        }
        tried("a request gets its answer", page == b"it runs", &page);
        let began = Instant::now();
        let big = machine.http(b"GET /big HTTP/1.0\r\n\r\n")?;
        let sum = sum(&big)?;
        tried(
            "64 MB come out as they were",
            big.len() == 64 * MIB && line("big").contains(&sum),
            &(big.len(), &sum),
        );
        println!(
            "      64 MB in {:.1} s, emulated",
            began.elapsed().as_secs_f32()
        );
        let mut post = format!(
            "POST /cgi-bin/sum HTTP/1.0\r\nContent-Length: {}\r\n\r\n",
            big.len()
        )
        .into_bytes();
        post.extend(&big);
        let answer = String::from_utf8_lossy(&machine.http(&post)?).into_owned();
        tried("64 MB go in as they were", answer.contains(&sum), &answer);
        many_leave_early(&mut machine, &mut stream)?;
        let ask = machine.connect(81);
        let mut nobody = machine.ask(&ask)?;
        let no = said(&mut nobody)?;
        tried(
            "a port at which nobody listens",
            matches!(no, Say::No(No::Start(_))),
            &no,
        );

        let began = Instant::now();
        stream.write_all(&words(&Tell::Stop(20_000))?)?;
        let (log, end) = read_until(&mut stream, "")?;
        let want = Say::Ended {
            code: 3,
            memory: false,
        };
        tried(
            "it ends by itself when it is asked to",
            began.elapsed() < Duration::from_secs(15)
                && end == Some(want)
                && log.contains("goodbye"),
            &(&log, &end),
        );
        tried(
            "until then it has closed no line",
            !machine.tart.has_crashed(),
            &(),
        );
        stream.write_all(&frame(Kind::Bye, b""))?;
        tried(
            "4: the machine goes off after it",
            machine.is_off_within(Duration::from_secs(30)),
            &(),
        );
        let clear = machine.has_on_its_disk(SECRET)?;
        // The 64 MB have come there.
        let wrote = fs::metadata(machine.folder.join("data"))?.blocks() / 2048;
        tried(
            "4: nothing readable is left on its disk",
            !clear && wrote >= 64,
            &(clear, wrote),
        );
        let clear = super::trial::has(&machine.folder.join("console"), SECRET)?;
        tried("no word of the customer at the console", !clear, &clear);
        Ok(())
    }

    /// Whoever leaves early leaves nothing behind. `run` is the line of the program.
    fn many_leave_early(machine: &mut Machine, run: &mut UnixStream) -> io::Result<()> {
        const AT_ONCE: usize = 20;
        let before = machine.tart.lines();
        let (all_there, began) = (Barrier::new(AT_ONCE), Instant::now());
        let many: Vec<_> = thread::scope(|scope| {
            let machine = &*machine;
            let one = || -> io::Result<()> {
                for n in 0..20 {
                    let mut line = machine.line()?;
                    line.write_all(&words(&machine.connect(8080))?)?;
                    match said(&mut line)? {
                        Say::Open => {}
                        other => return Err(io::Error::other(format!("{other:?}"))),
                    }
                    if n == 0 {
                        all_there.wait();
                    }
                    if n % 2 == 1 {
                        line.write_all(&frame(Kind::Data, b"GET /big HTTP/1.0\r\n\r\n"))?;
                    }
                    if n % 4 == 3 {
                        next(&mut line)?;
                    }
                    machine.is_over(line)?;
                }
                Ok(())
            };
            let all: Vec<_> = (0..AT_ONCE).map(|_| scope.spawn(one)).collect();
            all.into_iter().map(|t| t.join()).collect()
        });
        let lines = machine.tart.lines() - before;
        tried(
            "400 who leave early, 20 at once, leave nothing open",
            many.iter().all(|r| matches!(r, Ok(Ok(())))) && lines <= AT_ONCE,
            &(&many, lines),
        );
        println!("      in {:.1} s, emulated", began.elapsed().as_secs_f32());

        let ask = machine.connect(9090);
        let Ask::Connect { way, .. } = ask else {
            return Err(io::ErrorKind::InvalidData.into());
        };
        let mut line = machine.ask(&ask)?;
        let open = said(&mut line)?;
        let mut sends = line.try_clone()?;
        let blocked = thread::spawn(move || -> io::Result<()> {
            for _ in 0..64 {
                sends.write_all(&frame(Kind::Data, &[b'x'; LONGEST]))?;
            }
            Ok(())
        });
        sleep(Duration::from_secs(3));
        let was_blocked = !blocked.is_finished();
        run.write_all(&words(&Tell::Leave(way))?)?;
        let sent = blocked.join();
        let over = machine.is_over(line);
        tried(
            "a program that reads nothing holds no line when its visitor has left",
            open == Say::Open && was_blocked && matches!(sent, Ok(Ok(()))) && over.is_ok(),
            &(&open, was_blocked, &sent, &over),
        );
        let page = machine.http(b"GET /index.html HTTP/1.0\r\n\r\n")?;
        tried(
            "and the next visitor has his answer",
            page == b"it runs" && !machine.tart.has_crashed(),
            &(&page, machine.tart.has_crashed()),
        );
        Ok(())
    }

    fn sum(bytes: &[u8]) -> io::Result<String> {
        let mut sum = Command::new("sha256sum")
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .spawn()?;
        if let Some(mut to) = sum.stdin.take() {
            to.write_all(bytes)?;
        }
        let said = sum.wait_with_output()?.stdout;
        Ok(String::from_utf8_lossy(&said).chars().take(64).collect())
    }

    fn a_program_eats_its_memory(tools: &Tools) -> io::Result<()> {
        let mut machine = Machine::new(tools, "memory", &SMALL)?;
        let script = "dd if=/dev/zero of=/dev/null bs=480M count=1 && echo it had 480
            dd if=/dev/zero of=/dev/null bs=900M count=1; echo survived";
        let mut stream = machine.start(script, "", &SMALL)?;
        let began = Instant::now();
        let (log, end) = read_until(&mut stream, "")?;
        let want = Say::Ended {
            code: 137,
            memory: true,
        };
        tried(
            "3: it has the memory that was ordered",
            log.contains("it had 480"),
            &log,
        );
        tried(
            "5: more memory than ordered ends it, and that is said",
            end == Some(want) && !log.contains("survived"),
            &(&log, &end),
        );
        println!("      after {:.1} s", began.elapsed().as_secs_f32());
        let ask = machine.connect(1);
        let answer = machine.ask(&ask).and_then(|mut line| said(&mut line));
        tried(
            "5: the machine still answers",
            matches!(answer, Ok(Say::No(_))),
            &answer,
        );
        Ok(())
    }

    /// Also the one that has its processes: it forks until nothing goes any more.
    fn a_program_does_all_that_harms(tools: &Tools) -> io::Result<()> {
        let size = Size {
            memory_mib: 1024,
            cpus: 2,
            disk_mib: 512,
            console: true,
        };
        let mut machine = Machine::new(tools, "harm", &size)?;
        let script = r#"
            trap '' TERM
            dd if=/dev/zero of=/work/full bs=1M 2>&1 | grep -i space
            echo "wrote $(($(wc -c </work/full) / 1048576))"
            : >/work/full
            sh -c 'while :; do sleep 1000 & done' 2>&1 | head -1
            echo "processes $(cat /sys/fs/cgroup/pids.current) of $(cat /sys/fs/cgroup/pids.max)"
            cat /sys/fs/cgroup/pids.events
            echo still here
            while :; do sleep 1; done
        "#;
        let mut stream = machine.start(script, "", &size)?;
        let (log, _) = read_until(&mut stream, "still here")?;
        let number = |name: &str| {
            let line = log.lines().find_map(|l| l.strip_prefix(name));
            line.and_then(|l| l.split(' ').next()?.parse::<u64>().ok())
        };
        tried(
            "3: its disk ends where it was ordered",
            log.contains("No space left")
                && number("wrote ").is_some_and(|n| n > 400 && n < size.disk_mib),
            &log,
        );
        println!(
            "      it wrote {:?} of {} MiB",
            number("wrote "),
            size.disk_mib
        );
        tried(
            "3: no more than 4096 processes",
            number("processes ").is_some_and(|n| n > 4000 && n <= 4096),
            &log,
        );
        let began = Instant::now();
        stream.write_all(&words(&Tell::Stop(3000))?)?;
        let (_, end) = read_until(&mut stream, "")?;
        let want = Say::Ended {
            code: 137,
            memory: false,
        };
        tried(
            "5: one that ignores the end is ended",
            end == Some(want) && began.elapsed() < Duration::from_secs(20),
            &(&end, began.elapsed()),
        );
        Ok(())
    }

    /// The user of the image, a machine without any console, and what happens when iogridd is no more.
    fn nobody_wants_it_any_more(tools: &Tools) -> io::Result<()> {
        let size = Size {
            console: false,
            ..SMALL
        };
        let mut machine = Machine::new(tools, "lease", &size)?;
        let script = r#"
            echo "id $(id)"
            echo "home $HOME"
            ls -ldn /var/lib/its /var/lib/its/data /www/data /www
            echo x >/dev/null && echo "null is for everybody"
            touch /etc/x 2>/dev/null && echo "OPEN etc"
            echo "its output is a file of its own" >>/dev/stdout
            echo "its errors are too" >>/dev/stderr
            grep CapEff /proc/self/status
            echo ready
            while :; do sleep 1; done
        "#;
        let script = [ITS_FILES, script].concat();
        let ask = Ask::Start(Box::new(order(&["sh", "-c", &script], "web", &size)));
        let mut stream = machine.ask(&ask)?;
        tried(
            "it starts without a console",
            said(&mut stream)? == Say::Runs,
            &(),
        );
        let runs = Instant::now();
        let (log, _) = read_until(&mut stream, "ready")?;
        let all = [
            "id uid=101(web) gid=102(web) groups=7(logs)",
            "home /work",
            "null is for everybody",
            "0000000000000000",
        ];
        tried(
            "1: it is the user of its image, without any right",
            all.iter().all(|w| log.contains(w)) && !log.contains("OPEN"),
            &log,
        );
        begins_with_its_own_files("a user of its image", &log);
        let folders = ["/var/lib/its", "/var/lib/its/data", "/www/data", "/www"];
        let is_there = |folder: &&str| {
            // Its rights, a number, and who has it.
            let lines = log
                .lines()
                .map(|l| l.split_whitespace().collect::<Vec<_>>());
            let mut its = lines.filter(|w| w.len() > 4 && w.last() == Some(folder));
            its.any(|w| w[0] == "drwxr-xr-x" && w[2..4] == ["0", "0"])
        };
        tried(
            "the folders for its data are there, and belong to root",
            folders.iter().all(is_there),
            &log,
        );
        // As the log files of many images, which are links to these.
        let opened = ["its output is a file of its own\n", "its errors are too\n"];
        tried(
            "it opens /dev/stdout and /dev/stderr, and is not root",
            opened.iter().all(|w| log.contains(w)),
            &log,
        );
        // The connection stays, but nobody says anything.
        let off = machine.is_off_within(LEASE * 2);
        let after = runs.elapsed();
        tried(
            "4: without iogridd the machine goes off by itself",
            off && after >= LEASE - Duration::from_secs(5),
            &after,
        );
        println!("      after {:.0} s", after.as_secs_f32());
        Ok(())
    }

    fn what_cannot_start_says_why(tools: &Tools) -> io::Result<()> {
        let of = |args: &[&str], user: &str| order(args, user, &SMALL);
        let mut lacks = of(&["sh"], "");
        lacks.layers.push("sha256:cc".into());
        let mut file = of(&["sh"], "");
        file.folders.push("/etc/passwd/data".into());
        type Is = fn(&No) -> bool;
        let start: Is = |no| matches!(no, No::Start(_));
        let here: Is = |no| matches!(no, No::Here(_));
        thread::scope(|scope| {
            for (name, order, is) in [
                ("command", of(&["/not/there"], ""), start),
                ("rights", of(&["/etc/passwd"], ""), start),
                ("person", of(&["sh"], "ghost"), start),
                ("part", lacks, here),
                ("folder", file, start),
            ] {
                scope.spawn(move || {
                    let no = Machine::new(tools, name, &SMALL).and_then(|mut machine| {
                        let mut stream = machine.order(&order)?;
                        said(&mut stream)
                    });
                    let good = matches!(&no, Ok(Say::No(no)) if is(no));
                    tried(&format!("it says what it lacks: {name}"), good, &no);
                    println!("      {no:?}");
                });
            }
        });
        Ok(())
    }

    pub fn main() -> ExitCode {
        let words: Vec<PathBuf> = std::env::args_os().skip(1).map(PathBuf::from).collect();
        let [machine, busybox, vsock, firmware, work, only @ ..] = words.as_slice() else {
            eprintln!("Start it with tests/emulator.sh.");
            return ExitCode::from(2);
        };
        let tools = Tools {
            machine: machine.clone(),
            busybox: busybox.clone(),
            vsock: vsock.clone(),
            firmware: firmware.clone(),
            work: work.clone(),
        };
        if let Err(e) = image(&tools) {
            eprintln!("the image: {e}");
            return ExitCode::from(2);
        }
        type Try = fn(&Tools) -> io::Result<()>;
        let all: [(&str, Try); 5] = [
            ("a program is used", a_program_is_used),
            ("a program eats its memory", a_program_eats_its_memory),
            (
                "a program does all that harms",
                a_program_does_all_that_harms,
            ),
            ("nobody wants it any more", nobody_wants_it_any_more),
            ("what cannot start says why", what_cannot_start_says_why),
        ];
        thread::scope(|scope| {
            for (name, one) in all {
                if !only.is_empty() && !only.iter().any(|o| o.as_os_str() == name) {
                    continue;
                }
                let tools = &tools;
                scope.spawn(move || {
                    if let Err(e) = one(tools) {
                        tried(name, false, &e);
                    }
                });
            }
        });
        let (good, bad) = (GOOD.load(SeqCst), BAD.load(SeqCst));
        if bad == 0 {
            println!("EMULATOR: all {good} are GOOD");
            return ExitCode::SUCCESS;
        }
        println!("EMULATOR: BAD, {bad} of {}", good + bad);
        ExitCode::FAILURE
    }
}
