#!/bin/sh
# Starts the memory card for a home in $1 in an emulated Raspberry Pi 3 and waits until its system runs. It needs qemu and mtools.
set -eu
work=$(mktemp -d)
gunzip -c "$1/raspberry-pi.rest.gz" | cat "$1/raspberry-pi.start" - > "$work/card.img"
truncate -s 8G "$work/card.img"
mcopy -i "$work/card.img@@4M" ::/vmlinuz ::/bcm2710-rpi-3-b.dtb ::/cmdline.txt "$work/"
# This emulator's watchdog resets at once instead of counting.
# The network card has an address of the usual kind, or Linux would call it usb0 and not eth0 as on a real Pi.
qemu-system-aarch64 -M raspi3b -m 1G -kernel "$work/vmlinuz" -dtb "$work/bcm2710-rpi-3-b.dtb" \
	-append "$(tr -d '\n' < "$work/cmdline.txt") initcall_blacklist=bcm2835_wdt_driver_init console=ttyS0,115200" \
	-drive "file=$work/card.img,if=sd,format=raw" -device usb-net,netdev=n,mac=40:54:00:12:34:57 -netdev user,id=n \
	-display none -serial null -serial "file:$work/log" -no-reboot > /dev/null 2>&1 &
qemu=$!
for _ in $(seq 120); do
	sleep 1
	if grep -aq 'now listening on 10\.' "$work/log" 2> /dev/null; then # init ran, and the network gave an address
		kill $qemu
		rm -rf "$work"
		echo "The system starts."
		exit 0
	fi
	kill -0 $qemu 2> /dev/null || break
done
kill $qemu 2> /dev/null || true
tail -50 "$work/log"
echo "The system does not start." >&2
exit 1
