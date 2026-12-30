use crate::tree;
pub struct In;
pub struct Out;
pub fn start(_: &tree::Cable) -> Result<(In, Out, [u8; 6]), &'static str> { Err("not yet") }
impl In { pub fn heard(&self) {} pub fn up(&self, _: u64) -> (bool, u64) { (false, u64::MAX) } }
impl net::Coming for In { fn frame(&mut self) -> Option<&[u8]> { None } fn seen(&mut self) {} }
impl net::Going for Out { fn room(&mut self) -> Option<&mut [u8]> { None } fn send(&mut self, _: usize) {} }
