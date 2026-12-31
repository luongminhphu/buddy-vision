//! The serial port of a Zigbee stick, handed to the programs of the app. The kernel makes it for root alone, anew each time
//! the stick is put in, and takes it away when it is pulled out.

use std::fs;
use std::io::{Error, Result};
use std::os::unix::fs::{PermissionsExt, chown};
use std::path::Path;

/// The USB chips that Zigbee sticks of Silicon Labs are made with: the same list as in server/zigbee.go. The plain FTDI
/// chip counts only where the stick calls itself a Zigbee one. Anything else, such as a UPS, stays ours.
const KNOWN: [&str; 6] = ["10c4:ea60", "303a:4001", "303a:831a", "1a86:55d4", "1a86:7523", "0403:6001"];

/// Gives `name` (such as ttyUSB0) to `user`, and takes back every other such port. An empty name takes all back.
pub fn hand(name: &str, sys: &Path, dev: &Path, user: u32) -> Result<()> {
    if !name.is_empty() && !(serial(name) && known(&sys.join(name).join("device"))) {
        return Err(Error::other("not a Zigbee stick"));
    }
    for port in fs::read_dir(dev)?.flatten() {
        let other = port.file_name();
        if other.to_str().is_some_and(|n| serial(n) && n != name) {
            chown(port.path(), Some(0), Some(0))?;
        }
    }
    if name.is_empty() {
        return Ok(());
    }
    let node = dev.join(name);
    fs::set_permissions(&node, fs::Permissions::from_mode(0o600))?;
    chown(&node, Some(user), Some(user))
}

fn serial(name: &str) -> bool {
    let number = name.strip_prefix("ttyUSB").or_else(|| name.strip_prefix("ttyACM"));
    number.is_some_and(|n| !n.is_empty() && n.bytes().all(|b| b.is_ascii_digit()))
}

/// Whether the port is on a USB device of a kind above.
fn known(port: &Path) -> bool {
    let Ok(mut dir) = fs::canonicalize(port) else { return false };
    let read = |dir: &Path, name: &str| fs::read_to_string(dir.join(name)).unwrap_or_default().trim().to_owned();
    for _ in 0..3 {
        // the port, then its interface, then the stick
        if !read(&dir, "idVendor").is_empty() {
            let id = format!("{}:{}", read(&dir, "idVendor"), read(&dir, "idProduct"));
            let called = ["manufacturer", "product", "serial"].map(|n| read(&dir, n)).concat().to_lowercase();
            return KNOWN.contains(&id.as_str()) && (id != "0403:6001" || called.contains("zigbee"));
        }
        if !dir.pop() {
            break;
        }
    }
    false
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::fs::{MetadataExt, symlink};

    fn plug(root: &Path, port: &str, id: (&str, &str), product: &str) {
        let usb = root.join("usb").join(port);
        fs::create_dir_all(usb.join("if0").join(port)).unwrap();
        for (name, value) in [("idVendor", id.0), ("idProduct", id.1), ("product", product)] {
            fs::write(usb.join(name), format!("{value}\n")).unwrap();
        }
        fs::create_dir_all(root.join("sys").join(port)).unwrap();
        symlink(usb.join("if0").join(port), root.join("sys").join(port).join("device")).unwrap();
        fs::write(root.join("dev").join(port), "").unwrap();
    }

    #[test]
    fn only_a_zigbee_stick_is_handed_over() {
        let root = std::env::temp_dir().join(format!("buddy-stick-{}", std::process::id()));
        let _ = fs::remove_dir_all(&root);
        fs::create_dir_all(root.join("dev")).unwrap();
        plug(&root, "ttyUSB0", ("10c4", "ea60"), "Sonoff Zigbee");
        plug(&root, "ttyUSB1", ("0403", "6001"), "UPS");
        plug(&root, "ttyUSB2", ("0403", "6001"), "Zigbee-trial");
        let (sys, dev) = (root.join("sys"), root.join("dev"));
        // only root can give a file away, so elsewhere the trial hands it to itself
        let me = fs::metadata(&dev).unwrap().uid();
        let user = if me == 0 { 10001 } else { me };
        let owner = |p: &str| fs::metadata(dev.join(p)).unwrap().uid();
        for no in ["ttyUSB1", "ttyUSB9", "../dev/ttyUSB0", "sda", "ttyUSB"] {
            assert!(hand(no, &sys, &dev, user).is_err(), "{no}");
        }
        if me == 0 {
            hand("ttyUSB0", &sys, &dev, user).unwrap();
            assert_eq!((owner("ttyUSB0"), owner("ttyUSB1")), (user, 0));
            hand("ttyUSB2", &sys, &dev, user).unwrap();
            assert_eq!((owner("ttyUSB0"), owner("ttyUSB2")), (0, user));
            hand("", &sys, &dev, user).unwrap();
            assert_eq!(owner("ttyUSB2"), 0);
        }
        fs::remove_dir_all(&root).unwrap();
    }
}
