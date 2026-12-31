//! What must survive: the network with its key, and who is in it. The file is the open coordinator backup
//! (github.com/zigpy/open-coordinator-backup) as Zigbee2MQTT writes it, so that a home can move either way without
//! pairing again; our own things are under "buddy". As zigbee-herdsman does, the extended PAN id is kept in the
//! order the radio holds it, not in the order the specification asks for.

use std::fs::{self, File, OpenOptions};
use std::io::{self, Write};
use std::os::unix::fs::OpenOptionsExt;
use std::path::Path;

use aes::Aes128;
use aes::cipher::{BlockCipherEncrypt, KeyInit};
use serde_json::{Value as Json, json};

use crate::radio::{Network, random};

fn hex(bytes: &[u8]) -> String {
    bytes.iter().map(|b| format!("{b:02x}")).collect()
}

pub fn unhex(text: &str) -> Option<Vec<u8>> {
    if !text.len().is_multiple_of(2) || !text.bytes().all(|b| b.is_ascii_hexdigit()) {
        return None;
    }
    (0..text.len()).step_by(2).map(|i| u8::from_str_radix(&text[i..i + 2], 16).ok()).collect()
}

fn array<const N: usize>(v: &Json) -> Option<[u8; N]> {
    unhex(v.as_str()?)?.try_into().ok()
}

fn network(doc: &Json) -> Option<Network> {
    if doc["metadata"]["format"] != "zigpy/open-coordinator-backup" || doc["metadata"]["version"] != 1 {
        return None;
    }
    let key = &doc["network_key"];
    let mut extended_pan: [u8; 8] = array(&doc["extended_pan_id"])?;
    // zigpy and its radio libraries write it as the specification says, the other way round
    if doc["metadata"]["source"].as_str().is_some_and(|s| s.starts_with("zigpy") || s.starts_with("bellows")) {
        extended_pan.reverse();
    }
    Some(Network {
        pan: u16::from_str_radix(doc["pan_id"].as_str()?, 16).ok()?,
        extended_pan,
        channel: u8::try_from(doc["channel"].as_u64()?).ok().filter(|c| (11..=26).contains(c))?,
        update_id: u8::try_from(doc["nwk_update_id"].as_u64().unwrap_or(0)).ok()?,
        key: array(&key["key"])?,
        key_sequence: u8::try_from(key["sequence_number"].as_u64()?).ok()?,
        counter: u32::try_from(key["frame_counter"].as_u64()?).ok()?,
        // another stack's backup has none; devices keep the keys they have either way
        link_key: array(&doc["stack_specific"]["ezsp"]["hashed_tclk"]).unwrap_or_else(random),
    })
}

pub enum Found {
    Nothing,
    Backup(Json, Network),
    /// Something is there that can't be understood. Forming a new network over it would lose the whole home.
    Damaged(&'static str),
}

pub fn load(path: &Path) -> io::Result<Found> {
    let text = match fs::read(path) {
        Ok(text) => text,
        Err(e) if e.kind() == io::ErrorKind::NotFound => return Ok(Found::Nothing),
        Err(e) => return Err(e),
    };
    // the parser's message could quote the file, and the file holds keys
    let Ok(doc) = serde_json::from_slice::<Json>(&text) else { return Ok(Found::Damaged("the state file is damaged")) };
    Ok(match network(&doc) {
        Some(network) => Found::Backup(doc, network),
        None => Found::Damaged("the state file is not a coordinator backup that is understood"),
    })
}

/// Puts what is now into the document; keeps what others put there, their list of devices too.
pub fn update(doc: &mut Json, n: &Network, coordinator: u64, version: u8, own: Json) {
    if !doc.is_object() {
        *doc = json!({"devices": []});
    }
    let fields = json!({
        "metadata": {"format": "zigpy/open-coordinator-backup", "version": 1, "source": concat!("bv-zigbee@", env!("CARGO_PKG_VERSION")),
            "internal": {"ezspVersion": version}},
        "stack_specific": {"ezsp": {"hashed_tclk": hex(&n.link_key)}},
        "coordinator_ieee": format!("{coordinator:016x}"),
        "pan_id": format!("{:04x}", n.pan),
        "extended_pan_id": hex(&n.extended_pan),
        "security_level": 5,
        "nwk_update_id": n.update_id,
        "channel": n.channel,
        "channel_mask": [n.channel],
        "network_key": {"key": hex(&n.key), "sequence_number": n.key_sequence, "frame_counter": n.counter},
        "buddy": own,
    });
    for (key, value) in fields.as_object().into_iter().flatten() {
        doc[key.as_str()] = value.clone();
    }
}

/// Either the old file or the whole new one is there after a power cut, never a part of one.
pub fn save(path: &Path, doc: &Json) -> io::Result<()> {
    let next = path.with_extension("new");
    let _ = fs::remove_file(&next);
    let mut file = OpenOptions::new().write(true).create_new(true).mode(0o600).open(&next)?;
    file.write_all(&serde_json::to_vec_pretty(doc)?)?;
    file.sync_all()?;
    fs::rename(&next, path)?;
    let folder = path.parent().filter(|p| !p.as_os_str().is_empty()).unwrap_or(Path::new("."));
    File::open(folder)?.sync_all()
}

/// The key that a device's install code stands for: its CRC checked, then the Matyas-Meyer-Oseas hash with AES-128
/// (Zigbee Base Device Behavior specification, 10.1).
pub fn install_key(code: &str) -> Option<[u8; 16]> {
    let code = unhex(&code.chars().filter(|c| !matches!(c, ' ' | ':' | '-' | '|')).collect::<String>())?;
    if ![8, 10, 14, 18].contains(&code.len()) {
        return None;
    }
    let (body, check) = code.split_at(code.len() - 2);
    // CRC-16/X-25
    let crc = !body.iter().fold(0xFFFFu16, |c, &b| (0..8).fold(c ^ u16::from(b), |c, _| if c & 1 != 0 { (c >> 1) ^ 0x8408 } else { c >> 1 }));
    if crc.to_le_bytes() != check {
        return None;
    }
    // padded: a one bit, zeros, and the length in bits in the last two bytes
    let mut data = code.clone();
    data.push(0x80);
    while data.len() % 16 != 14 {
        data.push(0);
    }
    data.extend_from_slice(&(code.len() as u16 * 8).to_be_bytes());
    let mut hash = [0u8; 16];
    for block in data.chunks(16) {
        let cipher = Aes128::new(&hash.into());
        let mut out: [u8; 16] = block.try_into().ok()?;
        cipher.encrypt_block((&mut out).into());
        for (h, (o, b)) in hash.iter_mut().zip(out.iter().zip(block)) {
            *h = o ^ b;
        }
    }
    Some(hash)
}

#[cfg(test)]
mod tests {
    use super::*;

    /// The example of the Base Device Behavior specification.
    #[test]
    fn install_code() {
        assert_eq!(install_key("83FE D340 7A93 9723 A5C6 39B2 6916 D505 C3B5").map(|k| hex(&k)).as_deref(), Some("66b6900981e1ee3ca4206b6b861c02bb"));
        assert_eq!(install_key("83FED3407A939723A5C639B26916D505C3B6"), None);
    }

    /// A backup in the words of Zigbee2MQTT, and what we make of it.
    #[test]
    fn a_backup_of_zigbee2mqtt_is_taken_over() {
        let theirs = json!({"metadata": {"format": "zigpy/open-coordinator-backup", "version": 1, "source": "zigbee-herdsman@3", "internal": {"ezspVersion": 13}},
            "stack_specific": {"ezsp": {"hashed_tclk": "000102030405060708090a0b0c0d0e0f"}}, "coordinator_ieee": "0102030405060708", "pan_id": "1a62",
            "extended_pan_id": "dddddddddddddddd", "security_level": 5, "nwk_update_id": 0, "channel": 11, "channel_mask": [11],
            "network_key": {"key": "0102030405060708090a0b0c0d0e0f10", "sequence_number": 0, "frame_counter": 4321},
            "devices": [{"nwk_address": "1111", "ieee_address": "00124b0000000001", "is_child": true, "link_key": {"key": "ff", "rx_counter": 1, "tx_counter": 2}}]});
        let n = network(&theirs).expect("understood");
        assert_eq!((n.pan, n.channel, n.counter, n.key[15], n.link_key[15]), (0x1a62, 11, 4321, 16, 15));
        let mut ours = theirs.clone();
        update(&mut ours, &n, 9, 13, json!({}));
        assert_eq!(ours["devices"], theirs["devices"]);
        assert_eq!(ours["network_key"], theirs["network_key"]);
    }

    /// The shape zigbee-herdsman's emberAdapter.backup() writes: no devices, the PAN id not padded, the coordinator's
    /// address reversed, every channel in the mask.
    #[test]
    fn a_backup_of_the_ember_adapter_is_understood() {
        let theirs = json!({"metadata": {"format": "zigpy/open-coordinator-backup", "version": 1, "source": "zigbee-herdsman@4.0.0", "internal": {"date": "2026-01-01T00:00:00.000Z", "ezspVersion": 14}},
            "stack_specific": {"ezsp": {"hashed_tclk": "0f0e0d0c0b0a09080706050403020100"}}, "coordinator_ieee": "0807060504030201", "pan_id": "a62",
            "extended_pan_id": "0011223344556677", "security_level": 5, "nwk_update_id": 1, "channel": 15, "channel_mask": [11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26],
            "network_key": {"key": "000102030405060708090a0b0c0d0e0f", "sequence_number": 1, "frame_counter": 70000}, "devices": []});
        let n = network(&theirs).expect("understood");
        assert_eq!((n.pan, n.channel, n.update_id, n.counter, n.extended_pan[1], n.link_key[0]), (0x0a62, 15, 1, 70000, 0x11, 15));
    }
}

#[cfg(test)]
mod other_makers {
    use super::*;

    /// zigpy writes the extended PAN id as the specification says, the other way round from zigbee-herdsman.
    #[test]
    fn a_backup_by_zigpy_has_its_pan_id_turned() {
        let mut doc = json!({"metadata": {"format": "zigpy/open-coordinator-backup", "version": 1, "source": "bellows@0.40"}, "pan_id": "1a62",
            "extended_pan_id": "0011223344556677", "channel": 11, "network_key": {"key": "0102030405060708090a0b0c0d0e0f10", "sequence_number": 0, "frame_counter": 1}});
        assert_eq!(network(&doc).unwrap().extended_pan, [0x77, 0x66, 0x55, 0x44, 0x33, 0x22, 0x11, 0x00]);
        doc["metadata"]["source"] = "zigbee-herdsman@3.0".into();
        assert_eq!(network(&doc).unwrap().extended_pan[0], 0x00);
    }
}
