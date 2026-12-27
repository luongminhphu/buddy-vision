"""Fails when a text of the app has no English. Run in ios/, on a Mac: python3 Tests/texts.py"""
import glob, re, subprocess, sys, tempfile
import xml.etree.ElementTree as xml

FILES = {"BuddyVision/Localizable.xcstrings", "BuddyVision/InfoPlist.xcstrings"}
ns = "{urn:oasis:names:tc:xliff:document:1.2}"
out = tempfile.mkdtemp()
subprocess.run(["xcodebuild", "-exportLocalizations", "-project", "BuddyVision.xcodeproj", "-localizationPath", out, "-exportLanguage", "en"], check=True, stdout=subprocess.DEVNULL)
units = [(f.get("original"), u) for p in glob.glob(out + "/**/*.xliff", recursive=True) for f in xml.parse(p).iter(ns + "file") for u in f.iter(ns + "trans-unit")]
texts = [(file, u) for file, u in units if file in FILES]
SAME = {"AES", "AI", "App ID", "App Secret", "Community", "DES", "Firmware", "Imou", "MD5", "Model", "SHA", "SHA-256", "SNMP 2c", "UniFi", "192.168.1.20", "API key", "Buddy Vision", "Google", "Microsoft", "Object ID", "Passkey", "Rewind", "Router", "Webhook", "%lldh", "CFBundleDisplayName", "CFBundleName"}  # names, alike in both
words = lambda s: any(c.isalpha() for c in re.sub(r"%(\d\$)?(@|lld)", "", s))
missing = sorted({u.get("id") for _, u in texts if u.find(ns + "target") is None and u.get("id") not in SAME and words(u.get("id"))})
print(len(texts), "texts")
if len(texts) < 500 or missing:
    sys.exit("No English for:\n" + "\n".join(missing))
