//! The Linux machine for Android orders (ADR 0007, and `docs/contracts/builds-v1`,
//! section 5): how its image is made on this Mac, what each machine gets when it starts,
//! and Google's kit, which each machine fetches for itself.
//!
//! The image is Debian 13 with Java, Node, Docker and Android from its open sources. It is
//! made here and never handed on. All that does not come from Debian's own signed packages
//! is known by its checksum.

use std::sync::Mutex;
use std::time::Duration;

use tokio::time::Instant;
use uuid::Uuid;

use crate::images::{gb, in_words, taken, vms_of_builds, Broken, Image, Images, Record, Report};
use crate::logs::Masker;
use crate::mac;
use crate::make::Step;
use crate::place::Place;
use crate::platform::Platform;
use crate::scripts::sh_quote;
use crate::tart::lock;

/// What an order calls the image, and what a Mac says that it has. It is the name of this
/// machine in the contract and no version: services and Macs are never new at the same moment,
/// and a Mac gets orders only for a name that both know. So it stays, number and all.
pub(crate) const NAME: &str = "iogrid-android:1";
/// Stands in the record of each image as its `recipe`. Programs up to 0.1.5 go by it, so a Mac
/// that goes back to one of them builds on with the image that is there.
pub(crate) const NUMBER: u32 = 1;
/// The version of the recipe. It goes up with each change that the images which are there need
/// too, also with another [`BASE`]. Each Mac then makes its image anew when no build runs, and
/// uses the older one until the new one is ready. Nobody else knows this number.
pub(crate) const RECIPE: u32 = 2;
/// The base: Debian 13 for arm64 with the program that `tart exec` talks to.
pub(crate) const BASE: &str = "ghcr.io/cirruslabs/debian@sha256:\
                               7d7855c19080efc45dbc16fc306b330cffa33325afb1db1cbafe074ce2b25ea2";
/// Android 14 from its open sources (redroid 14.0.0_64only-240527, for arm64), from
/// whichever of the two answers. Not 15, whose screen ends with a video, and not 16, which
/// does not start without a graphics card.
const PHONE: &str = "sha256:46478a567194aed24cd0877d4434a9e58b534d4aad30931eb21999a52f2ce131";
const PHONE_FROM: &str = "docker.io/redroid/redroid mirror.gcr.io/redroid/redroid";
/// What the contract calls it in the machine.
const PHONE_NAME: &str = "iogrid-android-phone:14";
/// Space that a finished image takes (4,355 MB on a real Mac), and the most that is needed on the way, in GB.
pub(crate) const GB: u64 = 5;
pub(crate) const MOST_GB: u64 = 12;
/// The disk that a build sees, in GB as Tart counts them, and what Linux reports of it at
/// least once it has grown, in KB. It takes only what is on it.
const DISK: &str = "60";
const DISK_KB: &str = "50000000";
/// Apple's Rosetta, as Tart lends it to a Linux machine under this name.
pub(crate) const ROSETTA: &str = "--rosetta=rosetta";

/// Where the image has the program of the phone, with the files beside it.
const PHONE_PROGRAM: &str = "/opt/iogrid-phone";
/// Our own archive with that program (`demo-device/kit-android.sh --phone`). A release puts it
/// beside itself and is built with these two; every other build has a phone that says so.
const PHONE_URL: Option<&str> = option_env!("IOGRID_PHONE_URL");
const PHONE_SHA256: Option<&str> = option_env!("IOGRID_PHONE_SHA256");
const _: () = assert!(
    PHONE_URL.is_some() == PHONE_SHA256.is_some(),
    "IOGRID_PHONE_URL and IOGRID_PHONE_SHA256 belong together"
);

/// How long Google's kit may take, about 140 MB. The customer does not pay for it.
const KIT_LIMIT: Duration = Duration::from_secs(20 * 60);

/// A file from the internet that is known by its checksum, and where it goes.
#[derive(Debug, Clone)]
pub(crate) struct Archive {
    pub(crate) folder: String,
    pub(crate) sha256: String,
    pub(crate) address: String,
}

fn archive(folder: &str, sha256: &str, address: &str) -> Archive {
    Archive {
        folder: folder.into(),
        sha256: sha256.into(),
        address: address.into(),
    }
}

/// Google's kit: what is fetched, and which licence we have accepted.
#[derive(Debug, Clone)]
pub(crate) struct Kit {
    /// Google's list, in which the text of the licence is.
    pub(crate) list: String,
    /// Checksum of that text, as Google's own tool counts it and as `licenses/` holds it.
    pub(crate) licence: String,
    /// Folders in the kit.
    pub(crate) parts: Vec<Archive>,
}

/// What a machine gets. A test has its own.
#[derive(Debug, Clone)]
pub(crate) struct Linux {
    /// Stands before each absolute path, as a word of the shell.
    pub(crate) root: String,
    /// Tools that Debian 13 does not have in the version that Android builds want.
    pub(crate) tools: Vec<Archive>,
    pub(crate) kit: Kit,
    /// The program `iogrid-phone` of an image that has none.
    pub(crate) phone: String,
}

impl Default for Linux {
    fn default() -> Self {
        // The stand-in for a Linux machine has its system in its home folder.
        let stand_in = cfg!(feature = "stand-in-mac");
        let phone = PHONE_URL.zip(PHONE_SHA256);
        let phone = phone.map(|(address, sha256)| archive(PHONE_PROGRAM, sha256, address));
        let mut linux = Self {
            root: if stand_in { "$HOME/root" } else { "" }.into(),
            // The sums are those of the makers, read on 25 December 2026: the file
            // `.sha256.txt` beside the first and SHASUMS256.txt beside the second.
            tools: vec![
                archive(
                    "/opt/java-17",
                    "1d808f4b558e9de63d8ba3ead21ffc8b9de204894eff3c19d52c1480aa17cc58",
                    "https://github.com/adoptium/temurin17-binaries/releases/download/\
                     jdk-17.0.21.1%2B2/OpenJDK17U-jdk_aarch64_linux_hotspot_17.0.21.1_2.tar.gz",
                ),
                archive(
                    "/opt/node-22",
                    "2c80687029b236cb3db838be270e061391b6cee0bf32ac9aa303a3f15c405152",
                    "https://nodejs.org/dist/v22.24.0/node-v22.24.0-linux-arm64.tar.xz",
                ),
            ],
            kit: Kit::default(),
            phone: include_str!("../android/iogrid-phone").into(),
        };
        linux.tools.extend(phone);
        linux
    }
}

impl Default for Kit {
    /// Google publishes only SHA-1 and size, in its list. These sums are of the files that
    /// have both (25 December 2026).
    fn default() -> Self {
        let google = |file: &str| format!("https://dl.google.com/android/repository/{file}");
        Self {
            list: google("repository2-3.xml"),
            // `android-sdk-license`, the text of January 16, 2019.
            licence: "24333f8a63b6825ea9c5514f83c2829b004d1fee".into(),
            parts: vec![
                archive(
                    "platform-tools",
                    "214548146cadb2ca3508143d8a1d4be4c59de5bb837253e3ede89ed74cf450d1",
                    &google("platform-tools_r37.0.3-linux.zip"),
                ),
                archive(
                    "platforms/android-36",
                    "37607369a28c5b640b3a7998868d45898ebcb777565a0e85f9acf36f29631d2e",
                    &google("platform-36_r02.zip"),
                ),
                archive(
                    "build-tools/36.0.0",
                    "5d9ac77fb6ff43d9da518a337b4fcf8f9097113df531d99ccefe80ef7ce8250b",
                    &google("build-tools_r36_linux.zip"),
                ),
            ],
        }
    }
}

/// One line for each: folder, checksum, address.
fn lines(archives: &[Archive]) -> String {
    let line = |a: &Archive| format!("{} {} {}\n", a.folder, a.sha256, a.address);
    archives.iter().map(line).collect()
}

/// Begins each script. `put` writes a file of the system.
fn begin(linux: &Linux) -> String {
    format!(
        "set -euo pipefail\nroot=\"{}\"\n\
         put() {{ # <file>\n\
           sudo -n mkdir -p \"$(dirname \"$root$1\")\"\n\
           sudo -n tee \"$root$1\" > /dev/null\n\
         }}\n",
        linux.root
    )
}

impl Linux {
    /// `iogrid-kit`, with the addresses and sums of this program in it.
    fn kit_program(&self) -> String {
        format!(
            "#!/bin/bash\nlist={}\nlicence={}\nparts={}\n{}",
            sh_quote(&self.kit.list),
            sh_quote(&self.kit.licence),
            sh_quote(&lines(&self.kit.parts)),
            include_str!("../android/iogrid-kit"),
        )
    }

    /// What every machine needs once it answers: name servers, for the one it gets by
    /// itself is this Mac, which it may not reach; Rosetta; and our programs with the file for
    /// Gradle, those of this version and not those of the day on which the image was made.
    pub(crate) fn set_up(&self) -> String {
        let program = |name: &str, text: &str| {
            format!(
                "sudo -n rm -f \"$root/usr/local/bin/{name}\" # it may be a link\n\
                 printf '%s' {} | put /usr/local/bin/{name}\n\
                 sudo -n chmod 755 \"$root/usr/local/bin/{name}\"\n",
                sh_quote(text)
            )
        };
        [
            begin(self).as_str(),
            SET_UP,
            &program("iogrid-kit", &self.kit_program()),
            &program("iogrid-phone", &self.phone),
            &phone_link(),
            &program("iogrid-hermesc", HERMES),
            &GRADLE.replace("{text}", &sh_quote(FOR_GRADLE)),
        ]
        .concat()
    }

    /// The steps of the recipe.
    fn steps(&self) -> Vec<Step> {
        let step = |id, what: &str, loads, script: &str| Step {
            id,
            what: what.into(),
            script: [
                begin(self).as_str(),
                if loads { INTERNET } else { "" },
                script,
            ]
            .concat(),
            loads,
            since: 0,
        };
        let tools = TOOLS.replace("{tools}", &sh_quote(&lines(&self.tools)));
        let places = PLACES.replace("{root}", &self.root);
        let disk = DISK_GROWS.replace("{kb}", DISK_KB);
        // This machine started before the program was in it.
        let first_start = [&phone_link(), FIRST_START].concat();
        let phone = PHONE_IMAGE
            .replace("{from}", PHONE_FROM)
            .replace("{digest}", PHONE)
            .replace("{name}", PHONE_NAME);
        vec![
            step("packages", "the packages of Debian", true, PACKAGES),
            step("disk", "the larger disk", false, &disk),
            step(
                "tools",
                "Java 17, Node 22 and what else has a sum",
                true,
                &tools,
            ),
            step("places", "the places for a build", false, &places),
            step("phone", "Android from its open sources", true, &phone),
            step(
                PHONE_STEP,
                "the first start of the phone",
                false,
                &first_start,
            ),
            step("tidy", "tidying up", false, TIDY),
        ]
    }
}

/// The names must not come from the home's router either: Softnet closes the way to it. Then
/// Rosetta: Linux starts each program for Intel with it.
const SET_UP: &str = r#"
printf '[Resolve]\nDNS=1.1.1.1 9.9.9.9\nDomains=~.\n' | put /etc/systemd/resolved.conf.d/iogrid.conf
sudo -n systemctl try-restart systemd-resolved || true
sudo -n rm -f "$root/etc/resolv.conf" # it may be a link
printf 'nameserver 1.1.1.1\nnameserver 9.9.9.9\n' | put /etc/resolv.conf

at="$root/mnt/rosetta" kernel="$root/proc/sys/fs/binfmt_misc"
if ! mountpoint -q "$at"; then
  sudo -n mkdir -p "$at"
  sudo -n mount -t virtiofs rosetta "$at" || { echo "Rosetta is not in the machine" >&2; exit 1; }
fi
if ! [ -e "$kernel/rosetta" ]; then
  [ -e "$kernel/register" ] || sudo -n mount -t binfmt_misc binfmt_misc "$kernel"
  printf '%s' ':rosetta:M::\x7fELF\x02\x01\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x02\x00\x3e\x00:\xff\xff\xff\xff\xff\xfe\xfe\x00\xff\xff\xff\xff\xff\xff\xff\xff\xfe\xff\xff\xff:'"$at"'/rosetta:CF' |
    sudo -n tee "$kernel/register" > /dev/null || { echo "Linux does not take Rosetta" >&2; exit 1; }
fi
"#;

/// The phone of the image, when it has one, in the place of the text that says there is none. It
/// finds its files beside itself.
fn phone_link() -> String {
    format!(
        "phone=\"$root{PHONE_PROGRAM}/iogrid-phone\"\n\
         [ ! -x \"$phone\" ] || sudo -n ln -sfn \"$phone\" \"$root/usr/local/bin/iogrid-phone\"\n"
    )
}

/// Finds Hermes' compiler for the plugin of React Native, which knows none for Linux on arm64.
const HERMES: &str = include_str!("../android/iogrid-hermesc");
/// Names that program to the plugin, for a project that names none.
const FOR_GRADLE: &str = include_str!("../android/iogrid.gradle");

/// The folder that Gradle reads before each build of this user, whatever the project.
const GRADLE: &str = r#"
mkdir -p ~/.gradle/init.d
printf '%s' {text} > ~/.gradle/init.d/iogrid.gradle
"#;

/// Before a step that loads something, or the owner would read what a program makes of an
/// empty answer.
const INTERNET: &str = r#"
for host in deb.debian.org github.com; do
  getent hosts "$host" > /dev/null || {
    echo "no internet in the virtual machine: $host is not found" >&2; exit 1
  }
done
"#;

/// Google's programs for Intel want the plain libraries for it (`:amd64`). npm packages with a
/// part in C or C++ are compiled in the machine if their maker has nothing ready for arm64:
/// `node-gyp` wants `make`, `g++` and Python, as an iPhone machine has them from Xcode. The
/// machine lives for one order, so it looks for no updates of itself.
const PACKAGES: &str = r#"
sudo -n systemctl disable --now apt-daily.timer apt-daily-upgrade.timer unattended-upgrades.service > /dev/null 2>&1 || true
packages() {
  sudo -n env DEBIAN_FRONTEND=noninteractive apt-get -qq -o DPkg::Lock::Timeout=120 -o Acquire::Retries=3 "$@"
}
sudo -n dpkg --add-architecture amd64
packages update
packages install -y --no-install-recommends \
  adb apksigner ca-certificates cloud-guest-utils curl docker-cli docker.io e2fsprogs file g++ git \
  iptables jq make openssh-client perl procps python3 unzip xz-utils zip \
  libc6:amd64 libgcc-s1:amd64 libstdc++6:amd64 zlib1g:amd64
"#;

const DISK_GROWS: &str = r#"
part="$(findmnt -no SOURCE /)"
read -r disk number <<< "$(lsblk -nro PKNAME,PARTN "$part")"
sudo -n growpart "/dev/$disk" "$number" || [ $? = 1 ] # 1: it is as large already
sudo -n resize2fs "$part"
[ "$(df -Pk / | awk 'NR == 2 { print $2 }')" -ge {kb} ] || { df -Pk / >&2; exit 1; }
"#;

const TOOLS: &str = r#"
while read -r folder sum address; do
  curl -fsSL --proto '=https' --proto-redir '=https' --retry 3 --connect-timeout 20 \
    --speed-time 60 --speed-limit 10000 -o archive "$address"
  if [ "$(sha256sum < archive | cut -d ' ' -f 1)" != "$sum" ]; then
    echo "this is not the file that iogrid knows: $address" >&2; exit 1
  fi
  sudo -n rm -rf "$root$folder"
  sudo -n mkdir -p "$root$folder"
  sudo -n tar -xf archive -C "$root$folder" --strip-components=1 --no-same-owner
  # `npm install -g` writes there.
  sudo -n chown -R "$(id -u):$(id -g)" "$root$folder"
  rm -f archive
done < <(printf '%s' {tools})
"#;

/// Every shell of a build reads the first file. The kit itself comes later, into the empty
/// folder.
///
/// Nobody signs in here: the base has a password that everybody knows, and an app in the phone
/// could try it. What a build has in /tmp lies on the disk, and not in the memory that its order
/// has asked for. When a program of a build takes too much of that, Linux ends the program; by
/// itself systemd would then end the whole service through which we speak to the machine.
const PLACES: &str = r#"
sudo -n systemctl mask --now ssh.service ssh.socket
sudo -n systemctl mask tmp.mount
printf '[Service]\nOOMPolicy=continue\n' | put /etc/systemd/system/tart-guest-agent.service.d/iogrid.conf
put /etc/profile.d/iogrid.sh << 'END'
export IOGRID_PLATFORM=android JAVA_HOME="{root}/opt/java-17"
export ANDROID_HOME="{root}/opt/android-kit" ANDROID_SDK_ROOT="{root}/opt/android-kit"
export ANDROID_SERIAL=127.0.0.1:5555
export PATH="{root}/opt/java-17/bin:{root}/opt/node-22/bin:{root}/usr/local/bin:$PATH"
END
sudo -n mkdir -p "$root/opt/android-kit"
sudo -n chown "$(id -u):$(id -g)" "$root/opt/android-kit"
"#;

/// Docker compares the checksum. `binder` is what the programs of Android talk through; from
/// now on it is there with each start.
const PHONE_IMAGE: &str = r#"
printf 'options binder_linux devices=binder,hwbinder,vndbinder\n' | put /etc/modprobe.d/iogrid.conf
printf 'binder_linux\n' | put /etc/modules-load.d/iogrid.conf
printf 'KERNEL=="binder|hwbinder|vndbinder", MODE="0666"\n' | put /etc/udev/rules.d/90-iogrid.rules
sudo -n udevadm control --reload
sudo -n usermod -aG docker "$(id -un)"
sudo -n systemctl enable --now docker
for from in {from}; do
  if sudo -n docker pull -q "$from@{digest}"; then
    sudo -n docker tag "$from@{digest}" {name}
    exit 0
  fi
done
echo "Android could not be fetched" >&2
exit 1
"#;

/// The name of the step in which the phone starts for the first time.
const PHONE_STEP: &str = "first-start";

/// Android prepares itself in its first start, so that each later one is quick. Builds need
/// no phone, so one that does not start costs no image: the owner reads why.
const FIRST_START: &str = r#"
why=
sudo -n modprobe binder_linux devices=binder,hwbinder,vndbinder || why="this Linux has no binder"
# A new shell: this one began before its account was let to Docker.
phone() { sudo -n -iu "$(id -un)" "$root/usr/local/bin/iogrid-phone" "$@"; }
if [ -z "$why" ]; then
  code=0
  phone start || code=$?
  case $code in
    0) phone picture "$PWD/phone.png" && [ -s phone.png ] || why="it shows no picture" ;;
    3) why="this version of iogridd brings none" ;;
    5) why="an app could reach the machine through it" ;;
    *) why="it does not start: exit $code" ;;
  esac
  if [ $code != 3 ]; then
    phone stop || why="${why:-it does not end}"
  fi
  rm -f phone.png
fi
echo "phone ${why:-is ready}"
"#;

const TIDY: &str = r#"
sudo -n apt-get clean
sudo -n rm -rf "$root"/var/lib/apt/lists/*
rm -rf ~/.cache ~/.npm ~/.bash_history
"#;

/// What a build finds in a copy of the image: all that the contract names, and a program for
/// Intel that runs. Google's kit comes after it.
const PROOF: &str = r#"
[ "$(id -u)" != 0 ]
java -version 2>&1 | grep -F '"17.'
node --version | grep '^v22\.'
git --version
adb version | sed -n 1p
apksigner --version
make --version | sed -n 1p
g++ --version | sed -n 1p
python3 --version
docker image inspect --format 'phone {{.Id}}' {name}
"$root/lib/x86_64-linux-gnu/libc.so.6" | sed -n 1p
[ -w "$ANDROID_HOME" ] && [ -z "$(ls -A "$ANDROID_HOME")" ]
"#;

/// A program of the kit for Intel, and what an order says about all of it.
const KIT_PROOF: &str = r#"
"$ANDROID_HOME/build-tools/36.0.0/aapt2" version 2>&1
[ -s "$ANDROID_HOME/licenses/android-sdk-license" ]
"#;

/// Why a machine did not get Google's kit.
#[derive(Debug, PartialEq, Eq)]
pub(crate) enum NoKit {
    /// Another try, here or elsewhere, may bring it.
    Away(String),
    /// Google gives something else than what this program knows.
    Other(String),
}

/// Let a machine fetch Google's kit. `line` gets what it says.
pub(crate) async fn fetch_kit(
    linux: &Linux,
    place: &Place,
    mut line: impl FnMut(&[u8]),
) -> Result<(), NoKit> {
    let script = format!("exec \"{}/usr/local/bin/iogrid-kit\"", linux.root);
    let no_secrets = Masker::default();
    let mut last = String::new();
    let run = place.run(&script, &no_secrets, |_, l| {
        let said = String::from_utf8_lossy(l).trim().to_string();
        if !said.is_empty() {
            last = said;
        }
        line(l);
    });
    let code = tokio::time::timeout(KIT_LIMIT, run).await;
    let code = code.unwrap_or_else(|_| Err(format!("not here after {}", in_words(KIT_LIMIT))));
    let kit = "Google's kit for Android";
    match code {
        Ok(0) => Ok(()),
        Ok(3 | 4) => Err(NoKit::Other(format!("{kit} is another one now: {last}"))),
        Ok(code) => Err(NoKit::Away(format!(
            "{kit} could not be fetched: exit {code}, {last}"
        ))),
        Err(why) => Err(NoKit::Away(format!("{kit} could not be fetched: {why}"))),
    }
}

/// Make the image, or go on with it.
pub(crate) async fn make(images: &Images, report: &Report) -> Result<Image, Broken> {
    let platform = Platform::Android;
    // Before anything that takes long.
    crate::make::blocked(images).await?;

    let making = platform.making();
    let folder = images.vm(making);
    let mut record = if let Some(record) = Record::read(&folder) {
        report.say("going on with the image that was begun");
        record
    } else {
        let what = "the base with Debian";
        let base = images.pull(platform, BASE, what, report).await?;
        let record = Record {
            platform,
            recipe: NUMBER,
            android_recipe: RECIPE,
            from: BASE.into(),
            ..Record::default()
        };
        record.write(&base)?;
        std::fs::rename(&base, &folder).map_err(|e| e.to_string())?;
        record
    };
    images.forget_downloads(platform).await?;

    let alone = images.place_for_the_making(report).await?;
    // No build runs now, so these are copies from a try that was killed.
    for name in vms_of_builds(&images.home) {
        let grace = crate::tart::STOP_GRACE;
        images.delete_vm(&images.home, &name, None, grace).await?;
    }
    let blocked = crate::make::blocked(images).await?;
    // Every build waits meanwhile, also those for the iPhone. What a step has done stays.
    let limit = images.limits.renewal;
    let work = async {
        in_the_vm(images, &blocked, &mut record, report).await?;
        prove(images, &blocked, report).await
    };
    let done = tokio::time::timeout(limit, work).await;
    done.unwrap_or_else(|_| {
        let limit = in_words(limit);
        Err(Broken::Off(format!(
            "the image was not ready after {limit}"
        )))
    })?;
    record.gb = gb(taken(folder.clone()).await);
    // As for the iPhone: its steps stay until it has its name.
    let mut image = images.settle(&folder, record)?;
    image.record.done.clear();
    let _ = image.record.write(&images.vm(&image.name));
    drop(alone);
    report.say(&format!(
        "the image for Android is ready: {} GB",
        image.record.gb
    ));
    Ok(image)
}

/// All steps that are not done yet.
async fn in_the_vm(
    images: &Images,
    blocked: &mac::Blocked,
    record: &mut Record,
    report: &Report,
) -> Result<(), Broken> {
    let making = Platform::Android.making();
    let (cpus, memory) = (images.cpus.to_string(), images.memory_mib.to_string());
    let set = [
        &["set", making, "--random-mac", "--disk-size", DISK][..],
        &["--cpu", &cpus, "--memory", &memory][..],
    ]
    .concat();
    images.call(&set, mac::ASK).await?;
    report.now("the Android image: starting its virtual machine");
    let mut run = images.run_vm(making, blocked, None).await?;
    let place = images.boots(making, &mut run).await?;
    for step in images.linux.steps() {
        if record.done.iter().any(|d| d == step.id) {
            continue;
        }
        let words = images
            .do_step(making, &place, &step, record, report)
            .await?;
        if step.id == PHONE_STEP {
            let phone = words.lines().find_map(|l| l.strip_prefix("phone "));
            record.slow = match phone {
                Some("is ready") => String::new(),
                other => other.unwrap_or("nobody knows how it is").into(),
            };
            if images.only_phones && !record.slow.is_empty() {
                // Nothing else is to run here. The next try begins with this step.
                record.done.retain(|d| d != PHONE_STEP);
                let why = std::mem::take(&mut record.slow);
                record.write(&images.vm(making))?;
                return Err(Broken::Off(format!("the phone in it does not work: {why}")));
            }
            record.write(&images.vm(making))?;
        }
    }
    // Not `tart stop`: what is written has to be on the disk.
    let end = "sudo -n /sbin/shutdown -h now";
    let _ = images.step(&place, end, report).await;
    images.ends(making, run).await;
    Ok(())
}

/// Does a build find all that it needs in a copy? Only then the image counts.
async fn prove(images: &Images, blocked: &mac::Blocked, report: &Report) -> Result<(), Broken> {
    report.now("the Android image: trying it in a copy");
    let making = Platform::Android.making();
    // The next start deletes it if this program is killed here.
    let copy = images.vm_name(Platform::Android, Uuid::new_v4());
    let name = copy.as_str();
    let clone = ["clone", making, name];
    images.call(&clone, crate::tart::CLONE_LIMIT).await?;
    let begun = Instant::now();
    let mut run = images.run_vm(name, blocked, None).await?;
    let tried = async {
        let place = images.boots(name, &mut run).await?;
        let after = crate::images::since(begun);
        report.say(&format!("a copy of it answers after {after}"));
        let proof = PROOF.replace("{name}", PHONE_NAME);
        let would_not = |words: String| Broken::Off(format!("a build would not work: {words}"));
        let script = [begin(&images.linux).as_str(), &proof].concat();
        let found = images.step(&place, &script, report).await?;
        found.map_err(would_not)?;
        if images.only_phones {
            return Ok(());
        }
        let said = Mutex::new(Vec::new());
        let kit = fetch_kit(&images.linux, &place, |l| lock(&said).push(l.to_vec())).await;
        for line in lock(&said).iter() {
            report.say(&format!("  {}", String::from_utf8_lossy(line).trim_end()));
        }
        kit.map_err(|why| images.no_kit(why))?;
        let kit = images.step(&place, KIT_PROOF, report).await?;
        kit.map(|_| ()).map_err(would_not)
    };
    let tried: Result<(), Broken> = tried.await;
    let grace = crate::tart::STOP_GRACE;
    images
        .delete_vm(&images.home, name, Some(run), grace)
        .await?;
    copy.forget();
    tried
}

impl Images {
    /// Remember a kit that is another one, and say how a job ends with it.
    fn no_kit(&self, why: NoKit) -> Broken {
        match why {
            NoKit::Away(why) => Broken::Off(why),
            NoKit::Other(why) => {
                self.kit_is_another_one(&why);
                Broken::ForGood(why)
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn everything_from_outside_has_its_sum() {
        let linux = Linux::default();
        let hexadecimal = |s: &str| s.bytes().all(|b| matches!(b, b'0'..=b'9' | b'a'..=b'f'));
        for a in linux.tools.iter().chain(&linux.kit.parts) {
            assert!(a.sha256.len() == 64 && hexadecimal(&a.sha256), "{a:?}");
            assert!(a.address.starts_with("https://"), "{a:?}");
            assert!(!a.address.contains(char::is_whitespace), "{a:?}");
            assert!(!a.folder.contains(char::is_whitespace), "{a:?}");
        }
        for part in &linux.kit.parts {
            let google = "https://dl.google.com/android/repository/";
            assert!(part.address.starts_with(google), "{part:?}");
        }
        for pinned in [BASE.split_once('@').unwrap().1, PHONE] {
            let sum = pinned.strip_prefix("sha256:").unwrap();
            assert!(sum.len() == 64 && hexadecimal(sum), "{pinned}");
        }
        assert_eq!(linux.kit.licence.len(), 40);
        let phone = linux.tools.iter().any(|t| t.folder == PHONE_PROGRAM);
        assert_eq!(phone, PHONE_URL.is_some());
    }

    #[test]
    fn a_script_holds_no_gap() {
        let linux = Linux::default();
        for step in linux.steps() {
            assert!(!step.script.contains("{root}"), "{}", step.id);
            for gap in ["{tools}", "{kb}", "{from}", "{digest}", "{name}"] {
                assert!(!step.script.contains(gap), "{gap} in {}", step.id);
            }
        }
    }
}
