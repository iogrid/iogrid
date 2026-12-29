//! Bytes in a ring that grows when it has to, so that a quiet connection takes little memory and a quick one takes no
//! copy more than it needs: the system reads into it and writes out of it directly.

#[derive(Default)]
pub struct Buffer {
    bytes: Vec<u8>, // its length is 0 or a power of two
    head: usize,
    len: usize,
}

impl Buffer {
    pub fn len(&self) -> usize {
        self.len
    }

    pub fn is_empty(&self) -> bool {
        self.len == 0
    }

    fn at(&self, offset: usize) -> usize {
        (self.head + offset) & (self.bytes.len() - 1)
    }

    /// Room for `total` bytes from the first one on.
    pub fn reserve(&mut self, total: usize) {
        if total <= self.bytes.len() {
            return;
        }
        let mut larger = vec![0; total.next_power_of_two().max(4096)];
        // All of it, not only `len` bytes: `put` may have written behind them.
        let (a, b) = self.bytes.split_at(self.head);
        larger[..b.len()].copy_from_slice(b);
        larger[b.len()..b.len() + a.len()].copy_from_slice(a);
        self.bytes = larger;
        self.head = 0;
    }

    /// Up to `most` free bytes behind the last one, in one piece. Whoever fills some calls [`Buffer::filled`].
    pub fn free(&mut self, most: usize) -> &mut [u8] {
        if most == 0 {
            return &mut [];
        }
        if self.len == self.bytes.len() {
            self.reserve(self.len + 1);
        }
        let start = self.at(self.len);
        let end = if start < self.head {
            self.head
        } else {
            self.bytes.len()
        };
        let end = end.min(start + most);
        &mut self.bytes[start..end]
    }

    pub fn filled(&mut self, count: usize) {
        self.len += count;
        debug_assert!(self.len <= self.bytes.len());
    }

    /// `count` bytes from `offset` on, in two pieces.
    pub fn get(&self, offset: usize, count: usize) -> (&[u8], &[u8]) {
        if count == 0 {
            return (&[], &[]);
        }
        debug_assert!(offset + count <= self.len);
        let start = self.at(offset);
        let first = count.min(self.bytes.len() - start);
        (
            &self.bytes[start..start + first],
            &self.bytes[..count - first],
        )
    }

    /// Write at `offset`, also behind the last byte. That does not make the ring longer.
    pub fn put(&mut self, offset: usize, data: &[u8]) {
        if data.is_empty() {
            return;
        }
        self.reserve(offset + data.len());
        let start = self.at(offset);
        let first = data.len().min(self.bytes.len() - start);
        self.bytes[start..start + first].copy_from_slice(&data[..first]);
        self.bytes[..data.len() - first].copy_from_slice(&data[first..]);
    }

    /// Drop the first `count` bytes.
    pub fn drop_first(&mut self, count: usize) {
        debug_assert!(count <= self.len);
        self.len -= count;
        if !self.bytes.is_empty() {
            self.head = self.at(count);
        }
    }

    /// Give the memory back when nothing is in it.
    pub fn rest(&mut self) {
        if self.len == 0 {
            *self = Self::default();
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn all(b: &Buffer) -> Vec<u8> {
        let (x, y) = b.get(0, b.len());
        [x, y].concat()
    }

    #[test]
    fn it_goes_round_and_grows() {
        let mut b = Buffer::default();
        let mut told: std::collections::VecDeque<u8> = Default::default();
        let mut next = 0u8;
        for round in 0..2000usize {
            let want = (round * 37) % 700;
            let free = b.free(want);
            let n = free.len().min(want);
            for place in &mut free[..n] {
                *place = next;
                told.push_back(next);
                next = next.wrapping_add(1);
            }
            b.filled(n);
            let away = b.len() * (round % 5) / 5;
            b.drop_first(away);
            told.drain(..away);
            assert_eq!(all(&b), Vec::from(told.clone()));
        }
    }

    #[test]
    fn what_comes_early_waits_behind_a_gap() {
        let mut b = Buffer::default();
        b.put(0, &[1; 3000]);
        b.filled(3000);
        b.drop_first(2900);
        b.put(1100, &[3; 3000]); // behind a gap of 1000, and it has to grow
        b.put(100, &[2; 1000]);
        b.filled(4000);
        assert_eq!(
            all(&b),
            [vec![1; 100], vec![2; 1000], vec![3; 3000]].concat()
        );
    }
}
