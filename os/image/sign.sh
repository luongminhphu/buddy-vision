#!/bin/sh
# Signs a system that system.sh made: sign.sh <Ed25519 key, PEM> <file>. With the key alone it prints the public half, as init
# is built with it. ../init/src/verify.rs checks what this writes: the second line of the first sector. It needs OpenSSL 3.
set -eu
key=$1
if [ $# = 1 ]; then
	openssl pkey -in "$key" -pubout -outform DER | tail -c 32 | od -An -v -tx1 | tr -d ' \n'
	exit
fi
file=$2
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
line=$(head -n1 "$file")
set -- $line # buddy-system <chip> s<id> <size> <crc>
printf 'buddy-system-signature v1\n%s\n%s\n%s\n%s\n' "$2" "$3" "$4" "$(tail -c +513 "$file" | sha256sum | cut -d' ' -f1)" > "$work/said"
openssl pkeyutl -sign -inkey "$key" -rawin -in "$work/said" -out "$work/signature"
{ printf '%s\nsignature %s\n' "$line" "$(od -An -v -tx1 "$work/signature" | tr -d ' \n')"; head -c 512 /dev/zero; } | head -c 512 |
	dd of="$file" conv=notrunc status=none
