//! With pretended tools: what is asked of them, and what becomes of their answers. That gVisor locks a program
//! in is shown by `tests/real-linux.sh`, on a real computer with root.

use super::registry::tests::{digest_of, Image, Shop, STANDS};
use super::*;
use bytes::Bytes;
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
  exit 99 ;; # it would follow a redirect wherever it leads
"images import")
  rm -rf "$d/in"; mkdir -p "$d/in" "$d/content"; tar -xf - -C "$d/in" || exit 98
  name=$(sed 's/.*"io.containerd.image.name":"\([^"]*\)".*/\1/' "$d/in/index.json")
  layer='ctr: failed to extract layer (application/vnd.oci.image.layer.v1.tar+zstd sha256:0) to overlayfs as "x"'
  case $name in
  *full*) echo "$layer: failed to write file /a: no space left on device" >&2; exit 1 ;;
  *worn*) echo "$layer: read /a: input/output error" >&2; exit 1 ;;
  *strange*) echo "$layer: something new" >&2; exit 1 ;;
  *garbled*) echo "$layer: archive/tar: invalid tar header" >&2; exit 1 ;;
  *many*) echo "10 1000" > "$d/files.new"; mv "$d/files.new" "$d/files"; exec sleep 60 ;;
  *large*) at=$d/disk/containerd/io.containerd.snapshotter; mkdir -p "$at"; fallocate -l 2300M "$at/layer"; exec sleep 60 ;;
  *waits*) while [ ! -f "$d/go" ]; do sleep 0.02; done ;;
  esac
  for part in "$d"/in/blobs/sha256/*; do cp "$part" "$d/content/sha256:${part##*/}"; done
  echo "$name" >> "$d/images" ;;
"content ls")
  # After so many answers all of it is gone.
  n=$(cat "$d/vanishes" 2>/dev/null || echo 99)
  [ "$n" = 0 ] && exit 0
  [ "$n" = 99 ] || echo $((n - 1)) > "$d/vanishes"
  ls "$d/content" 2>/dev/null ;;
"images rm") grep -vxF "$last" "$d/images" > "$d/images.new"; mv "$d/images.new" "$d/images" ;;
"images mount")
  if [ -e "$d/activated" ]; then echo "ctr: activate error: mount \"$last\": already exists" >&2; exit 1; fi
  how=ro
  case " $* " in *" --rw "*) how=rw ;; esac
  mkdir -p "$last/etc"; echo "1 2 0:1 / $last $how - overlay overlay $how" >> "$d/proc/self/mountinfo"
  touch "$d/lease" "$d/activated" ;;
"images unmount")
  # With --rm the lease goes at once and what hangs on it some time later.
  : > "$d/proc/self/mountinfo"; case " $* " in *" --rm "*) rm "$d/lease" ;; esac ;;
"leases rm")
  [ -e "$d/lease" ] || { echo "ctr: lease \"$last\": not found" >&2; exit 1; }
  rm "$d/lease" "$d/activated" ;;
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
  # It makes the places for its mounts in the image.
  if grep -q " ro - " "$d/proc/self/mountinfo"; then
    echo '{"msg":"running container: starting container: setting up network: the sandbox exited before the container started","level":"error"}' > "$log"
    exit 1
  fi
  case $(cat "$2/config.json") in
  *'"/broken"'*)
    echo '{"msg":"running container: starting container: starting root container: failed to load /broken: no such file or directory","level":"error"}' > "$log"
    exit 128 ;;
  *'"/fault"'*)
    echo '{"msg":"running container: cannot set up cgroup for root: permission denied","level":"error"}' > "$log"
    exit 1 ;;
  *'"/own128"'*) echo it was mine; exit 128 ;;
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
    shop: Shop,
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

/// What the file `files` beside the disk says.
fn files_beside(disk: &Path) -> io::Result<(u64, u64)> {
    let text = fs::read_to_string(disk.with_file_name("files"))?;
    let (free, all) = text.trim().split_once(' ').unwrap();
    Ok((free.parse().unwrap(), all.parse().unwrap()))
}

/// The registry has this one under many names.
fn image(repository: &str) -> String {
    Image::new(json!({})).name(repository)
}

impl Computer {
    fn new() -> Self {
        let folder = tempfile::tempdir().unwrap();
        let d = folder.path().to_path_buf();
        put(d.join("files"), "900 1000");
        put(d.join("proc/self/mountinfo"), "");
        put(
            d.join("proc/meminfo"),
            "MemTotal: 16777216 kB\nMemFree: 1 kB\nMemAvailable: 12582912 kB\n",
        );
        let its = Image::new(json!({}));
        let shop = Shop::new(move |_, path, _| match path {
            missing if missing.contains("missing") => (404, vec![], vec![]),
            away if away.contains("away") => (503, vec![], vec![]),
            path => match its.part(path).unwrap() {
                // The rest of a layer never comes.
                part if path.contains("slow") && !part.starts_with(b"{") => {
                    (200, vec![(STANDS, "1".into())], vec![7])
                }
                part => (200, vec![], part.clone()),
            },
        });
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
            patience: PATIENCE,
            files: files_beside,
            cpus: || 16,
        };
        Self {
            _containerd: UnixListener::bind(&settings.containerd).unwrap(),
            place: Arc::new(Gvisor::with(settings, shop.internet.clone()).unwrap()),
            shop,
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

    /// Prepares it meanwhile, and returns when that has come so far.
    async fn begins(&self, order: &Order, so_far: impl Fn(&Self) -> bool) -> Preparing {
        let (place, order) = (Arc::clone(&self.place), order.clone());
        let preparing = tokio::spawn(async move { place.prepare(&order).await });
        self.until(so_far).await;
        preparing
    }

    async fn until(&self, so_far: impl Fn(&Self) -> bool) {
        let wait = async {
            while !so_far(self) {
                tokio::time::sleep(Duration::from_millis(10)).await;
            }
        };
        tokio::time::timeout(Duration::from_secs(60), wait)
            .await
            .expect("it does not come so far");
    }

    /// So many files can still be made on its disk, of 1000.
    fn has_files_left(&self, many: u32) {
        put(self.d.join("files.new"), &format!("{many} 1000"));
        fs::rename(self.d.join("files.new"), self.d.join("files")).unwrap();
    }

    /// The registry was asked for a part of it.
    fn comes(&self, repository: &str) -> bool {
        let part = format!("/{repository}/blobs/");
        self.shop.asked.lock().iter().any(|a| a.contains(&part))
    }

    fn on_its_way(&self, order: &Order) -> Arc<Coming> {
        let run = self.place.run(&order.run_id).unwrap();
        Arc::clone(run.coming.as_ref().unwrap())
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
        assert!(!self.d.join("activated").exists());
        assert!(self.place.runs.lock().is_empty());
    }
}

type Preparing = tokio::task::JoinHandle<Result<(), Trouble>>;

/// Within a minute, where it would take hours.
async fn soon<T>(what: impl Future<Output = T>) -> T {
    let done = tokio::time::timeout(Duration::from_secs(60), what).await;
    done.expect("it takes too long")
}

fn has_given_way(done: Result<(), Trouble>) {
    let why = done.unwrap_err();
    assert!(
        matches!(&why, Trouble::Here(w) if w.contains("slower")),
        "{why}"
    );
}

fn order(run: char, more: serde_json::Value) -> Order {
    let mut order = json!({
        "run_id": run.to_string().repeat(32), "program_id": "p", "copy": 1,
        "image": image("web"), "image_mib": 1,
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
        first.cpus == 12 && first.card_memory_mib == 0 && !first.internet,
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
    let files = it.d.join("disk/runs").join(run.as_str()).join("image");
    assert!(files.join("its/data").is_dir());
    // The settings of the customer are neither on the disk nor on a command line.
    assert!(is_in_a_file(&it.d.join("run"), "very-secret"));
    assert!(!is_in_a_file(&it.d.join("disk"), "very-secret"));
    assert!(!it.calls().contains("very-secret"));
    let limit =
        |name: &str| fs::read_to_string(it.d.join(format!("group/run-{run}")).join(name)).unwrap();
    assert_eq!(limit("memory.high"), (1024u64 << 20).to_string());
    assert_eq!(limit("memory.max"), (1056u64 << 20).to_string());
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
    assert_eq!(it.calls().matches(" images import ").count(), 1);
    let asked = it.shop.asked.lock().len();
    assert_eq!(asked, 4, "an index, a manifest, and two parts");
    // Of another one that has its layers in common only its texts are fetched.
    place.clean(run).await.unwrap();
    let other = self::order('c', json!({"image": image("other")}));
    place.prepare(&other).await.unwrap();
    let asked = it.shop.asked.lock().split_off(asked);
    assert_eq!(asked.len(), 3, "{asked:?}");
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
    let other_digest = format!("registry.example/missing@{}", digest_of(b""));
    for (more, is_the_image) in [
        (json!({"image": other_digest}), true),
        (json!({"image": "registry.example/web:1"}), true),
        (json!({"image": image("away")}), false),
        (json!({"image": image("full")}), false),
        (json!({"image": image("worn")}), false),
        (json!({"image": image("strange")}), false),
        (json!({"image": image("garbled")}), true),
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
            "/own128",
            '2',
            Exit {
                code: 128,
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
    let names: Vec<_> = ["one", "two", "three"].map(image).into();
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

/// They go when the next one needs their place. If they were missing in the offer, no order would come any more
/// that is too large for the rest, and none would make them go.
#[tokio::test]
async fn images_that_nobody_uses_are_on_offer() {
    let it = Computer::new();
    let place = &it.place;
    let is_full = || {
        place.used_mib.store(SPACE_MIB, Relaxed);
        place.images_mib.store(SPACE_MIB, Relaxed);
    };
    let old = order('1', json!({"image": image("old")}));
    place.prepare(&old).await.unwrap();
    place.clean(&old.run_id).await.unwrap();
    is_full();
    assert_eq!(place.offer().await.unwrap().disk_mib, SPACE_MIB);

    // Of one in use it is not known what it takes, but the most is.
    place.used_mib.store(0, Relaxed);
    let used = order('2', json!({"image": image("used"), "image_mib": 1000}));
    place.prepare(&used).await.unwrap();
    is_full();
    let offer = place.offer().await.unwrap().disk_mib;
    assert_eq!(offer, SPACE_MIB - needs_mib(&used) - writes_mib(&used));

    place.clean(&used.run_id).await.unwrap();

    // One that is here already needs only what it writes, and no other goes for it.
    let again = order('3', json!({"image": image("old"), "image_mib": 1000}));
    place
        .used_mib
        .store(SPACE_MIB - writes_mib(&again), Relaxed);
    place.prepare(&again).await.unwrap();
    assert!(place.images_here().await.unwrap().contains(&used.image));

    // And what the offer says, it keeps.
    is_full();
    let next = order('4', json!({"image": image("next"), "image_mib": 1000}));
    assert!(needs_mib(&next) < place.offer().await.unwrap().disk_mib);
    place.prepare(&next).await.unwrap();
    assert!(!place.images_here().await.unwrap().contains(&used.image));
}

/// A stranger's registry can take its time, but only its own.
#[tokio::test]
async fn an_image_on_its_way_keeps_nobody_waiting() {
    let it = Computer::new();
    let slow = order('1', json!({"image": image("slow")}));
    let preparing = it.begins(&slow, |it| it.comes("slow")).await;
    let other = order('2', json!({}));
    soon(it.place.prepare(&other)).await.unwrap();
    // Both have what they were promised.
    let offer = it.place.offer().await.unwrap();
    assert_eq!(offer.memory_mib, 11264 - 2 * 1024);
    // Nothing is left of one that its customer stops.
    let folder = it.d.join("disk/coming").join(slow.run_id.as_str());
    assert!(folder.exists() && !preparing.is_finished());
    preparing.abort();
    assert!(preparing.await.unwrap_err().is_cancelled() && !folder.exists());
    // Nor of a service that was ended.
    put(folder.join("part"), "x");
    let internet = it.shop.internet.clone();
    let again = Gvisor::with(it.place.settings.clone(), internet).unwrap();
    assert!(!folder.exists());
    drop(again);
}

/// Nobody pays for it yet. So what its order holds is there for others as soon as it comes slower than over an
/// ordinary line.
#[tokio::test]
async fn a_late_image_holds_nothing_that_another_program_needs() {
    let it = Computer::with_a_card();
    let place = &it.place;
    // They all have the same parts. As if they had not:
    put(it.d.join("vanishes"), "0");
    let slow = |run, more: serde_json::Value| {
        let mut slow = json!({"image": image(&format!("slow{run}")), "memory_mib": 8000});
        slow.as_object_mut()
            .unwrap()
            .extend(more.as_object().unwrap().clone());
        order(run, slow)
    };
    let first = slow('1', json!({"card_memory_mib": 4096}));
    let preparing = it.begins(&first, |it| it.comes("slow1")).await;
    let offer = place.offer().await.unwrap();
    assert_eq!((offer.memory_mib, offer.card_memory_mib), (3264, 0));
    it.on_its_way(&first).is_up();
    let offer = place.offer().await.unwrap();
    assert_eq!((offer.memory_mib, offer.card_memory_mib), (11264, 12000));

    // One that fits beside it does not end it.
    let small = order('2', json!({}));
    soon(place.prepare(&small)).await.unwrap();
    assert!(!preparing.is_finished());
    let with_the_card = order('3', json!({"card_memory_mib": 1}));
    soon(place.prepare(&with_the_card)).await.unwrap();
    has_given_way(soon(preparing).await.unwrap());
    let offer = place.offer().await.unwrap();
    assert_eq!((offer.memory_mib, offer.card_memory_mib), (9216, 0));

    // The same for the memory and for the space. Of two the one goes that is late for longer.
    for (run, more) in [
        ('4', json!({"memory_mib": 9000})),
        ('5', json!({"image_mib": 1000})),
    ] {
        let mut one = slow('6', json!({}));
        let other = slow('7', json!({"memory_mib": 100}));
        if run == '5' {
            (one.memory_mib, one.image_mib) = (100, 1000);
            place.used_mib.store(SPACE_MIB - 13_000, Relaxed);
        }
        let first = it
            .begins(&one, |it| it.place.run(&one.run_id).is_ok())
            .await;
        it.on_its_way(&one).is_up();
        let second = it
            .begins(&other, |it| it.place.run(&other.run_id).is_ok())
            .await;
        it.on_its_way(&other).is_up();
        let needs_it = order(run, more);
        soon(place.prepare(&needs_it)).await.unwrap();
        has_given_way(soon(first).await.unwrap());
        assert!(!second.is_finished());
        second.abort();
        let _ = second.await;
        for run in [&one.run_id, &other.run_id, &needs_it.run_id] {
            place.clean(run).await.unwrap();
        }
    }
    for run in [&first, &small, &with_the_card] {
        place.clean(&run.run_id).await.unwrap();
    }
    it.is_clean();
}

#[tokio::test]
async fn a_late_image_that_comes_after_all_holds_its_place_again() {
    let it = Computer::new();
    let late = order('1', json!({"image": image("waits"), "memory_mib": 8000}));
    let imports = |it: &Computer| it.calls().contains(" images import ");
    let preparing = it.begins(&late, imports).await;
    it.on_its_way(&late).is_up();
    assert_eq!(it.place.offer().await.unwrap().memory_mib, 11264);
    put(it.d.join("go"), "");
    soon(preparing).await.unwrap().unwrap();
    assert_eq!(it.place.offer().await.unwrap().memory_mib, 3264);
    // One that was ordered a moment before that finds no place.
    let other = order('2', json!({"memory_mib": 8000}));
    let why = it.place.prepare(&other).await.unwrap_err();
    assert!(
        matches!(&why, Trouble::Here(w) if w.contains("not free any more")),
        "{why}"
    );
    it.place.start(&late).await.unwrap();
    for order in [&late, &other] {
        it.place.clean(&order.run_id).await.unwrap();
    }
    it.is_clean();
}

#[tokio::test]
async fn containerd_does_not_wait_for_one_that_is_late() {
    let it = Computer::new();
    let one = order('1', json!({"image": image("waits")}));
    let imports = |it: &Computer| it.calls().contains(" images import ");
    let first = it.begins(&one, imports).await;
    let other = order('2', json!({}));
    let second = it.begins(&other, |it| it.comes("web")).await;
    // The one that waits for its turn has no less time for that.
    let its = it.on_its_way(&other);
    let until = its.until();
    it.until(|_| its.until() > until + Duration::from_secs(1))
        .await;
    assert!(!first.is_finished() && !second.is_finished());
    it.on_its_way(&one).is_up();
    has_given_way(soon(first).await.unwrap());
    soon(second).await.unwrap().unwrap();
}

/// Otherwise one that has come fast and is made to unpack slowly would hold up all others for as long as it saved.
#[tokio::test]
async fn an_image_has_its_own_time_to_unpack() {
    let it = Computer::new();
    let one = order('1', json!({"image": image("waits"), "image_mib": 3200}));
    let turn = it.place.unpacking.lock().await;
    let preparing = it.begins(&one, |it| it.comes("waits")).await;
    let its = it.on_its_way(&one);
    its.more(Duration::from_secs(5000));
    drop(turn);
    it.until(|it| it.calls().contains(" images import ")).await;
    let left = its.until() - Instant::now();
    let most = PATIENCE + Duration::from_secs(100);
    assert!(
        left <= most && left > most - Duration::from_secs(60),
        "{left:?}"
    );
    put(it.d.join("go"), "");
    soon(preparing).await.unwrap().unwrap();
}

/// Many file systems have a fixed number of files, and an image can have millions that are empty.
#[tokio::test]
async fn no_image_takes_all_files_that_the_disk_can_have() {
    let it = Computer::new();
    let place = &it.place;
    let many = order('1', json!({"image": image("many")}));
    let why = soon(place.prepare(&many)).await.unwrap_err();
    assert!(
        matches!(&why, Trouble::Image(w) if w.contains("files")),
        "{why}"
    );

    // Together those that nobody uses can have too many. One goes with each question.
    it.has_files_left(900);
    for (run, name) in [('2', "one"), ('3', "two")] {
        let order = order(run, json!({"image": image(name)}));
        place.prepare(&order).await.unwrap();
        place.clean(&order.run_id).await.unwrap();
    }
    it.has_files_left(10);
    assert!(place.offer().await.unwrap_err().contains("file"));
    assert_eq!(place.images_here().await.unwrap(), [image("two")]);
    it.has_files_left(900);
    place.offer().await.unwrap();

    // Somebody else takes them, while an image comes and while one is unpacked: no image is at fault.
    for (run, name) in [('4', "slow"), ('5', "waits")] {
        it.has_files_left(60);
        let order = order(run, json!({"image": image(name)}));
        let so_far = |it: &Computer| match name {
            "slow" => it.comes("slow"),
            _ => it.calls().matches(" images import ").count() == 4,
        };
        put(it.d.join("vanishes"), "0");
        let preparing = it.begins(&order, so_far).await;
        it.has_files_left(40);
        let why = soon(preparing).await.unwrap().unwrap_err();
        assert!(
            matches!(&why, Trouble::Here(w) if w.contains("full")),
            "{name}: {why}"
        );
    }
}

#[tokio::test]
async fn an_image_for_two_programs_is_fetched_once() {
    let it = Computer::new();
    let (one, other) = (order('1', json!({})), order('2', json!({})));
    let (first, second) = tokio::join!(it.place.prepare(&one), it.place.prepare(&other));
    first.unwrap();
    second.unwrap();
    assert_eq!(it.shop.asked.lock().len(), 4);
    assert_eq!(it.calls().matches(" images import ").count(), 1);
}

/// They were there when the rest was fetched, and went with another image.
#[tokio::test]
async fn parts_that_vanish_are_fetched() {
    let it = Computer::new();
    let web = order('1', json!({}));
    it.place.prepare(&web).await.unwrap();
    it.place.clean(&web.run_id).await.unwrap();
    put(it.d.join("vanishes"), "1");
    let other = order('2', json!({"image": image("other")}));
    it.place.prepare(&other).await.unwrap();
    assert!(it.comes("other"));
}

/// Unpacked it is as large on every computer. This takes 2.3 GB on the disk for a moment.
#[tokio::test]
async fn an_image_that_is_larger_than_allowed_is_at_fault() {
    let it = Computer::new();
    let order = order('4', json!({"image": image("large"), "image_mib": 1}));
    let why = it.place.prepare(&order).await.unwrap_err();
    assert!(
        matches!(&why, Trouble::Image(w) if w.contains("2051 MB")),
        "{why}"
    );
}

/// With the containerd of the installer in the folder `IOGRID_CONTAINERD`, and images from the internet in
/// `IOGRID_IMAGES`. Without root it goes as far as to the first layer that containerd wants to mount.
#[tokio::test]
#[ignore = "needs the real containerd and the internet"]
async fn the_real_containerd_gets_images_and_asks_nobody() {
    let folder = tempfile::tempdir().unwrap();
    let d = folder.path();
    let host = crate::host::Host {
        tools: std::env::var_os("IOGRID_CONTAINERD").unwrap().into(),
        disk: d.join("disk"),
        run: d.join("run"),
        account: String::new(),
        server: "https://api.iogrid.org".into(),
        public_ip: None,
    };
    fs::create_dir_all(&host.run).unwrap();
    let _containerd = host.containerd().unwrap();
    let mut settings =
        Settings::of_the_service(&host.tools, &host.disk, &host.run, d.join("group"));
    settings.keep_free_mib = 1024;
    for _ in 0..100 {
        tokio::time::sleep(Duration::from_millis(100)).await;
        if UnixStream::connect(&settings.containerd).await.is_ok() {
            break;
        }
    }
    let an_order = |image: &str| order('5', json!({"image": image, "image_mib": 2000}));
    // As far as it goes without root: what a fetch that fails takes away stays here to be looked at.
    async fn fetch(place: &Gvisor, order: &Order) -> Result<(), Trouble> {
        let folder = tempfile::tempdir().unwrap();
        let mut registry = Registry::of(&place.internet, &order.image)?;
        let image = registry.look(&order.image, place.processor).await?;
        let coming = Coming::new(PATIENCE);
        place
            .bring(order, &mut registry, &image, folder.path(), &coming)
            .await?;
        place.unpack(order, &image, folder.path()).await
    }

    // A device at home, to which a registry sends whoever asks for the layer.
    let device = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
    device.set_nonblocking(true).unwrap();
    let way = format!("http://{}/restart?now=1", device.local_addr().unwrap());
    let its = Image::new(json!({"urls": [way]}));
    let (name, to) = (its.name("web"), way.clone());
    let shop = Shop::new(move |_, path, _| {
        if path.contains("/blobs/") {
            return (307, vec![("location", to.clone())], vec![]);
        }
        (200, vec![], its.part(path).unwrap().clone())
    });
    let place = Gvisor::with(settings.clone(), shop.internet.clone()).unwrap();
    let why = fetch(&place, &an_order(&name)).await.unwrap_err();
    println!("a redirect to a device at home: {why}");
    assert!(matches!(why, Trouble::Image(_)));
    assert!(place.images_here().await.unwrap().is_empty());
    let heard = device.accept();
    assert!(
        matches!(&heard, Err(e) if e.kind() == io::ErrorKind::WouldBlock),
        "{heard:?}"
    );

    // Names of the internet with such an address.
    let home = EgressGuard::new(&host.server, None);
    home.share(true);
    let place = Gvisor::new(settings, Arc::new(home)).unwrap();
    for host in [
        "127.0.0.1.nip.io",
        "10.0.0.7.nip.io",
        "169.254.169.254.nip.io",
    ] {
        let order = an_order(&format!("{host}/web@{}", digest_of(b"")));
        let why = fetch(&place, &order).await.unwrap_err();
        println!("{host}: {why}");
        assert!(matches!(&why, Trouble::Here(w) if w.contains("target_blocked")));
    }

    for image in std::env::var("IOGRID_IMAGES")
        .unwrap_or_default()
        .split_whitespace()
    {
        let order = an_order(image);
        let begin = Instant::now();
        let done = fetch(&place, &order).await;
        let took = begin.elapsed();
        println!(
            "{image}: {done:?} after {took:?}, {} MB",
            place.in_images_mib().await
        );
        match done {
            Ok(()) => {}
            Err(Trouble::Here(why)) if why.contains("operation not permitted") => {}
            Err(why) => panic!("{why}"),
        }
        assert!(place.images_here().await.unwrap().contains(&order.image));
        place.config(&order.image).await.unwrap();
    }
}
