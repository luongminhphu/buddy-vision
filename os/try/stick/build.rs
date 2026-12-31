// The stand-in also knows how to start the driver for its own trials, which nothing here does.
fn main() {
    println!("cargo:rustc-env=CARGO_BIN_EXE_bv-zigbee=unused");
    println!("cargo:rustc-env=CARGO_TARGET_TMPDIR=unused");
    println!("cargo:rerun-if-changed=build.rs");
}
