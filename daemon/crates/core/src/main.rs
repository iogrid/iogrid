//! iogridd binary entry point.
//!
//! Subcommands:
//!  * `iogridd run`               — run the daemon in the foreground; this is
//!    what launchd, systemd and the Windows service manager start. The bare
//!    `iogridd` does the same.
//!  * `iogridd pair`              — exchange a pairing code for a fresh mTLS
//!    identity bundle, then exit. The code comes from `IOGRID_PAIR_CODE` or
//!    the standard input.
//!  * `iogridd status`            — is it up and paired? The exit code says it.
//!  * `iogridd [options] configure` — store the options in config.toml, with
//!    `--own-devices yes` let the owner's own iPhone out through this computer, and with
//!    `--share-my-internet yes` other people at the VPN.
//!  * `iogridd ios-image`         — make, fetch, list and delete the images for
//!    iOS builds on this Mac.
//!  * `iogridd signing-key`       — print the public key for the results of iOS
//!    builds.
//!  * `iogridd pause`, `resume`   — take no new work until told to go on.
//!  * `iogridd stop`              — end the running daemon.
//!  * `iogridd connect`           — open the page that connects this Mac with an account, or
//!    where the owner of a connected one chooses what it does.
//!  * `iogridd services`          — open the page on which the owner of a Mac lets it run ioGrid's
//!    AI models and help his iPhone with signing in, and hides his address from visitors.
//!  * `iogridd update`            — take the new version that is there.
//!  * `iogridd uninstall`         — remove service unit + state dir.
//!  * `iogridd version`           — print version + commit + target triple.
//!  * `iogridd container`         — what our image for Docker and Podman starts, on Linux.
//!
//! On macOS the daemon is a service with an account of its own. `status`, `signing-key`,
//! `pause`, `resume`, `stop`, `connect`, `services`, `update` and `ios-image` reach it through its socket ([`ask_service`]),
//! and what writes into its state folder needs sudo ([`as_the_service`]).

use std::path::{Path, PathBuf};
use std::sync::Arc;

use anyhow::{Context, Result};
use clap::builder::BoolishValueParser;
use clap::{Parser, Subcommand};
#[cfg(target_os = "linux")]
use iogrid_core::container;
use iogrid_core::ios_image::{self, ImageCmd};
use iogrid_core::kept;
#[cfg(target_os = "macos")]
use iogrid_core::kept::What;
use iogrid_core::pair::{refusal, run_pair};
use iogrid_core::sharing::{self, Senses, Wish};
use iogrid_core::status::{self, Health};
use iogrid_core::{init_tracing, DaemonConfig, Supervisor};
use iogrid_line::own_devices;
use iogrid_workload_ios::RunnerChoice;
use tokio::sync::Notify;

#[cfg(windows)]
mod windows_service;

/// What customers send and get goes through the memory of this process, and none of it stays there.
#[global_allocator]
static MEMORY: iogrid_wipe::Wiping = iogrid_wipe::Wiping(std::alloc::System);

#[derive(Parser)]
#[command(name = "iogridd", version, about = "iogrid provider daemon")]
struct Cli {
    /// State dir (defaults to ~/.iogrid, on macOS to the one of the service, on Windows
    /// to %ProgramData%\\iogrid).
    #[arg(long, env = "IOGRID_STATE_DIR")]
    state_dir: Option<PathBuf>,

    /// vpn-svc base URL — `https://api.iogrid.org` in prod. Setting
    /// this enables the VPN modules (register + health + ICE +
    /// peer-binder) and the boringtun WG server on `--vpn-listen-addr`.
    /// Empty / unset = pure-SOCKS5 deployment (legacy default).
    #[arg(long = "vpn-svc", env = "IOGRID_VPN_SVC_URL")]
    vpn_svc: Option<String>,

    /// UDP address the boringtun WG server binds to. Default
    /// `0.0.0.0:51820`. Only used when `--vpn-svc` is set.
    #[arg(long = "vpn-listen-addr", env = "IOGRID_VPN_LISTEN_ADDR")]
    vpn_listen_addr: Option<String>,

    /// Has no effect. The daemon learns its home's address from the
    /// coordinator; services set up for an earlier release still pass this.
    #[arg(long = "stun-server", env = "IOGRID_STUN_SERVER", hide = true)]
    stun_server: Option<String>,

    /// Region slug the daemon advertises on register + health POSTs.
    /// Default `us-east-1`. Only used when `--vpn-svc` is set.
    #[arg(long, env = "IOGRID_REGION")]
    region: Option<String>,

    /// vpn-svc accepts only hosts paired with `iogridd pair`; do not set
    /// this on such a host, it would replace the paired id.
    ///
    /// Provider UUID for VPN-only standalone mode (no coordinator
    /// pairing — VPN-544 #544). When set, the daemon skips the
    /// providers-svc pairing handshake and registers directly with
    /// vpn-svc using this id. If unset AND `--vpn-svc` is set AND
    /// the daemon has not been paired through the normal flow, a
    /// fresh UUID v4 is generated + persisted to
    /// `<state_dir>/provider_id` so subsequent boots reuse the
    /// same identity without re-passing the flag.
    #[arg(long = "provider-id", env = "IOGRID_PROVIDER_ID")]
    provider_id: Option<String>,

    /// #557: the public IP to publish for the VPN instead of the address
    /// the coordinator sees this home under. For a daemon behind a UDP
    /// load balancer or a port-forward with another address.
    #[arg(long = "public-ip", env = "IOGRID_PUBLIC_IP")]
    public_ip: Option<String>,

    /// #529 path c: Linux WAN interface the TunForwardSink installs
    /// iptables MASQUERADE on. Defaults to `eth0` if unset. Set this
    /// when the provider host's uplink is named differently (e.g.
    /// `wlan0` on a laptop, `enp4s0` on a workstation).
    #[arg(long = "wan-iface", env = "IOGRID_WAN_IFACE")]
    wan_iface: Option<String>,

    /// #529 path c: name of the TUN device the daemon creates for
    /// inner-packet forwarding. Defaults to `iogrid-tun0`. Override
    /// only if the host already has an interface with that name.
    #[arg(long = "tun-ifname", env = "IOGRID_TUN_IFNAME")]
    tun_ifname: Option<String>,

    /// The website of another iogrid server, for `iogridd connect`.
    #[arg(long, env = "IOGRID_WEB_URL")]
    web_url: Option<String>,

    /// Whether this Mac builds iOS apps for others: `off` = no, `tart` = yes, each
    /// build in a virtual machine of its own, `native` = yes, straight on this Mac,
    /// without isolation.
    #[arg(long, env = "IOGRID_IOS_RUNNER")]
    ios_runner: Option<RunnerChoice>,

    /// Whether this Mac builds Android apps for others too (true or false), each in a
    /// virtual machine with Linux of its own. It needs `--ios-runner tart`, or `off` for a
    /// Mac that builds only these.
    #[arg(long, env = "IOGRID_ANDROID_BUILDS", value_parser = BoolishValueParser::new())]
    android_builds: Option<bool>,

    /// How many builds run on this Mac at the same time. Two for the iPhone need 24 GB of
    /// memory and 10 processors. With 16 GB, 2 lets the demo of an Android app run beside
    /// an iPhone build.
    #[arg(long, env = "IOGRID_IOS_MAX_BUILDS", value_parser = clap::value_parser!(u8).range(1..=2))]
    ios_max_builds: Option<u8>,

    /// How many images with macOS and Xcode to keep, 50 to 85 GB each. The one for Android,
    /// 5 GB, does not count.
    #[arg(long, env = "IOGRID_IOS_KEEP_IMAGES")]
    ios_keep_images: Option<usize>,

    /// Build also while the ioGrid server does not tell the address of this home on the
    /// internet (true or false). A build can then reach what the router of this home has
    /// opened there. For an owner who knows whose apps his Mac builds.
    #[arg(long, env = "IOGRID_IOS_WITHOUT_HOME_ADDRESS", value_parser = BoolishValueParser::new())]
    ios_without_home_address: Option<bool>,

    /// Start no build with less free disk space than this, in GB. ioGrid's AI models leave as much free when they
    /// are fetched, and 15 at least.
    #[arg(long, env = "IOGRID_IOS_MIN_FREE_GB")]
    ios_min_free_gb: Option<u64>,

    /// Keep this Mac awake while the daemon runs and the Mac is on mains
    /// power (true or false). Without it, one that takes builds stays awake.
    /// With false that one sleeps too, and hears of no order then.
    #[arg(long, env = "IOGRID_KEEP_AWAKE", value_parser = BoolishValueParser::new())]
    keep_awake: Option<bool>,

    #[command(subcommand)]
    command: Option<Cmd>,
}

/// "Share my internet". Only here and on the page that this computer shows itself, so that no start of the program and
/// no website can switch it on.
#[derive(clap::Args, Clone, Copy)]
struct ShareArgs {
    /// Whether people at ioGrid's VPN go into the internet through this computer (yes or no). Normally not. Before a
    /// yes you read what it means. Both count at once.
    #[arg(long, value_parser = BoolishValueParser::new())]
    share_my_internet: Option<bool>,
    /// How fast they are, all of them together, in Mbit/s. Normally 20.
    #[arg(long, value_name = "MBIT")]
    share_speed: Option<u32>,
    /// How much they use in a month at most, in GB. Normally 100.
    #[arg(long, value_name = "GB")]
    share_month: Option<u32>,
    /// How many of them may be here at the same time. Normally 5.
    #[arg(long, value_name = "NUMBER")]
    share_people: Option<u32>,
}

impl ShareArgs {
    fn wish(self) -> Wish {
        Wish {
            share: self.share_my_internet,
            mbits: self.share_speed,
            month_gb: self.share_month,
            guests: self.share_people,
        }
    }
}

#[derive(Subcommand)]
enum Cmd {
    /// Run the daemon in the foreground until it is stopped.
    Run,
    /// One-time pairing — exchange a code for a mTLS identity bundle.
    Pair {
        /// The code from the website. Everybody on this machine can read a
        /// command line: better leave it out here, then it is read from
        /// IOGRID_PAIR_CODE or from the standard input.
        #[arg(env = "IOGRID_PAIR_CODE", hide_env_values = true)]
        code: Option<String>,
        /// Optional coordinator URL override.
        #[arg(long)]
        coordinator_url: Option<String>,
        /// Take this machine out of the account it is in, into the account of
        /// the code. Without this a code of another account is refused.
        #[arg(long)]
        change_account: bool,
        /// Only ask the server if it would accept, and change nothing.
        #[arg(long)]
        check: bool,
    },
    /// Say if the daemon runs and is paired. Exit code: 0 = both, 3 = it does
    /// not run, 4 = it runs but is not paired, anything else = error.
    Status,
    /// Store the options given before this word (or as IOGRID_* variables) in
    /// config.toml. The daemon reads them at its next start.
    Configure {
        /// Whether customers use the internet through this machine's connection, by proxy and
        /// VPN (true or false). Normally not. Only here, so that no start of the program and
        /// no website can switch it on. Off counts at once, on with the next start.
        #[arg(long, env = "IOGRID_SHARE_CONNECTION", value_parser = BoolishValueParser::new())]
        share_connection: Option<bool>,
        /// Whether customers' own programs run on this computer, each locked in, or on a Mac ioGrid's own AI
        /// models on its graphics chip (true or false; they take about 2 GB of the disk, 5 GB with 16 GB of memory). Normally not. Only here, for the same reason. They need
        /// the install command with IOGRID_PROGRAMS=1. Off counts at once, on with the next start.
        #[arg(long, env = "IOGRID_PROGRAMS", value_parser = BoolishValueParser::new())]
        programs: Option<bool>,
        /// Whether customers' own programs run on this Mac beside ioGrid's AI models, each in a virtual machine
        /// of its own without internet (true or false). Normally not, and only with `--programs true`. Off
        /// counts at once, on with the next start.
        #[arg(long, env = "IOGRID_PROGRAMS_OF_OTHERS", value_parser = BoolishValueParser::new())]
        programs_of_others: Option<bool>,
        /// Whether ioGrid's own AI models are among the programs of this Mac (true or false). Normally they are.
        /// With false it runs customers' programs alone, and what is here of the models is deleted. Both count
        /// with the next start, which comes by itself after a false.
        #[arg(long, value_parser = BoolishValueParser::new())]
        ai_models: Option<bool>,
        /// Whether your own iPhone, iPad or Mac goes into the internet through this computer (true
        /// or false). Normally not. No customer gets in with it. Only here and in the browser on
        /// this computer, so that no website can switch it on. Both count at once.
        #[arg(long, value_parser = BoolishValueParser::new())]
        own_devices: Option<bool>,
        /// Whether the visitors of a demo that runs on this Mac may connect straight to it (true or
        /// false). Normally yes: it is faster, and they can then see the address of your home on
        /// the internet. Only here and in the browser on this Mac. Counts from the next phone on.
        #[arg(long, value_parser = BoolishValueParser::new())]
        demo_direct: Option<bool>,
        #[command(flatten)]
        share: ShareArgs,
    },
    /// Print an operator-pasteable diagnostic bundle: state-dir contents,
    /// config snapshot, pair status, bearer presence, recent log tail,
    /// heartbeat recency. The operator (or an SSH-via-tunnel session)
    /// pastes the output to the issue/comment so the platform side can
    /// diagnose why the daemon stopped reporting without round-tripping
    /// through the operator for each follow-up question. Refs #479.
    Diag {
        /// Pretty-print as JSON instead of the default human-readable
        /// format. JSON is easier to forward into a tracker / logging
        /// pipeline but harder to skim by eye.
        #[arg(long)]
        json: bool,
    },
    /// The images for builds on this Mac: with macOS and Xcode, and with Linux for Android.
    #[command(visible_alias = "image")]
    IosImage {
        #[command(subcommand)]
        what: ImageCmd,
    },
    /// Print the public key with which customers check what this Mac has built, and its
    /// fingerprint. Give them this on a way that is not the server.
    SigningKey,
    /// Take nothing new, until `resume`. A build or a connection that is open now goes on to its
    /// end; a phone closes within some minutes, and programs of customers end.
    Pause,
    /// Work again after `pause`.
    Resume,
    /// Stop the running daemon. It starts again with the machine.
    Stop,
    /// Open the page in your browser that connects this Mac with your account. The owner of a
    /// Mac that is connected chooses there what it does for others. Only on a Mac.
    Connect {
        /// Print the address and open nothing. It counts once, for 30 minutes, and only in a
        /// browser on this Mac.
        #[arg(long)]
        print: bool,
    },
    /// Open the page "What this Mac does" in your browser: ioGrid's AI models, and help with
    /// signing in to Apple. Both are off until you switch them on there. There you also hide the
    /// address of your home from the visitors of a demo. The page counts for as long as this
    /// runs. Only on a Mac.
    Services {
        /// Open it at the switch for help with signing in.
        #[arg(long)]
        sign_in: bool,
    },
    /// What launchd starts in the session of the person who installed iogridd, while help with
    /// signing in is on: it asks macOS for the service.
    #[cfg(target_os = "macos")]
    #[command(hide = true)]
    SignInReader,
    /// What that starts for each question.
    #[cfg(target_os = "macos")]
    #[command(hide = true)]
    SignInValues,
    /// What launchd starts for each virtual machine.
    #[cfg(unix)]
    #[command(hide = true)]
    VmHost,
    /// What launchd starts as root when the owner lets virtual machines run here: it fetches
    /// Tart and Softnet, and knows nothing else.
    #[cfg(unix)]
    #[command(hide = true)]
    ToolsHost,
    /// What iogridd starts for each of its own programs for AI on a Mac: it locks the program in and ends it
    /// when iogridd is gone, see docs/adr/0019.
    #[cfg(unix)]
    #[command(hide = true)]
    AiHost {
        /// The folder with the programs and the models.
        #[arg(long)]
        folder: PathBuf,
        /// A model of the list in iogridd.
        #[arg(long)]
        model: String,
        /// With its half for the Neural Engine.
        #[arg(long)]
        neural: bool,
        /// The longest sound that it takes, in seconds.
        #[arg(long)]
        longest_sound: u64,
        /// The run, which has a folder of its own.
        #[arg(long)]
        run: String,
    },
    /// What systemd starts as root when the owner lets customers' programs run here: the place that locks
    /// them in, see docs/adr/0014.
    #[cfg(target_os = "linux")]
    #[command(hide = true)]
    PlaceHost {
        /// The account of the program that may ask it.
        #[arg(long, default_value = "iogrid")]
        account: String,
        /// The folder with gVisor and containerd.
        #[arg(long, default_value = iogrid_workload_program::host::TOOLS)]
        tools: PathBuf,
        /// Images, and what programs write.
        #[arg(long, default_value = iogrid_workload_program::host::DISK)]
        disk: PathBuf,
        /// What must not be on a disk, and the socket.
        #[arg(long, default_value = iogrid_workload_program::host::RUN)]
        run: PathBuf,
    },
    /// What the system starts with all rights to get a new version of iogridd, see docs/adr/0012, 0029 and 0030.
    #[command(hide = true)]
    UpdateHost {
        /// Only say, with the exit code, whether this build takes new versions by itself.
        #[cfg(not(target_os = "macos"))]
        #[arg(long)]
        can: bool,
        /// Take this job away. The .msi asks for it, which knows nothing of the job.
        #[cfg(windows)]
        #[arg(long)]
        remove: bool,
    },
    /// Print the installer of this version. The version before starts it for an update.
    #[command(hide = true)]
    Installer,
    /// What our image starts first: it runs this program in a container and brings new versions, see docs/adr/0034.
    /// The choice has the names that `configure` has.
    #[cfg(target_os = "linux")]
    #[command(hide = true)]
    Container {
        /// Only say, with the exit code, whether all of it works. The image asks this again and again.
        #[arg(long)]
        check: bool,
        /// Whether customers use the internet through this connection.
        #[arg(long, env = "IOGRID_SHARE_CONNECTION", value_parser = BoolishValueParser::new())]
        share_connection: Option<bool>,
        /// Not in a container. Here only to say so.
        #[arg(long, env = "IOGRID_PROGRAMS", value_parser = BoolishValueParser::new())]
        programs: Option<bool>,
        /// Not in a container either.
        #[arg(long, env = "IOGRID_PROGRAMS_OF_OTHERS", value_parser = BoolishValueParser::new())]
        programs_of_others: Option<bool>,
        /// Another server than ours, for a trial.
        #[arg(long, env = "IOGRID_COORDINATOR_URL")]
        coordinator_url: Option<String>,
    },
    /// Remove the service, the identity and the settings. The state folder is
    /// the one that the service was installed with.
    Uninstall {
        /// Leave this here for a new installation: iphone, android and models are the downloads for these parts,
        /// settings is the key of this Mac in your account. More than one: iphone,models
        #[cfg(target_os = "macos")]
        #[arg(long, value_delimiter = ',')]
        keep: Vec<What>,
    },
    /// What `uninstall` starts in the account of a person, because root does not remove
    /// anything there.
    #[cfg(target_os = "macos")]
    #[command(hide = true)]
    CleanUp,
    /// The part of `uninstall` for which it asks sudo.
    #[cfg(target_os = "macos")]
    #[command(hide = true)]
    RemoveService {
        #[arg(long, value_delimiter = ',')]
        keep: Vec<What>,
    },
    /// Print version + target.
    Version,
    /// Take the new version that is there. It takes over when nobody uses this machine any more: a
    /// build goes to its end first, and a phone closes within some minutes.
    Update,
    /// What the installer asks before it changes this program: take nothing new for some minutes, and
    /// say what still runs for a customer. It ends with 0 when that is nothing and with 5 as long as somebody
    /// is here.
    #[command(hide = true)]
    Free,
}

/// It is in the program, so that a new version puts itself in with its own.
#[cfg(not(windows))]
const INSTALLER: &str = include_str!("../../../../installer/install.sh");
/// It is in the program, so that a new version puts itself in with its own.
#[cfg(windows)]
const INSTALLER: &str = include_str!("../../../../installer/install.ps1");

fn main() -> Result<()> {
    // rustls 0.23 no longer auto-selects a CryptoProvider — it requires the
    // process to install one explicitly. Both `ring` and `aws-lc-rs` are
    // valid; we pin `ring` to match the dev-loop story (no system libcrypto
    // dependency) + because tokio-rustls in our deps already pulls it in.
    // Without this, every TLS handshake
    // panics with "Could not automatically determine the process-level
    // CryptoProvider from Rustls crate features".
    if rustls::crypto::CryptoProvider::get_default().is_none() {
        rustls::crypto::ring::default_provider()
            .install_default()
            .expect("rustls: failed to install default CryptoProvider");
    }
    let cli = Cli::parse();
    // Before there is a second thread, which would be without them.
    #[cfg(target_os = "linux")]
    if matches!(cli.command, Some(Cmd::Container { check: false, .. }))
        || std::env::var_os(iogrid_platform_linux::container::KEEPER).is_some()
    {
        container::take_rights().context("take the right that this container was given")?;
    }
    // Its standard output is a connection, so not even the log may write there.
    #[cfg(unix)]
    if matches!(cli.command, Some(Cmd::VmHost)) {
        iogrid_workload_ios::vm_host(&cli.state_dir.unwrap_or_else(default_state_dir));
        std::process::exit(1);
    }
    #[cfg(unix)]
    if matches!(cli.command, Some(Cmd::ToolsHost)) {
        iogrid_workload_ios::tools_host();
        return Ok(());
    }
    #[cfg(unix)]
    if let Some(Cmd::AiHost {
        folder,
        model,
        neural,
        longest_sound,
        run,
    }) = &cli.command
    {
        let how = iogrid_workload_ai::list::How {
            neural: *neural,
            longest_sound: std::time::Duration::from_secs(*longest_sound),
        };
        let host = iogrid_workload_ai::keeper::host(folder, model, how, run);
        // It is not dropped: that would wait for the end of what it still reads, the files or its input.
        let runtime = runtime()?;
        let code = runtime.block_on(host).unwrap_or_else(|why| {
            eprintln!("{why}");
            1
        });
        std::process::exit(code);
    }
    #[cfg(target_os = "linux")]
    if let Some(Cmd::UpdateHost { can }) = cli.command {
        use iogrid_platform_linux::update_host;
        if can {
            anyhow::ensure!(
                update_host::takes_updates(),
                "this build does not update itself"
            );
            return Ok(());
        }
        let state_dir = cli.state_dir.context("the unit names the state folder")?;
        return Ok(update_host::host(&state_dir)?);
    }
    #[cfg(all(unix, not(target_os = "linux")))]
    if matches!(cli.command, Some(Cmd::UpdateHost {})) {
        let state_dir = cli.state_dir.unwrap_or_else(default_state_dir);
        return Ok(iogrid_platform_mac::update_host::host(&state_dir)?);
    }
    // Before there is a log: nothing of what they carry gets into one.
    #[cfg(target_os = "macos")]
    if matches!(cli.command, Some(Cmd::SignInValues)) {
        use std::io::Write;
        std::process::exit(match iogrid_sign_in_help::this_mac::values() {
            Ok(values) => i32::from(std::io::stdout().write_all(&values).is_err()),
            Err(iogrid_sign_in_help::No::Macos) => iogrid_core::reader::NOT_THIS_MACOS,
            Err(_) => 1,
        });
    }
    #[cfg(target_os = "macos")]
    if matches!(cli.command, Some(Cmd::SignInReader)) {
        return runtime()?.block_on(sign_in_reader());
    }
    if matches!(cli.command, Some(Cmd::Installer)) {
        use std::io::Write;
        return Ok(std::io::stdout().write_all(INSTALLER.as_bytes())?);
    }
    // Before the service of Windows, which runs all of its life in the next lines.
    if !goes_on_after_a_fault(cli.command.as_ref()) {
        let say = std::panic::take_hook();
        std::panic::set_hook(Box::new(move |fault| {
            say(fault);
            std::process::abort();
        }));
    }
    #[cfg(windows)]
    if let Some(Cmd::UpdateHost { can, remove }) = cli.command {
        use iogrid_platform_windows::update_host;
        if can {
            return update_host::can().map_err(anyhow::Error::msg);
        } else if remove {
            return Ok(update_host::remove_the_job()?);
        }
        let is_service = windows_service::run_the_job()?;
        anyhow::ensure!(is_service, "only Windows starts this, as a service");
        return Ok(());
    }
    #[cfg(windows)]
    if matches!(cli.command, None | Some(Cmd::Run)) && windows_service::run_as_service()? {
        return Ok(());
    }
    init_tracing(matches!(cli.command, Some(Cmd::SigningKey)));
    tracing::debug!(version = env!("CARGO_PKG_VERSION"), "iogridd begins");
    runtime()?.block_on(dispatch(cli))
}

/// Half of a daemon is worse than none: its service manager starts it again, whole. The place for programs is
/// the exception, because the programs of all customers on this computer end with it.
fn goes_on_after_a_fault(command: Option<&Cmd>) -> bool {
    #[cfg(target_os = "linux")]
    return matches!(command, Some(Cmd::PlaceHost { .. }));
    #[cfg(not(target_os = "linux"))]
    {
        let _ = command;
        false
    }
}

fn runtime() -> Result<tokio::runtime::Runtime> {
    tokio::runtime::Builder::new_multi_thread()
        .enable_all()
        .build()
        .context("start the async runtime")
}

async fn dispatch(cli: Cli) -> Result<()> {
    let configures = matches!(cli.command, Some(Cmd::Configure { .. }));
    let state_dir = match &cli.state_dir {
        Some(folder) => folder.clone(),
        None if is_about_the_service(cli.command.as_ref()) => {
            folder_of_the_service().unwrap_or_else(default_state_dir)
        }
        None => default_state_dir(),
    };
    #[cfg(target_os = "linux")]
    let configures = configures && !container::is_here();
    if configures
        || cfg!(target_os = "macos")
            && matches!(
                cli.command,
                None | Some(Cmd::Run | Cmd::Pair { .. } | Cmd::Diag { .. })
            )
    {
        as_the_service(&state_dir)?;
    }
    #[cfg(target_os = "macos")]
    if matches!(
        cli.command,
        None | Some(Cmd::Run | Cmd::Pair { .. } | Cmd::Configure { .. } | Cmd::IosImage { .. })
    ) {
        not_as_root_in_a_home(&state_dir)?;
    }

    match cli.command {
        None | Some(Cmd::Run) => {
            #[cfg(target_os = "macos")]
            iogrid_workload_ios::open_more_files();
            run_daemon(&state_dir, &cli, None).await
        }
        Some(Cmd::Pair {
            code,
            coordinator_url,
            change_account,
            check,
        }) => {
            let code = the_code(code, ask_for_code)?;
            let url = coordinator_url.as_deref();
            match run_pair(&state_dir, &code, url, change_account, check).await {
                Ok(said) => {
                    println!("{said}");
                    Ok(())
                }
                Err(e) => {
                    let (text, exit_code) = refusal(&e);
                    eprintln!("{text}");
                    std::process::exit(exit_code);
                }
            }
        }
        Some(Cmd::Status) => run_status(&state_dir).await,
        Some(Cmd::Configure {
            share_connection,
            programs,
            programs_of_others,
            ai_models,
            own_devices,
            demo_direct,
            share,
        }) => {
            #[cfg(target_os = "linux")]
            let share_connection = if container::is_here() {
                not_in_a_container(&cli, programs, programs_of_others)?;
                let typed = std::env::args().any(|it| it.starts_with("--share-connection"));
                container::by_hand(&state_dir, typed, share_connection)?
            } else {
                share_connection
            };
            if let Some(yes) = own_devices {
                println!("{}", let_own_devices(&state_dir, yes)?);
            }
            let wish = share.wish();
            if wish != Wish::default() {
                let words = share_my_internet(&state_dir, wish, &sharing::System, ask_for_yes)?;
                println!("{words}");
            }
            run_configure(
                &state_dir,
                &cli,
                share_connection,
                programs,
                programs_of_others,
                ai_models,
                demo_direct,
            )
        }
        #[cfg(target_os = "linux")]
        Some(Cmd::PlaceHost {
            account,
            tools,
            disk,
            run,
        }) => {
            // As in the program that asks it. Without them the usual server says which address this home has.
            let config = DaemonConfig::read(&state_dir).unwrap_or_else(|_| {
                tracing::warn!("the settings of iogridd cannot be read, the usual ones count");
                DaemonConfig::default()
            });
            let host = iogrid_workload_program::host::Host {
                tools,
                disk,
                run,
                account,
                server: config.coordinator_url,
                public_ip: config.vpn.public_ip.trim().parse().ok(),
            };
            host.work().await.map_err(anyhow::Error::msg)
        }
        #[cfg(target_os = "linux")]
        Some(Cmd::Container { check: true, .. }) => {
            let mut config = DaemonConfig::read(&state_dir)?;
            apply_cli_settings(&mut config, &cli);
            container::check(&config).await
        }
        #[cfg(target_os = "linux")]
        Some(Cmd::Container {
            share_connection,
            programs,
            programs_of_others,
            ref coordinator_url,
            ..
        }) => {
            anyhow::ensure!(
                container::is_here(),
                "only our image starts this: https://iogrid.org/install"
            );
            not_in_a_container(&cli, programs, programs_of_others)?;
            let choice = container::Choice {
                share: share_connection == Some(true),
                vpn: cli.vpn_svc.clone(),
                server: coordinator_url.clone(),
            };
            container::keep(&state_dir, &choice).await
        }
        Some(Cmd::Diag { json }) => run_diag(&state_dir, json).await,
        Some(Cmd::IosImage { what }) => run_ios_image(&state_dir, what).await,
        Some(Cmd::SigningKey) => run_signing_key(&state_dir).await,
        #[cfg(target_os = "linux")]
        Some(Cmd::Stop | Cmd::Uninstall { .. }) if container::is_here() => anyhow::bail!(
            "Whoever made this container ends it: docker stop iogrid. To take all of it away: docker rm -f iogrid, and \
             docker volume rm iogrid"
        ),
        Some(Cmd::Pause) => run_pause(&state_dir, true).await,
        Some(Cmd::Resume) => run_pause(&state_dir, false).await,
        Some(Cmd::Stop) => match service_socket(&state_dir) {
            Some(socket) => ask_service(&socket, Question::Quit).await,
            None => run_stop().await,
        },
        #[cfg(unix)]
        Some(Cmd::VmHost | Cmd::ToolsHost | Cmd::AiHost { .. }) => unreachable!("main does it"),
        Some(Cmd::UpdateHost { .. } | Cmd::Installer) => unreachable!("main does it"),
        Some(Cmd::Connect { print }) => run_connect(&state_dir, print).await,
        Some(Cmd::Services { sign_in }) => run_services(&state_dir, sign_in).await,
        #[cfg(target_os = "macos")]
        Some(Cmd::SignInReader | Cmd::SignInValues) => unreachable!("main does it"),
        #[cfg(target_os = "macos")]
        Some(Cmd::Uninstall { keep }) => run_uninstall(cli.state_dir, &keep).await,
        #[cfg(not(target_os = "macos"))]
        Some(Cmd::Uninstall {}) => run_uninstall(cli.state_dir).await,
        #[cfg(target_os = "macos")]
        Some(Cmd::CleanUp) => {
            if !clean_up(cli.state_dir)? {
                std::process::exit(iogrid_platform_mac::service::NOTHING);
            }
            Ok(())
        }
        #[cfg(target_os = "macos")]
        Some(Cmd::RemoveService { keep }) => {
            if let Some(account) = remove_service(&keep)? {
                eprintln!("Error: {account}");
                std::process::exit(iogrid_platform_mac::service::ONLY_THE_ACCOUNT);
            }
            Ok(())
        }
        Some(Cmd::Version) => {
            println!(
                "iogridd {} ({} on {})",
                env!("CARGO_PKG_VERSION"),
                option_env!("VERGEN_GIT_SHA").unwrap_or("unknown"),
                std::env::consts::OS,
            );
            Ok(())
        }
        Some(Cmd::Update) => match service_socket(&state_dir) {
            Some(socket) => ask_service(&socket, Question::Update).await,
            None => {
                let said = status::update(&DaemonConfig::read(&state_dir)?).await;
                let said = said.map_err(|why| anyhow::anyhow!("iogridd does not do that: {why}"));
                println!("{}", said?);
                Ok(())
            }
        },
        Some(Cmd::Free) => match service_socket(&state_dir) {
            Some(socket) => ask_service(&socket, Question::Free).await,
            None => {
                let free = status::free(&DaemonConfig::read(&state_dir)?).await;
                let free =
                    free.map_err(|why| anyhow::anyhow!("iogridd does not say that: {why}"))?;
                let (words, code) = status::whether_free(&free);
                if !words.is_empty() {
                    println!("{words}");
                }
                std::process::exit(code)
            }
        },
    }
}

/// What works only outside (docs/adr/0034). Whoever names it hears that, instead of a container that leaves it out.
#[cfg(target_os = "linux")]
fn not_in_a_container(
    cli: &Cli,
    programs: Option<bool>,
    programs_of_others: Option<bool>,
) -> Result<()> {
    let builds = cli.ios_runner.is_some_and(|it| it != RunnerChoice::Off);
    let all = [
        (programs == Some(true), "IOGRID_PROGRAMS"),
        (
            programs_of_others == Some(true),
            "IOGRID_PROGRAMS_OF_OTHERS",
        ),
        (builds, "IOGRID_IOS_RUNNER"),
        (cli.android_builds == Some(true), "IOGRID_ANDROID_BUILDS"),
    ];
    let named: Vec<_> = all.iter().filter(|it| it.0).map(|it| it.1).collect();
    anyhow::ensure!(
        named.is_empty(),
        "A container shares the internet of this home and nothing else yet. Take {} out of the command. Customers' \
         programs need ioGrid itself on this computer: https://iogrid.org/install",
        named.join(" and ")
    );
    Ok(())
}

/// What somebody asks or sets at the program that runs here already.
fn is_about_the_service(command: Option<&Cmd>) -> bool {
    matches!(
        command,
        Some(
            Cmd::Configure { .. }
                | Cmd::Status
                | Cmd::Pause
                | Cmd::Resume
                | Cmd::Update
                | Cmd::Free
                | Cmd::Connect { .. }
        )
    )
}

fn default_state_dir() -> PathBuf {
    #[cfg(windows)]
    {
        iogrid_platform_windows::state_dir()
    }
    #[cfg(not(windows))]
    {
        #[cfg(target_os = "macos")]
        if let Some(folder) = state_dir_in(Path::new(iogrid_platform_mac::service::SERVICE_FILE)) {
            return folder;
        }
        std::env::var_os("HOME")
            .map(PathBuf::from)
            .unwrap_or_else(|| PathBuf::from("/var/lib/iogrid"))
            .join(".iogrid")
    }
}

/// The folder of the program that runs here as a service. Whoever asks or configures something means
/// that one: on Linux it is not always below `HOME`. What a person has written there, root does not follow.
#[cfg(target_os = "linux")]
fn folder_of_the_service() -> Option<PathBuf> {
    use iogrid_platform_linux::{is_mine_alone, system_service, systemd_unit_path};
    let system = system_service();
    let unit = if system.exists() {
        system
    } else {
        systemd_unit_path()?
    };
    is_mine_alone(&unit).then(|| state_dir_in(&unit))?
}

/// Everywhere else the usual folder is that one.
#[cfg(not(target_os = "linux"))]
fn folder_of_the_service() -> Option<PathBuf> {
    None
}

/// The socket of the service of the system, if `state_dir` is its folder: on a Mac, and on Linux that of our
/// package.
fn service_socket(state_dir: &Path) -> Option<PathBuf> {
    #[cfg(target_os = "macos")]
    {
        use iogrid_platform_mac::service;
        let folder = state_dir_in(Path::new(service::SERVICE_FILE))?;
        (folder == state_dir).then(service::socket)
    }
    #[cfg(target_os = "linux")]
    {
        use iogrid_platform_linux::{system_service, CONTROL_SOCKET, PACKAGE_SYSTEM_UNIT};
        let unit = system_service();
        let its = unit == Path::new(PACKAGE_SYSTEM_UNIT)
            && state_dir_in(&unit).is_some_and(|folder| folder == state_dir);
        its.then(|| CONTROL_SOCKET.into())
    }
    #[cfg(not(any(target_os = "macos", target_os = "linux")))]
    {
        let _ = state_dir;
        None
    }
}

/// A question for the service, on every system.
#[cfg_attr(not(unix), allow(dead_code))]
enum Question {
    Status,
    SigningKey,
    Pause,
    Resume,
    Quit,
    Connect,
    Update,
    Free,
    Images(ImageCmd),
}

/// Ask that service, and end with the exit code that it says.
async fn ask_service(socket: &Path, what: Question) -> Result<()> {
    let long = matches!(&what, Question::Images(what) if what.takes_long());
    let hear = |line: &str| {
        if long {
            say(line);
        } else {
            println!("{line}");
        }
    };
    hear_service(socket, what, hear).await
}

/// The same, and `hear` gets what it says.
#[cfg_attr(not(unix), allow(unused_variables))]
async fn hear_service(socket: &Path, what: Question, hear: impl FnMut(&str)) -> Result<()> {
    #[cfg(unix)]
    {
        use iogrid_core::control::{ask, Answer, Ask};
        let what = match what {
            Question::Status => Ask::Status,
            Question::SigningKey => Ask::SigningKey,
            Question::Pause => Ask::Pause,
            Question::Resume => Ask::Resume,
            Question::Quit => Ask::Quit,
            Question::Connect => Ask::Connect,
            Question::Update => Ask::Update,
            Question::Free => Ask::Free,
            // The service has another working folder.
            Question::Images(ImageCmd::Make {
                xcode: Some(app),
                android,
            }) => Ask::IosImage {
                what: ImageCmd::Make {
                    xcode: Some(std::path::absolute(app)?),
                    android,
                },
            },
            Question::Images(what) => Ask::IosImage { what },
        };
        match ask(socket, &what, hear).await {
            Answer::Done(0) => Ok(()),
            Answer::Done(code) => std::process::exit(code),
            Answer::No(why) => anyhow::bail!(why),
            Answer::Nobody(why) => {
                println!("iogridd does not run: {why}");
                std::process::exit(Health::NotRunning(why).exit_code());
            }
        }
    }
    #[cfg(not(unix))]
    unreachable!("Windows has no such service")
}

/// The state folder of a service of the system belongs to its account. root goes on as that
/// account, so that what it writes there is not root's, and everybody else reads how to
/// become root.
#[cfg_attr(windows, allow(clippy::unnecessary_wraps))]
fn as_the_service(state_dir: &Path) -> Result<()> {
    #[cfg(unix)]
    {
        use std::os::unix::fs::MetadataExt;
        use std::os::unix::process::CommandExt;
        let Ok(folder) = std::fs::metadata(state_dir) else {
            return Ok(());
        };
        let me = my_uid()?;
        if folder.uid() == me {
            return Ok(());
        }
        #[cfg(target_os = "macos")]
        if iogrid_platform_mac::service::Mac::default().account() != Some(folder.uid()) {
            return Ok(());
        }
        if me != 0 {
            anyhow::ensure!(
                std::fs::read_dir(state_dir).is_ok(),
                "{} belongs to the service. Put sudo in front of this command",
                state_dir.display()
            );
            return Ok(());
        }
        let mut again = std::process::Command::new(std::env::current_exe()?);
        again.args(std::env::args_os().skip(1)).current_dir("/");
        again
            .env("IOGRID_STATE_DIR", state_dir)
            .env("HOME", state_dir);
        // This process becomes the other one.
        let failed = again.uid(folder.uid()).gid(folder.gid()).exec();
        Err(failed).with_context(|| format!("go on as the owner of {}", state_dir.display()))
    }
    #[cfg(not(unix))]
    {
        let _ = state_dir;
        Ok(())
    }
}

/// sudo keeps `HOME` on a Mac. What root wrote below it would stay there: the person may not
/// delete it, and root removes nothing where a person can put a link.
#[cfg(target_os = "macos")]
fn not_as_root_in_a_home(state_dir: &Path) -> Result<()> {
    let mac = iogrid_platform_mac::service::Mac::default();
    let folder = std::path::absolute(state_dir)?;
    anyhow::ensure!(
        my_uid()? != 0 || !mac.is_of_a_person(&folder),
        "{} is in a folder of a person, and root writes nothing there. Run this without sudo, or \
         name a folder of root with --state-dir",
        folder.display()
    );
    Ok(())
}

#[cfg(unix)]
fn my_uid() -> Result<u32> {
    let out = std::process::Command::new("/usr/bin/id")
        .arg("-u")
        .output()?;
    let uid = String::from_utf8_lossy(&out.stdout).trim().parse();
    uid.context("the number of this account")
}

/// CLI flags > env vars > config.toml: clap already collapsed env into
/// `cli.*` (via `#[arg(env = ...)]`), so this is a straightforward
/// "if Some, overwrite the loaded config" pass.
fn apply_cli_settings(config: &mut DaemonConfig, cli: &Cli) {
    // A yes or a no by hand is an answer: the Mac does not ask any more by itself.
    if let Some(Cmd::Configure {
        programs: Some(_), ..
    }) = &cli.command
    {
        config.asked_about_models = true;
    }
    if let Some(url) = &cli.web_url {
        config.web_url.clone_from(url);
    }
    if let Some(url) = cli.vpn_svc.as_deref() {
        config.vpn.vpn_svc_url = url.to_string();
    }
    if let Some(addr) = cli.vpn_listen_addr.as_deref() {
        config.vpn.vpn_listen_addr = addr.to_string();
    }
    if cli.stun_server.is_some() {
        tracing::warn!("--stun-server has no effect any more; the coordinator tells the address");
    }
    if let Some(region) = cli.region.as_deref() {
        config.vpn.region = region.to_string();
    }
    if let Some(iface) = cli.wan_iface.as_deref() {
        config.vpn.wan_iface = iface.to_string();
    }
    if let Some(name) = cli.tun_ifname.as_deref() {
        config.vpn.tun_ifname = name.to_string();
    }
    if let Some(ip) = cli.public_ip.as_deref() {
        config.vpn.public_ip = ip.to_string();
    }
    if let Some(runner) = cli.ios_runner {
        config.ios_runner = runner;
    }
    if let Some(on) = cli.android_builds {
        config.android_builds = on;
    }
    if let Some(most) = cli.ios_max_builds {
        config.ios_max_builds = most.into();
    }
    if let Some(on) = cli.ios_without_home_address {
        config.ios_without_home_address = on;
    }
    if let Some(keep) = cli.ios_keep_images {
        config.ios_keep_images = keep;
    }
    if let Some(free) = cli.ios_min_free_gb {
        config.ios_min_free_gb = free;
    }
    if let Some(on) = cli.keep_awake {
        config.stay_awake(on);
    }
}

/// The settings of the program that is connected with an account. Only that one hears a word of the owner: in
/// another folder it would be a yes, or a no, that nobody hears.
fn connected(state_dir: &Path) -> Result<DaemonConfig> {
    let folder = state_dir.display();
    if let Err(e) = std::fs::read(state_dir.join("key.pem")) {
        anyhow::ensure!(
            e.kind() != std::io::ErrorKind::PermissionDenied,
            "This account may not read {folder}. {}",
            if cfg!(windows) {
                "Open PowerShell as administrator, and run it there"
            } else {
                "Put sudo in front of this command"
            }
        );
    }
    let config = DaemonConfig::read(state_dir)?;
    anyhow::ensure!(
        status::is_paired(&config),
        "In {folder} is no computer that is connected with an account, so nobody would hear this. If \
         ioGrid runs here, run the command as the one who has installed it{}, or name its folder with \
         --state-dir. If not, connect this computer first: {}/macs/new",
        if cfg!(target_os = "linux") {
            ", without sudo"
        } else {
            ""
        },
        config.web_url
    );
    Ok(config)
}

/// The owner's word about their own devices.
fn let_own_devices(state_dir: &Path, yes: bool) -> Result<String> {
    let config = connected(state_dir)?;
    own_devices::choose(state_dir, yes)
        .with_context(|| format!("write into {}", state_dir.display()))?;
    Ok(if yes {
        format!(
            "Your own devices may go into the internet through this computer. Websites then see the internet \
             address of this home. ioGrid writes down nowhere where they go. Go on at {}/use/vpn",
            config.web_url
        )
    } else {
        "None of your devices goes into the internet through this computer any more.".into()
    })
}

/// The owner's word about "Share my internet" (docs/adr/0033). Before a yes stands what it means, and it is asked for
/// once more.
fn share_my_internet(
    state_dir: &Path,
    wish: Wish,
    senses: &dyn Senses,
    ask: impl FnOnce(&str) -> std::io::Result<String>,
) -> Result<String> {
    let config = connected(state_dir)?;
    let limits = wish.limits(state_dir);
    if wish.share == Some(true) {
        let means = sharing::means(limits).map(|line| format!("  - {line}\n"));
        let question = format!(
            "To share your internet means:\n\n{}\nType yes if you want that: ",
            means.concat()
        );
        let answer = ask(&question)?;
        anyhow::ensure!(
            answer.trim().eq_ignore_ascii_case("yes"),
            "You have not said yes, so nothing was changed"
        );
    }
    wish.does(state_dir, senses).map_err(anyhow::Error::msg)?;
    Ok(match wish.share {
        Some(true) => format!(
            "People at the VPN may go into the internet through this computer. How it stands: iogridd status, or {}/macs. \
             To stop it: iogridd configure --share-my-internet no",
            config.web_url
        ),
        Some(false) => {
            "Nobody else goes into the internet through this computer any more.".into()
        }
        None => format!(
            "People at the VPN get at most {} Mbit/s and {} GB in a month, and {} of them may be here at the same time. \
             {}",
            limits.mbits,
            limits.month_gb,
            limits.guests,
            if sharing::chosen(state_dir) {
                "That counts at once."
            } else {
                "Nobody is here before you say yes: iogridd configure --share-my-internet yes"
            }
        ),
    })
}

fn ask_for_yes(question: &str) -> std::io::Result<String> {
    eprint!("{question}");
    let mut line = String::new();
    std::io::stdin().read_line(&mut line)?;
    Ok(line)
}

/// Keep the settings for every later start, so that an update or a restart
/// needs no variables.
fn run_configure(
    state_dir: &Path,
    cli: &Cli,
    share_connection: Option<bool>,
    programs: Option<bool>,
    programs_of_others: Option<bool>,
    ai_models: Option<bool>,
    demo_direct: Option<bool>,
) -> Result<()> {
    let mut config = DaemonConfig::load_or_init(state_dir).context("load daemon config")?;
    // The installer may say a yes before the service has started once.
    kept::settle(&mut config);
    apply_cli_settings(&mut config, cli);
    config.share_connection = share_connection.unwrap_or(config.share_connection);
    config.switch_programs(programs.unwrap_or(config.programs));
    let of_others = programs_of_others.unwrap_or(config.programs_of_others);
    if of_others && !config.programs {
        anyhow::bail!("--programs-of-others needs --programs true: nothing was changed");
    }
    config.switch_programs_of_others(of_others);
    if let Some(models) = ai_models {
        if !models && !of_others {
            anyhow::bail!("--ai-models false needs --programs-of-others true, or nothing would run here: nothing was changed. To switch all of it off: --programs false");
        }
        config.ai_models = models;
    }
    config.demo_direct = demo_direct.unwrap_or(config.demo_direct);
    config.save()?;
    println!("settings saved in {}", config.config_path().display());
    if let Some(why) = config.ios_settings().only_phones(config.ios_runner) {
        println!("{why}.");
        if !config.android_builds {
            println!("To switch the phones on: --android-builds true");
        }
    }
    Ok(())
}

/// Run the daemon until a signal, or `stop` for a caller that gets none.
async fn run_daemon(state_dir: &Path, cli: &Cli, stop: Option<Arc<Notify>>) -> Result<()> {
    tracing::info!(version = env!("CARGO_PKG_VERSION"), "starting iogridd");
    let mut config = DaemonConfig::load_or_init(state_dir).context("load daemon config")?;
    kept::settle(&mut config);
    apply_cli_settings(&mut config, cli);
    if let Some(pid) = cli.provider_id.as_deref() {
        config.provider_id = pid.to_string();
    }
    // VPN-544 (#544): standalone VPN-only mode. If --vpn-svc is set but
    // the daemon hasn't been paired (no provider_id from config or CLI),
    // load-or-generate a persistent UUID at `<state_dir>/provider_id`
    // so the daemon can register directly with vpn-svc without going
    // through the providers-svc pairing handshake. Subsequent boots
    // reuse the same id automatically — no flag re-pass needed.
    if !config.vpn.vpn_svc_url.trim().is_empty() && config.provider_id.trim().is_empty() {
        match iogrid_core::vpn_wiring::load_or_generate_provider_id(state_dir) {
            Ok(pid) => {
                tracing::info!(provider_id = %pid, "VPN-only standalone provider_id active");
                config.provider_id = pid;
            }
            Err(e) => {
                tracing::warn!(error = %e, "load_or_generate_provider_id failed; VPN modules will refuse to start");
            }
        }
    }
    let supervisor = Supervisor::new(config);
    if let Some(stop) = stop {
        let shutdown = supervisor.shutdown_handle();
        tokio::spawn(async move {
            stop.notified().await;
            shutdown.notify_one();
        });
    }
    let renewal = supervisor.renewal();
    supervisor.run().await?;
    if renewal.is_due() {
        std::process::exit(iogrid_core::renewal::EXIT_CODE);
    }
    Ok(())
}

/// The one of macOS itself.
const OSASCRIPT: &str = "/usr/bin/osascript";

/// Whether an address is the page of our website for this Mac. The service has an account of its
/// own, and what it says opens nothing else here: `file:` would start a program.
fn is_our_page(address: &str) -> bool {
    address.starts_with("https://iogrid.org/connect#")
        && address
            .bytes()
            .all(|b| b.is_ascii_graphic() && !matches!(b, b'"' | b'\\'))
}

/// Open the page for this computer in the browser of the person who runs this. On Linux he opens it himself:
/// who asks here is root as a rule, and the browser is not.
async fn run_connect(state_dir: &Path, print: bool) -> Result<()> {
    let socket = service_socket(state_dir)
        .context("this is for the service of a Mac, and for Linux where ioGrid's VPN application has set it up. Get the command for this machine at https://iogrid.org/onboard")?;
    let mut address = String::new();
    hear_service(&socket, Question::Connect, |line| address = line.into()).await?;
    if print {
        println!("{address}");
        return Ok(());
    }
    if cfg!(target_os = "linux") {
        println!(
            "Open this address in a browser on this computer. It counts once, for 30 minutes:"
        );
        println!("{address}");
        return Ok(());
    }
    anyhow::ensure!(
        is_our_page(&address),
        "the service did not answer with a page of https://iogrid.org, so nothing is opened"
    );
    open_in_browser(&address)
}

/// Everybody on this Mac can read a command line, and there is a secret in the address. So it
/// goes over the standard input.
fn open_in_browser(address: &str) -> Result<()> {
    use std::io::Write;
    let mut child = std::process::Command::new(OSASCRIPT)
        .arg("-")
        .stdin(std::process::Stdio::piped())
        .spawn()
        .context("start osascript")?;
    let mut to = child.stdin.take().context("speak to osascript")?;
    writeln!(to, "open location \"{address}\"")?;
    drop(to);
    anyhow::ensure!(child.wait()?.success(), "the browser did not open");
    println!("Your browser opens. Go on there.");
    Ok(())
}

#[cfg(not(unix))]
async fn run_services(_: &Path, _: bool) -> Result<()> {
    anyhow::bail!("only a Mac has such a page")
}

/// Open the page "What this Mac does", and stay for as long as it counts: it opens anew when the
/// service has started again, and ends with this program. When the service needs somebody who asks
/// macOS, that is put into the session of this person. `sign_in`: the page begins at that switch.
#[cfg(unix)]
async fn run_services(state_dir: &Path, sign_in: bool) -> Result<()> {
    use iogrid_core::control::{ask, Answer, Ask};
    use iogrid_core::services::{is_this_page, Secret, PUT_READER};
    /// The service starts again when the first switch changes, and launchd may take a while.
    const STARTS: std::time::Duration = std::time::Duration::from_secs(120);
    /// A service that ends again and again shall not fill the browser with pages.
    const PAGES: u32 = 5;

    let socket = service_socket(state_dir).context("only a Mac has such a page")?;
    let me = my_uid()?;
    anyhow::ensure!(
        me != 0,
        "run this without sudo: the page opens in your own browser"
    );
    let put_reader = || -> Result<()> {
        let home = std::env::var_os("HOME").context("there is no home folder")?;
        let program = std::env::current_exe()?;
        let mac = iogrid_platform_mac::service::Mac::default();
        Ok(mac.put_agent(Path::new(&home), me, &program)?)
    };
    let mut pages = 0;
    let mut answered = std::time::Instant::now();
    loop {
        // A new one each time. While the service starts again, a program of another account can listen in its
        // place, and the page that is open says its secret to whoever does. So that one must be worth nothing
        // to the service that comes.
        let secret = Secret::default();
        let question = Ask::Services {
            secret: secret.clone(),
        };
        let mut opened = false;
        let hear = |line: &str| {
            answered = std::time::Instant::now();
            if line == PUT_READER {
                if let Err(e) = put_reader() {
                    eprintln!("The part that asks macOS for this Mac does not start: {e:#}");
                }
            } else if !opened {
                opened = true;
                pages += 1;
                let done = if is_this_page(line) {
                    let at = if sign_in { "&help" } else { "" };
                    open_in_browser(&format!("{line}#{}{at}", secret.as_str()))
                } else {
                    Err(anyhow::anyhow!("the service did not answer with its page"))
                };
                if let Err(e) = done {
                    // Without a page there is nothing to wait for.
                    eprintln!("Error: {e:#}");
                    std::process::exit(1);
                }
            }
        };
        match ask(&socket, &question, hear).await {
            Answer::Done(_) => return Ok(()),
            Answer::No(why) => anyhow::bail!(why),
            Answer::Nobody(why) if pages == 0 || pages == PAGES || answered.elapsed() > STARTS => {
                println!("iogridd does not run: {why}");
                std::process::exit(Health::NotRunning(why).exit_code());
            }
            Answer::Nobody(_) => tokio::time::sleep(std::time::Duration::from_millis(500)).await,
        }
    }
}

/// See [`iogrid_core::reader`]. launchd starts it again whenever it ends.
#[cfg(target_os = "macos")]
async fn sign_in_reader() -> Result<()> {
    use iogrid_platform_mac::service;
    println!("started");
    let program = std::env::current_exe()?;
    let ended = iogrid_core::reader::read(&service::socket(), &program).await;
    println!("ended");
    // It is switched off, or ioGrid is not on this Mac any more.
    if matches!(ended, Ok(true)) || !service::installed_by().exists() {
        let home = std::env::var_os("HOME").context("there is no home folder")?;
        service::Mac::default().take_agent(Path::new(&home), my_uid()?)?;
    }
    Ok(())
}

/// The code that was given, or else the one that `ask` gets, for whoever does
/// not want it on a command line.
fn the_code(
    given: Option<String>,
    ask: impl FnOnce() -> std::io::Result<String>,
) -> Result<String> {
    let code = match given {
        Some(code) if !code.trim().is_empty() => code,
        _ => ask().context("read the code")?,
    };
    anyhow::ensure!(!code.trim().is_empty(), "there is no code");
    Ok(code.trim().to_string())
}

/// The first line of the standard input.
fn ask_for_code() -> std::io::Result<String> {
    use std::io::IsTerminal;
    if std::io::stdin().is_terminal() {
        eprintln!("The code of this machine, from https://iogrid.org/onboard:");
    }
    let mut line = String::new();
    std::io::stdin().read_line(&mut line)?;
    Ok(line)
}

/// The one of macOS itself: a name alone could be another program.
const PGREP: &str = if cfg!(target_os = "macos") {
    "/usr/bin/pgrep"
} else {
    "pgrep"
};

async fn run_status(state_dir: &Path) -> Result<()> {
    if let Some(socket) = service_socket(state_dir) {
        return ask_service(&socket, Question::Status).await;
    }
    let (words, code) = status::report(&DaemonConfig::read(state_dir)?).await;
    println!("{words}");
    #[cfg(target_os = "linux")]
    if container::is_here() {
        println!("{}", container::about().join("\n"));
    }
    std::process::exit(code);
}

async fn run_signing_key(state_dir: &Path) -> Result<()> {
    if let Some(socket) = service_socket(state_dir) {
        return ask_service(&socket, Question::SigningKey).await;
    }
    anyhow::ensure!(
        iogrid_workload_ios::host_macos_major() > 0,
        "only a Mac builds iPhone apps, and only it has such a key"
    );
    println!("{}", own_signing_key(state_dir)?);
    Ok(())
}

/// Not in a folder that no service uses: the service would later have another key, and the
/// owner would have told his customers a wrong one.
fn own_signing_key(state_dir: &Path) -> Result<String> {
    anyhow::ensure!(
        !DaemonConfig::read(state_dir)?.provider_id.is_empty(),
        "iogrid is not set up on this Mac yet, so it has no key. Set it up first: https://iogrid.org/onboard"
    );
    iogrid_workload_ios::public_key(state_dir).map_err(anyhow::Error::msg)
}

async fn run_pause(state_dir: &Path, on: bool) -> Result<()> {
    if let Some(socket) = service_socket(state_dir) {
        let what = if on {
            Question::Pause
        } else {
            Question::Resume
        };
        return ask_service(&socket, what).await;
    }
    let done = status::pause(&DaemonConfig::read(state_dir)?, on).await;
    done.map_err(|why| anyhow::anyhow!("iogridd does not do that: {why}"))?;
    println!("{}", if on { status::PAUSED } else { status::RESUMED });
    Ok(())
}

/// Diagnostic bundle the `iogridd diag` subcommand emits. Kept stable
/// so JSON consumers (issue auto-paste, monitoring exporters) can rely
/// on the shape. Refs #479.
#[derive(serde::Serialize)]
struct Diag {
    iogridd_version: &'static str,
    target_os: &'static str,
    state_dir: String,
    state_dir_exists: bool,
    /// Contents of state_dir (just file names + sizes) so the operator
    /// can spot a missing key.pem / bearer.txt at a glance.
    state_dir_entries: Vec<DiagEntry>,
    /// Loaded DaemonConfig.coordinator_url + state_dir + provider_id +
    /// caps — small enough to dump inline. Secrets are NOT included
    /// (the keypair lives in key.pem; bearer in bearer.txt — each is
    /// reported as present/absent + size only).
    config_summary: Option<DiagConfig>,
    /// True if state_dir/cert.pem + key.pem both exist + non-empty.
    paired: bool,
    /// True if state_dir/bearer.txt exists + non-empty. (Different
    /// from `paired` — a fresh pair without /pair-handler invocation
    /// is paired-but-no-bearer.)
    bearer_present: bool,
    /// True if the daemon answers on its local port.
    ui_bridge_reachable: bool,
    /// True if the daemon process is running on the local box. Best-
    /// effort `pgrep iogridd` minus our own pid.
    daemon_process_running: bool,
    /// Last few lines from the platform-conventional log file. Empty
    /// if the log file doesn't exist yet (fresh install).
    log_tail: Vec<String>,
    log_path_probed: String,
}

#[derive(serde::Serialize)]
struct DiagEntry {
    name: String,
    size_bytes: u64,
}

#[derive(serde::Serialize)]
struct DiagConfig {
    coordinator_url: String,
    provider_id: String,
    bandwidth_cap_gb: u64,
    cpu_cap_pct: u8,
    memory_cap_pct: u8,
    heartbeat_secs: u64,
}

async fn run_diag(state_dir: &Path, as_json: bool) -> Result<()> {
    let state_dir_exists = state_dir.exists();
    let state_dir_entries = if state_dir_exists {
        std::fs::read_dir(state_dir)
            .map(|rd| {
                rd.filter_map(|e| e.ok())
                    .filter_map(|e| {
                        let meta = e.metadata().ok()?;
                        Some(DiagEntry {
                            name: e.file_name().to_string_lossy().into_owned(),
                            size_bytes: meta.len(),
                        })
                    })
                    .collect()
            })
            .unwrap_or_default()
    } else {
        Vec::new()
    };
    // Loading config is best-effort — a corrupt config shouldn't crash
    // the diag command (that's exactly the kind of state we want to
    // surface).
    let config = DaemonConfig::read(state_dir).ok();
    let ui_bridge_reachable = match &config {
        Some(cfg) => !matches!(status::check(cfg).await, Health::NotRunning(_)),
        None => false,
    };
    let config_summary = config.map(|c| DiagConfig {
        coordinator_url: c.coordinator_url,
        provider_id: c.provider_id,
        bandwidth_cap_gb: c.bandwidth_cap_gb,
        cpu_cap_pct: c.cpu_cap_pct,
        memory_cap_pct: c.memory_cap_pct,
        heartbeat_secs: c.heartbeat_secs,
    });
    let cert_path = state_dir.join("cert.pem");
    let key_path = state_dir.join("key.pem");
    let bearer_path = state_dir.join("bearer.txt");
    let paired = file_nonempty(&cert_path) && file_nonempty(&key_path);
    let bearer_present = file_nonempty(&bearer_path);
    // pgrep iogridd minus our own pid → at least one other instance is
    // running. Best-effort; if pgrep is missing we report unknown.
    let daemon_process_running = std::process::Command::new(PGREP)
        .arg("iogridd")
        .output()
        .map(|o| {
            String::from_utf8_lossy(&o.stdout)
                .lines()
                .filter_map(|l| l.trim().parse::<u32>().ok())
                .any(|pid| pid != std::process::id())
        })
        .unwrap_or(false);
    // Log tail, where the service writes a file: launchd on macOS, the
    // daemon itself on Windows. On Linux the log is in the journal
    // (`journalctl --user -u iogridd`).
    let log_path = service_log_path(state_dir);
    let log_tail = std::fs::read_to_string(&log_path)
        .ok()
        .map(|s| {
            s.lines()
                .rev()
                .take(50)
                .map(|l| l.to_string())
                .collect::<Vec<_>>()
        })
        .map(|mut v| {
            v.reverse();
            v
        })
        .unwrap_or_default();
    let bundle = Diag {
        iogridd_version: env!("CARGO_PKG_VERSION"),
        target_os: std::env::consts::OS,
        state_dir: state_dir.display().to_string(),
        state_dir_exists,
        state_dir_entries,
        config_summary,
        paired,
        bearer_present,
        ui_bridge_reachable,
        daemon_process_running,
        log_tail,
        log_path_probed: log_path.display().to_string(),
    };
    if as_json {
        println!("{}", serde_json::to_string_pretty(&bundle)?);
    } else {
        print_diag_human(&bundle);
    }
    Ok(())
}

fn file_nonempty(p: &Path) -> bool {
    std::fs::metadata(p).map(|m| m.len() > 0).unwrap_or(false)
}

/// Where the service writes its log. On macOS `installer/install.sh` puts the
/// same path into the file for launchd.
fn service_log_path(state_dir: &Path) -> PathBuf {
    #[cfg(target_os = "macos")]
    if service_socket(state_dir).is_some() {
        return iogrid_platform_mac::service::LOG_FILE.into();
    }
    state_dir.join("iogridd.log")
}

fn print_diag_human(b: &Diag) {
    println!("iogridd diag — {} ({})", b.iogridd_version, b.target_os);
    println!();
    println!(
        "state_dir:  {} (exists={})",
        b.state_dir, b.state_dir_exists
    );
    for e in &b.state_dir_entries {
        println!("  {:<24} {:>10} bytes", e.name, e.size_bytes);
    }
    println!();
    if let Some(c) = &b.config_summary {
        println!("coordinator_url:    {}", c.coordinator_url);
        println!(
            "provider_id:        {}",
            if c.provider_id.is_empty() {
                "(unpaired)"
            } else {
                &c.provider_id
            }
        );
        println!("bandwidth_cap_gb:   {}", c.bandwidth_cap_gb);
        println!("cpu/mem_cap_pct:    {}/{}", c.cpu_cap_pct, c.memory_cap_pct);
        println!("heartbeat_secs:     {}", c.heartbeat_secs);
    } else {
        println!("config:             could not load (corrupt / missing)");
    }
    println!();
    println!("paired (cert+key):  {}", b.paired);
    println!("bearer.txt present: {}", b.bearer_present);
    println!(
        "ui_bridge reachable (127.0.0.1:7777): {}",
        b.ui_bridge_reachable
    );
    println!(
        "daemon process running:               {}",
        b.daemon_process_running
    );
    println!();
    println!("log path probed:    {}", b.log_path_probed);
    if b.log_tail.is_empty() {
        println!("log tail:           (empty or file missing)");
    } else {
        println!("log tail (last {} lines):", b.log_tail.len());
        for line in &b.log_tail {
            println!("  {}", line);
        }
    }
}

async fn run_stop() -> Result<()> {
    #[cfg(unix)]
    {
        // Best-effort: send SIGTERM via pidfile if present, else via pgrep.
        if let Ok(out) = std::process::Command::new(PGREP).arg("iogridd").output() {
            for line in String::from_utf8_lossy(&out.stdout).lines() {
                if let Ok(pid) = line.trim().parse::<i32>() {
                    if pid == std::process::id() as i32 {
                        continue;
                    }
                    let _ = std::process::Command::new("/bin/kill")
                        .arg("-TERM")
                        .arg(pid.to_string())
                        .status();
                    println!("sent SIGTERM to pid {pid}");
                }
            }
        }
        Ok(())
    }
    #[cfg(not(unix))]
    {
        // sc stop iogridd on Windows; for other platforms a no-op message.
        let _ = std::process::Command::new("sc.exe")
            .args(["stop", "iogridd"])
            .status();
        Ok(())
    }
}

/// Each line says when it was printed: whoever makes an image wants to know how
/// long each step takes.
fn say(line: &str) {
    println!("{} {line}", chrono::Local::now().format("%H:%M:%S"));
}

async fn run_ios_image(state_dir: &Path, what: ImageCmd) -> Result<()> {
    if let Some(socket) = service_socket(state_dir) {
        let long = what.takes_long();
        return tokio::select! {
            done = ask_service(&socket, Question::Images(what)) => done,
            // The service hears that this program is gone, and stops.
            () = asked_to_end() => Err(stopped(long)),
        };
    }
    let config = DaemonConfig::read(state_dir)?;
    let long = what.takes_long();
    let hear = move |line: &str| if long { say(line) } else { println!("{line}") };
    tokio::select! {
        // What this program has started ends with this future.
        done = ios_image::run(&config, what, hear) => done.map_err(anyhow::Error::msg),
        () = asked_to_end() => Err(stopped(long)),
    }
}

fn stopped(long: bool) -> anyhow::Error {
    let more = if long {
        "; the same command goes on from here"
    } else {
        ""
    };
    anyhow::anyhow!("stopped{more}")
}

/// Ctrl-C, `kill`, or a terminal that is gone.
async fn asked_to_end() {
    #[cfg(unix)]
    {
        use tokio::signal::unix::{signal, SignalKind};
        let hears = |kind| async move {
            match signal(kind) {
                Ok(mut signal) => drop(signal.recv().await),
                Err(_) => std::future::pending().await,
            }
        };
        tokio::select! {
            () = hears(SignalKind::interrupt()) => {}
            () = hears(SignalKind::terminate()) => {}
            () = hears(SignalKind::hangup()) => {}
        }
    }
    #[cfg(not(unix))]
    let _ = tokio::signal::ctrl_c().await;
}

/// Take away the service and the state folder. The program file itself belongs
/// to the installer's folder (root, or the package manager).
#[cfg(not(target_os = "macos"))]
async fn run_uninstall(state_dir: Option<PathBuf>) -> Result<()> {
    #[cfg(target_os = "linux")]
    let services = {
        use iogrid_platform_linux::{system_service, systemd_unit_path, PACKAGE_SYSTEM_UNIT};
        let system = system_service();
        // The package manager would miss its file, and bring it back with the next version.
        anyhow::ensure!(
            system != Path::new(PACKAGE_SYSTEM_UNIT),
            "iogridd came here with ioGrid's VPN application, so nothing was removed. Run: sudo iogrid-vpn earn remove"
        );
        // Before anything is gone: half of it would leave the identity here.
        if system.exists()
            && std::fs::OpenOptions::new()
                .write(true)
                .open(&system)
                .is_err()
        {
            anyhow::bail!(
                "this machine runs iogridd as a system service, so nothing was removed. Run: sudo {} uninstall",
                std::env::current_exe()?.display()
            );
        }
        [Some(system), systemd_unit_path()]
    };
    #[cfg(windows)]
    let services: [Option<PathBuf>; 0] = [];

    let services: Vec<PathBuf> = services
        .into_iter()
        .flatten()
        .filter(|service| service.exists())
        .collect();
    // sudo may keep HOME. What a service file there says, a person has written, not root.
    #[cfg(target_os = "linux")]
    let services: Vec<PathBuf> = services
        .into_iter()
        .filter(|service| iogrid_platform_linux::is_mine_alone(service))
        .collect();
    let folders = folders_to_remove(state_dir, &services);
    if cfg!(unix) && services.is_empty() && !folders.iter().any(|folder| folder.exists()) {
        // The person has done his part, and this is the one of root.
        #[cfg(target_os = "linux")]
        if my_uid()? == 0 && Path::new(iogrid_platform_linux::update_host::WATCH).exists() {
            return remove_the_updates();
        }
        anyhow::bail!(
            "nothing is installed for this account: there is neither a service nor {}. Run this as the person who installed it, or name the folder with --state-dir",
            folders[0].display()
        );
    }

    #[cfg(target_os = "linux")]
    {
        use iogrid_platform_linux::{OPENRC_PATH, SYSTEMD_UNIT, SYSTEM_UNIT_PATH};
        if services.iter().any(|s| s == Path::new(SYSTEM_UNIT_PATH)) {
            run_quietly("systemctl", &["disable", "--now", SYSTEMD_UNIT]);
        }
        if services.iter().any(|s| s == Path::new(OPENRC_PATH)) {
            run_quietly("rc-service", &["iogridd", "stop"]);
            run_quietly("rc-update", &["del", "iogridd", "default"]);
        }
        run_quietly("systemctl", &["--user", "disable", "--now", SYSTEMD_UNIT]);
    }
    #[cfg(windows)]
    {
        use iogrid_platform_windows::{uninstall_service, update_host};
        // First, because it brings iogridd back when it is in the middle of a change.
        update_host::remove_the_job().context("run this as administrator")?;
        uninstall_service().context("run this as administrator")?;
    }
    for service in &services {
        std::fs::remove_file(service).with_context(|| format!("remove {}", service.display()))?;
    }
    #[cfg(target_os = "linux")]
    if services
        .iter()
        .any(|s| s == Path::new(iogrid_platform_linux::SYSTEM_UNIT_PATH))
    {
        run_quietly("systemctl", &["daemon-reload"]);
    }

    #[cfg(unix)]
    run_stop().await?;
    #[cfg(target_os = "linux")]
    {
        remove_the_place()?;
        remove_the_updates()?;
    }

    println!("removed the service");
    for folder in folders.iter().filter(|folder| folder.exists()) {
        #[cfg(target_os = "linux")]
        let removed = iogrid_platform_linux::remove_folder(folder);
        #[cfg(not(target_os = "linux"))]
        let removed = std::fs::remove_dir_all(folder);
        removed.with_context(|| format!("remove {}", folder.display()))?;
        println!("removed {}", folder.display());
    }
    say_what_stays();
    Ok(())
}

/// The part of root for customers' programs, if there is one: its service, gVisor and containerd, the images,
/// and what programs have written.
#[cfg(target_os = "linux")]
fn remove_the_place() -> Result<()> {
    use iogrid_workload_program::host::{DISK, IP, TOOLS};
    let unit = Path::new("/etc/systemd/system/iogrid-programs.service");
    if unit.exists() && iogrid_platform_linux::is_mine_alone(unit) {
        // It cleans up after the programs before it ends.
        run_quietly(
            "systemctl",
            &["disable", "--now", "iogrid-programs.service"],
        );
        std::fs::remove_file(unit).with_context(|| format!("remove {}", unit.display()))?;
        run_quietly("systemctl", &["daemon-reload"]);
        run_quietly(IP, &["netns", "delete", "iogrid-programs"]);
        for folder in [TOOLS, DISK].map(Path::new).iter().filter(|f| f.exists()) {
            std::fs::remove_dir_all(folder)
                .with_context(|| format!("remove {}", folder.display()))?;
            println!("removed {}", folder.display());
        }
    }
    Ok(())
}

/// The job of root that gets new versions, if there is one. Somebody with a service of his own cannot
/// remove it.
#[cfg(target_os = "linux")]
fn remove_the_updates() -> Result<()> {
    use iogrid_platform_linux::update_host::{FOLDER, WATCH};
    let watch = Path::new(WATCH);
    if !watch.exists() {
        return Ok(());
    }
    let me = std::env::current_exe()?;
    if my_uid()? != 0 {
        println!(
            "What gets new versions of this program belongs to root and is still there. To remove \
             that too: sudo {} uninstall",
            me.display()
        );
        return Ok(());
    }
    let units = [
        watch.with_extension("timer"),
        watch.with_extension("service"),
    ];
    // The one that starts the others goes last, so whatever breaks off can be done again.
    for unit in units.iter().map(PathBuf::as_path).chain([watch]) {
        let name = unit.file_name().unwrap_or_default().to_string_lossy();
        run_quietly("systemctl", &["disable", "--now", &name]);
    }
    let folder = Path::new(FOLDER);
    if folder.exists() {
        std::fs::remove_dir_all(folder).with_context(|| format!("remove {FOLDER}"))?;
    }
    let program = me.with_file_name(iogrid_update::PROGRAM);
    for file in units.iter().chain([&program, &watch.to_path_buf()]) {
        match std::fs::remove_file(file) {
            Err(e) if e.kind() != std::io::ErrorKind::NotFound => {
                return Err(e).with_context(|| format!("remove {}", file.display()))
            }
            _ => {}
        }
    }
    run_quietly("systemctl", &["daemon-reload"]);
    println!("removed what gets new versions of this program");
    Ok(())
}

fn say_what_stays() {
    if let Ok(exe) = std::env::current_exe() {
        println!("the program itself is still there: {}", exe.display());
    }
}

/// Take away the service, its account and its tools, and what an older version left in
/// the account of the person. In a folder of his only the files of iogridd go.
#[cfg(target_os = "macos")]
async fn run_uninstall(state_dir: Option<PathBuf>, keep: &[What]) -> Result<()> {
    let service = iogrid_platform_mac::service::Mac::default().has_service()
        || Path::new(iogrid_workload_ios::TOOLS).exists();
    let removed = if service && my_uid()? != 0 {
        println!("The service belongs to the system; for this macOS asks for your password.");
        let mut again = std::process::Command::new("/usr/bin/sudo");
        again.arg(std::env::current_exe()?).arg("remove-service");
        if !keep.is_empty() {
            let ids: Vec<_> = keep.iter().map(|what| what.id()).collect();
            again.args(["--keep", &ids.join(",")]);
        }
        // It has said itself what is left.
        match again.status().context("sudo")? {
            done if done.success() => Ok(()),
            _ => Err(anyhow::anyhow!("it is not removed, or not all of it")),
        }
    } else if service {
        remove_service(keep).and_then(|account| match account {
            Some(account) => Err(anyhow::anyhow!(account)),
            None => Ok(()),
        })
    } else {
        Ok(())
    };
    // One of them does not stop the other: whoever runs this once gets rid of all that can go.
    let cleaned = clean_up(state_dir);
    let found = service || !matches!(cleaned, Ok(false));
    anyhow::ensure!(found, "nothing of iogridd is installed here");
    say_what_stays();
    match (removed, cleaned) {
        (Err(service), Err(person)) => Err(anyhow::anyhow!("{service:#}. {person:#}")),
        (removed, cleaned) => removed.and(cleaned.map(drop)),
    }
}

/// This needs root. What comes back is about the account, when that alone is left.
#[cfg(target_os = "macos")]
fn remove_service(keep: &[What]) -> Result<Option<String>> {
    use iogrid_platform_mac::service::{Mac, SERVICE_FILE, STATE_DIR};
    use std::io::Write;
    // Whoever asked may have ended. That nobody reads this is no reason to stop in the middle.
    let mut say = |line: String| drop(writeln!(std::io::stdout(), "{line}"));
    let tools = Path::new(iogrid_workload_ios::TOOLS);
    let state = state_dir_in(Path::new(SERVICE_FILE)).unwrap_or_else(|| STATE_DIR.into());
    let stays = |state: &Path| kept::stays(state, keep);
    let removed = Mac::default().remove_service(&state, &stays, &mut say);
    // Softnet has the rights of root, so it goes also when something else has to stay.
    if tools.exists() {
        std::fs::remove_dir_all(tools).with_context(|| format!("remove {}", tools.display()))?;
        say(format!("removed {} with Tart and Softnet", tools.display()));
    }
    say(
        "What stays: your Xcode, a Tart of your own with its images, and one setting of macOS \
         that Softnet has changed (a virtual machine has its address for ten minutes, not for a \
         day)"
            .into(),
    );
    removed.map_err(anyhow::Error::msg)
}

/// Take away what an older version left in the home folder, and in the state folder that
/// somebody names. sudo keeps `HOME` on a Mac, so for root that is the folder of a person.
/// Returns whether there was anything.
#[cfg(target_os = "macos")]
fn clean_up(state_dir: Option<PathBuf>) -> Result<bool> {
    let mac = iogrid_platform_mac::service::Mac::default();
    let me = my_uid()?;
    let program = std::env::current_exe()?;
    let mut say = |line: String| println!("{line}");
    let mut found = false;
    if let Some(home) = std::env::var_os("HOME") {
        found |= mac.clean_up(Path::new(&home), true, me, &program, &mut say)?;
    }
    if let Some(folder) = state_dir {
        let folder = std::path::absolute(folder)?;
        found |= mac.clean_up(&folder, false, me, &program, &mut say)?;
    }
    Ok(found)
}

/// The state folders that hold the identity of this machine: the one that was
/// asked for, or those that the service files name, or the usual one. With them
/// the folder that the installer copied the identity from, as long as it holds
/// the same key. All that is in these folders goes, also what is not iogridd's.
#[cfg_attr(target_os = "macos", allow(dead_code))]
fn folders_to_remove(asked: Option<PathBuf>, services: &[PathBuf]) -> Vec<PathBuf> {
    let mut folders: Vec<PathBuf> = match asked {
        Some(folder) => vec![folder],
        None => services.iter().filter_map(|s| state_dir_in(s)).collect(),
    };
    if folders.is_empty() {
        folders.push(default_state_dir());
    }
    let key = |folder: &Path| std::fs::read(folder.join("key.pem")).ok();
    let mut i = 0;
    while let Some(folder) = folders.get(i) {
        i += 1;
        let Ok(from) = std::fs::read_to_string(folder.join("adopted-from")) else {
            continue;
        };
        let from = PathBuf::from(from.trim());
        if key(folder).is_some() && key(folder) == key(&from) && !folders.contains(&from) {
            folders.push(from);
        }
    }
    folders
}

/// The state folder in a service file that `installer/install.sh` wrote. For systemd and for OpenRC it is
/// in the same words, `"IOGRID_STATE_DIR=<folder>"`.
fn state_dir_in(service: &Path) -> Option<PathBuf> {
    let text = std::fs::read_to_string(service).ok()?;
    let (_, rest) = text
        .split_once("IOGRID_STATE_DIR=")
        .or_else(|| text.split_once("<key>IOGRID_STATE_DIR</key><string>"))?;
    let folder = &rest[..rest.find(['"', '<', '\n'])?];
    Some(match folder.strip_prefix("%h/") {
        Some(inside) => PathBuf::from(std::env::var_os("HOME")?).join(inside),
        None => PathBuf::from(folder),
    })
}

#[cfg(target_os = "linux")]
fn run_quietly(program: &str, args: &[&str]) {
    let _ = std::process::Command::new(program)
        .args(args)
        .stdout(std::process::Stdio::null())
        .stderr(std::process::Stdio::null())
        .status();
}

#[cfg(test)]
mod cli_tests {
    use super::*;

    #[test]
    fn service_managers_can_start_run() {
        let cli = Cli::try_parse_from(["iogridd", "run"]).unwrap();
        assert!(matches!(cli.command, Some(Cmd::Run)));
    }

    #[cfg(target_os = "linux")]
    #[test]
    fn a_container_says_what_it_does_not_do() {
        let says = |args: &[&str]| {
            let all = ["iogridd"].iter().chain(args).chain(&["container"]);
            let cli = Cli::try_parse_from(all).unwrap();
            not_in_a_container(&cli, None, Some(false)).map_err(|e| e.to_string())
        };
        assert_eq!(says(&["--ios-runner", "off"]), Ok(()));
        let no = says(&["--ios-runner", "tart", "--android-builds", "yes"]).unwrap_err();
        assert!(
            no.contains("Take IOGRID_IOS_RUNNER and IOGRID_ANDROID_BUILDS out"),
            "{no}"
        );
        let cli = Cli::try_parse_from(["iogridd", "container"]).unwrap();
        assert!(not_in_a_container(&cli, Some(true), None).is_err());
    }

    /// What the unit and the installer of every version call.
    #[cfg(not(target_os = "macos"))]
    #[test]
    fn the_job_of_root_has_its_command() {
        for (all, only_asks) in [
            (&["iogrid-update", "update-host"][..], false),
            (&["iogridd", "update-host", "--can"], true),
        ] {
            let cli = Cli::try_parse_from(all).unwrap();
            assert!(matches!(cli.command, Some(Cmd::UpdateHost { can, .. }) if can == only_asks));
        }
    }

    /// A computer that is connected with an account has its state there.
    fn paired(state: &Path) {
        let mut config = DaemonConfig::load_or_init(state).unwrap();
        config.provider_id = "a-machine".into();
        config.save().unwrap();
        let pem = |kind| format!("-----BEGIN {kind}-----\nx\n-----END {kind}-----\n");
        iogrid_transport::identity::IdentityBundle {
            cert_pem: pem("CERTIFICATE").into_bytes(),
            key_pem: pem("PRIVATE KEY").into_bytes(),
        }
        .save(state)
        .unwrap();
    }

    /// The yes at a computer without an icon: Windows and Linux, and a Mac in its Terminal.
    #[test]
    fn the_own_devices_are_let_out_only_where_somebody_hears_it() {
        let said = |all: &[&str]| match Cli::try_parse_from(all).map(|cli| cli.command) {
            Ok(Some(Cmd::Configure { own_devices, .. })) => own_devices,
            _ => panic!("another command"),
        };
        for (word, yes) in [("yes", true), ("no", false)] {
            assert_eq!(
                said(&["iogridd", "configure", "--own-devices", word]),
                Some(yes)
            );
        }
        assert_eq!(said(&["iogridd", "configure"]), None);
        assert!(Cli::try_parse_from(["iogridd", "run", "--own-devices", "yes"]).is_err());

        let dir = tempfile::tempdir().unwrap();
        let state = dir.path().join("state");
        for yes in [true, false] {
            let why = let_own_devices(&state, yes).unwrap_err().to_string();
            assert!(why.contains("connect this computer first"), "{why}");
        }
        assert!(!state.exists(), "it leaves something in a wrong folder");

        DaemonConfig::load_or_init(&state).unwrap();
        assert!(let_own_devices(&state, true).is_err() && !own_devices::chosen(&state));
        paired(&state);
        for yes in [true, true, false, false] {
            let words = let_own_devices(&state, yes).unwrap();
            assert_eq!(own_devices::chosen(&state), yes);
            assert_eq!(words.contains("https://iogrid.org/use/vpn"), yes, "{words}");
        }
        // What is stored beside it says nothing about it.
        let_own_devices(&state, true).unwrap();
        let cli = Cli::try_parse_from(["iogridd", "--keep-awake", "1", "configure"]).unwrap();
        run_configure(&state, &cli, None, None, None, None, None).unwrap();
        assert!(own_devices::chosen(&state));
    }

    #[test]
    fn nobody_shares_before_they_have_read_what_it_means() {
        let said = |all: &[&str]| match Cli::try_parse_from(all).map(|cli| cli.command) {
            Ok(Some(Cmd::Configure { share, .. })) => share.wish(),
            _ => panic!("another command"),
        };
        assert_eq!(said(&["iogridd", "configure"]), Wish::default());
        let all = [
            "iogridd",
            "configure",
            "--share-my-internet",
            "yes",
            "--share-speed",
            "50",
            "--share-month",
            "300",
            "--share-people",
            "2",
        ];
        let wish = said(&all);
        let (share, mbits, month_gb, guests) = (Some(true), Some(50), Some(300), Some(2));
        assert_eq!(
            wish,
            Wish {
                share,
                mbits,
                month_gb,
                guests
            }
        );

        struct AtHome;
        impl Senses for AtHome {
            fn address(&self) -> Option<std::net::IpAddr> {
                None
            }
            fn look(&self) -> sharing::Here {
                sharing::Here {
                    network: sharing::Network::Router("a4:2b:b0:01:02:03".into()),
                    battery: false,
                }
            }
        }
        let dir = tempfile::tempdir().unwrap();
        let state = dir.path().join("state");
        let asks_nobody = |_: &str| -> std::io::Result<String> { panic!("it asks") };
        let why = share_my_internet(&state, wish, &AtHome, asks_nobody).unwrap_err();
        assert!(
            why.to_string().contains("connect this computer first"),
            "{why}"
        );
        paired(&state);

        for no in ["", "no\n", "y es\n"] {
            assert!(share_my_internet(&state, wish, &AtHome, |_| Ok(no.into())).is_err());
            assert!(!sharing::chosen(&state), "{no:?} is no yes");
            assert_eq!(sharing::Limits::read(&state), sharing::Limits::default());
        }
        let yes = |question: &str| {
            assert!(question.contains("at most 50 Mbit/s and 300 GB in a month"));
            Ok("Yes\r\n".into())
        };
        share_my_internet(&state, wish, &AtHome, yes).unwrap();
        assert!(sharing::chosen(&state));
        let limits = Wish {
            mbits: Some(10),
            ..Wish::default()
        };
        let words = share_my_internet(&state, limits, &AtHome, asks_nobody).unwrap();
        assert!(words.contains("10 Mbit/s and 300 GB") && words.contains("at once"));
        assert!(sharing::chosen(&state), "a limit is no word about the yes");
        let no = Wish {
            share: Some(false),
            ..Wish::default()
        };
        share_my_internet(&state, no, &AtHome, asks_nobody).unwrap();
        assert!(!sharing::chosen(&state));
        let words = share_my_internet(&state, limits, &AtHome, asks_nobody).unwrap();
        assert!(words.contains("before you say yes"), "{words}");
    }

    #[test]
    fn configure_keeps_what_was_not_given() {
        let dir = tempfile::tempdir().unwrap();
        let args = ["iogridd", "--ios-runner", "native", "--wan-iface", "ens3"];
        let more = [
            "--ios-max-builds",
            "2",
            "--ios-min-free-gb",
            "70",
            "--ios-without-home-address",
            "true",
            "--android-builds",
            "yes",
            "configure",
        ];
        let cli = Cli::try_parse_from(args.into_iter().chain(more)).unwrap();
        run_configure(dir.path(), &cli, None, None, None, None, None).unwrap();
        let cfg = DaemonConfig::read(dir.path()).unwrap();
        assert!(!cfg.share_connection && cfg.demo_direct);
        // These belong to `configure`, so nothing that starts the program can bring them.
        let share = ["--share-connection", "yes", "--demo-direct", "no"];
        assert!(Cli::try_parse_from(["iogridd", "run", "--demo-direct", "yes"]).is_err());
        let args = |all: &[&str]| Cli::try_parse_from(all.iter().chain(&share));
        assert!(args(&["iogridd", "run"]).is_err() && args(&["iogridd"]).is_err());
        let Some(Cmd::Configure {
            share_connection,
            programs,
            programs_of_others,
            demo_direct,
            ..
        }) = args(&["iogridd", "configure"]).unwrap().command
        else {
            panic!("another command");
        };
        assert_eq!((programs, programs_of_others), (None, None));
        let set = |share, programs, others, models, direct| {
            run_configure(dir.path(), &cli, share, programs, others, models, direct)
        };
        // On a Mac this is a yes beside the first one, never without it.
        assert!(set(None, None, Some(true), None, None).is_err());
        set(share_connection, Some(true), None, None, demo_direct).unwrap();
        let of_others = || DaemonConfig::read(dir.path()).unwrap().programs_of_others;
        assert!(!of_others());
        // Without ioGrid's models a Mac runs those of customers, or nothing at all.
        let models = || DaemonConfig::read(dir.path()).unwrap().ai_models;
        assert!(set(None, None, None, Some(false), None).is_err());
        assert!(models());
        set(None, None, Some(true), Some(false), None).unwrap();
        assert!(of_others() && !models());
        set(None, None, None, None, None).unwrap();
        assert!(of_others() && !models());
        // Whoever switches all of it off and on again has the models, as everybody.
        set(None, Some(false), None, None, None).unwrap();
        assert!(!of_others() && models());
        set(None, Some(true), Some(true), None, None).unwrap();
        assert!(of_others() && models());
        let args = ["iogridd", "--keep-awake", "1", "--provider-id", "x"];
        let cli = Cli::try_parse_from(args.into_iter().chain(["configure"])).unwrap();
        run_configure(dir.path(), &cli, None, None, None, None, None).unwrap();
        let cfg = DaemonConfig::read(dir.path()).unwrap();
        assert!(cfg.share_connection && cfg.programs && cfg.programs_of_others);
        assert!(!cfg.demo_direct);
        assert_eq!(cfg.ios_runner, RunnerChoice::Native);
        assert_eq!((cfg.ios_max_builds, cfg.ios_min_free_gb), (2, 70));
        assert_eq!(cfg.ios_keep_images, 2);
        assert!(cfg.ios_without_home_address && cfg.android_builds);
        assert!(Cli::try_parse_from(["iogridd", "--ios-max-builds", "3", "run"]).is_err());
        assert_eq!(cfg.vpn.wan_iface, "ens3");
        assert_eq!(cfg.stays_awake(), Some(true));
        // Only pairing may set the identity.
        assert!(cfg.provider_id.is_empty());
    }

    // A person can put a program of the same name into a folder of his. Linux and Windows
    // give a service a PATH without such folders.
    #[test]
    fn on_a_mac_a_program_is_started_by_its_full_path() {
        fn look(folder: &Path, found: &mut Vec<String>) {
            for entry in std::fs::read_dir(folder).unwrap().flatten() {
                let path = entry.path();
                if path.ends_with("tests.rs") || path.ends_with("tests") {
                    continue;
                }
                if path.is_dir() {
                    look(&path, found);
                    continue;
                }
                let text = std::fs::read_to_string(&path).unwrap_or_default();
                for part in text.split("Command::new(\"").skip(1) {
                    let name = part.split('"').next().unwrap();
                    if !name.starts_with('/') {
                        found.push(format!("{} in {}", name, path.display()));
                    }
                }
            }
        }
        let mut found = Vec::new();
        let crates = Path::new(env!("CARGO_MANIFEST_DIR")).parent().unwrap();
        for name in [
            "core",
            "platform-mac",
            "transport",
            "workload-ios",
            "workload-program",
        ] {
            look(&crates.join(name).join("src"), &mut found);
        }
        // Of Windows, and of a test.
        found.retain(|f| !f.starts_with("sc.exe in ") && !f.starts_with("setsid in "));
        assert!(found.is_empty(), "{found:?}");
    }

    #[test]
    fn uninstall_finds_the_folder_of_the_service() {
        let dir = tempfile::tempdir().unwrap();
        let put = |name: &str, text: &str| {
            let path = dir.path().join(name);
            std::fs::create_dir_all(path.parent().unwrap()).unwrap();
            std::fs::write(&path, text).unwrap();
            path
        };
        let unit = put(
            "iogridd.service",
            "[Service]\nExecStart=/x run\nEnvironment=\"IOGRID_STATE_DIR=/var/lib/io grid\"\nUser=iogrid\n",
        );
        let plist = put(
            "org.iogrid.daemon.plist",
            "  <dict>\n    <key>IOGRID_STATE_DIR</key><string>/Users/me/.iogrid</string>\n",
        );
        let openrc = put(
            "iogridd",
            "#!/sbin/openrc-run\nexport \"IOGRID_STATE_DIR=/var/lib/iogrid\"\nsupervisor=supervise-daemon\n",
        );
        let without = put("old.service", "[Service]\nExecStart=/x run\n");
        let found = |asked: Option<&str>, services: &[&PathBuf]| {
            let services: Vec<PathBuf> = services.iter().map(|s| (*s).clone()).collect();
            folders_to_remove(asked.map(PathBuf::from), &services)
        };
        assert_eq!(found(None, &[&unit]), [PathBuf::from("/var/lib/io grid")]);
        assert_eq!(found(None, &[&plist]), [PathBuf::from("/Users/me/.iogrid")]);
        assert_eq!(found(None, &[&openrc]), [PathBuf::from("/var/lib/iogrid")]);
        assert_eq!(found(None, &[&without]), [default_state_dir()]);
        assert_eq!(found(None, &[]), [default_state_dir()]);
        assert_eq!(found(Some("/mine"), &[&unit]), [PathBuf::from("/mine")]);

        // The folder that the identity came from goes too, unless it holds
        // another machine by now.
        let key = put("state/key.pem", "k1");
        let state = key.parent().unwrap().to_path_buf();
        let from = put("home/key.pem", "k1").parent().unwrap().to_path_buf();
        put("state/adopted-from", &format!("{}\n", from.display()));
        assert_eq!(
            folders_to_remove(Some(state.clone()), &[]),
            [state.clone(), from.clone()]
        );
        // That one came from a third folder before, and names itself.
        let first = put("first/key.pem", "k1").parent().unwrap().to_path_buf();
        put("home/adopted-from", &first.display().to_string());
        put("first/adopted-from", &first.display().to_string());
        assert_eq!(
            folders_to_remove(Some(state.clone()), &[]),
            [state.clone(), from, first]
        );
        put("home/key.pem", "k2");
        assert_eq!(folders_to_remove(Some(state.clone()), &[]), [state]);
    }

    #[test]
    fn a_code_needs_no_command_line() {
        let cli = Cli::try_parse_from(["iogridd", "pair", "--check"]).unwrap();
        assert!(matches!(
            cli.command,
            Some(Cmd::Pair {
                code: None,
                check: true,
                ..
            })
        ));
        let cli = Cli::try_parse_from(["iogridd", "pair", "typed"]).unwrap();
        assert!(matches!(cli.command, Some(Cmd::Pair { code: Some(c), .. }) if c == "typed"));

        let piped = || Ok("piped\n".to_string());
        assert_eq!(the_code(None, piped).unwrap(), "piped");
        assert_eq!(the_code(Some(String::new()), piped).unwrap(), "piped");
        assert_eq!(the_code(Some("typed".into()), piped).unwrap(), "typed");
        assert!(the_code(None, || Ok(String::new())).is_err());
    }

    #[test]
    fn looking_writes_nothing() {
        let dir = tempfile::tempdir().unwrap();
        let state = dir.path().join("state");
        let cfg = DaemonConfig::read(&state).unwrap();
        assert_eq!(cfg.state_dir, state);
        assert!(!state.exists());
    }
}

#[cfg(test)]
mod pairing_tests {
    use super::*;
    use iogrid_core::pair::load_or_mint_pairing_key;
    use iogrid_transport::identity::IdentityBundle;

    /// CSR carries the daemon's public key + a self-signature; key.pem
    /// is a real PEM-encoded private key (not the old placeholder
    /// comment string). Round-trip through `IdentityBundle::save/load`
    /// must succeed so that downstream `Identity::from_pem(cert, key)`
    /// in tonic does not abort with "tls configuration failed".
    #[test]
    fn load_or_mint_pairing_key_emits_real_csr_and_key() {
        let dir = tempfile::tempdir().expect("tempdir");
        let local = load_or_mint_pairing_key(dir.path()).expect("mint local key");
        assert!(
            local
                .csr_pem
                .starts_with("-----BEGIN CERTIFICATE REQUEST-----"),
            "CSR PEM header missing: {:?}",
            &local.csr_pem[..local.csr_pem.len().min(80)],
        );
        assert!(
            local.csr_pem.contains("-----END CERTIFICATE REQUEST-----"),
            "CSR PEM trailer missing",
        );
        // rcgen 0.13 emits PKCS#8 or SEC1 EC PRIVATE KEY blocks depending
        // on the keypair flavour. Accept either as long as it's a real
        // PEM block — what we explicitly reject is the pre-#235
        // "# key.pem placeholder ..." comment string.
        assert!(
            local.key_pem.starts_with("-----BEGIN"),
            "key.pem must start with a PEM block, got {:?}",
            &local.key_pem[..local.key_pem.len().min(80)],
        );
        assert!(
            !local.key_pem.contains("placeholder"),
            "key.pem must NOT be the legacy placeholder string",
        );

        // The CSR is parseable as PKCS#10 by rustls-pemfile + a minimal
        // ASN.1 sanity check via openssl-free path: we only assert PEM
        // boundaries here; full RFC-2986 validation lives on the
        // providers-svc side (see rest_pair.go CSR parsing).

        // Atomic save + reload round-trip — the exact path the
        // post-pair daemon will exercise on every restart.
        let dir = tempfile::tempdir().expect("tempdir");
        let bundle = IdentityBundle {
            cert_pem: b"-----BEGIN CERTIFICATE-----\nfake\n-----END CERTIFICATE-----\n".to_vec(),
            key_pem: local.key_pem.into_bytes(),
        };
        bundle.save(dir.path()).expect("save bundle");
        let reloaded = IdentityBundle::load(dir.path()).expect("load bundle");
        assert_eq!(reloaded.key_pem, bundle.key_pem);
    }

    /// Refs #502. Re-pairing from the same `state_dir` MUST reuse the
    /// persisted keypair so the CSR carries the same SubjectPublicKey on
    /// every call. Without this, providers-svc's `(owner, public_key)`
    /// dedupe would miss on every re-pair and orphan the existing
    /// provider row with a fresh UUID.
    #[test]
    fn load_or_mint_pairing_key_reuses_existing_keypair() {
        let dir = tempfile::tempdir().expect("tempdir");
        let first = load_or_mint_pairing_key(dir.path()).expect("first pair");
        // Simulate what run_pair does on success — persist key.pem alongside
        // the issued cert (IdentityBundle::save).
        std::fs::write(dir.path().join("key.pem"), first.key_pem.as_bytes())
            .expect("persist key.pem");
        let second = load_or_mint_pairing_key(dir.path()).expect("second pair");
        assert_eq!(
            first.key_pem, second.key_pem,
            "re-pair must reuse the persisted keypair (refs #502)",
        );
    }

    #[test]
    fn only_the_page_of_our_website_is_opened() {
        assert!(is_our_page(
            "https://iogrid.org/connect#v=1&s=0f&name=Mac+mini"
        ));
        for other in [
            "",
            "file:///Users/Shared/x.app",
            "http://iogrid.org/connect#v=1",
            "https://iogrid.org.example/connect#v=1",
            "https://iogrid.org@example.com/connect#v=1",
            "https://iogrid.org/other#v=1",
            "https://iogrid.org/connect#\"",
            "https://iogrid.org/connect#\\",
            "https://iogrid.org/connect#a b",
            "https://iogrid.org/connect#\nfile:",
        ] {
            assert!(!is_our_page(other), "{other}");
        }
    }

    /// A server for one request after the other: `answer` gets the body and
    /// returns status and body, or `None` to hang up without an answer.
    async fn server<F>(mut answer: F) -> String
    where
        F: FnMut(serde_json::Value) -> Option<(u16, String)> + Send + 'static,
    {
        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}", listener.local_addr().unwrap());
        tokio::spawn(async move {
            while let Ok((mut socket, _)) = listener.accept().await {
                let mut seen = Vec::new();
                let body = loop {
                    let mut part = [0; 4096];
                    let n = socket.read(&mut part).await.unwrap_or(0);
                    seen.extend_from_slice(&part[..n]);
                    let text = String::from_utf8_lossy(&seen);
                    if let Some((_, body)) = text.split_once("\r\n\r\n") {
                        if let Ok(json) = serde_json::from_str(body) {
                            break json;
                        }
                    }
                    assert!(n > 0, "no whole request: {text}");
                };
                if let Some((status, text)) = answer(body) {
                    let head = format!(
                        "HTTP/1.1 {status} X\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                        text.len()
                    );
                    let _ = socket.write_all((head + &text).as_bytes()).await;
                }
            }
        });
        url
    }

    fn accepted(id: &str) -> Option<(u16, String)> {
        let cert = "-----BEGIN CERTIFICATE-----\nx\n-----END CERTIFICATE-----\n";
        let body = serde_json::json!({"cert_pem": cert, "provider_id": id, "server_ca_pem": ""});
        Some((200, body.to_string()))
    }

    fn refused(status: u16, reason: &str) -> Option<(u16, String)> {
        Some((status, serde_json::json!({ "error": reason }).to_string()))
    }

    /// The key is on the disk before the server sees it, so whoever runs the
    /// same command again after a lost answer is the same machine.
    #[tokio::test]
    async fn a_lost_answer_makes_no_second_machine() {
        let dir = tempfile::tempdir().unwrap();
        let state = dir.path().join("state");
        let keys = Arc::new(std::sync::Mutex::new(Vec::new()));
        let (seen, key_file) = (keys.clone(), state.join("key.pem"));
        let url = server(move |body| {
            let on_disk = std::fs::read_to_string(&key_file).unwrap_or_default();
            seen.lock().unwrap().push((
                body["csr_pem"].as_str().unwrap().to_string(),
                on_disk.starts_with("-----BEGIN"),
            ));
            None
        })
        .await;
        let e = run_pair(&state, "c", Some(&url), false, false)
            .await
            .unwrap_err();
        assert!(refusal(&e).0.contains("with the same code"), "{e:#}");
        let kept = std::fs::read(state.join("key.pem")).unwrap();
        {
            let keys = keys.lock().unwrap();
            assert_eq!(keys.len(), 3, "it asks again by itself");
            assert!(keys
                .iter()
                .all(|(csr, stored)| *stored && *csr == keys[0].0));
        }

        let url = server(|_| accepted("p1")).await;
        let said = run_pair(&state, "c", Some(&url), false, false)
            .await
            .unwrap();
        assert_eq!(said, "paired: provider_id=p1");
        assert_eq!(std::fs::read(state.join("key.pem")).unwrap(), kept);
        assert!(status::is_paired(&DaemonConfig::read(&state).unwrap()));
    }

    /// The person reads the server's own reason, and a refusal leaves nothing.
    #[tokio::test]
    async fn a_refusal_says_why_and_leaves_nothing() {
        let dir = tempfile::tempdir().unwrap();
        let state = dir.path().join("state");
        for (status, exit, reason, hint) in [
            (412, 1, "this machine was suspended", "does not change that"),
            (
                403,
                1,
                "this code has expired",
                "https://iogrid.org/onboard",
            ),
            (
                409,
                5,
                "this machine is in another account",
                "--change-account",
            ),
        ] {
            let url = server(move |_| refused(status, reason)).await;
            let e = run_pair(&state, "c", Some(&url), false, false)
                .await
                .unwrap_err();
            let (text, code) = refusal(&e);
            assert!(text.contains(reason) && text.contains(hint), "{text}");
            assert_eq!(code, exit, "{text}");
            assert_eq!(status == 403, text.contains("new command"), "{text}");
            assert!(!state.exists(), "{status} left something behind");
        }
        // A key that was there before stays.
        std::fs::create_dir(&state).unwrap();
        let old = load_or_mint_pairing_key(&state).unwrap().key_pem;
        std::fs::write(state.join("key.pem"), &old).unwrap();
        let url = server(|_| refused(403, "no")).await;
        run_pair(&state, "c", Some(&url), false, false)
            .await
            .unwrap_err();
        assert_eq!(std::fs::read_to_string(state.join("key.pem")).unwrap(), old);
    }

    /// Some proxy between answers the second try, but the first one may have
    /// paired this machine: the key stays, for the same command once more.
    #[tokio::test]
    async fn a_refusal_after_a_lost_answer_keeps_the_key() {
        let dir = tempfile::tempdir().unwrap();
        let state = dir.path().join("state");
        let mut tries = 0;
        let url = server(move |_| {
            tries += 1;
            (tries > 1).then(|| (404, "404 page not found".into()))
        })
        .await;
        let e = run_pair(&state, "c", Some(&url), false, false)
            .await
            .unwrap_err();
        assert!(refusal(&e).0.contains("404 page not found"), "{e:#}");
        let kept = std::fs::read_to_string(state.join("key.pem")).unwrap();
        let next = load_or_mint_pairing_key(&state).unwrap();
        assert_eq!((next.new, next.key_pem), (false, kept));
    }

    /// A key that is there and cannot be read is not "no key".
    #[tokio::test]
    async fn a_key_that_cannot_be_read_stays() {
        let dir = tempfile::tempdir().unwrap();
        // Unreadable for everybody, root too.
        let key = dir.path().join("key.pem");
        std::fs::create_dir(&key).unwrap();
        let url = server(|_| panic!("the server was asked")).await;
        let e = run_pair(dir.path(), "c", Some(&url), false, false)
            .await
            .unwrap_err();
        assert!(format!("{e:#}").contains("read the key"), "{e:#}");
        assert!(key.is_dir());
    }

    /// The server is told which machine this is and whether it may move, and a
    /// check writes nothing.
    #[tokio::test]
    async fn a_paired_machine_says_who_it_is() {
        let dir = tempfile::tempdir().unwrap();
        let bodies = Arc::new(std::sync::Mutex::new(Vec::new()));
        let seen = bodies.clone();
        let url = server(move |body| {
            seen.lock().unwrap().push(body.clone());
            if body["check"] == true {
                Some((200, "{}".into()))
            } else {
                accepted("p1")
            }
        })
        .await;
        run_pair(&dir.path().join("none"), "c", Some(&url), false, true)
            .await
            .unwrap();
        assert!(!dir.path().join("none").exists(), "a check writes nothing");
        run_pair(dir.path(), "c", Some(&url), false, false)
            .await
            .unwrap();
        let account = || DaemonConfig::read(dir.path()).unwrap().account;
        assert_eq!(account(), "", "a code of an older server");
        run_pair(
            dir.path(),
            "d.YWzigKZAZXhhbXBsZS5jb20",
            Some(&url),
            true,
            false,
        )
        .await
        .unwrap();
        assert_eq!(account(), "al…@example.com");
        for nonsense in ["d.", "d.%%", "d._w", "d.G1szMW0"] {
            run_pair(dir.path(), nonsense, Some(&url), false, false)
                .await
                .unwrap();
            assert_eq!(account(), "", "{nonsense}");
        }
        let bodies = bodies.lock().unwrap();
        assert_eq!(bodies[0]["check"], true);
        assert_eq!(bodies[1].get("provider_id"), None);
        assert_eq!(bodies[1].get("change_account"), None);
        assert_eq!(bodies[2]["provider_id"], "p1");
        assert_eq!(bodies[2]["change_account"], true);
        assert_eq!(bodies[2].get("check"), None);
    }

    /// Whoever has answered at the Mac, or in the command that installs it, is not asked by the menu bar app. The
    /// next owner is.
    #[tokio::test]
    async fn only_another_account_is_asked_about_ai_again() {
        for (words, asked) in [
            (&["--programs", "false"][..], true),
            (&["--programs", "true"], true),
            (&[], false),
        ] {
            let all = ["iogridd", "configure"].iter().chain(words);
            let mut config = DaemonConfig::default();
            apply_cli_settings(&mut config, &Cli::try_parse_from(all).unwrap());
            assert_eq!(config.asked_about_models, asked, "{words:?}");
        }
        let dir = tempfile::tempdir().unwrap();
        let config = || DaemonConfig::read(dir.path()).unwrap();
        let mut before = config();
        before.asked_about_models = true;
        before.save().unwrap();
        // The first one is that of whoever has just installed it.
        for (id, change_account, asked) in
            [("p1", false, true), ("p1", true, true), ("p2", true, false)]
        {
            let url = server(move |_| accepted(id)).await;
            run_pair(dir.path(), "c", Some(&url), change_account, false)
                .await
                .unwrap();
            assert_eq!(config().asked_about_models, asked, "{id} {change_account}");
        }
        // Its owner took it out of his account, and it joins another one without that word.
        let mut answered = config();
        answered.asked_about_models = true;
        answered.save().unwrap();
        let url = server(|_| accepted("p3")).await;
        run_pair(dir.path(), "c", Some(&url), false, false)
            .await
            .unwrap();
        assert!(!config().asked_about_models);
    }

    /// Customers know the key for the results of iOS builds: it changes with the owner of
    /// the machine, and with nothing else. The yes to the owner's own devices goes with them.
    #[tokio::test]
    async fn only_another_account_takes_the_signing_key_away() {
        let dir = tempfile::tempdir().unwrap();
        let key = dir.path().join(iogrid_workload_ios::KEY_FILE);
        assert!(own_signing_key(dir.path()).is_err());
        assert!(!key.exists(), "nobody has set this machine up");
        let url = server(move |_| accepted("p1")).await;
        run_pair(dir.path(), "c", Some(&url), false, false)
            .await
            .unwrap();
        for (id, change_account, known, stays) in [
            ("p1", false, true, true),
            ("p1", true, true, true),
            ("p2", true, true, false),
            // Whose machine it was is not known any more.
            ("p2", true, false, false),
        ] {
            own_devices::choose(dir.path(), true).unwrap();
            if !known {
                std::fs::remove_file(dir.path().join("config.toml")).unwrap();
            }
            let url = server(move |_| accepted(id)).await;
            std::fs::write(&key, "x").unwrap();
            run_pair(dir.path(), "c", Some(&url), change_account, false)
                .await
                .unwrap();
            assert_eq!(key.exists(), stays, "{id}, {change_account}");
            let own = own_devices::chosen(dir.path());
            assert_eq!(own, stays, "{id}, {change_account}");
        }
        // Its owner has taken it out of the account on the website, and then it joins another one.
        let url = server(move |_| accepted("p3")).await;
        own_devices::choose(dir.path(), true).unwrap();
        run_pair(dir.path(), "c", Some(&url), false, false)
            .await
            .unwrap();
        assert!(!own_devices::chosen(dir.path()), "nobody there has said so");
        assert!(own_signing_key(dir.path()).unwrap().contains("PUBLIC KEY"));
    }

    /// Refs #502. Genuine first-pair (no `key.pem` on disk) mints fresh
    /// each time. Two back-to-back invocations on an empty state_dir
    /// produce different keypairs — confirms the reuse path is gated on
    /// the file actually existing rather than always producing the same
    /// deterministic bytes.
    #[test]
    fn load_or_mint_pairing_key_mints_fresh_when_no_existing_key() {
        let dir_a = tempfile::tempdir().expect("tempdir");
        let dir_b = tempfile::tempdir().expect("tempdir");
        let a = load_or_mint_pairing_key(dir_a.path()).expect("mint a");
        let b = load_or_mint_pairing_key(dir_b.path()).expect("mint b");
        assert_ne!(
            a.key_pem, b.key_pem,
            "two fresh-mint calls must produce distinct keypairs",
        );
    }

    /// Refs #502. An empty `key.pem` (truncated file, half-written from a
    /// crash) is treated as "no key" — fresh-mint path runs rather than
    /// failing the parse.
    #[test]
    fn load_or_mint_pairing_key_mints_fresh_when_existing_key_is_empty() {
        let dir = tempfile::tempdir().expect("tempdir");
        std::fs::write(dir.path().join("key.pem"), b"   \n").expect("write empty");
        let local = load_or_mint_pairing_key(dir.path()).expect("fresh mint");
        assert!(
            local.key_pem.contains("-----BEGIN"),
            "fresh-mint must produce a real PEM block",
        );
    }
}

#[cfg(all(test, target_os = "linux"))]
mod memory_tests {
    use std::os::unix::fs::FileExt;

    /// Looks at a place in the memory of this process after it was given back, as somebody would who reads it.
    #[test]
    fn nothing_stays_of_what_went_through_it() {
        let memory = std::fs::File::open("/proc/self/mem").unwrap();
        let mut left = vec![0; 4000];
        let words = std::hint::black_box(vec![0xA5_u8; 4000]);
        let at = words.as_ptr() as u64;
        memory.read_exact_at(&mut left, at).unwrap();
        assert_eq!(left, words);
        drop(words);
        memory.read_exact_at(&mut left, at).unwrap();
        let stay = left.iter().filter(|b| **b == 0xA5).count();
        assert!(stay < 100, "{stay} bytes of 4000 are still there");
    }
}
