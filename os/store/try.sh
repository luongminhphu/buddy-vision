#!/bin/sh
# Tries the store on this machine. ROUNDS=n lives, from SEED=n on.
cd "$(dirname "$0")" && RUSTUP_TOOLCHAIN=$(sed -n 's/channel *= *"\(.*\)"/\1/p' ../kernel/rust-toolchain.toml) \
    cargo test --release --target "$(uname -m)-unknown-linux-gnu" -- --nocapture "$@"
