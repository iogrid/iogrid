//! Making the image for builds on this Mac: a small base with macOS, the Mac's own
//! Xcode and the iOS platform from Apple, and nothing that no build needs. The
//! ready-made images with Xcode take 70 to 85 GB, more than most Macs have to spare.
//!
//! The work is done in a VM of its own, which is kept away from the home network like
//! that of a build. What a finished step has done stays: a job that broke off goes on
//! with the next step.

use std::path::{Path, PathBuf};
use std::sync::Mutex;
use std::time::Duration;

use tokio::process::Command;
use tokio::time::Instant;
use uuid::Uuid;

use crate::images::{
    gb, in_words, since, taken, vms_of_builds, Broken, Image, Images, Record, Report, NOT_STARTED,
};
use crate::logs::Masker;
use crate::mac::{self, output};
use crate::place::Place;
use crate::platform::{Platform, IPHONE_MIB};
use crate::tart::lock;
use crate::vm_host::Running;

/// The version of what an image is made of and how. It goes up with each change that the
/// images which are there need too: with another [`BASE`], or with a step that has the new
/// number in `since`. A Mac then makes its image again, and builds with the old one until
/// that is done.
///
/// 1: the libraries of iOS are in one file, and one iPhone has started once. 0 is
/// everything before.
pub(crate) const RECIPE: u32 = 1;
/// The base: macOS 26 with the program that `tart exec` talks to, Homebrew, Node and
/// Ruby.
pub(crate) const BASE: &str = "ghcr.io/cirruslabs/macos-tahoe-base@sha256:\
                               f747a1980f560701c3f91ea5559371df4d12d2ff78a4b0bf34ba2d48135bb51a";
/// The macOS in it.
const MACOS: u32 = 26;
/// The virtual machine in which it is made.
const MAKING: &str = Platform::Ios.making();
/// Space that a finished image takes, and the most that is needed on the way: Apple's
/// download of the platform lies beside the platform for a while.
pub(crate) const GB: u64 = 50;
pub(crate) const MOST_GB: u64 = 62;
/// The same for an image that is renewed: what the steps since [`RECIPE`] 0 write. The rest
/// it shares with the old one.
pub(crate) const RENEWED_GB: u64 = 12;
/// And for a ready-made one while somebody looks into a copy: what macOS writes in a start.
pub(crate) const LOOK_GB: u64 = 4;
/// The disk that a build sees, in GB as Tart counts them. It takes only what is on it.
const DISK: &str = "90";
/// What macOS reports of it at least, once it has grown to its size, in KB.
const DISK_KB: &str = "70000000";

/// Xcode has thousands of files to check.
const SIGNATURE_LIMIT: Duration = Duration::from_secs(1800);
/// What Apple's Xcode says of itself: from the App Store, or signed by its developers for
/// the page where they offer it. `anchor apple` alone is the mark of macOS itself, and no
/// Xcode has it.
const FROM_APPLE: &str = "(anchor apple generic and certificate \
    leaf[field.1.2.840.113635.100.6.1.9] exists or anchor apple generic and certificate \
    1[field.1.2.840.113635.100.6.2.6] exists and certificate \
    leaf[field.1.2.840.113635.100.6.1.13] exists and certificate leaf[subject.OU] = \
    \"59GAB85EFG\") and identifier \"com.apple.dt.Xcode\"";
/// The name of the last step.
const PHONE_STEP: &str = "simulator";
/// The last two, for a person.
const LIBRARIES_WHAT: &str = "preparing the libraries of iOS";
const PHONE_WHAT: &str = "the first start of the simulator";
/// Tries for a step that loads something.
const TRIES: u32 = 3;

/// The Xcode of this Mac.
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct Xcode {
    pub(crate) app: PathBuf,
    /// As the service writes it.
    pub(crate) version: String,
    pub(crate) build: String,
}

/// Why no image can be made with the Xcode of this Mac.
#[derive(Debug)]
pub(crate) enum NoXcode {
    /// There is none, or it is one of which no image can be made. A ready-made image can
    /// take its place.
    None(String),
    /// That cannot be said now, for example while macOS updates it.
    Unknown(String),
}

impl From<NoXcode> for String {
    fn from(why: NoXcode) -> Self {
        match why {
            NoXcode::None(why) | NoXcode::Unknown(why) => why,
        }
    }
}

impl Xcode {
    pub(crate) async fn of_this_mac(images: &Images, app: &Path) -> Result<Self, NoXcode> {
        if images.macos < MACOS {
            return Err(NoXcode::None(format!(
                "the image has macOS {MACOS}, and this Mac has only macOS {}",
                images.macos
            )));
        }
        if let Err(e) = app.symlink_metadata() {
            return Err(if e.kind() == std::io::ErrorKind::NotFound {
                NoXcode::None(format!("there is no Xcode in {}", app.display()))
            } else {
                NoXcode::Unknown(format!("{}: {e}", app.display()))
            });
        }
        let unknown = |why| {
            NoXcode::Unknown(format!(
                "cannot see which Xcode is in {}: {why}",
                app.display()
            ))
        };
        let plist = app.join("Contents/version.plist");
        if !plist.exists() {
            return Err(unknown("a part of it is missing".into()));
        }
        let read = |key: &str| {
            let mut command = Command::new(&images.tools.plutil);
            command.args(["-extract", key, "raw"]).arg(&plist);
            async move { output(&mut command, mac::ASK).await }
        };
        let version = read("CFBundleShortVersionString").await.map_err(unknown)?;
        let build = read("ProductBuildVersion").await.map_err(unknown)?;
        let (version, build) = (version.trim(), build.trim());
        let plain = |c: char| c.is_ascii_alphanumeric();
        if version.is_empty() || build.is_empty() || !build.chars().all(plain) {
            let why = format!("it says version {version:?}, build {build:?}");
            return Err(unknown(why));
        }
        // The service writes 26 for 26.0.
        let short = version.strip_suffix(".0").unwrap_or(version);
        let offered = images.catalog.iter().find(|r| r.xcode == short);
        let offered = offered.ok_or_else(|| {
            NoXcode::None(format!(
                "iogrid has no builds for Xcode {version}, which is here"
            ))
        })?;
        Ok(Self {
            app: app.to_path_buf(),
            version: offered.xcode.to_string(),
            build: build.to_string(),
        })
    }
}

/// One thing that is done in the VM.
pub(crate) struct Step {
    /// How the record calls it.
    pub(crate) id: &'static str,
    pub(crate) what: String,
    pub(crate) script: String,
    /// It loads something, so that a second try can help.
    pub(crate) loads: bool,
    /// The [`RECIPE`] in which it came or changed. An older image has to do it.
    pub(crate) since: u32,
}

/// Before a step that loads something: else the owner would read what a program makes of
/// an empty answer, such as "No matching downloadable found for platform: iOS". The words
/// go where those of curl go: what comes last there is what the owner reads.
const INTERNET: &str = "for host in www.apple.com github.com; do\n\
    curl -sS -o /dev/null --connect-timeout 20 --max-time 60 \"https://$host/\" || {\n\
      echo \"no internet in the virtual machine: $host does not answer\" >&2; exit 1\n\
    }\n\
  done\n";

/// The Ruby of the image is built there, against libraries of Homebrew. If one of them is
/// gone, it ends before its first line.
const RUBY_STARTS: &str = "for ruby in ~/.rbenv/versions/*/bin/ruby; do\n\
    \"$ruby\" -ropenssl -rpsych -e 1 || exit\n\
  done\n";

/// Homebrew does not know that Ruby needs these libraries. `install` brings what is missing
/// and marks the rest as wanted, or it would take them away in a customer's build, after
/// any `brew uninstall`. Whether all is well then says Ruby itself.
const LIBRARIES_OF_RUBY: &str = "export HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_AUTOREMOVE=1\n\
  export HOMEBREW_NO_INSTALL_UPGRADE=1 HOMEBREW_NO_INSTALLED_DEPENDENTS_CHECK=1\n\
  names=\"$(find ~/.rbenv/versions -type f \\( -path '*/bin/ruby' -o -name '*.bundle' \\\n\
      -o -name '*.dylib' \\) -exec otool -L {} + |\n\
    sed -n 's|^[[:space:]]*/opt/homebrew/opt/\\([^/]*\\)/.*|\\1|p' | sort -u)\"\n\
  [ -z \"$names\" ] || brew install $names\n";

/// Times in whole seconds, and an end for what might hang. macOS has no `timeout`; what is
/// cut ends with 142.
const CLOCK: &str = "set -eo pipefail\n\
  from=$SECONDS\n\
  took() { echo \"$1: $((SECONDS - from)) s\"; from=$SECONDS; }\n\
  limit() { perl -e 'alarm shift; exec @ARGV' \"$@\"; }\n";

/// The programs in a simulator find the libraries of iOS in one big file, which macOS puts
/// together when a simulator starts for the first time. Until it is there, each program
/// loads hundreds of files from the disk image of iOS by itself. A build always has a fresh
/// machine, so each one waited for that again: 565 seconds for a walk through an app that
/// took 161 the second time. This command ends when the file is there. On a Mac with an M1
/// it took 80 seconds, and the first start of an iPhone then 53 instead of 422.
///
/// Apple names it in the release notes of Xcode 26.1. An older one may not know it, and a
/// newer one may do without it. It only saves time, so it costs no image: then the first
/// start of the iPhone has to put them together.
const LIBRARIES_OF_IOS: &str = r#"
limit "$libraries" xcrun simctl runtime dyld_shared_cache update --all ||
  echo "Xcode did not prepare the libraries of iOS: exit $?"
took 'the libraries of iOS for the simulator'
"#;
/// Where they are, and what they take at least, in MB. One iOS took 3109.
const CACHES: &str = "/Library/Developer/CoreSimulator/Caches";
const FEWEST_MB: u64 = 100;

/// The iPhone that is ready in an image: of the newest iOS the plain one with the highest
/// number, else any. The program that shows an app in the browser chooses by the same rule,
/// and it needs what `names` waits for: a list of the programs of iOS, which has Safari and
/// Settings. iOS makes that list in the first start of a phone. A phone that was cut in its
/// first start never makes it again.
pub(crate) const PHONE: &str = r#"
newest() {
  awk '
    /^-- / { ios = 0 }
    /^-- iOS / { split($3, v, "."); ios = (v[1] * 1000 + v[2]) * 1000 + v[3] }
    match($0, /\([-0-9A-F]+\) \(/) {
      name = substr($0, 1, RSTART - 2)
      id = substr($0, RSTART + 1, RLENGTH - 4)
      sub(/^ +/, "", name)
      if (name !~ /^iPhone /) next
      rank = ios * 1000
      if (name ~ /^iPhone [0-9]+$/) rank += substr(name, 8)
      if (best == "" || rank > most || (rank == most && id < best)) { most = rank; best = id }
    }
    END { print best }'
}
names() { # <seconds at most>
  local end=$((SECONDS + $1)) list
  until list="$(limit 60 xcrun simctl listapps "$phone" | plutil -convert xml1 -o - -)" &&
    grep -qF '<key>com.apple.mobilesafari</key>' <<< "$list" &&
    grep -qF '<key>com.apple.Preferences</key>' <<< "$list"
  do
    if [ $SECONDS -ge $end ]; then
      echo "the iPhone does not name Safari and Settings" >&2
      return 1
    fi
    sleep 1
  done
}
phone="$(xcrun simctl list devices available | newest)"
[ -n "$phone" ] || { echo "there is no simulated iPhone" >&2; exit 1; }
"#;

/// Its first start. A try that broke off may have cut it, and macOS may still count it as
/// running, so it is ended and made new before. No app comes in and nothing is opened: each
/// build gets the iPhone as Apple delivers it.
const FIRST_START: &str = r#"
limit 60 xcrun simctl shutdown "$phone" 2> /dev/null || true
limit 60 xcrun simctl erase "$phone"
limit "$first_start" xcrun simctl bootstatus "$phone" -b || {
  code=$?
  if [ $code = 142 ]; then echo "the iPhone did not start within $first_start s" >&2; fi
  exit $code
}
took 'the first start of a simulated iPhone'
names "$most"
took 'until it named its programs'
"#;

/// Wait until macOS and iOS have done what they do once: index, copy, check. That took 97
/// seconds. Five minutes are the most, because some of it may never end, and half a minute
/// the least: iOS needs time to write its list down. Then the iPhone is shut down like a
/// real one, so that all it has written is whole.
const REST: &str = r#"
calm=0
for look in $(seq 25); do
  now="$(top -l 2 -s 10 -n 4 -o cpu -stats command,cpu | awk '/^Processes:/ { n++ } n == 2')"
  idle="$(sed -n 's/^CPU usage:.* \([0-9]*\)[.0-9]*% idle.*/\1/p' <<< "$now")"
  if [ "${idle:-0}" -ge 85 ]; then calm=$((calm + 1)); else calm=0; fi
  [ $calm -lt 3 ] || break
  if [ $calm = 0 ] && [ $((look % 3)) = 1 ]; then
    echo "still at work: $(awk '/^COMMAND/ { f = 1; next } f { printf "%s, ", $0 }' <<< "$now" | tr -s ' ')"
  fi
done
if [ $calm -ge 3 ]; then took 'until it was calm'; else took 'it never was calm'; fi
limit 120 xcrun simctl shutdown "$phone"
xcrun simctl list devices available | grep -F "($phone) (Shutdown)" ||
  { echo "the iPhone did not end" >&2; exit 1; }
took 'its end'
"#;

/// What a build finds: this iPhone starts, and it knows its programs at once. One that was
/// cut in its first start would never name them. A second start took 15 seconds; one of more
/// than five minutes saves no build anything.
const NEXT_START: &str = r#"
limit 300 xcrun simctl bootstatus "$phone" -b
took 'the next start of the iPhone, in a copy'
names 5
"#;

/// One script of these parts, with the times that they may take.
fn timed(images: &Images, parts: &[&str]) -> String {
    let limits = [
        ("libraries", images.limits.libraries),
        ("first_start", images.limits.first_start),
        ("most", images.limits.names),
    ];
    let limits = limits.map(|(name, limit)| format!("{name}={}\n", limit.as_secs()));
    [CLOCK, &limits.concat(), &parts.concat()].concat()
}

fn steps(images: &Images, xcode: &Xcode) -> Vec<Step> {
    let step = |id, what: &str, loads, script: String| Step {
        id,
        what: what.to_string(),
        script: if loads {
            INTERNET.to_string() + &script
        } else {
            script
        },
        loads,
        since: 0,
    };
    let guest = &images.guest;
    let app = format!("{}/Xcode_{}.app", guest.apps, xcode.version);
    vec![
        step(
            "disk",
            "waiting for the larger disk",
            false,
            format!(
                "n=0; until [ \"$(df -k / | awk 'NR == 2 {{ print $2 }}')\" -ge {DISK_KB} ]; do\n\
                   n=$((n + 1)); [ $n -lt 90 ] || {{ df -k /; exit 1; }}; sleep 2\n\
                 done"
            ),
        ),
        // Before Xcode comes in, so that it takes the place of this.
        step(
            "room",
            "removing what no build of an iPhone app needs",
            false,
            // Each `uninstall` and `cleanup` would take away what Homebrew believes that
            // nobody needs, and so the libraries of Ruby.
            "export HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_AUTOREMOVE=1\n\
             for name in awscli gitlab-runner buildkite-agent otel-cli git-credential-manager \
                gcc cmake wget mise; do\n\
               brew uninstall --force --ignore-dependencies \"$name\" >/dev/null 2>&1 || true\n\
             done\n\
             now=\"$(rbenv global 2>/dev/null || true)\"\n\
             for version in $(rbenv versions --bare 2>/dev/null || true); do\n\
               [ \"$version\" = \"$now\" ] || rbenv uninstall --force \"$version\" || true\n\
             done\n\
             rm -rf ~/actions-runner ~/hostedtoolcache\n\
             brew cleanup --prune=all -s >/dev/null 2>&1 || true\n\
             rm -rf ~/Library/Caches/* ~/.npm\n\
             sudo -n rm -rf /Library/Caches/*\n"
                .to_string()
                + RUBY_STARTS
                + "node --version",
        ),
        // ditto and cp stop at the first symbolic link in a folder that a Mac lends to its
        // VM ("Too many levels of symbolic links"): they ask for its attributes. tar does
        // not. Both keep the files compressed.
        step(
            "xcode",
            "copying Xcode",
            false,
            format!(
                "set -eo pipefail\nsudo -n rm -rf {app}\nsudo -n mkdir {app}\n\
                 sudo -n tar -cf - -C \"{shared}/xcode\" . |\n\
                   sudo -n tar -xpf - --hfsCompression -C {app}\n\
                 sudo -n chown -R root:wheel {app}\n\
                 codesign --verify --strict '-R={FROM_APPLE}' {app}",
                shared = guest.shared,
            ),
        ),
        step(
            "first-start",
            "the first start of Xcode",
            false,
            format!(
                "set -e\nsudo -n xcode-select -s {app}/Contents/Developer\n\
                 sudo -n xcodebuild -license accept\nsudo -n xcodebuild -runFirstLaunch\n\
                 xcodebuild -version | grep -qx 'Build version {}'",
                xcode.build
            ),
        ),
        step(
            "platform",
            "the iOS platform from Apple",
            true,
            "xcodebuild -downloadPlatform iOS 2>&1 | tr '\\r' '\\n'\n\
             [ \"${PIPESTATUS[0]}\" -eq 0 ] && xcrun simctl list runtimes | grep -q '^iOS '"
                .into(),
        ),
        step(
            "tools",
            "CocoaPods",
            true,
            // An image that was begun may lack them.
            LIBRARIES_OF_RUBY.to_string()
                + RUBY_STARTS
                + "gem install cocoapods --no-document --silent && pod --version",
        ),
        step(
            "tidy",
            "tidying up",
            false,
            "rm -rf ~/Library/Caches/* ~/.npm ~/.cocoapods\n\
             sudo -n rm -rf /Library/Caches/*\n\
             rm -f ~/.zsh_history ~/.bash_history"
                .into(),
        ),
        // The last two: nothing may delete again what they leave.
        Step {
            since: 1,
            ..step(
                "libraries",
                LIBRARIES_WHAT,
                false,
                timed(images, &[LIBRARIES_OF_IOS]),
            )
        },
        Step {
            since: 1,
            ..step(
                PHONE_STEP,
                PHONE_WHAT,
                false,
                timed(images, &[PHONE, FIRST_START, REST]),
            )
        },
    ]
}

/// Prints a name and a size for each part of the image.
const SIZES: &str = "for part in {app} /Library/Developer /System/Library/AssetsV2 \
                     /Library/Developer/CoreSimulator/Caches /opt/homebrew ~/.rbenv ~/Library/Developer; do\n\
                       size=\"$(sudo -n du -sm $part 2>/dev/null | awk '{ n += $1 } END { print n }')\"\n\
                       echo \"part $part: ${size:-0} MB\"\n\
                     done\n\
                     echo \"runtime $(xcrun simctl list runtimes | sed -n 's/^\\(iOS .*)\\) - .*/\\1/p' \
                     | tail -n 1)\"\n\
                     echo \"macos $(sw_vers -productVersion)\"";

/// What a build finds in a copy of the image. `pod install` loads ffi, a gem with a native
/// part, and `pod --version` does not.
const PROOF: &str = "xcodebuild -version && xcrun simctl list runtimes | grep '^iOS ' && \
                     xcrun simctl list devices available | grep -m 1 iPhone && node --version && \
                     pod --version && ruby -ropenssl -rpsych -rffi -e 1";

/// CocoaPods in an image works only if its Active Support can write and read JSON. The one that
/// it takes does not know version 3 of the gem `json`, which came into ready-made images beside
/// the version that belongs to Ruby. So what counts is whether that works, not which versions
/// are there, and Ruby has its own one when the other is gone.
const PODS: &str = r##"
works() {
  limit 120 ruby -e '
    begin
      gem "cocoapods"
      require "active_support"
      require "active_support/json"
      json = ActiveSupport::JSON
      json.decode(json.encode({ "a" => [1] })) == { "a" => [1] } or raise "it reads JSON wrongly"
    rescue StandardError, ScriptError => e
      abort "#{e.message[/.*/]} (#{e.class})"
    end'
}
if why="$(works 2>&1)"; then took 'CocoaPods works'; exit 0; fi
echo "CocoaPods does not work: $(tail -n 1 <<< "$why")"
gem uninstall json --version '>= 3' --executables --ignore-dependencies || true
if why="$(works 2>&1)"; then took '{repaired}'; exit 0; fi
tail -n 1 <<< "$why"
exit 1
"##;
/// What it says when it has changed the image.
const PODS_REPAIRED: &str = "CocoaPods works without version 3 of json";

/// Whether CocoaPods works in the VM of an image, and what keeps it from that.
struct Pods {
    /// It does since something was taken away.
    repaired: bool,
    /// See [`Record::pods`].
    why_not: String,
}

async fn pods(images: &Images, place: &Place, report: &Report) -> Result<Pods, Broken> {
    let script = [CLOCK, &PODS.replace("{repaired}", PODS_REPAIRED)].concat();
    Ok(match images.step(place, &script, report).await? {
        Ok(said) => Pods {
            repaired: said.contains(PODS_REPAIRED),
            why_not: String::new(),
        },
        Err(why) => {
            tracing::warn!(why, "CocoaPods does not work in an image");
            Pods {
                repaired: false,
                why_not: why,
            }
        }
    })
}

/// What the machine of an image may not reach. An error says why none can start.
pub(crate) async fn blocked(images: &Images) -> Result<mac::Blocked, Broken> {
    let tools = &images.tools;
    mac::protection(tools)?;
    let ports = mac::versions(tools).await?;
    images.starter.ready()?;
    // It may be unknown: no stranger's program runs in this machine.
    let outside = images.outside.addresses().unwrap_or_default();
    Ok(mac::blocked(&tools.ifconfig, &outside, ports).await?)
}

/// Do something with a copy of an image that is here, [`MAKING`]. If that fails the copy is
/// gone, and the image is as it was.
async fn in_a_copy<T>(
    images: &Images,
    image: &Image,
    blocked: &mac::Blocked,
    limit: Duration,
    work: impl AsyncFnOnce(Place, Running) -> Result<T, Broken>,
) -> Result<T, Broken> {
    let work = async {
        let copy = ["clone", &image.name, MAKING];
        images.call(&copy, crate::tart::CLONE_LIMIT).await?;
        let (cpus, memory) = (images.cpus.to_string(), IPHONE_MIB.to_string());
        let set = ["set", MAKING, "--memory", &memory, "--cpu", &cpus];
        images.call(&set, mac::ASK).await?;
        let mut run = images.run_vm(MAKING, blocked, None).await?;
        let place = images.boots(MAKING, &mut run).await?;
        work(place, run).await
    };
    let done = tokio::time::timeout(limit, work).await;
    let done = done.unwrap_or_else(|_| {
        let limit = in_words(limit);
        Err(Broken::Off(format!("it was not ready after {limit}")))
    });
    if done.is_err() {
        images.delete_vm(&images.home, MAKING, None, "0").await?;
    }
    done
}

/// Look once into a ready-made image that is here. What is wrong with it is repaired in a
/// copy, which then takes its place. Without a repair the image stays as it was fetched, and
/// builds use it whatever is wrong with it. An error means that nobody could look: then they
/// use it only if a machine with macOS has started here ([`Images::has_started_macos`]).
/// Whoever calls this has [`Images::place_for_the_making`].
pub(crate) async fn look(images: &Images, image: &Image, report: &Report) -> Result<Image, Broken> {
    let blocked = blocked(images).await?;
    report.now("the image: looking whether CocoaPods works in it");
    let limit = images.limits.look_into;
    let looked = in_a_copy(images, image, &blocked, limit, async |place, run| {
        let pods = pods(images, &place, report).await?;
        if pods.repaired {
            images.shut_down(&place, run, report).await;
        }
        Ok(pods)
    });
    let pods = looked.await.map_err(|broken| {
        let why = broken.why();
        Broken::Off(format!("nobody could look into the image: {why}"))
    })?;
    let record = Record {
        pods: Some(pods.why_not),
        ..image.record.clone()
    };
    if pods.repaired {
        return images.settle(&images.vm(MAKING), record);
    }
    images.delete_vm(&images.home, MAKING, None, "0").await?;
    record.write(&images.vm(&image.name))?;
    Ok(Image {
        record,
        ..image.clone()
    })
}

/// Start the iPhone of a ready-made image for the first time, in a copy, which then takes the
/// place of the image: no build has to wait for that any more. Builds may run beside it, see
/// [`crate::images::Job::gives_way`].
pub(crate) async fn warm(images: &Images, image: &Image, report: &Report) -> Result<Image, Broken> {
    let blocked = blocked(images).await?;
    report.now("the image: starting its virtual machine");
    let mut record = Record {
        recipe: RECIPE,
        ..image.record.clone()
    };
    let limit = images.limits.renewal;
    let done = in_a_copy(images, image, &blocked, limit, async |place, run| {
        for (what, script) in [
            (LIBRARIES_WHAT, timed(images, &[LIBRARIES_OF_IOS])),
            (PHONE_WHAT, timed(images, &[PHONE, FIRST_START, REST])),
        ] {
            report.now(&format!("the image: {what}"));
            let begun = Instant::now();
            let done = images.step(&place, &script, report).await?;
            done.map_err(|words| Broken::Off(format!("{what} failed: {words}")))?;
            report.say(&format!("{what}: {}", since(begun)));
        }
        sizes(images, &place, &mut record, report).await?;
        images.shut_down(&place, run, report).await;
        prove(images, None, &blocked, true, report).await
    });
    done.await.map_err(|broken| {
        let why = broken.why();
        Broken::Off(format!("the iPhone in the image is not ready: {why}"))
    })?;
    record.gb = gb(taken(images.vm(MAKING)).await);
    images.settle(&images.vm(MAKING), record)
}

/// Make the image, or go on with it.
pub(crate) async fn make(images: &Images, xcode: &Xcode, report: &Report) -> Result<Image, Broken> {
    // Before anything that takes long.
    blocked(images).await?;

    report.now("the image: checking the signature of Xcode");
    let mut check = Command::new(&images.tools.codesign);
    check.args(["--verify", "--strict", &format!("-R={FROM_APPLE}")]);
    let genuine = output(check.arg(&xcode.app), SIGNATURE_LIMIT).await;
    genuine.map_err(|why| Broken::ForGood(format!("this Xcode is not as Apple made it: {why}")))?;
    report.say(&format!(
        "Xcode {} ({}) is signed by Apple",
        xcode.version, xcode.build
    ));

    let folder = images.vm(MAKING);
    let old = images.to_renew(xcode);
    let has_old = old.is_some();
    let mut steps = steps(images, xcode);
    let mut record = if let Some(record) = Record::read(&folder) {
        report.say("going on with the image that was begun");
        record
    } else if let Some(old) = old {
        report.say("the image that is here is an older one: a copy of it gets what is new");
        let copy = ["clone", &old.name, MAKING];
        images.call(&copy, crate::tart::CLONE_LIMIT).await?;
        Record {
            done: steps.iter().map(|s| s.id.into()).collect(),
            ..old.record
        }
    } else {
        let base = images
            .pull(Platform::Ios, BASE, "the base with macOS", report)
            .await?;
        let record = Record {
            xcode: xcode.version.clone(),
            build: xcode.build.clone(),
            from: BASE.into(),
            ..Record::default()
        };
        record.write(&base)?;
        std::fs::rename(&base, &folder).map_err(|e| e.to_string())?;
        record
    };
    if record.recipe == 0 {
        // Before the first number nothing started it.
        record.cold = true;
    }
    // What a newer version of this program does in another way is not done.
    let not = |id: &String| {
        let new = steps.iter().any(|s| s.id == id && s.since > record.recipe);
        new || (record.cold && id == PHONE_STEP)
    };
    record.done = record.done.iter().filter(|id| !not(id)).cloned().collect();
    record.recipe = RECIPE;
    if record.cold && !has_old {
        // The start of the iPhone only saves time, and it can fail. So the first image for
        // this Xcode comes before anything touches an iPhone, and builds use it while a copy
        // gets the start. An iPhone that something has touched goes that way to its end.
        steps.retain(|s| s.id != PHONE_STEP);
    }
    record.write(&folder)?;
    images.forget_downloads(Platform::Ios).await?;

    let alone = images.place_for_the_making(report).await?;
    // No build runs now, so these are copies from a try that was killed.
    for name in vms_of_builds(&images.home) {
        let grace = crate::tart::STOP_GRACE;
        images.delete_vm(&images.home, &name, None, grace).await?;
    }
    let blocked = blocked(images).await?;
    let work = async {
        in_the_vm(images, xcode, &steps, &blocked, &mut record, report).await?;
        prove(images, Some(xcode), &blocked, !record.cold, report).await
    };
    let done = if has_old {
        // Builds wait meanwhile, and could have the old one.
        let limit = images.limits.renewal;
        let done = tokio::time::timeout(limit, work).await;
        done.unwrap_or_else(|_| {
            let limit = in_words(limit);
            let why = format!("the new image was not ready after {limit}");
            Err(Broken::Off(why))
        })
    } else {
        work.await
    };
    if let Err(why) = done {
        // Whatever it was: an iPhone that did not work in the copy is no better in the next
        // one. Only a new first start repairs it.
        record.done.retain(|id| id != PHONE_STEP);
        record.write(&folder)?;
        return Err(why);
    }
    record.gb = gb(taken(folder.clone()).await);
    // Its steps stay in the record until it has its name: cut between the two, it would
    // begin with the first one again. In an image they mean nothing.
    let mut image = images.settle(&folder, record)?;
    image.record.done.clear();
    let _ = image.record.write(&images.vm(&image.name));
    drop(alone);
    report.say(&format!(
        "the image for Xcode {} is ready: {} GB",
        xcode.version, image.record.gb
    ));
    Ok(image)
}

/// All steps that are not done yet.
async fn in_the_vm(
    images: &Images,
    xcode: &Xcode,
    steps: &[Step],
    blocked: &mac::Blocked,
    record: &mut Record,
    report: &Report,
) -> Result<(), Broken> {
    let (cpus, memory) = (images.cpus.to_string(), IPHONE_MIB.to_string());
    let size = ["--cpu", &cpus, "--memory", &memory];
    let set = [
        &["set", MAKING, "--random-mac", "--disk-size", DISK][..],
        &size[..],
    ]
    .concat();
    images.call(&set, mac::ASK).await?;
    report.now("the image: starting its virtual machine");
    let mut run = images.run_vm(MAKING, blocked, Some(&xcode.app)).await?;
    let place = images.boots(MAKING, &mut run).await?;
    for step in steps {
        if record.done.iter().any(|d| d == step.id) {
            continue;
        }
        if step.id == PHONE_STEP {
            // Whatever comes now, also the end of this program.
            record.cold = false;
            record.write(&images.vm(MAKING))?;
        }
        images.do_step(MAKING, &place, step, record, report).await?;
    }
    sizes(images, &place, record, report).await?;
    record.pods = Some(pods(images, &place, report).await?.why_not);
    record.write(&images.vm(MAKING))?;
    images.shut_down(&place, run, report).await;
    Ok(())
}

/// Write down what the VM of an image has, and why a simulator starts later in it than it could.
async fn sizes(
    images: &Images,
    place: &Place,
    record: &mut Record,
    report: &Report,
) -> Result<(), Broken> {
    record.slow = if record.cold {
        NOT_STARTED.into()
    } else {
        String::new()
    };
    let app = format!("{}/Xcode_{}.app", images.guest.apps, record.xcode);
    let sizes = SIZES.replace("{app}", &app);
    if let Ok(lines) = images.step(place, &sizes, report).await? {
        for line in lines.lines() {
            match line.split_once(' ') {
                Some(("runtime", name)) => record.runtime = name.trim().into(),
                Some(("macos", version)) => record.macos = version.trim().into(),
                Some(("part", size)) => {
                    let mb = size.strip_prefix(CACHES).and_then(|s| s.strip_prefix(": "));
                    let mb = mb.and_then(|s| s.strip_suffix(" MB")?.parse().ok());
                    // The first start of an iPhone brings them too, if the command has not.
                    if let Some(mb) = mb.filter(|mb: &u64| *mb < FEWEST_MB) {
                        tracing::warn!(mb, "the libraries of iOS are missing in the image");
                        if record.slow.is_empty() {
                            record.slow = format!("the libraries of iOS are missing, {mb} MB");
                        }
                    }
                }
                _ => {}
            }
        }
    }
    Ok(())
}

impl Images {
    /// Do a step in the VM `making` and write down that it is done. Returns what it said.
    pub(crate) async fn do_step(
        &self,
        making: &str,
        place: &Place,
        step: &Step,
        record: &mut Record,
        report: &Report,
    ) -> Result<String, Broken> {
        report.now(&format!("the image: {}", step.what));
        let begun = Instant::now();
        let mut tries = 1;
        let said = loop {
            let words = match self.step(place, &step.script, report).await? {
                Ok(said) => break said,
                Err(words) => words,
            };
            if !step.loads || tries >= TRIES {
                return Err(Broken::Off(format!("{} failed: {words}", step.what)));
            }
            tries += 1;
            report.say(&format!("{} failed, trying again: {words}", step.what));
            tokio::time::sleep(self.limits.again).await;
        };
        record.done.push(step.id.into());
        record.write(&self.vm(making))?;
        let free = mac::free_gb(&self.tools.df, &self.state_dir, mac::ASK).await?;
        let size = gb(taken(self.vm(making)).await);
        report.say(&format!(
            "{}: {}; the image has {size} GB, {free} GB are free on this Mac",
            step.what,
            since(begun)
        ));
        Ok(said)
    }

    /// End the VM of an image. Not `tart stop`: what is written has to be on the disk.
    async fn shut_down(&self, place: &Place, run: Running, report: &Report) {
        let _ = self
            .step(place, "sudo -n /sbin/shutdown -h now", report)
            .await;
        self.ends(MAKING, run).await;
    }

    /// Run a script in a VM and show the owner what it says. `Ok(Err)` has its last
    /// words, and an error means that nobody knows how it ended.
    pub(crate) async fn step(
        &self,
        place: &Place,
        script: &str,
        report: &Report,
    ) -> Result<Result<String, String>, Broken> {
        let mut said = String::new();
        let heard = Mutex::new(Instant::now());
        let line = |_, l: &[u8]| {
            *lock(&heard) = Instant::now();
            let l = String::from_utf8_lossy(l);
            let l = l.trim_end();
            if l.contains('%') {
                // How far a download is. Only the last one counts.
                report.now(&format!("the image: {}", l.trim()));
            } else if !l.is_empty() && said.len() < 64 * 1024 {
                report.say(&format!("  {l}"));
                said += l;
                said.push('\n');
            }
        };
        // A VM that is killed after this step keeps what the step has done.
        let script = format!("(\n{script}\n)\ncode=$?; sync; exit $code");
        let no_secrets = Masker::default();
        let code = tokio::select! {
            code = place.run(&script, &no_secrets, line) => code?,
            () = self.stands_still(&self.home, 64 << 20, &heard) => {
                let minutes = self.limits.stall.as_secs() / 60;
                let why = format!("nothing more happened in its VM for {minutes} minutes");
                return Err(Broken::Off(why));
            }
        };
        if code == 0 {
            return Ok(Ok(said));
        }
        let last = said.lines().last().unwrap_or("it says nothing");
        Ok(Err(format!("exit {code}, {last}")))
    }
}

/// Does a build find all that it needs in a copy? Only then the image counts. A ready-made one
/// was good for builds before, so only its iPhone is asked.
async fn prove(
    images: &Images,
    xcode: Option<&Xcode>,
    blocked: &mac::Blocked,
    with_iphone: bool,
    report: &Report,
) -> Result<(), Broken> {
    report.now("the image: trying it in a copy");
    // The next start deletes it if this program is killed here.
    let copy = images.vm_name(Platform::Ios, Uuid::new_v4());
    let name = copy.as_str();
    images
        .call(&["clone", MAKING, name], crate::tart::CLONE_LIMIT)
        .await?;
    let begun = Instant::now();
    let mut run = images.run_vm(name, blocked, None).await?;
    let tried = async {
        let place = images.boots(name, &mut run).await?;
        report.say(&format!("a copy of it answers after {}", since(begun)));
        let proof = if xcode.is_some() { PROOF } else { "true" };
        match images.step(&place, proof, report).await? {
            // It says how long a build waits for these.
            Ok(words) if with_iphone => {
                let start = [CLOCK, PHONE, NEXT_START].concat();
                let started = images.step(&place, &start, report).await?;
                Ok(started.map(|_| words))
            }
            done => Ok(done),
        }
    };
    let tried: Result<Result<String, String>, Broken> = tried.await;
    let grace = crate::tart::STOP_GRACE;
    images
        .delete_vm(&images.home, name, Some(run), grace)
        .await?;
    copy.forget();
    match tried? {
        Ok(words) if xcode.is_none_or(|x| words.contains(&x.build)) => Ok(()),
        Ok(words) => Err(Broken::ForGood(format!(
            "a build would find another Xcode: {words}"
        ))),
        Err(words) => Err(Broken::Off(format!("a build would not work: {words}"))),
    }
}
