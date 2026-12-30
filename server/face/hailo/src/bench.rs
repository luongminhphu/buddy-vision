//! A computer with the stand-in for the chip in it, for trials within one program.

use crate::fake::{Answer, Bus, Fake};
use crate::{Machine, Result};
use std::cell::{Cell, RefCell, UnsafeCell};
use std::rc::Rc;
use std::time::Instant;

const AT: u64 = 0x12_3450_0000; // where the chip sees the memory
const SIZE: usize = 8 << 20;

#[repr(align(65536))]
struct Memory(UnsafeCell<[u8; SIZE]>);

pub struct Bench {
    pub fake: RefCell<Fake>,
    memory: Box<Memory>,
    rings: Cell<usize>,
    pub most: Cell<u16>,
    pub room: Cell<usize>,
}

impl Bus for &Bench {
    fn get(&mut self, at: u64, to: &mut [u8]) -> bool {
        let Some(from) = at.checked_sub(AT).filter(|&n| n as usize + to.len() <= SIZE) else { return false };
        unsafe { self.memory.0.get().cast::<u8>().add(from as usize).copy_to(to.as_mut_ptr(), to.len()) };
        true
    }

    fn put(&mut self, at: u64, from: &[u8]) -> bool {
        let Some(to) = at.checked_sub(AT).filter(|&n| n as usize + from.len() <= SIZE) else { return false };
        unsafe { self.memory.0.get().cast::<u8>().add(to as usize).copy_from(from.as_ptr(), from.len()) };
        true
    }

    fn ring(&mut self) {
        self.rings.set(self.rings.get() + 1);
    }
}

impl Machine for Rc<Bench> {
    fn read(&self, window: usize, at: usize) -> u32 {
        self.fake.borrow_mut().read(window, at)
    }

    fn write(&self, window: usize, at: usize, n: u32) {
        self.fake.borrow_mut().write(&mut &**self, window, at, n);
    }

    fn wait(&self, until: Instant) -> Result<()> {
        // The stand-in does everything at once, so whoever waits without a ring waits in vain.
        if self.rings.replace(0) == 0 {
            std::thread::sleep(until.saturating_duration_since(Instant::now()));
        }
        Ok(())
    }

    fn memory(&self) -> (*mut u8, usize, u64) {
        (self.memory.0.get().cast(), self.room.get(), AT)
    }

    fn most(&self) -> u16 {
        self.most.get()
    }
}

/// Something that depends on the whole picture.
pub fn answer(picture: &[u8], sizes: &[usize]) -> Vec<Vec<u8>> {
    sizes.iter().enumerate().map(|(k, &n)| (0..n).map(|i| picture[(i * 31 + k) % picture.len()].wrapping_add(k as u8)).collect()).collect()
}

impl Bench {
    pub fn new(answer: Answer) -> Rc<Bench> {
        // Safety: bytes may be anything, zero too.
        let memory = unsafe { Box::<Memory>::new_zeroed().assume_init() };
        Rc::new(Bench { fake: RefCell::new(Fake::new(answer)), memory, rings: Cell::new(0), most: Cell::new(512), room: Cell::new(SIZE) })
    }
}
