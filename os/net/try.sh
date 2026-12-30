#!/bin/sh
# Tries the network part on this machine, over a wire that loses, doubles, delays and spoils.
cd "$(dirname "$0")" && RUSTUP_TOOLCHAIN=$(sed -n 's/channel *= *"\(.*\)"/\1/p' ../kernel/rust-toolchain.toml) \
    cargo test --release --target "$(uname -m)-unknown-linux-gnu" -- --nocapture "$@"
