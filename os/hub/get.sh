# For the scripts beside it: gets a source once, at one commit, and checks it; and runs a step whose words matter only when it fails.
get() { # <name> <repository> <commit> <sum>
	[ -d "$work/$1-$3" ] && return
	curl -sSfL --retry 4 -o "$work/$1.tgz" "https://codeload.github.com/$2/tar.gz/$3"
	echo "$4  $work/$1.tgz" | sha256sum -c >&2
	mkdir -p "$work/$1.new"
	tar xzf "$work/$1.tgz" -C "$work/$1.new" --strip-components=1
	mv "$work/$1.new" "$work/$1-$3"
	rm "$work/$1.tgz"
}
run() { # <name> <command>
	log=$work/$1-$arch.log
	shift
	"$@" > "$log" 2>&1 || { tail -30 "$log" >&2; exit 1; }
}
