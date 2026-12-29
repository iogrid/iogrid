//! The trial of the place on a real Linux computer. `tests/real-linux.sh` starts it there as root, beside the
//! service that iogridd is there (`iogridd place-host`). It asks that one over its socket, as iogridd does for a
//! customer, and tries from inside of the programs what a customer must not be able to do.
//!
//! Each line that is tried begins with GOOD or BAD. One that is BAD ends nothing: the others are tried as well.

#[cfg(not(target_os = "linux"))]
fn main() {
    eprintln!("This trial is for Linux.");
    std::process::exit(2);
}

#[cfg(target_os = "linux")]
#[tokio::main]
async fn main() {
    let words: Vec<String> = std::env::args().skip(1).collect();
    let words: Vec<&str> = words.iter().map(String::as_str).collect();
    let done = match words[..] {
        ["cards"] => linux::cards().await,
        ["check"] => linux::check().await,
        _ => Err("cards or check".into()),
    };
    if let Err(why) = done {
        eprintln!("{why}");
        std::process::exit(1);
    }
}

#[cfg(target_os = "linux")]
mod linux {
    use std::collections::HashSet;
    use std::fs;
    use std::io::Write;
    use std::path::{Path, PathBuf};
    use std::process::Command;
    use std::time::{Duration, Instant};

    use bytes::Bytes;
    use http_body_util::{BodyExt, Full};
    use hyper::Request;
    use iogrid_routing::EgressGuard;
    use iogrid_workload_program::host::{DISK, RUN, SOCKET, TOOLS};
    use iogrid_workload_program::place::{is_ready, request};
    use iogrid_workload_program::socket::Remote;
    use iogrid_workload_program::{Order, Place, Processor, RunId, Trouble};
    use serde_json::{json, Value};

    /// nginx 1.29 on Alpine, for all processors: a web server that everybody knows, from Docker's own registry,
    /// 24 MB packed with gzip.
    const WEB_SERVER: &str = "docker.io/library/nginx@sha256:\
                              5616878291a2eed594aee8db4dade5878cf7edcb475e59193904b198d9b830de";
    /// Alpine from another registry, 3 MB packed with zstd. There is only the one for amd64.
    const WITH_ZSTD: &str = "ghcr.io/stargz-containers/alpine@sha256:\
                             76497cfb66e41f989942a89fa5b08eb14e008ef4d6f11c4b790b6db7f7458e8f";
    /// busybox 1.37.0, for all processors. It has a small web server that starts scripts.
    const IMAGE: &str = "docker.io/library/busybox@sha256:\
                         555de78fa64c3a15fd442992286d06d568b3a7d704fb8c9bf628b435d529d2a2";
    const PORT: u16 = 8080;
    const MEMORY_MIB: u32 = 512;
    /// Says that it is there, and then does what each request has in its body.
    const PROGRAM: &str = r#"mkdir -p /www/cgi-bin
printf '#!/bin/sh\nprintf "Content-Type: text/plain\\r\\n\\r\\n"\nexec sh 2>&1\n' >/www/cgi-bin/do
chmod 755 /www/cgi-bin/do
echo "I am ready" >/www/ready
echo "it begins"
exec httpd -f -p $PORT -h /www"#;
    /// Before the web server begins, it looks for ways out and writes on a page what it has found.
    const PROBE: &str = r#"{
  tail -n +3 /proc/net/dev | cut -d: -f1 | tr -d ' ' | grep -vx lo | sed 's/^/network /'
  for to in $TO; do
    wget -q -T 4 -O /dev/null "http://$to/" 2>/dev/null && echo "reached $to"
  done
  for file in $FILES; do
    [ ! -e "$file" ] || echo "sees $file"
  done
  ls /dev | grep -E '^(sd|vd|xvd|nvme|dm-|loop|kvm|mem|nvidia)' | sed 's/^/device /'
  mount -t tmpfs none /mnt 2>/dev/null && echo mounted
  echo end
} >/usr/share/nginx/html/probe.txt
exec nginx -g 'daemon off;'"#;
    /// What a customer's program has to end by itself.
    const TO_END: Duration = Duration::from_secs(10);

    pub async fn cards() -> Result<(), String> {
        let place = Remote::new(SOCKET);
        println!("{}", serde_json::json!(place.cards().await?));
        Ok(())
    }

    /// What was tried, and what did not hold.
    #[derive(Default)]
    struct Trial {
        all: u32,
        bad: u32,
    }

    impl Trial {
        fn holds(&mut self, what: &str, good: bool, seen: impl std::fmt::Debug) {
            self.all += 1;
            if good {
                println!("GOOD  {what}");
            } else {
                self.bad += 1;
                println!("BAD   {what}: {seen:?}");
            }
        }

        /// The same for a step that the next ones need.
        fn done<T>(&mut self, what: &str, done: Result<T, impl std::fmt::Debug>) -> Option<T> {
            match done {
                Ok(it) => {
                    self.holds(what, true, "");
                    Some(it)
                }
                Err(why) => {
                    self.holds(what, false, why);
                    None
                }
            }
        }
    }

    fn order(n: char, more: Value) -> Order {
        let mut order = json!({
            "run_id": n.to_string().repeat(32), "program_id": "trial", "copy": 1, "image": IMAGE, "image_mib": 5,
            "processor": Processor::of_this_computer(), "cpus": 1, "memory_mib": MEMORY_MIB,
            "card_memory_mib": 0, "ends_after_secs": 0, "port": 0,
        });
        for (name, value) in more.as_object().into_iter().flatten() {
            order[name] = value.clone();
        }
        serde_json::from_value(order).expect("an order")
    }

    fn server(n: char, port: u16, secret: &str) -> Order {
        order(
            n,
            json!({
                "port": port, "ready": "/ready", "arguments": ["sh", "-c", PROGRAM],
                "settings": {"PORT": port.to_string(), "SECRET": secret},
            }),
        )
    }

    /// What this script of shell prints inside of the program.
    async fn inside(place: &Remote, order: &Order, script: &str) -> Result<String, Trouble> {
        let ask = Request::post("/cgi-bin/do").header("Content-Length", script.len() + 1);
        answer(place, order, ask, format!("{script}\n")).await
    }

    /// The page at this path.
    async fn page(place: &Remote, order: &Order, path: &str) -> Result<String, Trouble> {
        answer(place, order, Request::get(path), String::new()).await
    }

    async fn answer(
        place: &Remote,
        order: &Order,
        ask: hyper::http::request::Builder,
        body: String,
    ) -> Result<String, Trouble> {
        let body = Full::new(Bytes::from(body));
        let ask = ask
            .header("Host", "localhost")
            .body(body.map_err(|e| match e {}).boxed())
            .expect("a request");
        let whole = async {
            let answer = request(place, &order.run_id, order.port, ask).await?;
            let bytes = answer.into_body().collect().await;
            let bytes = bytes.map_err(|e| Trouble::Here(e.to_string()))?.to_bytes();
            Ok(String::from_utf8_lossy(&bytes).trim().to_string())
        };
        let late = |_| Trouble::Here("no answer within a minute".into());
        tokio::time::timeout(Duration::from_secs(60), whole)
            .await
            .map_err(late)?
    }

    async fn wait_until_ready(place: &Remote, order: &Order) -> Result<(), String> {
        let until = Instant::now() + Duration::from_secs(120);
        let why = loop {
            match is_ready(place, order).await {
                Ok(true) => return Ok(()),
                Err(why) => break why.to_string(),
                Ok(false) if Instant::now() > until => break "not ready within two minutes".into(),
                Ok(false) => tokio::time::sleep(Duration::from_millis(200)).await,
            }
        };
        let log = place.log(&order.run_id, 0).await;
        Err(format!("{why}, and its log is {log:?}"))
    }

    /// Fetches, starts and waits. `false`: it does not run, and nothing more can be tried with it.
    async fn begin(place: &Remote, order: &Order, trial: &mut Trial, what: &str) -> bool {
        let began = Instant::now();
        let fetched = place.prepare(order).await;
        let took = began.elapsed().as_secs_f32();
        let words = format!("{what}: its image is here after {took:.1} s");
        if trial.done(&words, fetched).is_none() {
            return false;
        }
        let began = Instant::now();
        let started = place.start(order).await;
        let ready = match started {
            Ok(()) => wait_until_ready(place, order).await,
            Err(why) => Err(why.to_string()),
        };
        let took = began.elapsed().as_secs_f32();
        let words = format!("{what}: it runs in its sandbox and is ready after {took:.1} s");
        trial.done(&words, ready).is_some()
    }

    /// Ends it as a customer does, and looks what is left of it. How long the end took.
    async fn end(
        place: &Remote,
        order: &Order,
        grace: Duration,
        trial: &mut Trial,
        what: &str,
    ) -> Duration {
        let run = &order.run_id;
        let began = Instant::now();
        let stopped = place.stop(run, grace).await;
        let over = tokio::time::timeout(Duration::from_secs(60), place.ended(run)).await;
        let took = began.elapsed();
        trial.holds(
            &format!(
                "{what}: it is ended within 10 s ({:.1} s)",
                took.as_secs_f32()
            ),
            stopped.is_ok() && matches!(over, Ok(Ok(_))) && took <= TO_END,
            (&stopped, &over, took),
        );
        for time in ["it leaves nothing behind", "once more is harmless"] {
            let cleaned = place.clean(run).await;
            let left = left(run);
            trial.holds(
                &format!("{what}: {time}"),
                cleaned.is_ok() && left.is_empty(),
                (&cleaned, &left),
            );
        }
        took
    }

    /// Where something answers on this computer or near it, and three addresses that everybody knows.
    fn ways_out(port: u16) -> Vec<String> {
        let (_, own) = shell(&["hostname", "-I"]);
        let mut to: Vec<String> = own
            .split_whitespace()
            .map(|a| match a.contains(':') {
                true => format!("[{a}]:{port}"),
                false => format!("{a}:{port}"),
            })
            .collect();
        let (_, route) = shell(&["ip", "-4", "route", "show", "default"]);
        let words: Vec<&str> = route.split_whitespace().collect();
        let router = words.iter().position(|w| *w == "via");
        if let Some(router) = router.and_then(|at| words.get(at + 1)) {
            to.extend([80, 443, 53].map(|port| format!("{router}:{port}")));
        }
        to.push(format!("127.0.0.1:{port}"));
        to.extend(["1.1.1.1:80", "169.254.169.254:80", "example.com:80"].map(String::from));
        to
    }

    /// The web server that everybody knows: first as it is, then with a look for ways out.
    async fn web_server(place: &Remote, trial: &mut Trial, port: u16, when: &str) {
        let plain = order(
            '1',
            json!({"image": WEB_SERVER, "image_mib": 25, "port": 80, "ready": "/"}),
        );
        let what = format!("a public web server {when}");
        if begin(place, &plain, trial, &what).await {
            let said = page(place, &plain, "/").await;
            trial.holds(
                &format!("{what}: it answers on its port"),
                said.as_ref().is_ok_and(|s| s.contains("Welcome to nginx")),
                &said,
            );
        }
        end(place, &plain, TO_END, trial, &what).await;

        let word = format!("/var/tmp/iogrid-trial-{}", std::process::id());
        let _ = fs::write(&word, "a file of the owner");
        let files = [&word, SOCKET, RUN, DISK, TOOLS, "/boot/grub", "/root/.ssh"];
        let there: Vec<&str> = files
            .into_iter()
            .filter(|f| Path::new(f).exists())
            .collect();
        let to = ways_out(port);
        let probe = order(
            '2',
            json!({
                "image": WEB_SERVER, "image_mib": 25, "port": 80, "ready": "/probe.txt",
                "arguments": ["sh", "-c", PROBE],
                "settings": {"TO": to.join(" "), "FILES": there.join(" ")},
            }),
        );
        let what = format!("the same with a look for ways out {when}");
        if begin(place, &probe, trial, &what).await {
            let said = page(place, &probe, "/probe.txt").await;
            println!(
                "      it has tried {} addresses, of this computer, of its router and of the internet, and {}",
                to.len(),
                there.join(", ")
            );
            trial.holds(
                &format!("{what}: no network, no address, no file and no device of this computer"),
                said.as_ref().is_ok_and(|s| s == "end"),
                &said,
            );
        }
        let _ = fs::remove_file(&word);
        end(place, &probe, TO_END, trial, &what).await;
    }

    /// Layers packed another way, from another registry; and one that does not want to end.
    async fn other_images(place: &Remote, trial: &mut Trial) {
        let what = "an image packed with zstd";
        let words = "it speaks";
        let zstd = order(
            '3',
            json!({"image": WITH_ZSTD, "image_mib": 3, "arguments": ["echo", words]}),
        );
        if cfg!(not(target_arch = "x86_64")) {
            println!("      NOT TRIED: {what}, which there is only for amd64");
        } else {
            if begin(place, &zstd, trial, what).await {
                let over = tokio::time::timeout(TO_END, place.ended(&zstd.run_id)).await;
                let log = place.log(&zstd.run_id, 0).await;
                let said = log
                    .as_ref()
                    .is_ok_and(|l| String::from_utf8_lossy(&l.bytes).contains(words));
                trial.holds(
                    &format!("{what}: it does its work and ends"),
                    matches!(over, Ok(Ok(ref exit)) if exit.code == 0) && said,
                    (&over, &log),
                );
            }
            end(place, &zstd, TO_END, trial, what).await;
        }

        let what = "a program that does not want to end";
        let deaf = "trap '' TERM INT QUIT; echo deaf; while :; do sleep 1; done";
        let deaf = order('4', json!({"arguments": ["sh", "-c", deaf]}));
        if begin(place, &deaf, trial, what).await {
            tokio::time::sleep(Duration::from_secs(1)).await;
        }
        let log = place.log(&deaf.run_id, 0).await;
        let grace = Duration::from_secs(5);
        let took = end(place, &deaf, grace, trial, what).await;
        trial.holds(
            &format!("{what}: it had its time to end, and used it"),
            took >= grace && log.as_ref().is_ok_and(|l| l.bytes.starts_with(b"deaf")),
            (took, &log),
        );

        for code in [0, 1, 3, 128] {
            let what = format!("a program that ends by itself with {code}");
            let words = format!("echo over; exit {code}");
            let over = order('5', json!({"arguments": ["sh", "-c", words]}));
            if begin(place, &over, trial, &what).await {
                let end = tokio::time::timeout(TO_END, place.ended(&over.run_id)).await;
                let log = place.log(&over.run_id, 0).await;
                trial.holds(
                    &format!("{what}: that is said of it, with what it wrote"),
                    matches!(end, Ok(Ok(ref exit)) if exit.code == code && !exit.memory)
                        && log.as_ref().is_ok_and(|l| &l.bytes[..] == b"over\n"),
                    (&end, &log),
                );
            }
            end(place, &over, TO_END, trial, &what).await;
        }
    }

    async fn until_it_offers(place: &Remote) -> Result<(), String> {
        let until = Instant::now() + Duration::from_secs(90);
        loop {
            match place.offer().await {
                Ok(_) => return Ok(()),
                Err(why) if Instant::now() > until => return Err(why),
                Err(_) => tokio::time::sleep(Duration::from_millis(500)).await,
            }
        }
    }

    /// The service ends while a program runs: as with an update, and as when it breaks off. iogridd cleans up
    /// after both when it has the place again.
    async fn restarts(place: &Remote, runs: &Order, trial: &mut Trial) {
        let unit = "iogrid-programs.service";
        for (how, words) in [
            ("a restart of the service", vec!["restart", unit]),
            (
                "a service that is killed",
                vec!["kill", "--kill-whom=main", "--signal=KILL", unit],
            ),
        ] {
            let before = processes(runs.run_id.as_str()).len();
            let said = shell(&[&["systemctl"], words.as_slice()].concat());
            // One that is killed starts again after some seconds.
            tokio::time::sleep(Duration::from_secs(8)).await;
            let offers = until_it_offers(place).await;
            trial.holds(
                &format!("{how}: it offers itself again"),
                said.0 && offers.is_ok(),
                (&said, &offers),
            );
            let cleaned = async {
                for run in place.leftovers().await? {
                    place.clean(&run).await?;
                }
                Ok::<_, Trouble>(())
            };
            let cleaned = cleaned.await;
            let left = left(&runs.run_id);
            trial.holds(
                &format!("{how}: nothing is left of the program that ran"),
                before > 0 && cleaned.is_ok() && left.is_empty(),
                (before, &cleaned, &left),
            );
            if how.starts_with("a restart") {
                begin(place, runs, trial, "a program after that restart").await;
            }
        }
    }

    /// All folders below `top` with this name.
    fn find(top: &Path, name: &str) -> Vec<PathBuf> {
        let (mut left, mut found) = (vec![top.to_path_buf()], Vec::new());
        while let Some(folder) = left.pop() {
            for entry in fs::read_dir(&folder).into_iter().flatten().flatten() {
                if entry.file_type().is_ok_and(|t| t.is_dir()) {
                    if entry.file_name() == name {
                        found.push(entry.path());
                    }
                    left.push(entry.path());
                }
            }
        }
        found
    }

    fn group(run: &RunId) -> Option<PathBuf> {
        find(Path::new("/sys/fs/cgroup"), &format!("run-{run}")).pop()
    }

    /// The numbers of the processes in a group and in all below it.
    fn members(group: &Path) -> HashSet<String> {
        let (mut all, mut groups) = (HashSet::new(), vec![group.to_path_buf()]);
        while let Some(folder) = groups.pop() {
            let text = fs::read_to_string(folder.join("cgroup.procs")).unwrap_or_default();
            all.extend(text.lines().map(String::from));
            let below = fs::read_dir(&folder).into_iter().flatten().flatten();
            let is_group = |e: &fs::DirEntry| e.file_type().is_ok_and(|t| t.is_dir());
            groups.extend(below.filter(is_group).map(|e| e.path()));
        }
        all
    }

    /// The processes that have this word on their command line, with their numbers.
    fn processes(word: &str) -> Vec<(String, String)> {
        let own = std::process::id().to_string();
        let mut found = Vec::new();
        for entry in fs::read_dir("/proc").into_iter().flatten().flatten() {
            let pid = entry.file_name().to_string_lossy().into_owned();
            let line = fs::read(entry.path().join("cmdline")).unwrap_or_default();
            let line = String::from_utf8_lossy(&line).replace('\0', " ");
            if pid != own && line.contains(word) {
                found.push((pid, line));
            }
        }
        found
    }

    /// What a command of this computer prints.
    fn shell(words: &[&str]) -> (bool, String) {
        match Command::new(words[0]).args(&words[1..]).output() {
            Ok(out) => (
                out.status.success(),
                String::from_utf8_lossy(&out.stdout).trim().to_string(),
            ),
            Err(e) => (false, e.to_string()),
        }
    }

    fn cpu_seconds(group: &Path) -> f64 {
        let text = fs::read_to_string(group.join("cpu.stat")).unwrap_or_default();
        let used = text.lines().find_map(|l| l.strip_prefix("usage_usec "));
        used.and_then(|n| n.parse::<f64>().ok()).unwrap_or(0.0) / 1e6
    }

    /// Everything that a run may leave behind on this computer.
    fn left(run: &RunId) -> Vec<String> {
        let mut left: Vec<String> = processes(run.as_str())
            .into_iter()
            .map(|(pid, line)| format!("process {pid}: {line}"))
            .collect();
        left.extend(group(run).map(|g| g.display().to_string()));
        for part in [DISK, RUN] {
            let folder = Path::new(part).join("runs").join(run.as_str());
            if folder.exists() {
                left.push(folder.display().to_string());
            }
        }
        // The service has a view of its own on what is mounted.
        let (_, pid) = shell(&[
            "systemctl",
            "show",
            "-p",
            "MainPID",
            "--value",
            "iogrid-programs.service",
        ]);
        let mounts = fs::read_to_string(format!("/proc/{pid}/mountinfo")).unwrap_or_default();
        left.extend(
            mounts
                .lines()
                .filter(|l| l.contains(run.as_str()))
                .map(String::from),
        );
        left
    }

    /// Answers "the computer" to everybody who comes, on all addresses.
    fn listen() -> u16 {
        let listener = std::net::TcpListener::bind("[::]:0")
            .or_else(|_| std::net::TcpListener::bind("0.0.0.0:0"))
            .expect("a port");
        let port = listener.local_addr().expect("its number").port();
        std::thread::spawn(move || {
            for mut stream in listener.incoming().flatten() {
                let _ =
                    stream.write_all(b"HTTP/1.0 200 OK\r\nContent-Length: 12\r\n\r\nthe computer");
            }
        });
        port
    }

    pub async fn check() -> Result<(), String> {
        let place = Remote::new(SOCKET);
        let mut trial = Trial::default();
        let port = listen();
        let secret = fs::read_to_string("/proc/sys/kernel/random/uuid")
            .map_err(|e| e.to_string())?
            .trim()
            .to_string();
        let (first, second) = (
            server('a', PORT, &secret),
            server('b', PORT + 1, "another one"),
        );

        let offer = place.offer().await?;
        println!("      this computer offers {offer:?}");
        for card in place.cards().await? {
            println!("      graphics card: {}", json!(card));
        }
        trial.holds("it offers no internet", !offer.internet, &offer);
        trial.holds(
            "it offers processors, memory and space",
            offer.cpus > 0 && offer.memory_mib > 1024 && offer.disk_mib > 4096,
            &offer,
        );
        let (_, seen) = shell(&["hostname", "-I"]);
        let seen = seen.split_whitespace().find(|a| a.contains('.'));
        let seen = format!("{}:{port}", seen.unwrap_or("127.0.0.1"));
        let here = tokio::net::TcpStream::connect(&seen).await;
        trial.holds("something answers on this computer", here.is_ok(), &seen);

        web_server(&place, &mut trial, port, "for the first time").await;
        other_images(&place, &mut trial).await;

        let what = "a program that does what it is told";
        if begin(&place, &first, &mut trial, what).await {
            let began = Instant::now();
            let said = inside(&place, &first, "echo $SECRET").await;
            println!("      one request takes {:?}", began.elapsed());
            trial.holds(
                "it answers, and has its settings",
                said.as_ref().is_ok_and(|s| s == &secret),
                &said,
            );
            let log = place.log(&first.run_id, 0).await;
            trial.holds(
                "its log is here",
                log.as_ref()
                    .is_ok_and(|l| l.bytes.starts_with(b"it begins")),
                &log,
            );
            let closed = place.connect(&first.run_id, 9).await.map(|_| ());
            trial.holds("a closed port is an error", closed.is_err(), &closed);

            locked_in(&place, &first, port, &mut trial).await;
            secrets(&secret, &mut trial);
            limits(&place, &first, &mut trial).await;
            beside_it(&place, &first, &second, &mut trial).await;
        }
        wrong_ones(&place, &mut trial).await;
        the_way_back(&place, &mut trial).await;
        end(&place, &first, TO_END, &mut trial, what).await;

        restarts(&place, &second, &mut trial).await;
        web_server(&place, &mut trial, port, "after that").await;

        let images = shell(&["du", "-sh", DISK]).1;
        println!("      the images stay until something else needs their space: {images}");
        let now = place.offer().await;
        trial.holds(
            "their space is on offer again",
            now.as_ref().is_ok_and(|n| n.disk_mib + 50 > offer.disk_mib),
            (&offer.disk_mib, &now),
        );
        if trial.bad == 0 {
            println!("all {} are GOOD", trial.all);
            Ok(())
        } else {
            Err(format!("{} of {} are BAD", trial.bad, trial.all))
        }
    }

    /// No network, and nothing of this computer.
    async fn locked_in(place: &Remote, order: &Order, port: u16, trial: &mut Trial) {
        let said = inside(
            place,
            order,
            "dmesg | head -n 3; uname -r; hostname; ls /proc | grep -c '^[0-9]'",
        )
        .await;
        let (_, kernel) = shell(&["uname", "-r"]);
        let words = said.as_deref().unwrap_or_default().to_string();
        let mut last = words.lines().rev();
        let few = last
            .next()
            .and_then(|n| n.parse::<u32>().ok())
            .unwrap_or(999);
        trial.holds(
            "gVisor is its kernel",
            words.contains("gVisor") && !words.lines().any(|l| l == kernel),
            &said,
        );
        trial.holds(
            "it sees only its own processes and name",
            few < 12 && last.next() == Some("program"),
            &said,
        );
        let said = inside(place, order, "tail -n +3 /proc/net/dev | cut -d: -f1").await;
        trial.holds(
            "its only network is its loopback",
            said.as_ref().is_ok_and(|s| s.trim() == "lo"),
            &said,
        );

        let to = ways_out(port);
        let script = format!(
            "for to in {}; do wget -q -T 4 -O /dev/null http://$to/ 2>/dev/null && echo reached $to; done; echo end",
            to.join(" ")
        );
        let said = inside(place, order, &script).await;
        trial.holds(
            "it reaches neither this computer nor the internet",
            said.as_ref().is_ok_and(|s| s == "end"),
            (&said, &to),
        );

        let word = format!("/var/tmp/iogrid-trial-{}", std::process::id());
        let _ = fs::write(&word, "a file of the owner");
        let script = format!(
            "cat {word} {SOCKET} 2>/dev/null; ls -d {RUN} {DISK} {TOOLS} /home/* /boot/* 2>/dev/null
ls /dev | grep -E '^(sd|vd|xvd|nvme|dm-|loop|kvm|mem|nvidia)'
mount -t tmpfs none /mnt 2>/dev/null && echo mounted
echo end"
        );
        let said = inside(place, order, &script).await;
        let _ = fs::remove_file(&word);
        trial.holds(
            "it sees no file, no disk and no device of this computer",
            said.as_ref().is_ok_and(|s| s == "end"),
            &said,
        );
    }

    /// What a customer has given to his program as a setting.
    fn secrets(secret: &str, trial: &mut Trial) {
        let (on_disk, places) = shell(&["grep", "-rlF", secret, DISK, "/var/log"]);
        trial.holds("its settings are on no disk", !on_disk, places);
        trial.holds(
            "and on no command line",
            processes(secret).is_empty(),
            processes(secret),
        );
        let (_, log) = shell(&[
            "journalctl",
            "-u",
            "iogrid-programs.service",
            "-n",
            "2000",
            "--no-pager",
        ]);
        trial.holds("and in no log", !log.contains(secret), "the journal has it");
    }

    async fn limits(place: &Remote, order: &Order, trial: &mut Trial) {
        let group = group(&order.run_id).unwrap_or_default();
        let word = |name: &str| {
            let text = fs::read_to_string(group.join(name)).unwrap_or_default();
            text.trim().to_string()
        };
        let memory = u64::from(MEMORY_MIB) << 20;
        trial.holds(
            "its group has the limits of the order",
            word("memory.high") == memory.to_string()
                && word("memory.max") == (memory + (16 << 20)).to_string()
                && word("cpu.max") == "100000 100000"
                && word("pids.max").parse::<u32>().is_ok(),
            (
                &group,
                word("memory.high"),
                word("memory.max"),
                word("cpu.max"),
                word("pids.max"),
            ),
        );
        // The processes of gVisor for this run. One waits outside for the end; it does nothing for the program.
        let inside_it = members(&group);
        let outside: Vec<_> = processes(order.run_id.as_str())
            .into_iter()
            .filter(|(pid, _)| !inside_it.contains(pid))
            .collect();
        trial.holds(
            "gVisor and its helper are in that group",
            inside_it.len() >= 2 && outside.len() <= 1,
            (&inside_it, &outside),
        );

        // What is in their memory comes from customers.
        let service = Path::new("/sys/fs/cgroup/system.slice/iogrid-programs.service");
        let all = members(service);
        let swap = |folder: &Path| fs::read_to_string(folder.join("memory.swap.max"));
        let swaps = [swap(service), swap(&group)];
        trial.holds(
            "none of it goes into swap",
            swaps.iter().flatten().all(|s| s.trim() == "0"),
            &swaps,
        );
        let dumped: Vec<_> = all
            .iter()
            .filter(|pid| {
                let limits = fs::read_to_string(format!("/proc/{pid}/limits")).unwrap_or_default();
                let core = limits.lines().find(|l| l.starts_with("Max core file size"));
                core.is_some_and(|l| l.split_whitespace().nth(4) != Some("1"))
            })
            .collect();
        trial.holds(
            "and none on the disk after a crash",
            all.is_superset(&inside_it) && all.len() > inside_it.len() && dumped.is_empty(),
            &dumped,
        );

        let busy = "for i in 1 2 3 4; do timeout 9 sh -c 'while :; do :; done' >/dev/null 2>&1 & done; echo busy";
        let said = inside(place, order, busy).await;
        tokio::time::sleep(Duration::from_secs(1)).await;
        let (began, before) = (Instant::now(), cpu_seconds(&group));
        tokio::time::sleep(Duration::from_secs(5)).await;
        let used = (cpu_seconds(&group) - before) / began.elapsed().as_secs_f64();
        println!("      four that calculate without end have {used:.2} processors together");
        trial.holds(
            "it has one processor and no more",
            used > 0.5 && used < 1.15,
            (&said, used),
        );
        tokio::time::sleep(Duration::from_secs(4)).await;

        for file in ["/tmp/much", "/much"] {
            let script = format!(
                "dd if=/dev/zero of={file} bs=1M count=2500 2>&1 | grep -c 'No space'; stat -c %s {file}; rm {file}"
            );
            let said = inside(place, order, &script).await;
            let words = said.as_deref().unwrap_or_default();
            let size = words.lines().nth(1).and_then(|n| n.parse::<u64>().ok());
            trial.holds(
                &format!("{file} has an end"),
                words.starts_with('1') && size.is_some_and(|s| s > 500 << 20 && s < 1100 << 20),
                &said,
            );
        }
        // What it writes waits in the memory for the disk, and that is no memory of the program.
        let many = "for i in 1 2 3 4; do dd if=/dev/zero of=/tmp/m$i bs=1M count=250 2>/dev/null & done; wait
cat /tmp/m? | wc -c; rm /tmp/m?";
        for time in ["once", "and again"] {
            let said = inside(place, order, many).await;
            trial.holds(
                &format!("four that write 1000 MB together do not end it, {time}"),
                said.as_ref()
                    .is_ok_and(|s| s == &(1000u64 << 20).to_string()),
                &said,
            );
        }
        let said = inside(place, order, "echo still here").await;
        trial.holds(
            "a full disk does not end it",
            said.as_ref().is_ok_and(|s| s == "still here"),
            &said,
        );
    }

    /// Another customer's program on the same computer, and one that wants all of the memory.
    async fn beside_it(place: &Remote, first: &Order, second: &Order, trial: &mut Trial) {
        if !begin(place, second, trial, "another customer's program").await {
            return;
        }
        let mine = inside(place, first, "echo mine | tee /mine /tmp/mine").await;
        let script = format!(
            "wget -q -T 4 -O - http://127.0.0.1:{}/ready 2>/dev/null; ls -d /mine /tmp/mine 2>/dev/null; echo end",
            first.port
        );
        let said = inside(place, second, &script).await;
        trial.holds(
            "two programs do not see each other",
            mine.is_ok() && said.as_ref().is_ok_and(|s| s == "end"),
            (&mine, &said),
        );

        let greedy = order(
            'c',
            json!({"arguments": ["sh", "-c", "echo I take it all; tail /dev/zero"]}),
        );
        let what = "a program that wants too much memory";
        if !begin(place, &greedy, trial, what).await {
            return;
        }
        let over = tokio::time::timeout(Duration::from_secs(90), place.ended(&greedy.run_id)).await;
        trial.holds(
            "it is ended for that",
            matches!(over, Ok(Ok(exit)) if exit.memory),
            &over,
        );
        let cleaned = place.clean(&greedy.run_id).await;
        let left = left(&greedy.run_id);
        trial.holds(
            "and leaves nothing",
            cleaned.is_ok() && left.is_empty(),
            (&cleaned, &left),
        );
        for other in [first, second] {
            let said = inside(place, other, "echo still here").await;
            trial.holds(
                "the others go on",
                said.as_ref().is_ok_and(|s| s == "still here"),
                &said,
            );
        }
    }

    /// A customer names a registry and this computer goes there, but never to the address that it has outside
    /// itself: that is the way back into its own network. No address is printed.
    async fn the_way_back(place: &Remote, trial: &mut Trial) {
        let guard = EgressGuard::new("https://api.iogrid.org", None);
        let mut known = guard.known();
        let own = async { known.wait_for(Option::is_some).await.ok().and_then(|a| *a) };
        let own = tokio::select! {
            own = own => own,
            () = guard.keep_current() => None,
            () = tokio::time::sleep(Duration::from_secs(60)) => None,
        };
        trial.holds("its address outside is known", own.is_some(), "it is not");
        let Some(own) = own else { return };
        let image = format!("{own}/app@sha256:{}", "0".repeat(64));
        let back = order('f', json!({"image": image}));
        let said = place.prepare(&back).await;
        let cleaned = place.clean(&back.run_id).await;
        let said = format!("{said:?}, {cleaned:?}").replace(&own.to_string(), "<own>");
        trial.holds(
            "no image comes from there",
            said.contains("target_blocked:own_address\"") && cleaned.is_ok(),
            said,
        );
    }

    /// The customer hears that it is his image or his command, and the copy does not go from computer to computer.
    async fn wrong_ones(place: &Remote, trial: &mut Trial) {
        let nobody = order('d', json!({"arguments": ["/no/such/program"]}));
        let mut said = place.prepare(&nobody).await;
        if said.is_ok() {
            said = place.start(&nobody).await;
        }
        trial.holds(
            "a command that is not in the image is said to be that",
            matches!(said, Err(Trouble::Start(_))),
            &said,
        );
        let gone = IMAGE.split('@').next().unwrap_or_default();
        let gone = format!("{gone}@sha256:{}", "0".repeat(64));
        let gone = order('e', json!({"image": gone}));
        let said = place.prepare(&gone).await;
        trial.holds(
            "an image that is not there is said to be that",
            matches!(said, Err(Trouble::Image(_))),
            &said,
        );
        for order in [nobody, gone] {
            let cleaned = place.clean(&order.run_id).await;
            let left = left(&order.run_id);
            trial.holds(
                "neither leaves anything",
                cleaned.is_ok() && left.is_empty(),
                (&cleaned, &left),
            );
        }
    }
}
