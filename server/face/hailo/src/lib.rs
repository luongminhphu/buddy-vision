//! Drives a Hailo-8, a chip that finds things in pictures, straight over PCI Express: no program or library of the maker
//! stands in between, only the maker's own program inside the chip, which this one loads into it.

mod card;
mod chip;
mod model;
mod words;
#[cfg(any(test, feature = "stand-in"))]
pub mod bench;
#[cfg(any(test, feature = "stand-in"))]
pub mod fake;
#[cfg(test)]
mod gold;
#[cfg(test)]
mod trials;

pub use card::Card;
pub use chip::{Chip, Machine};
pub use model::{Layer, Model, Order, Result};
