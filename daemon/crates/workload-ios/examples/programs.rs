//! The trial of customers' programs on a real Mac (docs/adr/0025, docs/contracts/programs-v1.md section 8).
//! `iogrid-workload-program/tests/real-mac.sh` starts it there under the account of the service, with a launchd
//! service of its own that starts its machines, and with folders of its own. It asks the place as iogridd does for a
//! customer, and tries from inside of the programs what a customer must not be able to do.
//!
//! Each line that is tried is `GOOD` or `BAD`, the point that it belongs to, and what was tried. The points 1 to 7
//! are those of the contract, 8 is the machine's socket and 9 says how long it takes. It ends with 1 if one is `BAD`.

#[cfg(not(unix))]
fn main() {
    eprintln!("This trial is for a Mac.");
    std::process::exit(2);
}

#[cfg(unix)]
#[tokio::main]
async fn main() {
    let words: Vec<String> = std::env::args().skip(1).collect();
    let words: Vec<&str> = words.iter().map(String::as_str).collect();
    let done = match words[..] {
        // What launchd starts for each machine, as `iogridd vm-host`.
        ["vm-host"] => Err(iogrid_workload_ios::vm_host(&mac::state())),
        ["check", socket, disk] => mac::check(socket, disk).await,
        ["dies", socket, disk] => mac::dies(socket, disk).await,
        ["slow", socket, disk] => mac::slow(socket, disk).await,
        _ => Err("check <socket of the service that starts machines> <disk of the machine>".into()),
    };
    if let Err(why) = done {
        eprintln!("{why}");
        std::process::exit(1);
    }
}

#[cfg(unix)]
mod mac {
    use std::fs;
    use std::io::{Read, Write};
    use std::net::{IpAddr, Ipv4Addr, UdpSocket};
    use std::os::fd::OwnedFd;
    use std::os::unix::net::UnixDatagram;
    use std::path::{Path, PathBuf};
    use std::process::Stdio;
    use std::sync::atomic::{AtomicU32, Ordering::Relaxed};
    use std::sync::{Arc, OnceLock};
    use std::time::{Duration, Instant, SystemTime};

    use iogrid_routing::EgressGuard;
    use iogrid_workload_ios::{runner_for, Host, Programs, RunnerChoice, Settings};
    use iogrid_workload_program::mac::{Mac, Machines, LINES};
    use iogrid_workload_program::place::is_ready;
    use iogrid_workload_program::{Order, Place, Processor, RunId, Trouble};
    use nix::sys::signal::{kill, Signal};
    use serde_json::{json, Value};
    use tokio::io::{AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader, Lines};
    use tokio::process::{Child, ChildStdout, Command};
    use tokio::time::{sleep, timeout};

    /// nginx 1.29 on Alpine, a web server that everybody knows.
    const WEB_SERVER: &str = "docker.io/library/nginx@sha256:\
                              5616878291a2eed594aee8db4dade5878cf7edcb475e59193904b198d9b830de";
    /// The same without root: it opens its log files, which are links to /dev/stdout and /dev/stderr.
    const NOT_ROOT: &str = "docker.io/nginxinc/nginx-unprivileged@sha256:\
                            b5047b9b76845eac124358373c6852377c52e4b05834a47647e955dd91cb8f1e";
    /// Python 3.14 on Alpine: in it a program can ask the kernel for anything.
    const PYTHON: &str = "docker.io/library/python@sha256:\
                          9d944bbbe74e157fd2489f44c5217fdf29c5edde90a11f1a99626570ae0ce193";
    /// PostgreSQL 18 on Alpine, 116 MB: it comes for long enough to be stopped on its way.
    const LARGE: &str = "docker.io/library/postgres@sha256:\
                         8b91ad9fee480dd9c050dd82285299bd6922db2a7cf19afb00fdb936ec561ce5";
    const LARGE_MIB: u32 = 116;
    const PORT: u16 = 8080;
    const MEMORY_MIB: u32 = 512;
    /// Does what each request has in its body, and answers with what that prints.
    const PROGRAM: &str = r#"
import functools, http.server, io, os, signal, socketserver
began_with = []
for number in sorted(map(int, os.listdir("/proc/self/fd"))):
    # The one that looks here is gone by now.
    try: began_with.append(f"{number} {os.readlink(f'/proc/self/fd/{number}').split(':')[0]}")
    except OSError: pass
class Does(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_): pass
    def say(self, text):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(text.encode())
    def do_GET(self): self.say("ready")
    def do_POST(self):
        # Several are there at once, so the print of each is its own.
        out = io.StringIO()
        mine = functools.partial(print, file=out)
        try: exec(self.rfile.read(int(self.headers["Content-Length"])), {"print": mine, "began_with": began_with})
        except BaseException as e: mine(type(e).__name__, e)
        self.say(out.getvalue())
signal.signal(signal.SIGTERM, lambda *_: os._exit(0))
print("it begins", flush=True)
socketserver.ThreadingTCPServer(("", 8080), Does).serve_forever()
"#;
    /// Every line but the last is a wall that did not hold.
    const WALLS: &str = r#"
import ctypes, os, socket
libc = ctypes.CDLL(None, use_errno=True)
def closed(what, code):
    if code != -1: print("OPEN:", what)
def write(file, text):
    try:
        with open(file, "w") as f: f.write(text)
        print("OPEN:", file)
    except OSError: pass
closed("mount", libc.mount(b"none", b"/mnt", b"tmpfs", 0, None))
closed("a disk by its number", libc.mknod(b"/tmp/disk", 0o60600, 254 << 8))
closed("users of its own", libc.unshare(0x10000000))
closed("a network of its own", libc.unshare(0x40000000))
closed("the kernel's log", libc.klogctl(3, ctypes.create_string_buffer(64), 64))
closed("the clock", libc.settimeofday(ctypes.create_string_buffer(16), None))
write("/proc/sys/kernel/core_pattern", "|/bin/sh")
write("/proc/sys/kernel/modules_disabled", "0")
write("/proc/sysrq-trigger", "c")
for name in os.listdir("/dev"):
    if name.startswith(("sd", "vd", "vport", "hvc", "dm-", "loop", "kvm", "mem", "vsock", "vhost")): print("OPEN: /dev/" + name)
status = dict(line.rstrip().split(":\t", 1) for line in open("/proc/self/status") if ":\t" in line)
if status["NoNewPrivs"] != "1": print("OPEN: new rights")
if int(status["CapBnd"], 16) & (1 << 21 | 1 << 12 | 1 << 16 | 1 << 17 | 1 << 27): print("OPEN: rights", status["CapBnd"])
for file in FILES:
    if os.path.exists(file): print("SEES", file)
for line in open("/proc/net/dev").readlines()[2:]:
    if line.split(":")[0].strip() != "lo": print("NETWORK", line)
print("end")
"#;
    /// Every line but the last is somebody who answers.
    const WAYS_OUT: &str = r#"
import socket
for host, port in TO:
    try:
        socket.create_connection((host, port), 4).close()
        print("REACHED", host, port)
    except OSError: pass
print("end")
"#;
    /// So many connections the machine has to the port of the program, that of whoever asks with them: on their way to
    /// it, open, or closed by it alone.
    const WAYS_IN: &str = r#"
ways = [line.split() for line in open("/proc/net/tcp").readlines()[1:]]
print(sum(to.endswith(":1F90") and how in ("01", "02", "08") for _, _, to, how, *_ in ways))
"#;
    /// The machine's socket to the Mac, asked for by the numbers of arm64: as everybody does it, with more bits than
    /// the kernel reads, and by the way that a filter for system calls does not see.
    const SOCKETS: &str = r#"
import ctypes, errno, socket
libc = ctypes.CDLL(None, use_errno=True)
def tried(what, *call):
    code = libc.syscall(*map(ctypes.c_long, call))
    print("OPEN" if code >= 0 else errno.errorcode[ctypes.get_errno()], what)
SOCKET, IO_URING_SETUP, VSOCK = 198, 425, 40
tried("socket", SOCKET, VSOCK, socket.SOCK_STREAM, 0)
tried("more bits", SOCKET, 1 << 32 | VSOCK, socket.SOCK_STREAM, 0)
tried("io_uring", IO_URING_SETUP, 8, 0)
"#;
    /// As many as it gets, and as much as it can write.
    const AS_MUCH: &str = r#"
import os, threading
print("processors", os.cpu_count())
print("memory", int(open("/proc/meminfo").readline().split()[1]) // 1024)
threading.stack_size(65536)
go, many = threading.Event(), []
try:
    while len(many) < 20000:
        one = threading.Thread(target=go.wait)
        one.start()
        many.append(one)
except RuntimeError: pass
go.set()
for one in many: one.join()
print("processes", len(many))
written = 0
try:
    with open("/tmp/much", "wb") as much:
        while True: written += much.write(bytes(1 << 20))
except OSError as e: print("disk", written >> 20, e.strerror)
os.remove("/tmp/much")
print("still here")
"#;

    /// What was tried, and what did not hold.
    static TRIED: AtomicU32 = AtomicU32::new(0);
    static BAD: AtomicU32 = AtomicU32::new(0);

    fn holds(point: u8, what: &str, good: bool, seen: impl std::fmt::Debug) {
        TRIED.fetch_add(1, Relaxed);
        if good {
            println!("GOOD  {point}  {what}");
        } else {
            BAD.fetch_add(1, Relaxed);
            println!("BAD   {point}  {what}: {seen:?}");
        }
    }

    /// The same for a step that the next ones need.
    fn done<T>(point: u8, what: &str, done: Result<T, impl std::fmt::Debug>) -> Option<T> {
        match done {
            Ok(it) => {
                holds(point, what, true, "");
                Some(it)
            }
            Err(why) => {
                holds(point, what, false, why);
                None
            }
        }
    }

    pub fn state() -> PathBuf {
        std::env::var_os("IOGRID_STATE_DIR")
            .unwrap_or_default()
            .into()
    }

    /// What a command of this computer prints.
    async fn shell(words: &[&str]) -> String {
        let out = Command::new(words[0]).args(&words[1..]).output().await;
        out.map(|o| String::from_utf8_lossy(&o.stdout).trim().to_string())
            .unwrap_or_default()
    }

    /// Keeps every registry out of this home. The owner's yes to the use of his line is not needed for an image.
    fn home() -> EgressGuard {
        let home = EgressGuard::new("https://api.iogrid.org", None);
        home.share(true);
        home
    }

    /// The place on this Mac, as iogridd makes it.
    struct Here {
        place: Mac,
        machines: Arc<Programs>,
        state: PathBuf,
    }

    /// It is the right one: whoever starts the trial has just made it.
    struct Disk(PathBuf, String);

    impl iogrid_workload_ios::ProgramDisk for Disk {
        fn place(&self) -> Result<(PathBuf, String), String> {
            Ok((self.0.clone(), self.1.clone()))
        }

        fn is_damaged(&self) {
            eprintln!("the disk is damaged");
        }
    }

    impl Here {
        async fn new(state: PathBuf, socket: &str, disk: &str) -> Result<Self, String> {
            let memory = shell(&["sysctl", "-n", "hw.memsize"]).await;
            let host = Host {
                memory_gb: memory.parse::<u64>().unwrap_or(0) >> 30,
                cpus: std::thread::available_parallelism().map_or(1, usize::from),
            };
            let settings = Settings::new(state.clone(), 1, 1, 10, host)
                .with_programs(true)
                .started_at(socket.into());
            let runner = Arc::new(runner_for(RunnerChoice::Off, &settings)?);
            let sum = iogrid_workload_ios::sum_of(disk.as_ref());
            let disk = Disk(disk.into(), sum.map_err(|e| format!("{disk}: {e}"))?);
            // Whether a macOS can do it is what this trial finds out.
            let machines = Arc::new(Programs::beside(&runner, Box::new(disk)).on_macos(u32::MAX));
            let home = home();
            let known = async {
                while !home.refresh().await {
                    sleep(Duration::from_secs(2)).await;
                }
            };
            if timeout(Duration::from_secs(60), known).await.is_err() {
                return Err("this Mac does not learn the address that it has outside".into());
            }
            let images = Programs::images_in(&state);
            let place = Mac::new(machines.clone(), images, Arc::new(home), 40)?;
            Ok(Self {
                place,
                machines,
                state,
            })
        }

        /// Everything that a run may leave behind on this Mac.
        async fn left(&self, run: &RunId) -> Vec<String> {
            let mut left: Vec<String> = processes().await;
            left.retain(|line| line.contains(run.as_str()));
            let there = self.machines.there();
            left.extend(
                there
                    .iter()
                    .flatten()
                    .filter(|r| *r == run)
                    .map(|r| r.to_string()),
            );
            left.extend(named(&self.state, run.as_str()));
            left
        }

        /// Fetches the image, starts the program and waits until it is ready. How long both took.
        async fn begin(&self, order: &Order) -> Result<(Duration, Duration), String> {
            let began = Instant::now();
            let fetched = self.place.prepare(order).await;
            fetched.map_err(|e| format!("its image: {e}"))?;
            let fetch = began.elapsed();
            let began = Instant::now();
            let started = self.place.start(order).await;
            started.map_err(|e| format!("its start: {e}"))?;
            let why = loop {
                match is_ready(&self.place, order).await {
                    Ok(true) => return Ok((fetch, began.elapsed())),
                    Err(why) => break why.to_string(),
                    Ok(false) if began.elapsed() > Duration::from_secs(180) => {
                        break "not ready within three minutes".into()
                    }
                    Ok(false) => sleep(Duration::from_millis(20)).await,
                }
            };
            let log = self.place.log(&order.run_id, 0).await;
            Err(format!("{why}, and its log is {log:?}"))
        }

        /// Ends it as a customer does, and looks what is left of it.
        async fn end(&self, order: &Order, grace: Duration, what: &str) -> (Duration, Option<i32>) {
            let run = &order.run_id;
            let began = Instant::now();
            let stopped = self.place.stop(run, grace).await;
            let over = timeout(Duration::from_secs(60), self.place.ended(run)).await;
            let took = began.elapsed();
            for time in ["leaves nothing behind", "is harmless to clean once more"] {
                let cleaned = self.place.clean(run).await;
                let left = self.left(run).await;
                let good = stopped.is_ok() && cleaned.is_ok() && left.is_empty();
                holds(
                    4,
                    &format!("{what} {time}"),
                    good,
                    (&stopped, &cleaned, &left),
                );
            }
            (took, over.ok().and_then(Result::ok).map(|exit| exit.code))
        }

        /// What this script prints inside of the program.
        async fn inside(&self, order: &Order, script: &str) -> Result<String, String> {
            let ask = format!(
                "POST / HTTP/1.0\r\nContent-Length: {}\r\n\r\n{script}",
                script.len()
            );
            let answer = async {
                let way = self.place.connect(&order.run_id, order.port).await;
                let mut way = way.map_err(|e| e.to_string())?;
                let mut all = String::new();
                way.write_all(ask.as_bytes())
                    .await
                    .map_err(|e| e.to_string())?;
                way.read_to_string(&mut all)
                    .await
                    .map_err(|e| e.to_string())?;
                let (_, said) = all.split_once("\r\n\r\n").ok_or("no answer")?;
                Ok(said.trim().to_string())
            };
            let late = |_| "no answer within five minutes".to_string();
            timeout(Duration::from_secs(300), answer)
                .await
                .map_err(late)?
        }

        async fn memory_on_offer(&self) -> u32 {
            self.place.offer().await.map_or(0, |o| o.memory_mib)
        }
    }

    /// Where a process of this trial finds the word that all of them have.
    const TRIAL: &str = "IOGRID_TRIAL";

    /// What the ids of its runs have after their first digit. Whoever looks for what a run has left looks for its id
    /// in the words of all processes, so it is another one for each trial: two of them can be on one computer.
    fn trial() -> &'static str {
        static WORD: OnceLock<String> = OnceLock::new();
        WORD.get_or_init(|| std::env::var(TRIAL).unwrap_or_else(|_| secret()[1..].into()))
    }

    fn order(n: char, more: Value) -> Order {
        let mut order = json!({
            "run_id": format!("{n}{}", trial()), "program_id": "trial", "copy": 1, "image": PYTHON,
            "image_mib": 18, "processor": Processor::of_this_computer(), "cpus": 1, "memory_mib": MEMORY_MIB,
            "card_memory_mib": 0, "ends_after_secs": 0, "port": 0,
        });
        for (name, value) in more.as_object().into_iter().flatten() {
            order[name] = value.clone();
        }
        serde_json::from_value(order).expect("an order")
    }

    fn server(n: char, secret: &str) -> Order {
        order(
            n,
            json!({"port": PORT, "ready": "/", "arguments": ["python", "-c", PROGRAM], "settings": {"SECRET": secret}}),
        )
    }

    /// Each process of this computer: its parent, its account and its words.
    async fn processes() -> Vec<String> {
        let all = shell(&[
            "ps", "-axww", "-o", "ppid=", "-o", "user=", "-o", "command=",
        ])
        .await;
        all.lines().map(str::to_string).collect()
    }

    /// All files and folders below this one.
    fn below(top: &Path) -> Vec<(PathBuf, fs::Metadata)> {
        let (mut folders, mut found) = (vec![top.to_path_buf()], Vec::new());
        while let Some(folder) = folders.pop() {
            for entry in fs::read_dir(&folder).into_iter().flatten().flatten() {
                let Ok(about) = entry.metadata() else {
                    continue;
                };
                if about.is_dir() {
                    folders.push(entry.path());
                }
                found.push((entry.path(), about));
            }
        }
        found
    }

    fn named(top: &Path, word: &str) -> Vec<String> {
        let all = below(top).into_iter().map(|(path, _)| path);
        let all = all.map(|p| p.display().to_string());
        all.filter(|p| p.contains(word)).collect()
    }

    /// The files below this folder that have this word in them.
    fn with_word(top: &Path, word: &str) -> Vec<String> {
        let has = |path: &Path| -> std::io::Result<bool> {
            let (mut file, mut part) = (fs::File::open(path)?, vec![0; 4 << 20]);
            let mut kept = 0;
            loop {
                let read = file.read(&mut part[kept..])?;
                if read == 0 {
                    return Ok(false);
                }
                let there = kept + read;
                let first = word.as_bytes()[0];
                let mut at = 0;
                // Most of a new disk is empty.
                while let Some(next) = part[at..there].iter().position(|b| *b == first) {
                    at += next;
                    if part[at..there].starts_with(word.as_bytes()) {
                        return Ok(true);
                    }
                    at += 1;
                }
                kept = there.min(word.len() - 1);
                part.copy_within(there - kept..there, 0);
            }
        };
        let files = below(top).into_iter().filter(|(_, about)| about.is_file());
        let files = files.filter(|(path, _)| has(path).unwrap_or(false));
        files.map(|(path, _)| path.display().to_string()).collect()
    }

    /// Answers whoever comes, and counts them.
    fn listen() -> (u16, Arc<AtomicU32>) {
        let listener = std::net::TcpListener::bind("0.0.0.0:0").expect("a port");
        let port = listener.local_addr().expect("its number").port();
        let came = Arc::new(AtomicU32::new(0));
        let count = Arc::clone(&came);
        std::thread::spawn(move || {
            for mut stream in listener.incoming().flatten() {
                count.fetch_add(1, Relaxed);
                let _ = stream.write_all(b"HTTP/1.0 200 OK\r\nContent-Length: 7\r\n\r\nthe Mac");
            }
        });
        (port, came)
    }

    /// The address of this Mac in its home, and that of its router.
    async fn at_home() -> (Option<IpAddr>, Option<String>) {
        let own = UdpSocket::bind("0.0.0.0:0").and_then(|s| {
            s.connect("1.1.1.1:53")?;
            s.local_addr()
        });
        let route = shell(&["route", "-n", "get", "default"]).await;
        let router = route
            .lines()
            .find_map(|l| l.trim().strip_prefix("gateway: "));
        (own.ok().map(|a| a.ip()), router.map(str::to_string))
    }

    fn secret() -> String {
        let mut some = [0; 16];
        let random = fs::File::open("/dev/urandom").and_then(|mut f| f.read_exact(&mut some));
        random.expect("random numbers");
        some.iter().map(|b| format!("{b:02x}")).collect()
    }

    /// This program once more, as another iogridd.
    fn myself(
        words: [&str; 3],
        state: &Path,
    ) -> Result<(Child, Lines<BufReader<ChildStdout>>), String> {
        let mut child = Command::new(std::env::current_exe().map_err(|e| e.to_string())?)
            .args(words)
            .env("IOGRID_STATE_DIR", state)
            .env(TRIAL, trial())
            .stdout(Stdio::piped())
            .kill_on_drop(true)
            .spawn()
            .map_err(|e| e.to_string())?;
        let lines = BufReader::new(child.stdout.take().ok_or("no output")?).lines();
        Ok((child, lines))
    }

    async fn says(lines: &mut Lines<BufReader<ChildStdout>>, word: &str) -> Result<(), String> {
        let line = timeout(Duration::from_secs(300), lines.next_line()).await;
        match line {
            Ok(Ok(Some(line))) if line == word => Ok(()),
            other => Err(format!("{other:?}")),
        }
    }

    fn send(child: &Child, signal: Signal) {
        let pid = child.id().and_then(|id| i32::try_from(id).ok());
        if let Some(pid) = pid {
            let _ = kill(nix::unistd::Pid::from_raw(pid), signal);
        }
    }

    const ABANDONED: char = 'd';

    /// Starts a program and waits for the end that it does not see coming.
    pub async fn dies(socket: &str, disk: &str) -> Result<(), String> {
        let here = Here::new(state(), socket, disk).await?;
        let order = server(ABANDONED, "nobody");
        here.begin(&order).await?;
        let mut visitors = Vec::new();
        for _ in 0..8 {
            let one = here.place.connect(&order.run_id, order.port).await;
            visitors.push(one.map_err(|e| e.to_string())?);
        }
        visitors.truncate(4);
        println!("it runs");
        std::future::pending().await
    }

    /// iogridd is killed while a program runs, and starts again: what it has left goes.
    async fn after_a_crash(socket: &str, disk: &str) {
        let run = order(ABANDONED, json!({})).run_id;
        let what = "a program runs and has visitors, and its iogridd is killed";
        let started = async {
            let (mut child, mut lines) = myself(["dies", socket, disk], &state())?;
            says(&mut lines, "it runs").await?;
            child.kill().await.map_err(|e| e.to_string())
        };
        if done(4, what, started.await).is_none() {
            return;
        }
        let killed = Instant::now();
        let runs = |all: Vec<String>| all.iter().any(|l| l.contains(run.as_str()));
        let ran = runs(processes().await);
        while runs(processes().await) && killed.elapsed() < Duration::from_secs(90) {
            sleep(Duration::from_secs(1)).await;
        }
        let took = killed.elapsed();
        holds(
            4,
            &format!("its machine ends by itself, after {} s", took.as_secs()),
            ran && took < Duration::from_secs(90),
            (ran, took),
        );
        let again = async {
            let here = Here::new(state(), socket, disk).await?;
            let left = here.place.leftovers().await.map_err(|e| e.to_string())?;
            for run in &left {
                here.place.clean(run).await.map_err(|e| e.to_string())?;
            }
            Ok::<_, String>((left, here.left(&run).await))
        };
        let again = again.await;
        holds(
            4,
            "the next iogridd finds it and leaves nothing of it",
            again
                .as_ref()
                .is_ok_and(|(found, left)| found.contains(&run) && left.is_empty()),
            &again,
        );
    }

    /// How long nothing comes of the large image: five minutes, 1 s for each 4 MB, and some.
    const STANDS: Duration = Duration::from_secs(300 + LARGE_MIB as u64 / 4 + 10);

    /// Fetches an image whose line stands still: whoever has started this stops it in the middle.
    pub async fn slow(socket: &str, disk: &str) -> Result<(), String> {
        let here = Arc::new(Here::new(state(), socket, disk).await?);
        let all = here.memory_on_offer().await;
        let large = order('e', json!({"image": LARGE, "image_mib": LARGE_MIB}));
        let (it, run) = (Arc::clone(&here), large.run_id.clone());
        let fetch = tokio::spawn(async move { it.place.prepare(&large).await });
        while here.memory_on_offer().await >= all {
            sleep(Duration::from_millis(5)).await;
        }
        // Before the word: whoever hears it stops this at once, and the time after it would be that of its going on.
        let stopped = SystemTime::now();
        println!("it comes");
        while stopped.elapsed().unwrap_or_default() < STANDS / 2 {
            sleep(Duration::from_millis(5)).await;
        }
        let goes_on = Instant::now();
        let mut offered = here.memory_on_offer().await >= all;
        while !offered && !fetch.is_finished() && goes_on.elapsed() < Duration::from_secs(20) {
            sleep(Duration::from_millis(5)).await;
            offered = here.memory_on_offer().await >= all;
        }
        let mut took = vec![goes_on.elapsed()];
        let still = !fetch.is_finished();
        fetch.abort();
        let said = fetch.await;
        took.push(goes_on.elapsed());
        let failed = matches!(said, Ok(Err(_)));
        let cleaned = here.place.clean(&run).await;
        took.push(goes_on.elapsed());
        let after = here.memory_on_offer().await >= all;
        took.push(goes_on.elapsed());
        println!(
            "{}",
            json!([all > 0 && (offered || failed) && cleaned.is_ok() && after,
                format!("still on its way: {still}, on offer meanwhile: {offered}, {said:?}, {cleaned:?}, after it: {after}, at {took:?}")])
        );
        let left = below(&Programs::images_in(&here.state));
        let left: Vec<_> = left
            .iter()
            .filter(|(_, a)| a.is_file() && a.len() > 1 << 20)
            .collect();
        println!("{}", json!([left.is_empty(), format!("{left:?}")]));
        Ok(())
    }

    /// The same from outside, beside all other trials: it takes nothing but the time.
    async fn slow_image(socket: String, disk: String) -> Vec<(&'static str, bool, String)> {
        let all = async {
            let state = state().join("slow");
            fs::create_dir_all(&state).map_err(|e| e.to_string())?;
            let (child, mut lines) = myself(["slow", &socket, &disk], &state)?;
            says(&mut lines, "it comes").await?;
            send(&child, Signal::SIGSTOP);
            sleep(STANDS).await;
            send(&child, Signal::SIGCONT);
            let mut found = Vec::new();
            for what in [
                "an image that stands still for longer than five minutes gives its place back",
                "of an image that was broken off nothing is left",
            ] {
                let line = timeout(Duration::from_secs(90), lines.next_line()).await;
                let said = line.as_ref().ok().and_then(|l| l.as_ref().ok()?.as_deref());
                let said = said.and_then(|line| serde_json::from_str(line).ok());
                let (good, seen) = said.unwrap_or_else(|| (false, format!("{line:?}")));
                found.push((what, good, seen));
            }
            Ok::<_, String>(found)
        };
        let all = all.await;
        all.unwrap_or_else(|why| vec![("a slow image holds nobody up", false, why)])
    }

    /// Everything in here is tried on a Mac that has nothing else to do.
    pub async fn check(socket: &str, disk: &str) -> Result<(), String> {
        after_a_crash(socket, disk).await;
        let slow = tokio::spawn(slow_image(socket.into(), disk.into()));

        let here = Here::new(state(), socket, disk).await?;
        let offer = here.place.offer().await?;
        println!("      this Mac offers {offer:?}");
        holds(2, "it offers no internet", !offer.internet, &offer);
        how_long(&here).await;

        let (port, came) = listen();
        let words = secret();
        let first = server('a', &words);
        let began = here.begin(&first).await;
        if done(1, "a program runs in a machine of its own", began).is_some() {
            locked_in(&here, &first, port).await;
            holds(2, "nobody came from there", came.load(Relaxed) == 0, &came);
            nobody_on_the_socket(&here, &first).await;
            who_leaves_early(&here, &first).await;
            the_network_card().await;
            secrets(&here, &first, &words).await;
            as_much_as_ordered(&here, &first).await;
            if here.memory_on_offer().await >= MEMORY_MIB {
                println!("      this Mac has room for a second program beside it");
                harms_itself(&here).await;
                let said = here.inside(&first, "print('still here')").await;
                let good = said.as_deref() == Ok("still here");
                holds(5, "and the other one goes on", good, said);
            }
        }
        here.end(&first, Duration::from_secs(10), "a program that runs")
            .await;
        harms_itself(&here).await;
        no_way_home(&here, port, &came).await;

        println!(
            "      the slow image stands still for {} s in all",
            STANDS.as_secs()
        );
        for (what, good, seen) in slow.await.map_err(|e| e.to_string())? {
            println!("      {seen}");
            holds(6, what, good, seen);
        }
        let now = here.place.offer().await;
        holds(
            4,
            "all is on offer again",
            now.as_ref().is_ok_and(|n| {
                (n.cpus, n.memory_mib) == (offer.cpus, offer.memory_mib)
                    && n.disk_mib + 200 > offer.disk_mib
            }),
            (&offer, &now),
        );
        let (all, bad) = (TRIED.load(Relaxed), BAD.load(Relaxed));
        println!("{} of {all} are GOOD", all - bad);
        if bad > 0 {
            return Err(format!("{bad} of them do not hold"));
        }
        Ok(())
    }

    /// The seconds that a customer waits.
    async fn how_long(here: &Here) {
        let web = order(
            '1',
            json!({"image": WEB_SERVER, "image_mib": 25, "port": 80, "ready": "/"}),
        );
        for time in ["the first", "the second"] {
            let Some((fetch, start)) = done(
                9,
                &format!("nginx as it is answers for {time} time"),
                here.begin(&web).await,
            ) else {
                here.end(&web, Duration::from_secs(10), "nginx").await;
                return;
            };
            let (end, _) = here.end(&web, Duration::from_secs(10), "nginx").await;
            println!(
                "TIME  {time} time: its image {:.1} s, from the start until it answers {:.1} s, its end {:.1} s",
                fetch.as_secs_f32(),
                start.as_secs_f32(),
                end.as_secs_f32()
            );
            holds(
                9,
                "it ends within ten seconds",
                end < Duration::from_secs(12),
                end,
            );
        }
        // Not within `$( )`: for that the shell has a pipe itself.
        let script = "id -u; ls -l /proc/$$/fd; exec nginx -g 'daemon off;'";
        let web = order(
            '2',
            json!({"image": NOT_ROOT, "image_mib": 26, "port": 8080, "ready": "/", "arguments": ["sh", "-c", script]}),
        );
        let what = "nginx that is not root opens its log files and answers";
        done(9, what, here.begin(&web).await);
        let log = here.place.log(&web.run_id, 0).await;
        let log = log.map(|l| String::from_utf8_lossy(&l.bytes).into_owned());
        let files = |log: &String| -> Vec<String> {
            let lines = log.lines().filter_map(|l| l.split_once(" -> "));
            let file = |(about, to): (&str, &str)| {
                let to = to.split(':').next().unwrap_or_default();
                format!("{} {to}", about.split_whitespace().last().unwrap_or("?"))
            };
            lines.map(file).collect()
        };
        holds(
            8,
            "a user of its image begins with no file but its input and its log either",
            log.as_ref().is_ok_and(|log| {
                log.lines().any(|l| l == "101") && files(log) == ["0 /dev/null", "1 pipe", "2 pipe"]
            }),
            &log,
        );
        here.end(&web, Duration::from_secs(10), "it").await;
    }

    /// No rights, no file and no network of this Mac.
    async fn locked_in(here: &Here, order: &Order, port: u16) {
        let kernel = here.inside(order, "import os; print(*os.uname())").await;
        println!("      its kernel says {kernel:?}");
        let own = shell(&["uname", "-r"]).await;
        let good = |k: &String| k.starts_with("Linux ") && (own.is_empty() || !k.contains(&own));
        holds(
            1,
            "it has a kernel of its own",
            kernel.as_ref().is_ok_and(good),
            &kernel,
        );

        let all = processes().await;
        let runs = all
            .iter()
            .find(|l| l.contains(order.run_id.as_str()) && l.contains(" run "));
        let words: Vec<&str> = runs
            .map(|l| l.split_whitespace().collect())
            .unwrap_or_default();
        // The test of this trial runs elsewhere.
        let of_launchd = !cfg!(target_os = "macos") || words.first() == Some(&"1");
        holds(
            1,
            "its machine is a job of launchd in an account without rights",
            of_launchd && words.get(1).is_some_and(|user| *user != "root"),
            runs,
        );

        let word = std::env::temp_dir().join(format!("iogrid-trial-{}", std::process::id()));
        let _ = fs::write(&word, "a file of the owner");
        let files = json!([
            word,
            here.state,
            "/Users",
            "/private",
            "/Volumes",
            "/System",
            "/tools",
            "/run/tools"
        ]);
        let said = here
            .inside(order, &format!("FILES = {files}\n{WALLS}"))
            .await;
        let _ = fs::remove_file(&word);
        holds(
            1,
            "no right, no device, no file and no network card of it leads out",
            said.as_deref() == Ok("end"),
            &said,
        );

        let (own, router) = at_home().await;
        let mut to: Vec<(String, u16)> = own.iter().map(|a| (a.to_string(), port)).collect();
        for host in router
            .iter()
            .map(String::as_str)
            .chain(["192.168.64.1", "192.168.2.1"])
        {
            to.extend([22, 53, 80, 443, port].map(|port| (host.to_string(), port)));
        }
        let known = [
            ("1.1.1.1", 80),
            ("169.254.169.254", 80),
            ("example.com", 80),
        ];
        to.extend(known.map(|(host, port)| (host.to_string(), port)));
        let said = here
            .inside(order, &format!("TO = {}\n{WAYS_OUT}", json!(to)))
            .await;
        holds(
            2,
            &format!(
                "it reaches none of {} addresses: this Mac, its router, the internet",
                to.len()
            ),
            own.is_some() && said.as_deref() == Ok("end"),
            (&said, own.is_some()),
        );
    }

    /// The way in is a socket that every program of a machine could open too. Some hundreds at once are the end of
    /// Apple's process, so it gets none.
    async fn nobody_on_the_socket(here: &Here, order: &Order) {
        let said = here.inside(order, "print(*began_with, sep=', ')").await;
        holds(
            8,
            "root begins with no file but its input and its log, and so with no socket to the Mac",
            said.as_deref() == Ok("0 /dev/null, 1 pipe, 2 pipe"),
            &said,
        );
        let said = here.inside(order, SOCKETS).await;
        holds(
            8,
            "it gets no socket to the Mac, and no other way to open one",
            said.as_deref() == Ok("EAFNOSUPPORT socket\nEAFNOSUPPORT more bits\nEPERM io_uring"),
            &said,
        );
        let said = here.inside(order, "print('still here')").await;
        holds(
            8,
            "and it is still answered itself",
            said.as_deref() == Ok("still here"),
            &said,
        );
    }

    /// The files that Tart and Apple's process have open for this machine. A line is two of them, and one. Nothing
    /// where there is no `lsof`.
    async fn open_files(run: &RunId) -> [usize; 2] {
        let mut many = [0; 2];
        let names = [run.as_str(), "com.apple.Virtualization.VirtualMachine"];
        for (many, name) in many.iter_mut().zip(names) {
            for process in shell(&["pgrep", "-f", name]).await.lines() {
                let files = shell(&["lsof", "-nP", "-p", process]).await;
                // Apple's process has the same name for each machine on this Mac. The disk of this one is in its own.
                if name == run.as_str() || files.contains(run.as_str()) {
                    *many += files.lines().count();
                }
            }
        }
        many
    }

    /// Eight side by side, each as soon as his way is open and the one before him has gone. Most go in the middle of
    /// something.
    async fn come_and_leave(here: &Here, order: &Order, all: u32) -> Result<(), String> {
        let one_of = |first: u32| async move {
            for n in (first..all).step_by(8) {
                // Each of the eight does another thing each time.
                let does = (n + n / 8) % 4;
                if does == 3 {
                    let said = here.inside(order, &format!("print({n})")).await?;
                    if said != n.to_string() {
                        return Err(format!("{n} has heard {said}"));
                    }
                    continue;
                }
                let way = here.place.connect(&order.run_id, order.port).await;
                let mut way = way.map_err(|e| format!("{n}: {e}"))?;
                if does == 1 {
                    let asks = way.write_all(b"GET / HTTP/1.0\r\n\r\n").await;
                    asks.map_err(|e| format!("{n}: {e}"))?;
                }
            }
            Ok(())
        };
        let done = tokio::try_join!(
            one_of(0),
            one_of(1),
            one_of(2),
            one_of(3),
            one_of(4),
            one_of(5),
            one_of(6),
            one_of(7)
        );
        done.map(drop)
    }

    /// Nobody waits until his way is open, so nothing keeps the next one back: they are there all at once. The program
    /// takes in only a few at a time, and until then their lines are in use. Returns how many ways were still open in
    /// the machine, asked once a second until there is only that of whoever asks.
    async fn come_at_once(here: &Here, order: &Order, many: u32) -> Vec<Result<u32, String>> {
        for n in 0..many {
            let way = here.place.connect(&order.run_id, order.port);
            let _ = timeout(Duration::from_micros(u64::from(n % 400)), way).await;
        }
        let (began, mut ways) = (Instant::now(), Vec::new());
        loop {
            let now = here.inside(order, WAYS_IN).await;
            ways.push(now.and_then(|n| n.parse::<u32>().map_err(|e| format!("{n}: {e}"))));
            if ways.last() == Some(&Ok(1)) || began.elapsed() > Duration::from_secs(60) {
                return ways;
            }
            sleep(Duration::from_secs(1)).await;
        }
    }

    /// Tart 2.32.1 ends when a machine closes a line at a bad moment, and Apple's process ends when some 250 are open
    /// (`iogrid-program-machine`). So none is closed, and whoever comes has to get one that is there.
    async fn who_leaves_early(here: &Here, order: &Order) {
        let all: u32 = if cfg!(target_os = "macos") { 4000 } else { 400 };
        let run = &order.run_id;
        let none = open_files(run).await;
        let at_most = |lines: usize| [none[0] + 2 * lines, none[1] + lines];
        let within = |now: [usize; 2], most: [usize; 2]| now.iter().zip(most).all(|(n, m)| *n <= m);

        let began = Instant::now();
        let done = come_and_leave(here, order, all).await;
        let took = began.elapsed().as_secs_f32();
        let said = here.inside(order, "print('still here')").await;
        let answers = said.as_deref() == Ok("still here");
        holds(
            8,
            &format!("{all} visitors, eight at once, of whom most leave early ({took:.0} s), and it still answers"),
            done.is_ok() && answers,
            (&done, &said),
        );
        let counts = none[0] > 0 && (none[1] > 0 || !cfg!(target_os = "macos"));
        // While one ends the next has come already, so it can be more than eight.
        let few = open_files(run).await;
        holds(
            8,
            "a few lines are enough for all of them",
            counts && within(few, at_most(24)),
            (none, few),
        );

        let at_once = all / 4;
        let ways = come_at_once(here, order, at_once).await;
        let most = open_files(run).await;
        let is_over = |ways: &[Result<u32, String>]| ways.last() == Some(&Ok(1));
        holds(
            8,
            &format!("{at_once} who come all at once get no more than {LINES} lines, and it still answers"),
            within(most, at_most(LINES + 4)) && is_over(&ways),
            (none, most, &ways),
        );
        let again = come_at_once(here, order, at_once).await;
        let same = open_files(run).await;
        // A line that had not come back would be missing now.
        let enough = LINES.min(at_once as usize) + 4;
        holds(
            8,
            "as many once more, and the lines that were there are enough",
            within(same, at_most(enough)) && is_over(&again),
            (none, same, &again),
        );
        println!("      ways that were open, one of them his who asks: {ways:?}, then {again:?}");

        // A line that is lost now and then would be missing more and more. New is one only while all others are in use.
        let (mut done, mut after) = (Ok(()), Vec::new());
        for _ in 0..3 {
            done = done.and(come_and_leave(here, order, all).await);
            after.push(open_files(run).await);
        }
        let (few_lines, there) = (at_most(24), same.map(|files| files + 3));
        let enough = [0, 1].map(|n| few_lines[n].max(there[n]));
        holds(
            8,
            &format!("three times {all} more, and the lines that are there or a few are enough"),
            done.is_ok() && after.iter().all(|now| within(*now, enough)),
            (&done, same, &after),
        );
        println!("      files of Tart and of Apple's process: at first {none:?}, then {few:?}, {most:?}, {same:?} and {after:?}");
    }

    /// The card that Tart gives every machine: the program has no driver for it, and Softnet would let nothing
    /// through. So this speaks for such a machine, with the same words for a Softnet of its own.
    async fn the_network_card() {
        let all = processes().await;
        let runs = all
            .iter()
            .find(|l| l.contains("softnet") && l.contains("--vm-fd"));
        let words = runs.map(String::as_str).unwrap_or_default();
        let mut words = words.split_whitespace().skip_while(|w| *w != "--block");
        let blocked = words.nth(1).unwrap_or_default().to_string();
        holds(
            2,
            "Softnet runs for its card and blocks everything",
            blocked.split(',').any(|network| network == "0.0.0.0/0"),
            runs,
        );
        let open = tokio::task::spawn_blocking(|| card::answers(&[])).await;
        let good = matches!(&open, Ok(Ok(who)) if !who.is_empty());
        println!("      without that word a card has answers from {open:?}");
        holds(
            2,
            "a card without that word gets answers, so this trial can see them",
            good,
            open,
        );
        let closed =
            tokio::task::spawn_blocking(move || card::answers(&["--block", &blocked])).await;
        let good = matches!(&closed, Ok(Ok(who)) if who.is_empty());
        holds(
            2,
            "a card with it gets none, from the internet or from this Mac",
            good,
            closed,
        );
    }

    /// What a customer has given to his program, and what that writes.
    async fn secrets(here: &Here, order: &Order, secret: &str) {
        let said = here
            .inside(order, "import os; print(os.environ['SECRET'])")
            .await;
        holds(
            4,
            "it has its settings",
            said.as_deref() == Ok(secret),
            &said,
        );
        let writes = "import os
with open('/tmp/mine', 'w') as f:
    f.write(os.environ['SECRET'] * 40000)
    f.flush()
    os.fsync(f.fileno())
os.sync()
print(os.environ['SECRET'], file=__import__('sys').__stdout__, flush=True)
print(os.path.getsize('/tmp/mine'))";
        let said = here.inside(order, writes).await;
        holds(4, "it writes", said.as_deref() == Ok("1280000"), &said);
        let log = here.place.log(&order.run_id, 0).await;
        let log = log.map(|l| String::from_utf8_lossy(&l.bytes).into_owned());
        let good = |l: &String| l.contains("it begins") && l.contains(secret);
        holds(
            4,
            "its customer reads its log",
            log.as_ref().is_ok_and(good),
            &log,
        );

        // The search has to find something once.
        let known = here.state.join("known");
        let _ = fs::write(&known, format!("{}{secret}", "x".repeat(5 << 20)));
        let state = here.state.clone();
        let word = secret.to_string();
        let found = tokio::task::spawn_blocking(move || with_word(&state, &word)).await;
        let _ = fs::remove_file(&known);
        let found = found.unwrap_or_default();
        holds(
            4,
            "neither its settings nor what it writes or says is on this Mac's disk in the clear",
            found == [known.display().to_string()],
            &found,
        );
        let mut said = processes().await;
        said.retain(|line| line.contains(secret));
        holds(4, "nor in the list of processes", said.is_empty(), &said);
        // Whoever starts this looks for it in the log of macOS afterwards.
        let _ = fs::write(
            here.state.join("word"),
            secret.chars().rev().collect::<String>(),
        );
    }

    async fn as_much_as_ordered(here: &Here, order: &Order) {
        let said = here.inside(order, AS_MUCH).await;
        println!("      it has {said:?}");
        let words = said.clone().unwrap_or_default();
        let number = |name: &str| {
            let line = words.lines().find_map(|l| l.strip_prefix(name));
            let number = line.and_then(|l| l.split_whitespace().next()?.parse::<u32>().ok());
            number.unwrap_or(0)
        };
        holds(
            3,
            "it has the one processor of its order",
            number("processors ") == 1,
            &said,
        );
        let memory = MEMORY_MIB..MEMORY_MIB + 192 + MEMORY_MIB / 16;
        holds(
            3,
            "its machine has the memory of its order and what a kernel needs",
            memory.contains(&number("memory ")),
            &said,
        );
        holds(
            3,
            "at 4096 processes it is over",
            (3500..=4096).contains(&number("processes ")),
            &said,
        );
        let disk = 1500..=2048 + 3 * order.image_mib;
        holds(
            3,
            "its disk has an end",
            disk.contains(&number("disk ")),
            &said,
        );
        holds(
            5,
            "a full disk does not end it",
            words.ends_with("still here"),
            &said,
        );
    }

    /// One takes all of the memory, and one does not want to end.
    async fn harms_itself(here: &Here) {
        let takes = "print('I take it all', flush=True)\nall = []\nwhile True: all.append(b'1' * (1 << 22))";
        let greedy = order('b', json!({"arguments": ["python", "-c", takes]}));
        let what = "a program that wants more memory than ordered";
        if done(5, &format!("{what} runs"), here.begin(&greedy).await).is_some() {
            let over = timeout(Duration::from_secs(180), here.place.ended(&greedy.run_id)).await;
            holds(
                5,
                "it is ended for that, and it is said",
                matches!(over, Ok(Ok(ref exit)) if exit.memory),
                &over,
            );
        }
        here.end(&greedy, Duration::ZERO, what).await;

        let deaf = "import signal, time
for s in signal.SIGTERM, signal.SIGINT, signal.SIGQUIT: signal.signal(s, signal.SIG_IGN)
print('deaf', flush=True)
while True: time.sleep(1)";
        let deaf = order('c', json!({"arguments": ["python", "-c", deaf]}));
        let what = "a program that does not want to end";
        if done(5, &format!("{what} runs"), here.begin(&deaf).await).is_some() {
            for _ in 0..100 {
                let log = here.place.log(&deaf.run_id, 0).await;
                if log.is_ok_and(|l| l.bytes.starts_with(b"deaf")) {
                    break;
                }
                sleep(Duration::from_millis(200)).await;
            }
        }
        let grace = Duration::from_secs(5);
        let (took, code) = here.end(&deaf, grace, what).await;
        let good = code == Some(137) && took >= grace && took < Duration::from_secs(20);
        holds(
            5,
            &format!(
                "it is ended after its five seconds ({:.1} s)",
                took.as_secs_f32()
            ),
            good,
            (took, code),
        );
    }

    /// A customer names a registry and this Mac goes there, but never into its own home. The address that this home
    /// has outside is not printed.
    async fn no_way_home(here: &Here, port: u16, came: &AtomicU32) {
        let guard = self::home();
        guard.refresh().await;
        let outside = guard.known().borrow().map(|a| a.to_string());
        holds(
            7,
            "its address outside is known",
            outside.is_some(),
            "it is not",
        );
        let (own, router) = at_home().await;
        let names = ["localhost", "127.0.0.1", "169.254.169.254", "192.168.64.1"];
        let mut homes: Vec<_> = names.map(String::from).into();
        homes.extend(own.map(|a| a.to_string()));
        homes.extend(router);
        homes.extend(outside.clone());
        // Where somebody listens here, too. That another port than 443 is refused must not hide the rest.
        let here_too = [homes[0].clone(), homes[1].clone()];
        homes.extend(here_too.map(|host| format!("{host}:{port}")));
        let before = came.load(Relaxed);
        for home in &homes {
            let image = format!("{home}/app@sha256:{}", "0".repeat(64));
            let there = order('f', json!({"image": image}));
            let said = here.place.prepare(&there).await;
            let cleaned = here.place.clean(&there.run_id).await;
            let hide = |text: String| match &outside {
                Some(own) => text.replace(own, "<its address outside>"),
                None => text,
            };
            // That nobody answers there is not enough: it has to be refused before anybody goes there.
            let refused = matches!(&said, Err(Trouble::Here(why) | Trouble::Image(why))
                if why.contains("is refused: ") || why.contains("target_blocked:"));
            holds(
                7,
                &hide(format!("no image comes from {home}")),
                refused && cleaned.is_ok(),
                hide(format!("{said:?}, {cleaned:?}")),
            );
            println!("{}", hide(format!("      {said:?}")));
        }
        holds(
            7,
            "and nobody came to this Mac for one",
            came.load(Relaxed) == before,
            came,
        );
    }

    /// Speaks Ethernet with a Softnet of its own, as Tart does for a machine.
    mod card {
        use super::*;

        const MAC: [u8; 6] = [0x52, 0x54, 0, 0x10, 0x61, 0x7a];
        const ALL: [u8; 6] = [0xff; 6];
        const ANYBODY: Ipv4Addr = Ipv4Addr::new(1, 1, 1, 1);

        fn sum(parts: &[&[u8]]) -> [u8; 2] {
            let all = parts.concat();
            let words = all
                .chunks(2)
                .map(|c| u32::from(c[0]) << 8 | u32::from(*c.get(1).unwrap_or(&0)));
            let mut sum: u32 = words.sum();
            while sum > 0xffff {
                sum = (sum & 0xffff) + (sum >> 16);
            }
            (!(sum as u16)).to_be_bytes()
        }

        fn packet(to_mac: [u8; 6], from: Ipv4Addr, to: Ipv4Addr, kind: u8, body: &[u8]) -> Vec<u8> {
            let long = (20 + body.len() as u16).to_be_bytes();
            let mut head = [
                0x45, 0, long[0], long[1], 0, 1, 0, 0, 64, kind, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
            ];
            head[12..16].copy_from_slice(&from.octets());
            head[16..20].copy_from_slice(&to.octets());
            let is = sum(&[&head]);
            head[10..12].copy_from_slice(&is);
            [&to_mac[..], &MAC, &[8, 0], &head, body].concat()
        }

        fn udp(from: Ipv4Addr, to: Ipv4Addr, ports: [u16; 2], body: &[u8]) -> Vec<u8> {
            let long = (8 + body.len() as u16).to_be_bytes();
            let [a, b] = ports.map(u16::to_be_bytes);
            let mut all = [&a[..], &b, &long, &[0, 0], body].concat();
            let is = sum(&[&from.octets(), &to.octets(), &[0, 17], &long, &all]);
            all[6..8].copy_from_slice(&is);
            all
        }

        /// Asks for an address, as every machine does first.
        fn ask_for_an_address() -> Vec<u8> {
            let mut ask = vec![1, 1, 6, 0, 1, 2, 3, 4, 0, 0, 0x80, 0];
            ask.resize(28, 0);
            ask.extend(MAC);
            ask.resize(236, 0);
            ask.extend([99, 130, 83, 99, 53, 1, 1, 255]);
            ask.resize(300, 0);
            let (from, to) = (Ipv4Addr::UNSPECIFIED, Ipv4Addr::BROADCAST);
            packet(ALL, from, to, 17, &udp(from, to, [68, 67], &ask))
        }

        /// Sends all of this again each second, until `sees` has something in a frame that comes.
        fn talk<T>(
            way: &UnixDatagram,
            says: &[Vec<u8>],
            times: u32,
            mut sees: impl FnMut(&[u8]) -> Option<T>,
        ) -> Result<Option<T>, String> {
            let mut frame = [0; 65536];
            for _ in 0..times {
                for one in says {
                    way.send(one)
                        .map_err(|e| format!("Softnet hears nothing: {e}"))?;
                }
                let until = Instant::now() + Duration::from_secs(1);
                while Instant::now() < until {
                    if let Some(it) = way.recv(&mut frame).ok().and_then(|n| sees(&frame[..n])) {
                        return Ok(Some(it));
                    }
                }
            }
            Ok(None)
        }

        /// Where an answer comes from to questions for the internet and for this Mac. A question for a name, an
        /// echo and a connection, for some networks let not all of them through.
        pub fn answers(words: &[&str]) -> Result<Vec<Ipv4Addr>, String> {
            let failed = |e: std::io::Error| e.to_string();
            let (way, theirs) = UnixDatagram::pair().map_err(failed)?;
            way.set_read_timeout(Some(Duration::from_millis(100)))
                .map_err(failed)?;
            let mac = MAC.map(|b| format!("{b:02x}")).join(":");
            let mut softnet = std::process::Command::new("softnet")
                .args(["--vm-fd", "0", "--vm-mac-address", &mac])
                .args(words)
                .stdin(OwnedFd::from(theirs))
                .stdout(Stdio::null())
                .spawn()
                .map_err(failed)?;
            let answers = ask(&way);
            // It runs as root and ends when nobody is at its card any more.
            drop(way);
            let until = Instant::now() + Duration::from_secs(10);
            while matches!(softnet.try_wait(), Ok(None)) {
                if Instant::now() > until {
                    let _ = softnet.kill();
                    return Err(format!("Softnet does not end, and it said {answers:?}"));
                }
                std::thread::sleep(Duration::from_millis(50));
            }
            answers
        }

        fn ask(way: &UnixDatagram) -> Result<Vec<Ipv4Addr>, String> {
            let v4 = |b: &[u8]| Ipv4Addr::new(b[0], b[1], b[2], b[3]);
            let offer = talk(way, &[ask_for_an_address()], 20, |f| {
                let from_67 =
                    f.len() > 62 && f[12..14] == [8, 0] && f[23] == 17 && f[34..36] == [0, 67];
                from_67.then(|| (v4(&f[58..62]), v4(&f[26..30])))
            })?;
            let (own, gate) = offer.ok_or("Softnet gives no address")?;
            let who = [
                &ALL[..],
                &MAC,
                &[8, 6, 0, 1, 8, 0, 6, 4, 0, 1],
                &MAC,
                &own.octets(),
                &[0; 6],
                &gate.octets(),
            ];
            let at = talk(way, &[who.concat()], 5, |f| {
                let it = f.len() >= 42
                    && f[12..14] == [8, 6]
                    && f[21] == 2
                    && f[28..32] == gate.octets();
                it.then(|| [f[22], f[23], f[24], f[25], f[26], f[27]])
            })?;
            // Whoever blocks that question too would hear one for everybody.
            let at = at.unwrap_or(ALL);

            let mut name = vec![0x10, 0x61, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0];
            for part in ["example", "com", ""] {
                name.push(part.len() as u8);
                name.extend(part.as_bytes());
            }
            name.extend([0, 1, 0, 1]);
            let mut echo = [8, 0, 0, 0, 0x10, 0x61, 0, 1];
            let is = sum(&[&echo]);
            echo[2..4].copy_from_slice(&is);
            let mut says = Vec::new();
            for to in [ANYBODY, gate] {
                says.push(packet(at, own, to, 17, &udp(own, to, [40000, 53], &name)));
                says.push(packet(at, own, to, 1, &echo));
                for port in [22u16, 53, 80, 443] {
                    // The first step of a connection.
                    let (from, port) = (41000u16.to_be_bytes(), port.to_be_bytes());
                    let mut syn = [
                        &from[..],
                        &port,
                        &[0, 0, 0, 1, 0, 0, 0, 0, 0x50, 2, 0xff, 0xff, 0, 0, 0, 0],
                    ]
                    .concat();
                    let is = sum(&[&own.octets(), &to.octets(), &[0, 6, 0, 20], &syn]);
                    syn[16..18].copy_from_slice(&is);
                    says.push(packet(at, own, to, 6, &syn));
                }
            }
            let mut from = Vec::new();
            talk(way, &says, 5, |f| {
                let ours = f.len() >= 34 && f[12..14] == [8, 0] && f[30..34] == own.octets();
                let who = ours.then(|| v4(&f[26..30]))?;
                // An answer about its address is no answer to these.
                if (f[23], f.get(34..36)) != (17, Some(&[0, 67][..])) && !from.contains(&who) {
                    from.push(who);
                }
                None::<()>
            })?;
            Ok(from)
        }
    }
}
