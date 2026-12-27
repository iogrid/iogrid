//! Where the private key of a room lies in the memory of this program. The test reads all of it, as somebody would
//! who looks for the key. It is the only test of this file, so that no other one runs beside it.
#![cfg(target_os = "linux")]

use std::fs::{read_to_string, File};
use std::os::unix::fs::FileExt;

use iogrid_pass::Room;

const ORDER: &str = "0123456789abcdef0123456789abcdef";
const RUN: &str = "00112233445566778899aabbccddeeff";
const MASK: u8 = 0x5a;

struct Area {
    from: u64,
    to: u64,
    /// The lines about it in /proc/self/smaps.
    words: String,
}

/// All memory that this program can write.
fn areas() -> Vec<Area> {
    let mut all: Vec<Area> = Vec::new();
    for line in read_to_string("/proc/self/smaps").unwrap().lines() {
        let first = line.split_whitespace().next().unwrap_or_default();
        if let Some((from, to)) = first.split_once('-') {
            let at = |s| u64::from_str_radix(s, 16).unwrap();
            all.push(Area {
                from: at(from),
                to: at(to),
                words: String::new(),
            });
        }
        let area = all.last_mut().unwrap();
        area.words.push_str(line);
        area.words.push('\n');
    }
    all.retain(|a| a.words.split_whitespace().nth(1).unwrap().starts_with("rw"));
    all
}

/// The places where the bytes stand. `masked` has each byte changed, so that the search does not find itself.
fn places(masked: &[u8; 32]) -> Vec<u64> {
    let memory = File::open("/proc/self/mem").unwrap();
    let mut found = Vec::new();
    let mut part = vec![0; 1 << 20];
    for area in areas() {
        let mut at = area.from;
        while at < area.to {
            let size = part.len().min(usize::try_from(area.to - at).unwrap());
            let Ok(got) = memory.read_at(&mut part[..size], at) else {
                break;
            };
            for (i, bytes) in part[..got].windows(32).enumerate() {
                if bytes.iter().zip(masked).all(|(a, b)| a ^ MASK == *b) {
                    found.push(at + i as u64);
                }
            }
            part[..got].fill(0);
            if got < size || got < 32 {
                break;
            }
            at += got as u64 - 31;
            if size < part.len() {
                break;
            }
        }
    }
    found
}

#[test]
fn the_key_lies_in_one_locked_page_and_is_gone_afterwards() {
    let before: Vec<u64> = areas().iter().map(|a| a.from).collect();
    let room = Room::new(ORDER, RUN, "0.1.10").unwrap();
    let page = areas()
        .into_iter()
        .find(|a| {
            a.words.contains("\nLocked:") && !a.words.contains("\nLocked:                0 kB")
        })
        .expect("no page is locked");
    assert!(!before.contains(&page.from), "it was there before");
    let flags = page
        .words
        .lines()
        .find(|l| l.starts_with("VmFlags:"))
        .unwrap();
    for flag in ["lo", "dd", "dc"] {
        // Locked, not in a core dump, not in a child.
        assert!(
            flags.split_whitespace().any(|f| f == flag),
            "{flag} is not in {flags}"
        );
    }

    let mut masked = [0; 32];
    File::open("/proc/self/mem")
        .unwrap()
        .read_exact_at(&mut masked, page.from)
        .unwrap();
    masked.iter_mut().for_each(|b| *b ^= MASK);
    assert_ne!(masked, [MASK; 32], "there is no key in the page");
    assert_eq!(
        places(&masked),
        [page.from],
        "the key lies somewhere else, too"
    );

    room.close();
    assert_eq!(places(&masked), [0; 0], "the key is still there");
}
