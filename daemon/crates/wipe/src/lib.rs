//! An allocator that leaves nothing behind.
//!
//! What customers send and get goes through the memory of iogridd: a sound, a text, a file, the traffic of a VPN.
//! A piece of memory that is given back keeps its old words until something else needs the place, and that can
//! take days. With this allocator every piece is overwritten with zeros in the moment in which it is given back.
//!
//! It does not cover what is still in use, the stack and the registers, nor what the system itself keeps, as the
//! buffers of a connection.
//!
//! It is a crate of its own because an allocator is not possible without `unsafe`, and all others forbid that.

#![deny(missing_docs, unsafe_op_in_unsafe_fn)]

use std::alloc::{GlobalAlloc, Layout, System};

/// Takes memory from `A`, and gives it back empty.
#[derive(Debug, Default, Clone, Copy)]
pub struct Wiping<A = System>(pub A);

// SAFETY: every call goes on to `A` as it came. What is overwritten is only the piece that is given back, over the
// length that its owner has asked for, and nobody uses it any more. `realloc` stays the one of the trait: it takes a new
// piece, copies, and gives the old one back here. That of `A` could leave the old one behind as it was.
unsafe impl<A: GlobalAlloc> GlobalAlloc for Wiping<A> {
    unsafe fn alloc(&self, layout: Layout) -> *mut u8 {
        // SAFETY: the caller keeps the rules of `alloc`.
        unsafe { self.0.alloc(layout) }
    }

    unsafe fn alloc_zeroed(&self, layout: Layout) -> *mut u8 {
        // SAFETY: the caller keeps the rules of `alloc_zeroed`.
        unsafe { self.0.alloc_zeroed(layout) }
    }

    unsafe fn dealloc(&self, piece: *mut u8, layout: Layout) {
        // SAFETY: the caller gives back a piece of this length that came from here.
        unsafe {
            piece.write_bytes(0, layout.size());
            // The compiler sees that nobody reads the zeros, and would leave them out. This says that somebody may.
            std::arch::asm!("/* {} */", in(reg) piece, options(nostack, preserves_flags));
            self.0.dealloc(piece, layout);
        }
    }
}

#[cfg(test)]
mod tests {
    use std::sync::atomic::{AtomicUsize, Ordering::SeqCst};

    use super::*;

    /// Looks at each piece that comes back.
    #[derive(Default)]
    struct Looks {
        empty: AtomicUsize,
        full: AtomicUsize,
    }

    // SAFETY: it only reads what is given back, before the system gets it.
    unsafe impl GlobalAlloc for Looks {
        unsafe fn alloc(&self, layout: Layout) -> *mut u8 {
            // SAFETY: as it came.
            unsafe { System.alloc(layout) }
        }
        unsafe fn dealloc(&self, piece: *mut u8, layout: Layout) {
            // SAFETY: the piece is still there, and the tests have written all of it.
            let words = unsafe { std::slice::from_raw_parts(piece, layout.size()) };
            let which = if words.iter().all(|b| *b == 0) {
                &self.empty
            } else {
                &self.full
            };
            which.fetch_add(1, SeqCst);
            // SAFETY: as it came.
            unsafe { System.dealloc(piece, layout) }
        }
    }

    #[test]
    fn what_is_given_back_is_empty() {
        let memory = Wiping(Looks::default());
        for size in [1, 7, 64, 4096, 1 << 20] {
            let layout = Layout::from_size_align(size, 8).unwrap();
            // SAFETY: each piece is written whole, and given back once with its own layout.
            unsafe {
                let piece = memory.alloc(layout);
                piece.write_bytes(0xA5, size);
                // It grows, and the first place has nothing left of it either.
                let piece = memory.realloc(piece, layout, 2 * size);
                assert!(std::slice::from_raw_parts(piece, size)
                    .iter()
                    .all(|b| *b == 0xA5));
                piece.write_bytes(0xA5, 2 * size);
                memory.dealloc(piece, Layout::from_size_align(2 * size, 8).unwrap());
                let piece = memory.alloc_zeroed(layout);
                assert!(std::slice::from_raw_parts(piece, size)
                    .iter()
                    .all(|b| *b == 0));
                piece.write_bytes(0xA5, size);
                memory.dealloc(piece, layout);
            }
        }
        let count = |n: &AtomicUsize| n.load(SeqCst);
        assert_eq!((count(&memory.0.empty), count(&memory.0.full)), (15, 0));
    }
}
