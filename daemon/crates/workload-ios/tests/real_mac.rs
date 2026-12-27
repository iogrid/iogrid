//! Programs of a customer on a real Mac, from the order to the end of their machines: what the stand-ins of
//! the other tests cannot show. `real-mac.sh` makes the Mac free for it and starts it, and nothing else does:
//! the first look of a place deletes every machine of a build or a phone that runs there.
#![cfg(unix)]

use std::io::Write;
use std::net::{TcpListener, TcpStream};
use std::path::{Path, PathBuf};
use std::process::Command;
use std::sync::Arc;
use std::time::{Duration, Instant};

use bytes::Bytes;
use http_body_util::{BodyExt, Empty};
use hyper::Request;
use iogrid_workload_ios::{runner_for, Host, RunnerChoice, Settings, TartPlace};
use iogrid_workload_program::place::{is_ready, request};
use iogrid_workload_program::{Order, Place};
use serde_json::json;

/// Busybox 1.37 for all processors, 2 MB. It has a web server and the programs for the looks.
const IMAGE: &str = "docker.io/library/busybox@sha256:\
                     ab3c17bffe320906cb217e1ef8d840a2c188a4a133b53216f6f10acb6360981d";
const PORT: u16 = 8080;
const MEMORY_MIB: u64 = 1024;

/// Says what it can reach and what it has, serves two files, and ends when it is asked to.
const LOOKS: &str = r#"
mkdir /www
echo hello > /www/index.html
head -c 8000000 /dev/zero | tr '\0' x > /www/big
for a in $TRY; do
  if nc -z -w 5 "${a%:*}" "${a#*:}"; then echo "$a open"; else echo "$a closed"; fi
done
echo "memory $(cat /sys/fs/cgroup/memory.max)"
echo "processors $(cat /sys/fs/cgroup/cpu.max)"
echo "processes $(cat /sys/fs/cgroup/pids.max)"
dd if=/dev/zero of=/fill bs=1M count=4096 2> /dev/null
echo "disk $(stat -c %s /fill)"
rm /fill
trap 'exit 7' TERM
httpd -p 8080 -h /www
echo "all said"
while :; do sleep 1; done
"#;

struct Looks {
    bad: u32,
}

impl Looks {
    fn at(&mut self, good: bool, what: &str) {
        if !good {
            self.bad += 1;
        }
        println!("{} {what}", if good { "GOOD" } else { "BAD " });
        let _ = std::io::stdout().flush();
    }
}

fn order(run: char, script: &str, port: u16, tries: &[String], internet: bool) -> Order {
    serde_json::from_value(json!({
        "run_id": run.to_string().repeat(32),
        "program_id": "p",
        "copy": 1,
        "image": IMAGE,
        "image_mib": 10,
        "processor": "arm64",
        "cpus": 1,
        "memory_mib": MEMORY_MIB,
        "card_memory_mib": 0,
        "ends_after_secs": 0,
        "port": port,
        "ready": if port == 0 { "" } else { "/index.html" },
        "internet": internet,
        "arguments": ["sh", "-c", script],
        "settings": { "TRY": tries.join(" ") },
    }))
    .unwrap()
}

async fn get(place: &TartPlace, order: &Order, path: &str) -> Bytes {
    let ask = Request::get(path)
        .header("host", "localhost")
        .header("connection", "close")
        .body(Empty::new().map_err(|e| match e {}).boxed())
        .unwrap();
    let answer = request(place, &order.run_id, PORT, ask).await.unwrap();
    answer.into_body().collect().await.unwrap().to_bytes()
}

/// Starts it and waits until it has said all.
async fn runs(place: &TartPlace, order: &Order) -> String {
    let begun = Instant::now();
    place.prepare(order).await.unwrap();
    println!("     its image was there after {:.0?}", begun.elapsed());
    place.start(order).await.unwrap();
    println!("     it was started after {:.0?}", begun.elapsed());
    loop {
        let log = place.log(&order.run_id, 0).await.unwrap().bytes;
        let log = String::from_utf8_lossy(&log).into_owned();
        if log.contains("all said\n") && is_ready(place, order).await.unwrap() {
            println!("     it was ready after {:.0?}", begun.elapsed());
            print!("{log}");
            return log;
        }
        assert!(
            begun.elapsed() < Duration::from_secs(1800),
            "not ready: {log}"
        );
        tokio::time::sleep(Duration::from_secs(1)).await;
    }
}

/// The machines of orders that are on this Mac.
fn machines(state: &Path) -> Vec<String> {
    let entries = std::fs::read_dir(state.join("tart/vms")).unwrap();
    let names = entries.map(|e| e.unwrap().file_name().into_string().unwrap());
    let of_orders = |n: &String| {
        ["iogridd-android-", "iogridd-ios-"]
            .iter()
            .any(|p| n.starts_with(p))
    };
    names.filter(of_orders).collect()
}

fn number(command: &mut Command) -> u64 {
    let out = command.output().unwrap().stdout;
    String::from_utf8(out).unwrap().trim().parse().unwrap()
}

#[tokio::test]
#[ignore = "real-mac.sh starts it, on a real Mac"]
async fn programs_run_on_this_mac() {
    let state = PathBuf::from(std::env::var("REAL_MAC_STATE").unwrap());
    let tart = std::env::var("REAL_MAC_TART").unwrap();
    // Addresses of this Mac and of the router, as this home knows them.
    let own = std::env::var("REAL_MAC_ADDRESS").unwrap();
    let router = std::env::var("REAL_MAC_ROUTER").unwrap();
    assert_eq!(machines(&state), [""; 0], "somebody uses this Mac");
    let sysctl = |name: &str| number(Command::new("/usr/sbin/sysctl").args(["-n", name]));
    let host = Host {
        memory_gb: sysctl("hw.memsize") >> 30,
        cpus: usize::try_from(sysctl("hw.ncpu")).unwrap(),
    };
    let settings = Settings::new(state.clone(), 1, 1, 20, host)
        .with_android(true)
        .seen_from_outside(|| Ok(vec![]), false);
    let runner = Arc::new(runner_for(RunnerChoice::Off, &settings).unwrap());
    let place = TartPlace::beside(&runner).unwrap();
    let mut looks = Looks { bad: 0 };
    let offer = place.offer().await.unwrap();
    println!("     {} GB of memory: {offer:?}", host.memory_gb);

    // Something listens on this Mac, and maybe on the router.
    let listener = TcpListener::bind("0.0.0.0:0").unwrap();
    let ours = format!("{own}:{}", listener.local_addr().unwrap().port());
    let of_the_router = [80, 443, 53].map(|port| format!("{router}:{port}"));
    let mut closed = vec![ours];
    closed.extend(of_the_router.into_iter().filter(|a| {
        let address = a.parse().unwrap();
        TcpStream::connect_timeout(&address, Duration::from_secs(2)).is_ok()
    }));
    let world = "1.1.1.1:443".to_string();
    let all: Vec<String> = closed.iter().chain([&world]).cloned().collect();

    // 1. Without any network.
    let first = order('a', LOOKS, PORT, &all, false);
    let log = runs(&place, &first).await;
    for address in &all {
        let what = format!("without internet {address} is closed");
        looks.at(log.contains(&format!("{address} closed\n")), &what);
    }
    let [name] = &machines(&state)[..] else {
        panic!("{:?}", machines(&state));
    };
    // The machine around it has none either.
    let script = "exec 3<>/dev/tcp/1.1.1.1/443";
    let out = Command::new(&tart)
        .args(["exec", name, "timeout", "10", "bash", "-c", script])
        .env("TART_HOME", state.join("tart"))
        .status();
    looks.at(!out.unwrap().success(), "its machine reaches nothing");
    let memory = format!("memory {}\n", MEMORY_MIB << 20);
    looks.at(log.contains(&memory), "it has the memory of its order");
    let processors = log.contains("processors 100000 100000\n");
    looks.at(processors, "it has the processor of its order");
    looks.at(
        log.contains("processes 4096\n"),
        "its processes have a limit",
    );
    let disk = log.lines().find_map(|l| l.strip_prefix("disk "));
    let disk: u64 = disk.and_then(|d| d.parse().ok()).unwrap_or(u64::MAX);
    looks.at(disk < 2100 << 20, "its disk has an end");
    looks.at(get(&place, &first, "/").await == "hello\n", "it answers");
    let mut took = Vec::new();
    for _ in 0..20 {
        let begun = Instant::now();
        get(&place, &first, "/").await;
        took.push(begun.elapsed());
    }
    took.sort();
    let (middle, longest) = (took[10], took[19]);
    let what = format!("a request takes {middle:.0?}, and {longest:.0?} at most");
    looks.at(middle < Duration::from_secs(1), &what);
    let begun = Instant::now();
    let big = get(&place, &first, "/big").await;
    let whole = big.len() == 8_000_000 && big.iter().all(|b| *b == b'x');
    let what = format!("8 MB come whole, in {:.1?}", begun.elapsed());
    looks.at(whole, &what);
    let ten = Duration::from_secs(10);
    place.stop(&first.run_id, ten).await.unwrap();
    let exit = place.ended(&first.run_id).await.unwrap();
    looks.at(exit.code == 7, "it hears that it has to end");
    place.clean(&first.run_id).await.unwrap();
    looks.at(machines(&state).is_empty(), "nothing of it is left");

    // 2. With the internet, and still not with this home.
    let second = order('b', LOOKS, PORT, &all, true);
    let log = runs(&place, &second).await;
    let open = log.contains(&format!("{world} open\n"));
    looks.at(open, "with internet it reaches the internet");
    for address in &closed {
        let what = format!("with internet {address} is closed");
        looks.at(log.contains(&format!("{address} closed\n")), &what);
    }
    place.clean(&second.run_id).await.unwrap();

    // 3. The two other ends.
    for (run, script, code, memory, what) in [
        ('c', "exit 3", 3, false, "it ends with its own code"),
        (
            'd',
            "exec tail /dev/zero",
            137,
            true,
            "too much memory ends it, and is named",
        ),
    ] {
        let order = order(run, script, 0, &[], false);
        place.prepare(&order).await.unwrap();
        place.start(&order).await.unwrap();
        let exit = place.ended(&order.run_id).await.unwrap();
        looks.at((exit.code, exit.memory) == (code, memory), what);
        place.clean(&order.run_id).await.unwrap();
    }
    looks.at(machines(&state).is_empty(), "nothing is left at the end");
    assert_eq!(looks.bad, 0, "not all is good");
}
