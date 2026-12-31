//! The machines of customers' programs (docs/adr/0027): a small Linux for each run, in the same room as the
//! machines for builds and phones, and started the same way. What happens in one is the matter of
//! `iogrid-workload-program`.

use iogrid_workload_program::RunId;

/// Every such machine is called this and the id of its run.
const PREFIX: &str = "iogridd-program-";
/// Beside what Tart makes, a machine has these two in its folder.
const IMAGE: &str = "image.tar";
const DATA: &str = "data.img";

#[cfg(unix)]
pub(crate) fn name(run: &RunId) -> String {
    format!("{PREFIX}{run}")
}

/// The run that a machine belongs to, if it is one of these.
pub(crate) fn of_vm(name: &str) -> Option<RunId> {
    RunId::try_from(name.strip_prefix(PREFIX)?.to_string()).ok()
}

/// What such a machine is started with, beside its name. The one that starts it says this, and an order cannot
/// change it: no address may be reached, the disk that it starts from cannot be written to, and all else that it
/// gets lies in its own folder.
pub(crate) fn options(folder: &std::path::Path) -> Result<[String; 3], String> {
    let folder = folder.to_str().unwrap_or_default();
    // Tart would read on behind these.
    if !folder.starts_with('/') || folder.contains([':', ',']) {
        return Err(format!(
            "a virtual machine cannot have its disks in {folder:?}"
        ));
    }
    Ok([
        "--root-disk-opts=ro".into(),
        format!("--disk={folder}/{IMAGE}:ro"),
        // It is gone when the machine is: nothing has to be safe on it at any time.
        format!("--disk={folder}/{DATA}:sync=none"),
    ])
}

/// Customers' programs come from this macOS on. There the trial on a real Mac was green
/// (`workload-program/tests/real-mac.sh`); on an older one Softnet is another version, and Apple's process too.
const FROM_MACOS: u32 = 26;

/// Why a Mac with this macOS takes no program of a customer, for its owner.
pub fn why_no_programs(macos: u32) -> Option<String> {
    (macos < FROM_MACOS).then(|| {
        format!(
            "Programs of other people need macOS {FROM_MACOS} or newer, and this Mac has {macos}."
        )
    })
}

#[cfg(unix)]
pub use unix::{forget_programs, sum_of, ProgramDisk, Programs};

/// On Windows no program of a customer has such a machine.
#[cfg(not(unix))]
pub async fn forget_programs(_: &crate::Settings) -> Result<(), String> {
    Ok(())
}

#[cfg(unix)]
mod unix {
    use std::fs::{remove_file, OpenOptions};
    use std::io::{self, ErrorKind, Read as _};
    use std::os::unix::fs::OpenOptionsExt;
    use std::path::{Path, PathBuf};
    use std::sync::Arc;
    use std::time::Duration;

    use async_trait::async_trait;
    use iogrid_workload_program::mac::{Held, Machine, Machines, Runs, Size};
    use iogrid_workload_program::RunId;
    use sha2::{Digest, Sha256};

    use super::{name, of_vm, why_no_programs, DATA, IMAGE};
    use crate::images::Images;
    use crate::mac::{self, Blocked};
    use crate::tart::{Tart, COMMAND_LIMIT};
    use crate::vm_host::Running;
    use crate::{Runner, Settings};

    /// ioGrid's own model needs a moment to leave.
    const LEAVES: Duration = Duration::from_secs(60);
    /// The address of a socket is never longer on a Mac. The folder of a test is not on one.
    const LONGEST: usize = if cfg!(test) { 4096 } else { 103 };

    /// The disk that every such machine starts from.
    pub trait ProgramDisk: Send + Sync {
        /// Where it is, and its SHA-256 as the program knows it. An error says why it is not here, for the owner.
        fn place(&self) -> Result<(PathBuf, String), String>;
        /// The copy for a machine was another one. It has to be fetched again.
        fn is_damaged(&self);
    }

    /// Deletes all that is here for customers' programs: every machine, also one that still runs, their images, and
    /// what the machines start from. The owner has switched them off, or never on.
    pub async fn forget_programs(settings: &Settings) -> Result<(), String> {
        let images = Tart::new(settings).images;
        for run in there(&images)? {
            tracing::info!(%run, "deleting the machine of a program: they are switched off");
            delete(&images, &run).await?;
        }
        for folder in ["programs", "program-machine"] {
            let folder = images.home.join(folder);
            if folder.exists() {
                crate::images::remove(folder).await?;
            }
        }
        Ok(())
    }

    fn there(images: &Images) -> Result<Vec<RunId>, String> {
        let folder = images.home.join("vms");
        let names = std::fs::read_dir(&folder).and_then(|all| {
            let name = |e: io::Result<std::fs::DirEntry>| e.map(|e| e.file_name());
            all.map(name).collect::<io::Result<Vec<_>>>()
        });
        match names {
            Ok(names) => Ok(names.iter().filter_map(|n| of_vm(n.to_str()?)).collect()),
            Err(e) if e.kind() == ErrorKind::NotFound => Ok(Vec::new()),
            Err(e) => Err(format!("{}: {e}", folder.display())),
        }
    }

    async fn delete(images: &Images, run: &RunId) -> Result<(), String> {
        // It has been asked to end before, or there is no time for that.
        let gone = images.delete_vm(&images.home, &name(run), None, "0").await;
        gone.map_err(|_| "the machine of an old program cannot be deleted".into())
    }

    /// The part of this Mac that programs can have beside its builds and phones.
    pub struct Programs {
        runner: Arc<Runner>,
        disk: Box<dyn ProgramDisk>,
        macos: u32,
    }

    /// A machine that is switched on.
    struct On {
        runner: Arc<Runner>,
        name: String,
        running: Running,
    }

    #[async_trait]
    impl Runs for On {
        async fn ended(&mut self) -> String {
            self.running.ended().await;
            let images = &self.runner.tart.images;
            // The program begins anew elsewhere, and nobody waits with that for a report about this machine.
            let why = images.why_it_ended(&self.name, &mut self.running, Duration::ZERO);
            why.await
        }
    }

    impl Programs {
        /// The Mac of this runner.
        pub fn beside(runner: &Arc<Runner>, disk: Box<dyn ProgramDisk>) -> Self {
            Self {
                runner: Arc::clone(runner),
                disk,
                macos: crate::host_macos_major(),
            }
        }

        /// As if this Mac had that macOS: for tests, and for the trial that shows whether an older one can do it.
        #[must_use]
        pub fn on_macos(mut self, macos: u32) -> Self {
            self.macos = macos;
            self
        }

        /// Where their images lie. It has no name of its own beside the other folders: the installer knows them
        /// all, and an older one would take a new one for a file of the owner.
        pub fn images_in(state_dir: &Path) -> PathBuf {
            crate::images::home(state_dir).join("programs")
        }

        /// The same for what every machine starts from.
        pub fn machine_in(state_dir: &Path) -> PathBuf {
            crate::images::home(state_dir).join("program-machine")
        }

        fn images(&self) -> &Images {
            &self.runner.tart.images
        }
    }

    #[async_trait]
    impl Machines for Programs {
        async fn free(&self) -> Result<Size, String> {
            let runner = &self.runner;
            if let Some(why) = why_no_programs(self.macos) {
                return Err(why);
            }
            if let Some(why) = runner.why_none() {
                return Err(why.why().into());
            }
            self.disk.place()?;
            if let Some(job) = self.images().job() {
                return Err(format!("This Mac is busy with something else: {job}."));
            }
            self.images().owner_has_memory().await?;
            runner
                .tart
                .can_start()
                .await
                .map_err(|e| e.why().to_string())?;
            let memory_mib = runner.room.free();
            if memory_mib == 0 {
                return Err(
                    "This Mac has something else to do now. Programs wait for its end.".into(),
                );
            }
            Ok(Size {
                cpus: runner.cpus_of_a_program,
                memory_mib,
            })
        }

        async fn enter(&self, memory_mib: u32) -> Option<Held> {
            if self.runner.room.free() < memory_mib {
                return None;
            }
            // As each virtual machine has it: until it is free, nobody makes an image.
            let vm = self.images().place_for_a_build().ok()?;
            let enters = self.runner.room.enter_for_a_program(memory_mib);
            let room = tokio::time::timeout(LEAVES, enters).await.ok()??;
            // Nothing of a customer belongs into a backup, and his image comes next.
            self.images()
                .without_backup(&self.images().home)
                .await
                .ok()?;
            Some(Box::new((room, vm, mac::awake(&self.images().tools))))
        }

        async fn start(&self, run: &RunId, machine: &Machine) -> Result<Box<dyn Runs>, String> {
            let (images, name) = (self.images(), name(run));
            if self.socket(run).as_os_str().len() > LONGEST {
                return Err("the folder of ioGrid has too long a name for a machine".into());
            }
            let (disk, sum) = self.disk.place()?;
            let (cpus, memory) = (
                machine.size.cpus.to_string(),
                machine.size.memory_mib.to_string(),
            );
            for args in [
                &["create", "--linux", "--disk-size=1", &name][..],
                &["set", &name, "--cpu", &cpus, "--memory", &memory],
            ] {
                images.call(args, COMMAND_LIMIT).await?;
            }
            let (folder, machine) = (images.vm(&name), machine.clone());
            let put = tokio::task::spawn_blocking(move || put_disks(&folder, &disk, &machine));
            let put = put.await.map_err(io::Error::other).flatten();
            let copy = put.map_err(|e| format!("the disks of a machine cannot be made: {e}"))?;
            if copy != sum {
                self.disk.is_damaged();
                return Err("the disk that machines start from is damaged".into());
            }
            let running = images.run_vm(&name, &Blocked::everything(), None).await?;
            Ok(Box::new(On {
                runner: Arc::clone(&self.runner),
                name,
                running,
            }))
        }

        async fn delete(&self, run: &RunId) -> Result<(), String> {
            delete(self.images(), run).await
        }

        fn there(&self) -> Result<Vec<RunId>, String> {
            there(self.images())
        }

        fn socket(&self, run: &RunId) -> PathBuf {
            self.images().vm(&name(run)).join("control.sock")
        }
    }

    /// The three disks of a machine: its own copy of the one that it starts from and of the image, and an empty
    /// one. On a Mac a copy takes no space and no time. It is no second name of the same file, so that nothing that
    /// a machine might ever do to its own reaches the next run.
    ///
    /// The result is the SHA-256 of the machine's own copy of the first one: what was right an hour ago may not be
    /// any more, and nobody changes this one between now and its start.
    fn put_disks(folder: &Path, disk: &Path, machine: &Machine) -> io::Result<String> {
        let root = folder.join("disk.img");
        // Tart has made an empty one.
        remove_file(&root)?;
        std::fs::copy(disk, &root)?;
        std::fs::copy(&machine.archive, folder.join(IMAGE))?;
        let mut data = OpenOptions::new();
        let data = data.write(true).create_new(true).mode(0o600);
        data.open(folder.join(DATA))?
            .set_len(u64::from(machine.data_mib) << 20)?;
        sum_of(&root)
    }

    /// The SHA-256 of a file.
    pub fn sum_of(file: &Path) -> io::Result<String> {
        let mut sum = Sha256::new();
        let mut file = std::fs::File::open(file)?;
        let mut piece = vec![0; 1 << 20];
        loop {
            match file.read(&mut piece)? {
                0 => break Ok(format!("{:x}", sum.finalize())),
                n => sum.update(&piece[..n]),
            }
        }
    }
}
