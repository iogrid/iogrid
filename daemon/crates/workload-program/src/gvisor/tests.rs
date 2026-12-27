//! With pretended tools: what is asked of them, and what becomes of their answers. That gVisor locks a program
//! in is shown by `tests/real-linux.sh`, on a real computer with root.

use super::*;
use std::os::unix::fs::PermissionsExt;
use tokio::io::AsyncWriteExt;

const CTR: &str = r#"#!/bin/sh
d=$(dirname "$0")
echo "ctr $*" >> "$d/calls"
shift 4
for last; do :; done
case "$1 $2" in
"images ls") [ ! -f "$d/images" ] || cat "$d/images" ;;
"images pull")
  case $last in
  *missing*) echo "ctr: failed to resolve reference \"$last\": $last: not found" >&2; exit 1 ;;
  *away*) echo "ctr: dial tcp: lookup away: i/o timeout" >&2; exit 1 ;;
  esac
  echo "$last" >> "$d/images" ;;
"images rm") grep -vxF "$last" "$d/images" > "$d/images.new"; mv "$d/images.new" "$d/images" ;;
"images mount") mkdir -p "$last/etc"; echo "1 2 0:1 / $last ro - overlay overlay ro" >> "$d/proc/self/mountinfo" ;;
"images unmount") : > "$d/proc/self/mountinfo" ;;
"content get") cat "$d/content/$last" ;;
esac
exit 0
"#;

const RUNSC: &str = r#"#!/bin/sh
d=$(dirname "$0")
echo "runsc $*" >> "$d/calls"
case $1 in --root) root=$2; shift 2 ;; esac
while :; do
  case $1 in
  --overlay2) shift 2 ;;
  --log) log=$2; shift 2 ;;
  --*) shift ;;
  *) break ;;
  esac
done
what=$1; shift
case $what in
nvproxy) echo 550.90.12; echo 580.95.05 ;;
state) [ -f "$root/$1" ] || exit 128; echo '{"status":"running"}' ;;
kill) kill -s "${2#SIG}" "$(cat "$root/$1")" ;;
delete) rm -rf "$root/$2" "$d/group/run-$2" ;;
port-forward)
  case $4 in 81) exit 128 ;; esac
  echo "$2" > "$d/forward.new"; mv "$d/forward.new" "$d/forward"
  while [ ! -f "$d/forwarded" ]; do sleep 0.02; done ;;
run)
  id=$3; group=$d/group/run-$id; mkdir -p "$root"
  case $(cat "$2/config.json") in
  *'"/broken"'*)
    echo '{"msg":"running container: starting container: starting root container: failed to load /broken: no such file or directory","level":"error"}' > "$log"
    exit 128 ;;
  *'"/fault"'*)
    echo '{"msg":"running container: cannot set up cgroup for root: permission denied","level":"error"}' > "$log"
    exit 128 ;;
  *'"/greedy"'*) printf 'oom 1\noom_kill 1\n' > "$group/memory.events"; exit 137 ;;
  *'"/short"'*) echo out; echo err >&2; exit 3 ;;
  esac
  trap 'echo ending; exit 143' TERM
  case $(cat "$2/config.json") in *'"/deaf"'*) trap '' TERM ;; esac
  echo $$ > "$root/$id"
  echo started
  while [ ! -f "$group/cgroup.kill" ]; do sleep 0.02; done
  exit 137 ;;
esac
"#;

const NVIDIA_SMI: &str = r#"#!/bin/sh
d=$(dirname "$0")
echo "nvidia-smi $*" >> "$d/calls"
case $1 in
--query-gpu*) cat "$d/cards" ;;
--query-compute-apps*) [ ! -f "$d/apps" ] || cat "$d/apps" ;;
--gpu-reset) echo "GPU is in use" >&2; exit 255 ;;
esac
"#;

/// A pretended computer.
struct Computer {
    place: Arc<Gvisor>,
    d: PathBuf,
    _folder: tempfile::TempDir,
    _containerd: UnixListener,
}

fn put(at: PathBuf, text: &str) {
    fs::create_dir_all(at.parent().unwrap()).unwrap();
    fs::write(at, text).unwrap();
}

fn tool(at: &Path, text: &str) -> PathBuf {
    put(at.into(), text);
    fs::set_permissions(at, fs::Permissions::from_mode(0o755)).unwrap();
    at.into()
}

fn hex(c: char) -> String {
    format!("sha256:{}", c.to_string().repeat(64))
}

impl Computer {
    fn new() -> Self {
        let folder = tempfile::tempdir().unwrap();
        let d = folder.path().to_path_buf();
        put(d.join("proc/self/mountinfo"), "");
        put(
            d.join("proc/meminfo"),
            "MemTotal: 16777216 kB\nMemFree: 1 kB\nMemAvailable: 12582912 kB\n",
        );
        let own = Processor::of_this_computer().unwrap().word();
        let index = json!({"manifests": [
            {"digest": hex('0'), "platform": {"os": "linux", "architecture": "other"}},
            {"digest": hex('1'), "platform": {"os": "linux", "architecture": own}},
        ]});
        put(d.join("content").join(hex('a')), &index.to_string());
        put(
            d.join("content").join(hex('1')),
            &json!({"config": {"digest": hex('2')}}).to_string(),
        );
        let config = json!({"architecture": own, "config": {"Cmd": ["/serve"], "Env": ["LANG=C"]}});
        put(d.join("content").join(hex('2')), &config.to_string());
        let settings = Settings {
            runsc: tool(&d.join("runsc"), RUNSC),
            ctr: tool(&d.join("ctr"), CTR),
            containerd: d.join("containerd.sock"),
            disk: d.join("disk"),
            run: d.join("run"),
            group: d.join("group"),
            groups: d.clone(),
            network: "/run/netns/nowhere".into(),
            nvidia_smi: d.join("nvidia-smi"),
            nvidia_modprobe: d.join("nvidia-modprobe"),
            ldconfig: d.join("ldconfig"),
            dev: d.join("dev"),
            proc: d.join("proc"),
            sys: d.join("sys"),
            to_begin_mib: 0,
            keep_free_mib: 0,
        };
        Self {
            _containerd: UnixListener::bind(&settings.containerd).unwrap(),
            place: Arc::new(Gvisor::new(settings).unwrap()),
            d,
            _folder: folder,
        }
    }

    /// With a card of 12 GB and a driver that gVisor knows.
    fn with_a_card() -> Self {
        let it = Self::new();
        let d = &it.d;
        tool(&d.join("nvidia-smi"), NVIDIA_SMI);
        put(
            d.join("cards"),
            "GPU-1, 00000000:01:00.0, NVIDIA GeForce RTX 3060, 12288, 12000, 550.90.12\n",
        );
        put(
            d.join("proc/driver/nvidia/gpus/0000:01:00.0/information"),
            "Model: x\nDevice Minor: \t 3\n",
        );
        for device in ["nvidiactl", "nvidia-uvm", "nvidia3"] {
            put(d.join("dev").join(device), "");
        }
        put(d.join("lib/libcuda.so.1"), "cuda");
        let kind = if cfg!(target_arch = "aarch64") {
            "AArch64"
        } else {
            "x86-64"
        };
        let lib = d.join("lib/libcuda.so.1");
        let list = format!(
            "#!/bin/sh\necho '\tlibcuda.so.1 (libc6,{kind}) => {}'\n",
            lib.display()
        );
        tool(&d.join("ldconfig"), &list);
        it
    }

    fn calls(&self) -> String {
        fs::read_to_string(self.d.join("calls")).unwrap_or_default()
    }

    fn spec(&self, order: &Order) -> serde_json::Value {
        let at = self
            .d
            .join("run/runs")
            .join(order.run_id.as_str())
            .join("config.json");
        serde_json::from_str(&fs::read_to_string(at).unwrap()).unwrap()
    }

    /// Nothing of the run is left on it.
    fn is_clean(&self) {
        for part in ["disk/runs", "run/runs"] {
            assert_eq!(
                fs::read_dir(self.d.join(part)).unwrap().count(),
                0,
                "{part}"
            );
        }
        assert!(group::names(&self.d.join("group")).is_empty());
        assert_eq!(
            fs::read_to_string(self.d.join("proc/self/mountinfo")).unwrap(),
            ""
        );
        assert!(self.place.runs.lock().is_empty());
    }
}

fn order(run: char, more: serde_json::Value) -> Order {
    let mut order = json!({
        "run_id": run.to_string().repeat(32), "program_id": "p", "copy": 1,
        "image": format!("registry.example/web@{}", hex('a')), "image_mib": 1,
        "processor": Processor::of_this_computer().unwrap(), "cpus": 2, "memory_mib": 1024, "card_memory_mib": 0,
        "ends_after_secs": 0, "port": 8080, "settings": {"KEY": "very-secret"},
    });
    for (k, v) in more.as_object().unwrap() {
        order[k] = v.clone();
    }
    serde_json::from_value(order).unwrap()
}

/// Whether one of the files below this folder has the text in it.
fn is_in_a_file(folder: &Path, text: &str) -> bool {
    fs::read_dir(folder).unwrap().flatten().any(|e| {
        let at = e.path();
        if at.is_dir() {
            is_in_a_file(&at, text)
        } else {
            fs::read(&at).is_ok_and(|b| String::from_utf8_lossy(&b).contains(text))
        }
    })
}

#[tokio::test]
async fn a_program_from_its_image_to_the_last_trace() {
    let it = Computer::new();
    let place = &it.place;
    let first = place.offer().await.unwrap();
    // A quarter of 16 GB stays with the owner, and 12 GB are free, of which 1 GB stays free.
    assert_eq!(first.memory_mib, 11264);
    assert!(
        first.cpus >= 1 && first.card_memory_mib == 0 && !first.internet,
        "{first:?}"
    );

    let order = order('b', json!({"arguments": ["/serve", "--fast"]}));
    let run = &order.run_id;
    place.prepare(&order).await.unwrap();
    assert_eq!(place.offer().await.unwrap().memory_mib, 11264 - 1024);
    place.start(&order).await.unwrap();

    let spec = it.spec(&order);
    assert_eq!(spec["process"]["args"], json!(["/serve", "--fast"]));
    assert!(spec["process"]["env"]
        .as_array()
        .unwrap()
        .contains(&json!("KEY=very-secret")));
    assert_eq!(spec["process"]["noNewPrivileges"], true);
    let network = json!({"type": "network", "path": "/run/netns/nowhere"});
    assert!(spec["linux"]["namespaces"]
        .as_array()
        .unwrap()
        .contains(&network));
    assert_eq!(spec["linux"]["devices"], json!([]));
    assert_eq!(spec["linux"]["cgroupsPath"], format!("/group/run-{run}"));
    // The settings of the customer are neither on the disk nor on a command line.
    assert!(is_in_a_file(&it.d.join("run"), "very-secret"));
    assert!(!is_in_a_file(&it.d.join("disk"), "very-secret"));
    assert!(!it.calls().contains("very-secret"));
    let limit =
        |name: &str| fs::read_to_string(it.d.join(format!("group/run-{run}")).join(name)).unwrap();
    assert_eq!(limit("memory.max"), (1024u64 << 20).to_string());
    assert_eq!(limit("cpu.max"), "200000 100000");
    assert_eq!(limit("pids.max"), "4096");
    let calls = it.calls();
    // Half of 2 GB and the size of the image, once for /tmp and once for the rest.
    for wanted in [
        "--network=sandbox",
        "--directfs=false",
        "--host-uds=none",
        ",size=1074266112",
    ] {
        assert!(calls.contains(wanted), "{wanted}: {calls}");
    }

    assert_eq!(place.leftovers().await.unwrap(), std::slice::from_ref(run));
    place.stop(run, Duration::from_secs(5)).await.unwrap();
    assert_eq!(
        place.ended(run).await.unwrap(),
        Exit {
            code: 143,
            memory: false
        }
    );
    let log = place.log(run, 0).await.unwrap();
    assert_eq!(log.bytes, "started\nending\n");
    assert!(matches!(place.connect(run, 8080).await, Err(Trouble::Gone)));
    for _ in 0..2 {
        place.clean(run).await.unwrap();
    }
    it.is_clean();
    assert!(matches!(place.log(run, 0).await, Err(Trouble::Gone)));
    assert_eq!(place.offer().await.unwrap().memory_mib, 11264);

    // The image has stayed, and nobody fetches it again.
    place.prepare(&order).await.unwrap();
    assert_eq!(it.calls().matches(" images pull ").count(), 1);
}

#[tokio::test]
async fn what_goes_wrong_has_its_reason() {
    let it = Computer::new();
    let place = &it.place;
    let other = if cfg!(target_arch = "aarch64") {
        "amd64"
    } else {
        "arm64"
    };
    let missing = format!("registry.example/missing@{}", hex('a'));
    let away = format!("away.example/web@{}", hex('a'));
    for (more, is_the_image) in [
        (json!({"image": missing}), true),
        (json!({"image": "registry.example/web:1"}), true),
        (json!({"image": away}), false),
        (json!({"internet": true}), false),
        (json!({"processor": other}), false),
        (json!({"image_mib": 100_000}), false),
    ] {
        let order = order('c', more);
        let why = place.prepare(&order).await.unwrap_err();
        assert_eq!(matches!(why, Trouble::Image(_)), is_the_image, "{why}");
        assert_eq!(matches!(why, Trouble::Here(_)), !is_the_image, "{why}");
        place.clean(&order.run_id).await.unwrap();
        it.is_clean();
    }
    for (command, run) in [("/broken", 'd'), ("/fault", 'e')] {
        let order = order(run, json!({"arguments": [command]}));
        place.prepare(&order).await.unwrap();
        let why = place.start(&order).await.unwrap_err();
        assert_eq!(
            matches!(why, Trouble::Start(_)),
            command == "/broken",
            "{why}"
        );
        place.clean(&order.run_id).await.unwrap();
        it.is_clean();
    }
    for (command, run, exit) in [
        (
            "/short",
            'f',
            Exit {
                code: 3,
                memory: false,
            },
        ),
        (
            "/greedy",
            '1',
            Exit {
                code: 137,
                memory: true,
            },
        ),
    ] {
        let order = order(run, json!({"arguments": [command]}));
        place.prepare(&order).await.unwrap();
        place.start(&order).await.unwrap();
        assert_eq!(place.ended(&order.run_id).await.unwrap(), exit);
        if command == "/short" {
            let log = place.log(&order.run_id, 0).await.unwrap();
            assert_eq!(log.bytes, "out\nerr\n");
        }
        place.clean(&order.run_id).await.unwrap();
        it.is_clean();
    }
}

#[tokio::test]
async fn a_program_that_does_not_want_to_end_is_ended() {
    let it = Computer::new();
    let order = order('b', json!({"arguments": ["/deaf"]}));
    let run = &order.run_id;
    it.place.prepare(&order).await.unwrap();
    it.place.start(&order).await.unwrap();
    it.place
        .stop(run, Duration::from_millis(300))
        .await
        .unwrap();
    assert_eq!(it.place.ended(run).await.unwrap().code, 137);
    it.place.clean(run).await.unwrap();
    it.is_clean();

    // One that still runs, and one that a program before this one has left.
    it.place.prepare(&order).await.unwrap();
    it.place.start(&order).await.unwrap();
    it.place.runs.lock().clear();
    assert_eq!(
        it.place.leftovers().await.unwrap(),
        std::slice::from_ref(run)
    );
    it.place.clean(run).await.unwrap();
    it.is_clean();
}

#[tokio::test]
async fn a_request_comes_in_without_a_network() {
    let it = Computer::new();
    let order = order('b', json!({}));
    let run = &order.run_id;
    it.place.prepare(&order).await.unwrap();
    it.place.start(&order).await.unwrap();
    assert!(matches!(
        it.place.connect(run, 81).await,
        Err(Trouble::Here(_))
    ));

    let d = it.d.clone();
    let inside = tokio::spawn(async move {
        let socket = loop {
            match fs::read_to_string(d.join("forward")) {
                Ok(at) => break at.trim().to_string(),
                Err(_) => tokio::time::sleep(Duration::from_millis(10)).await,
            }
        };
        let mut way = UnixStream::connect(socket).await.unwrap();
        fs::write(d.join("forwarded"), "").unwrap();
        way.write_all(b"hello from inside").await.unwrap();
    });
    let mut way = it.place.connect(run, 8080).await.unwrap();
    let mut text = String::new();
    way.read_to_string(&mut text).await.unwrap();
    assert_eq!(text, "hello from inside");
    inside.await.unwrap();
    it.place.clean(run).await.unwrap();
    it.is_clean();
}

#[tokio::test]
async fn a_card_goes_to_one_program_and_comes_back_empty() {
    let it = Computer::with_a_card();
    let place = &it.place;
    let cards = place.cards().await.unwrap();
    assert_eq!((cards.len(), cards[0].cannot.as_str()), (1, ""));
    assert_eq!(place.offer().await.unwrap().card_memory_mib, 12000);
    // Two come at once. The one that gets it has it before its program runs.
    let first = order('b', json!({"card_memory_mib": 4096}));
    let second = order('c', json!({"card_memory_mib": 1}));
    let (one, other) = tokio::join!(place.prepare(&first), place.prepare(&second));
    one.unwrap();
    assert!(matches!(other, Err(Trouble::Here(_))), "{other:?}");
    assert_eq!(place.offer().await.unwrap().card_memory_mib, 0);
    place.start(&first).await.unwrap();
    assert_eq!(place.offer().await.unwrap().card_memory_mib, 0);
    let spec = it.spec(&first);
    let devices: Vec<_> = spec["linux"]["devices"]
        .as_array()
        .unwrap()
        .iter()
        .map(|d| &d["path"])
        .collect();
    assert_eq!(
        devices,
        ["/dev/nvidiactl", "/dev/nvidia-uvm", "/dev/nvidia3"]
    );
    let env = spec["process"]["env"].as_array().unwrap();
    for wanted in [
        "LD_LIBRARY_PATH=/usr/local/nvidia/lib",
        "NVIDIA_DRIVER_CAPABILITIES=compute,utility",
    ] {
        assert!(env.contains(&json!(wanted)), "{env:?}");
    }
    assert_eq!(
        fs::read_to_string(it.d.join("disk/driver/550.90.12/libcuda.so.1")).unwrap(),
        "cuda"
    );

    place.clean(&second.run_id).await.unwrap();
    place.clean(&first.run_id).await.unwrap();
    it.is_clean();
    assert_eq!(place.offer().await.unwrap().card_memory_mib, 12000);
    assert!(!it.calls().contains("--gpu-reset"));
}

#[tokio::test]
async fn a_card_that_is_not_empty_goes_to_nobody() {
    let it = Computer::with_a_card();
    let order = order('b', json!({"card_memory_mib": 4096}));
    it.place.prepare(&order).await.unwrap();
    it.place.start(&order).await.unwrap();
    put(it.d.join("apps"), "GPU-1, 4711\n");
    it.place.clean(&order.run_id).await.unwrap();
    assert!(it.calls().contains("nvidia-smi --gpu-reset -i GPU-1"));
    assert_eq!(it.place.offer().await.unwrap().card_memory_mib, 0);
    assert!(it.place.cards().await.unwrap()[0]
        .cannot
        .contains("restart"));
}

#[tokio::test]
async fn the_owner_reads_what_is_missing() {
    let mut it = Computer::with_a_card();
    put(
        it.d.join("cards"),
        "GPU-1, 00000000:01:00.0, NVIDIA GeForce RTX 3060, 12288, 12000, 545.1.1\n",
    );
    let cards = it.place.cards().await.unwrap();
    assert!(
        cards[0].cannot.contains("update the driver to 550.90.12"),
        "{cards:?}"
    );
    // The rest of the computer can be used all the same.
    assert_eq!(it.place.offer().await.unwrap().card_memory_mib, 0);
    put(
        it.d.join("cards"),
        "GPU-1, 00000000:01:00.0, NVIDIA GeForce GTX 1080, 8192, 8000, 550.90.12\n",
    );
    let cards = it.place.cards().await.unwrap();
    assert!(
        cards[0]
            .cannot
            .contains("does not use the graphics card NVIDIA GeForce GTX 1080"),
        "{cards:?}"
    );

    let place = Arc::get_mut(&mut it.place).unwrap();
    place.settings.to_begin_mib = u32::MAX;
    let why = place.offer().await.unwrap_err();
    assert!(why.contains("free disk space"), "{why}");
    place.settings.containerd = "/nowhere".into();
    assert!(place.offer().await.is_err());
}

#[test]
fn a_log_keeps_its_last_mib() {
    let mut tail = Tail::default();
    tail.add(b"first\n");
    assert_eq!(
        tail.from(0),
        Log {
            bytes: Bytes::from_static(b"first\n"),
            next: 6
        }
    );
    assert_eq!(
        tail.from(6),
        Log {
            bytes: Bytes::new(),
            next: 6
        }
    );
    tail.add(&vec![b'x'; LOG_KEPT]);
    let log = tail.from(2);
    assert_eq!((log.bytes.len(), log.next), (LOG_KEPT, LOG_KEPT as u64 + 6));
    assert!(tail.from(u64::MAX).bytes.is_empty());
}

#[tokio::test]
async fn the_oldest_image_goes_first_and_never_one_in_use() {
    let it = Computer::new();
    let names: Vec<_> = ["one", "two", "three"]
        .map(|n| format!("registry.example/{n}@{}", hex('a')))
        .into();
    for (name, run) in names.iter().zip(['1', '2', '3']) {
        let order = order(run, json!({"image": name}));
        it.place.prepare(&order).await.unwrap();
        if name != &names[0] {
            it.place.clean(&order.run_id).await.unwrap();
        }
    }
    assert!(it.place.forget_an_image().await);
    assert_eq!(
        it.place.images_here().await.unwrap(),
        [names[0].clone(), names[2].clone()]
    );
    assert!(it.place.forget_an_image().await);
    assert!(!it.place.forget_an_image().await);
    assert_eq!(it.place.images_here().await.unwrap(), [names[0].clone()]);
}
