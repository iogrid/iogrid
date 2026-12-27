//! The control group of a run: what the kernel lets it have, whatever it does (cgroup v2).

use std::fs;
use std::io;
use std::path::{Path, PathBuf};
use std::time::Duration;

use crate::order::Order;

/// The controllers that a limit needs.
const NEEDED: [&str; 3] = ["cpu", "memory", "pids"];
/// Threads of this computer for one run, those of gVisor with them. A program that starts others without
/// end meets it.
const THREADS: u32 = 4096;

/// The group of one run.
#[derive(Debug, Clone)]
pub(super) struct Group {
    folder: PathBuf,
}

impl Group {
    /// `all`: the group of this service.
    pub(super) fn of(all: &Path, name: &str) -> Self {
        Self {
            folder: all.join(format!("run-{name}")),
        }
    }

    /// As gVisor wants to hear it: from the top of all groups on.
    pub(super) fn name(&self, top: &Path) -> String {
        let name = self.folder.strip_prefix(top).unwrap_or(&self.folder);
        format!("/{}", name.display())
    }

    /// Makes it with the limits of the order. gVisor joins a group that is there and changes nothing in it.
    pub(super) fn make(&self, order: &Order) -> io::Result<()> {
        fs::create_dir_all(&self.folder)?;
        // Above what was ordered the kernel first slows a program down, and makes it write to the disk what waits
        // for that. Whoever writes a lot would else be ended for what the kernel keeps for him. A program that
        // really wants more has ended a moment later.
        let memory = u64::from(order.memory_mib) << 20;
        let end = memory + (u64::from((order.memory_mib / 32).clamp(16, 256)) << 20);
        self.set("memory.high", &memory.to_string())?;
        self.set("memory.max", &end.to_string())?;
        // The kernel ends all of the run, and not one part of it.
        self.set("memory.oom.group", "1")?;
        // Only where the computer has swap.
        if self.folder.join("memory.swap.max").exists() {
            self.set("memory.swap.max", "0")?;
        }
        self.set(
            "cpu.max",
            &format!("{} 100000", u64::from(order.cpus) * 100_000),
        )?;
        self.set("pids.max", &THREADS.to_string())?;
        // A kernel that rounds or refuses says so here and not in the middle of a run.
        let has = self.get("memory.max")?.parse::<u64>().unwrap_or(u64::MAX);
        if has > end {
            return Err(io::Error::other("the limit of the memory does not hold"));
        }
        Ok(())
    }

    fn set(&self, name: &str, value: &str) -> io::Result<()> {
        let file = self.folder.join(name);
        fs::write(&file, value)
            .map_err(|e| io::Error::new(e.kind(), format!("{}: {e}", file.display())))
    }

    fn get(&self, name: &str) -> io::Result<String> {
        Ok(fs::read_to_string(self.folder.join(name))?
            .trim()
            .to_string())
    }

    /// Whether the kernel has ended something in it because of the memory.
    pub(super) fn wanted_more_memory(&self) -> bool {
        let events = self.get("memory.events").unwrap_or_default();
        let kills = events.lines().find_map(|l| l.strip_prefix("oom_kill "));
        kills.is_some_and(|n| n.trim() != "0")
    }

    /// What it uses now, in MiB.
    pub(super) fn memory_mib(&self) -> u32 {
        let bytes = self
            .get("memory.current")
            .ok()
            .and_then(|n| n.parse::<u64>().ok());
        u32::try_from(bytes.unwrap_or(0) >> 20).unwrap_or(u32::MAX)
    }

    /// Ends everything in it at once.
    pub(super) fn kill(&self) -> io::Result<()> {
        match self.set("cgroup.kill", "1") {
            Err(e) if e.kind() == io::ErrorKind::NotFound => Ok(()),
            done => done,
        }
    }

    /// Ends everything and takes the group away.
    pub(super) async fn remove(&self) -> io::Result<()> {
        for _ in 0..100 {
            self.kill()?;
            match self.rmdir() {
                Err(e) if e.kind() == io::ErrorKind::ResourceBusy => {}
                Err(e) if e.kind() == io::ErrorKind::NotFound => return Ok(()),
                done => return done,
            }
            tokio::time::sleep(Duration::from_millis(100)).await;
        }
        Err(io::Error::other("something in it does not end"))
    }

    fn rmdir(&self) -> io::Result<()> {
        // gVisor may have made one inside.
        for inner in fs::read_dir(&self.folder)?.flatten() {
            if inner.file_type().is_ok_and(|t| t.is_dir()) {
                fs::remove_dir(inner.path())?;
            }
        }
        fs::remove_dir(&self.folder)
    }
}

/// The groups of runs that are there.
pub(super) fn names(all: &Path) -> Vec<String> {
    let folders = fs::read_dir(all).into_iter().flatten().flatten();
    let name = |e: fs::DirEntry| {
        e.file_name()
            .to_str()?
            .strip_prefix("run-")
            .map(String::from)
    };
    folders.filter_map(name).collect()
}

/// The group of this process, below `top`.
pub fn own_group(top: &Path) -> io::Result<PathBuf> {
    let text = fs::read_to_string("/proc/self/cgroup")?;
    let own = text.lines().find_map(|l| l.strip_prefix("0::/"));
    let own = own.ok_or_else(|| io::Error::other("this system has no cgroup v2"))?;
    Ok(top.join(own))
}

/// Makes the group of this service one that groups of runs can be in: the kernel wants that no process is in
/// it itself.
pub fn make_room(all: &Path) -> io::Result<()> {
    let own = all.join("host");
    fs::create_dir_all(&own)?;
    fs::write(own.join("cgroup.procs"), std::process::id().to_string())?;
    let can = fs::read_to_string(all.join("cgroup.controllers"))?;
    for needed in NEEDED {
        if !can.split_whitespace().any(|c| c == needed) {
            return Err(io::Error::other(format!(
                "no limits for {needed} on this system"
            )));
        }
        fs::write(all.join("cgroup.subtree_control"), format!("+{needed}"))?;
    }
    Ok(())
}
