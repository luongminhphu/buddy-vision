//! Who made a new system. The app faces the internet and may be taken over, so init believes nothing that it says about
//! one: a system is taken only with a signature (Ed25519, see ../../image/sign.sh) over what it is and all that is in it,
//! made with one of two keys that this init was built with. No clock is asked and nothing expires, so a machine that was
//! off for years still takes an update. New keys come with a newer init, in a system signed with an old one.
use ed25519_dalek::{Signature, VerifyingKey};

pub type Keys = [Option<[u8; 32]>; 2];

/// The public keys, in hex with a comma between, as they are at the build. A build without them takes no new system at all.
pub const KEYS: Keys = keys(if cfg!(feature = "trial") { option_env!("BUDDY_TRIAL_KEY") } else { option_env!("BUDDY_KEYS") });
const _: () = assert!(!(cfg!(feature = "trial") && option_env!("BUDDY_KEYS").is_some()), "a build with the real keys takes no trial keys");

const fn keys(text: Option<&str>) -> Keys {
    let mut all = [None; 2];
    let Some(text) = text else { return all };
    let mut rest = text.as_bytes();
    let mut i = 0;
    while !rest.is_empty() {
        assert!(i < 2 && rest.len() >= 64, "keys: one or two of 64 hex digits, with a comma between");
        let (one, more) = rest.split_at(64);
        all[i] = hex(one);
        assert!(all[i].is_some(), "keys: not hex");
        rest = match more {
            [] => more,
            [b',', next @ ..] => next,
            _ => panic!("keys: a comma goes between them"),
        };
        i += 1;
    }
    all
}

const fn hex<const N: usize>(text: &[u8]) -> Option<[u8; N]> {
    let mut all = [0; N];
    if text.len() != 2 * N {
        return None;
    }
    let mut i = 0;
    while i < text.len() {
        let digit = match text[i] {
            c @ b'0'..=b'9' => c - b'0',
            c @ b'a'..=b'f' => c - b'a' + 10,
            _ => return None,
        };
        all[i / 2] = all[i / 2] << 4 | digit;
        i += 1;
    }
    Some(all)
}

/// What is signed. It begins with what it is for and in which form, so that the signature is good for nothing else.
pub fn said(id: u64, size: u64, sha256: &[u8]) -> String {
    let sum: String = sha256.iter().map(|b| format!("{b:02x}")).collect();
    format!("buddy-system-signature v1\n{}\ns{id}\n{size}\n{sum}\n", std::env::consts::ARCH)
}

/// Is the second line of the first sector, "signature <hex>", one of theirs over this?
pub fn signed(keys: &Keys, sector: &[u8], said: &str) -> bool {
    let line = sector.split(|b| *b == b'\n').nth(1).and_then(|l| l.strip_prefix(b"signature "));
    let Some(signature) = line.and_then(hex::<64>).map(|raw| Signature::from_bytes(&raw)) else { return false };
    keys.iter().flatten().any(|key| VerifyingKey::from_bytes(key).is_ok_and(|key| key.verify_strict(said.as_bytes(), &signature).is_ok()))
}
