# Keys that exist only for this run of the trials, and stay in its folder: what system.sh makes is signed with the first, and
# init takes it and the spare. $out and $os are set. Read by prepare.sh and prepare-hub.sh.
for key in key spare next stranger; do
	[ -f "$out/$key.pem" ] || openssl genpkey -algorithm ed25519 -out "$out/$key.pem"
done
public() { sh "$os/image/sign.sh" "$out/$1.pem"; }
export SIGN="$out/key.pem" BUDDY_TRIAL_KEY="$(public key),$(public spare)"
unset BUDDY_KEYS
