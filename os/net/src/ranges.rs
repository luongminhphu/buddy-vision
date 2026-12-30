//! Pieces of a row of bytes that are there already, with gaps between them.

/// Where each piece begins and ends, in order. They neither touch nor overlap.
#[derive(Clone, Copy)]
pub struct Ranges<const N: usize> {
    list: [(u32, u32); N],
    count: usize,
}

impl<const N: usize> Ranges<N> {
    pub const fn new() -> Self {
        Ranges { list: [(0, 0); N], count: 0 }
    }

    pub fn list(&self) -> &[(u32, u32)] {
        &self.list[..self.count]
    }

    pub fn clear(&mut self) {
        self.count = 0;
    }

    /// Adds a piece. False when it would be one too many.
    pub fn add(&mut self, from: u32, to: u32) -> bool {
        // Those from `first` on until before `last` touch it: they become one with it.
        let first = self.list().iter().position(|r| r.1 >= from).unwrap_or(self.count);
        let last = self.list().iter().position(|r| r.0 > to).unwrap_or(self.count);
        if first < last {
            self.list[first] = (from.min(self.list[first].0), to.max(self.list[last - 1].1));
            self.list.copy_within(last..self.count, first + 1);
            self.count -= last - first - 1;
            return true;
        }
        if self.count == N {
            return false;
        }
        self.list.copy_within(first..self.count, first + 1);
        self.list[first] = (from, to);
        self.count += 1;
        true
    }

    /// Everything before that is done with, and all places are counted from there.
    pub fn forward(&mut self, by: u32) {
        let mut n = 0;
        for i in 0..self.count {
            let (from, to) = self.list[i];
            if to > by {
                self.list[n] = (from.saturating_sub(by), to - by);
                n += 1;
            }
        }
        self.count = n;
    }
}
