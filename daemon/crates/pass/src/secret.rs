//! A value in a page of memory of its own: locked, so that it is never written to the swap, and wiped at its end.

use std::marker::PhantomData;
use std::ptr;
use std::slice;

use region::{Allocation, LockGuard, Protection};
use zeroize::Zeroize;

use crate::Error;

pub(crate) struct Locked<T> {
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
    pub(crate) fn new(make: impl FnOnce() -> T) -> Result<Self, Error> {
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

    pub(crate) fn get(&self) -> &T {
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

/// Overwrites the stack below the caller, where the functions before have left parts of a key: Rust moves values
/// and does not wipe the place that they come from. To be called directly after such a function.
#[inline(never)]
pub(crate) fn burn() {
    let mut below = [0xa5_u8; 32 * 1024];
    below.zeroize();
    std::hint::black_box(&below);
}
