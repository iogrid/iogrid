//! In a process of its own, for the limit is one of the whole process.
#![cfg(unix)]

use iogrid_workload_ios::open_more_files;
use nix::sys::resource::{getrlimit, setrlimit, Resource::RLIMIT_NOFILE};

/// As launchd starts it. One way into the machine of a program takes two files of the one that runs the machine,
/// and there may be 160 of them.
#[test]
fn a_program_that_macos_starts_opens_enough_files() {
    let (_, most) = getrlimit(RLIMIT_NOFILE).unwrap();
    setrlimit(RLIMIT_NOFILE, 256, most).unwrap();
    open_more_files();
    let wanted = most.min(8192);
    assert_eq!(getrlimit(RLIMIT_NOFILE).unwrap(), (wanted, most));
    let all: Vec<_> = (0..1000).map(|_| std::fs::File::open("/")).collect();
    assert!(all.iter().all(Result::is_ok));

    // Where it may open more already, that stays.
    if most > 10_000 {
        setrlimit(RLIMIT_NOFILE, 10_000, most).unwrap();
        open_more_files();
        assert_eq!(getrlimit(RLIMIT_NOFILE).unwrap().0, 10_000);
    }
}
