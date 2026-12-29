//! A value in a page of memory of its own: locked, so that it is never written to the swap, and wiped at its end.

use std::marker::PhantomData;
use std::ptr;
use std::slice;

use region::{Allocation, LockGuard, Protection};
use zeroize::Zeroize;

use crate::Error;

/// See the module. It has no `Debug`, on purpose.
pub struct Locked<T> {
    // The page is unlocked before it is given back.
    _lock: LockGuard,
    page: Allocation,
    _holds: PhantomData<T>,
}

// SAFETY: it owns the page and what lies in it, as a Box does.
unsafe impl<T: Send> Send for Locked<T> {}
// SAFETY: as above; a shared reference gives a shared reference to the value and nothing else.
unsafe impl<T: Sync> Sync for Locked<T> {}

impl<T> Locked<T> {
    /// Locks a page first and then lets `make` make the value for it.
    pub fn new(make: impl FnOnce() -> T) -> Result<Self, Error> {
        let failed = |e: region::Error| Error::Memory(e.to_string());
        let size = size_of::<T>().max(1);
        let page = region::alloc(size, Protection::READ_WRITE).map_err(failed)?;
        assert!(size <= page.len() && align_of::<T>() <= region::page::size());
        let lock = region::lock(page.as_ptr::<u8>(), page.len()).map_err(failed)?;
        keep_out(&page)?;
        put(&page, make);
        burn();
        Ok(Self {
            _lock: lock,
            page,
            _holds: PhantomData,
        })
    }

    /// The value, where it lies.
    pub fn get(&self) -> &T {
        // SAFETY: `new` has put a T there, and it stays until `drop`.
        unsafe { &*self.page.as_ptr::<T>() }
    }
}

impl<T> Drop for Locked<T> {
    fn drop(&mut self) {
        let at = self.page.as_ptr::<u8>().cast_mut();
        // SAFETY: the page is ours alone, holds one T, and nobody reads it after this.
        unsafe {
            ptr::drop_in_place(at.cast::<T>());
            slice::from_raw_parts_mut(at, self.page.len()).zeroize();
        }
    }
}

/// Not into a core dump, and not into a child process.
#[cfg(target_os = "linux")]
fn keep_out(page: &Allocation) -> Result<(), Error> {
    use rustix::mm::{madvise, Advice};
    for advice in [Advice::LinuxDontDump, Advice::LinuxDontFork] {
        // SAFETY: the range is the page that was just allocated.
        unsafe { madvise(page.as_ptr::<u8>().cast_mut().cast(), page.len(), advice) }
            .map_err(|e| Error::Memory(e.to_string()))?;
    }
    Ok(())
}

#[cfg(not(target_os = "linux"))]
fn keep_out(_: &Allocation) -> Result<(), Error> {
    Ok(())
}

/// In a function of its own, so that what the libraries leave of the value on the stack lies below the caller.
#[inline(never)]
fn put<T>(page: &Allocation, make: impl FnOnce() -> T) {
    // SAFETY: the page is ours, writable, large enough and aligned for a T.
    unsafe { page.as_ptr::<T>().cast_mut().write(make()) }
}

/// Overwrites the stack below the caller. Rust moves values and does not wipe the place that they come from, so a
/// function that had a key can leave a copy there. To be called directly after such a function.
///
/// It is there for the day when a library or the compiler changes: with those of today tests/memory.rs finds no
/// copy on the stack, also without it.
#[inline(never)]
pub fn burn() {
    let mut below = [0xa5_u8; 32 * 1024];
    below.zeroize();
    std::hint::black_box(&below);
}

#[cfg(all(test, target_os = "linux"))]
mod tests {
    use std::fs::File;
    use std::hint::black_box;
    use std::os::unix::fs::FileExt;
    use std::sync::mpsc::channel;
    use std::thread;

    use super::*;

    const LEFT: usize = 16 * 1024;

    /// Leaves a pattern on the stack and says where.
    #[inline(never)]
    fn leaves() -> u64 {
        let mut here = [0_u8; LEFT];
        for (i, b) in here.iter_mut().enumerate() {
            *b = pattern(i);
        }
        black_box(&mut here).as_ptr() as u64
    }

    fn pattern(i: usize) -> u8 {
        (i % 251) as u8 + 3
    }

    /// How many bytes of the pattern are still there, seen from another thread while this one stands still.
    fn left_after(then: fn()) -> usize {
        let (says, heard) = channel();
        let (go_on, hears) = channel::<()>();
        let other = thread::spawn(move || {
            let at = leaves();
            then();
            says.send(at).unwrap();
            hears.recv().unwrap();
        });
        let at = heard.recv().unwrap();
        let mut seen = vec![0; LEFT];
        let memory = File::open("/proc/self/mem").unwrap();
        memory.read_exact_at(&mut seen, at).unwrap();
        go_on.send(()).unwrap();
        other.join().unwrap();
        let is_left = |(i, b): &(usize, &u8)| **b == pattern(*i);
        seen.iter().enumerate().filter(is_left).count()
    }

    #[test]
    fn burn_wipes_what_a_function_has_left_on_the_stack() {
        let without = left_after(|| {});
        assert!(without > LEFT / 2, "only {without} bytes were left");
        let with = left_after(burn);
        assert!(with < 100, "{with} bytes are left");
    }
}
