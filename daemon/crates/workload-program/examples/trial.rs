//! The trial of the place on a real Linux computer. `tests/real-linux.sh` starts it there as root: once as the
//! service, and once to run programs in it and to try from inside what a customer must not be able to do.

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
        ["place-host", "--account", account] => linux::host(account).await,
        ["cards"] => linux::cards().await,
        ["check"] => linux::check().await,
        _ => Err("place-host --account <name>, cards or check".into()),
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
    use iogrid_workload_program::host::{Host, DISK, RUN, SOCKET, TOOLS};
    use iogrid_workload_program::place::{is_ready, request};
    use iogrid_workload_program::socket::Remote;
    use iogrid_workload_program::{Order, Place, Processor, RunId, Trouble};
    use serde_json::{json, Value};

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

    pub async fn host(account: &str) -> Result<(), String> {
        let host = Host {
            tools: TOOLS.into(),
            disk: DISK.into(),
            run: RUN.into(),
            account: account.into(),
        };
        host.work().await
    }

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
                println!("ok      {what}");
            } else {
                self.bad += 1;
                println!("FAILED  {what}: {seen:?}");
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
        let body = Full::new(Bytes::from(format!("{script}\n")));
        let ask = Request::post("/cgi-bin/do")
            .header("Host", "localhost")
            .header("Content-Length", script.len() + 1)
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
        let until = Instant::now() + Duration::from_secs(60);
        while !is_ready(place, order).await.map_err(|e| e.to_string())? {
            if Instant::now() > until {
                let log = place.log(&order.run_id, 0).await;
                return Err(format!("the program is not ready within a minute: {log:?}"));
            }
            tokio::time::sleep(Duration::from_millis(200)).await;
        }
        Ok(())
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
        let listener = std::net::TcpListener::bind("0.0.0.0:0").expect("a port");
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
        let secret = fs::read_to_string("/proc/sys/kernel/random/uuid")
            .map_err(|e| e.to_string())?
            .trim()
            .to_string();
        let (first, second) = (
            server('a', PORT, &secret),
            server('b', PORT + 1, "another one"),
        );

        let offer = place.offer().await?;
        println!("        this computer offers {offer:?}");
        for card in place.cards().await? {
            println!("        graphics card: {}", json!(card));
        }
        trial.holds("it offers no internet", !offer.internet, &offer);
        trial.holds(
            "it offers processors, memory and space",
            offer.cpus > 0 && offer.memory_mib > 1024 && offer.disk_mib > 4096,
            &offer,
        );

        let began = Instant::now();
        place.prepare(&first).await.map_err(|e| e.to_string())?;
        println!("        the image is here after {:?}", began.elapsed());
        let began = Instant::now();
        place.start(&first).await.map_err(|e| e.to_string())?;
        wait_until_ready(&place, &first).await?;
        println!(
            "        the program is ready after {:?} more",
            began.elapsed()
        );
        let began = Instant::now();
        let said = inside(&place, &first, "echo $SECRET").await;
        println!("        one request takes {:?}", began.elapsed());
        trial.holds(
            "it answers, and has its settings",
            said.as_ref().is_ok_and(|s| s == &secret),
            &said,
        );
        let log = place
            .log(&first.run_id, 0)
            .await
            .map_err(|e| e.to_string())?;
        trial.holds(
            "its log is here",
            log.bytes.starts_with(b"it begins"),
            &log.bytes,
        );
        let closed = place.connect(&first.run_id, 9).await.map(|_| ());
        trial.holds("a closed port is an error", closed.is_err(), &closed);

        locked_in(&place, &first, &mut trial).await;
        secrets(&secret, &mut trial);
        limits(&place, &first, &mut trial).await;
        beside_it(&place, &first, &second, &mut trial).await?;
        wrong_ones(&place, &mut trial).await;

        // The end.
        let stopped = place.stop(&first.run_id, Duration::from_secs(5)).await;
        let over = tokio::time::timeout(Duration::from_secs(20), place.ended(&first.run_id)).await;
        trial.holds(
            "it ends when it is told to",
            stopped.is_ok() && matches!(over, Ok(Ok(_))),
            (&stopped, &over),
        );
        for time in ["its disk and its group are gone", "once more is harmless"] {
            let cleaned = place.clean(&first.run_id).await;
            let left = left(&first.run_id);
            trial.holds(time, cleaned.is_ok() && left.is_empty(), (&cleaned, &left));
        }

        // The service of root ends while a program runs.
        let (restarted, words) = shell(&["systemctl", "restart", "iogrid-programs.service"]);
        let until = Instant::now() + Duration::from_secs(60);
        while place.offer().await.is_err() && Instant::now() < until {
            tokio::time::sleep(Duration::from_millis(500)).await;
        }
        for run in place.leftovers().await.map_err(|e| e.to_string())? {
            place.clean(&run).await.map_err(|e| e.to_string())?;
        }
        let left = left(&second.run_id);
        trial.holds(
            "a restart of the service leaves nothing of a program",
            restarted && left.is_empty(),
            (&words, &left),
        );
        let again = place.offer().await;
        trial.holds("and it offers itself again", again.is_ok(), &again);

        if trial.bad == 0 {
            println!("all {} hold", trial.all);
            Ok(())
        } else {
            Err(format!("{} of {} do not hold", trial.bad, trial.all))
        }
    }

    /// No network, and nothing of this computer.
    async fn locked_in(place: &Remote, order: &Order, trial: &mut Trial) {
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

        // Everything that answers on this computer, and three addresses that everybody knows.
        let port = listen();
        let (_, own) = shell(&["hostname", "-I"]);
        let mut to: Vec<String> = own
            .split_whitespace()
            .filter(|a| a.contains('.'))
            .map(|a| format!("{a}:{port}"))
            .collect();
        let seen = to.first().cloned().unwrap_or_default();
        let here = tokio::net::TcpStream::connect(&seen).await;
        trial.holds("this trial listens on the computer", here.is_ok(), &seen);
        to.push(format!("127.0.0.1:{port}"));
        to.extend(["1.1.1.1:80", "169.254.169.254:80", "example.com:80"].map(String::from));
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
            word("memory.max") == memory.to_string()
                && word("cpu.max") == "100000 100000"
                && word("pids.max").parse::<u32>().is_ok(),
            (
                &group,
                word("memory.max"),
                word("cpu.max"),
                word("pids.max"),
            ),
        );
        // The processes of gVisor for this run. One waits outside for the end; it does nothing for the program.
        let mut inside_it: HashSet<String> = HashSet::new();
        let mut groups = vec![group.clone()];
        while let Some(folder) = groups.pop() {
            let text = fs::read_to_string(folder.join("cgroup.procs")).unwrap_or_default();
            inside_it.extend(text.lines().map(String::from));
            groups.extend(
                fs::read_dir(&folder)
                    .into_iter()
                    .flatten()
                    .flatten()
                    .filter(|e| e.file_type().is_ok_and(|t| t.is_dir()))
                    .map(|e| e.path()),
            );
        }
        let outside: Vec<_> = processes(order.run_id.as_str())
            .into_iter()
            .filter(|(pid, _)| !inside_it.contains(pid))
            .collect();
        trial.holds(
            "gVisor and its helper are in that group",
            inside_it.len() >= 2 && outside.len() <= 1,
            (&inside_it, &outside),
        );

        let busy = "for i in 1 2 3 4; do timeout 9 sh -c 'while :; do :; done' >/dev/null 2>&1 & done; echo busy";
        let said = inside(place, order, busy).await;
        tokio::time::sleep(Duration::from_secs(1)).await;
        let (began, before) = (Instant::now(), cpu_seconds(&group));
        tokio::time::sleep(Duration::from_secs(5)).await;
        let used = (cpu_seconds(&group) - before) / began.elapsed().as_secs_f64();
        println!("        four that calculate without end have {used:.2} processors together");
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
        let said = inside(place, order, "echo still here").await;
        trial.holds(
            "a full disk does not end it",
            said.as_ref().is_ok_and(|s| s == "still here"),
            &said,
        );
    }

    /// Another customer's program on the same computer, and one that wants all of the memory.
    async fn beside_it(
        place: &Remote,
        first: &Order,
        second: &Order,
        trial: &mut Trial,
    ) -> Result<(), String> {
        place.prepare(second).await.map_err(|e| e.to_string())?;
        place.start(second).await.map_err(|e| e.to_string())?;
        wait_until_ready(place, second).await?;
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
        place.prepare(&greedy).await.map_err(|e| e.to_string())?;
        place.start(&greedy).await.map_err(|e| e.to_string())?;
        let over = tokio::time::timeout(Duration::from_secs(90), place.ended(&greedy.run_id)).await;
        trial.holds(
            "a program that wants too much memory is ended for that",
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
        Ok(())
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
