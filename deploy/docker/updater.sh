#!/bin/sh
# Updates Buddy Vision when an admin presses the button in the app. Install it once, as the person who runs docker compose:
#   sh updater.sh install
# The server can't do this itself, since whoever controls Docker controls the whole machine. All it can do is leave an empty
# file in update/ask. That file only says "now": what is installed is always the main branch of this repository. A file named
# zigbee starts the service of that name in compose.yaml, which most homes don't need and so don't download.
# GitHub builds and tests every version, so this machine, often a Raspberry Pi, only downloads it. It builds one itself only
# when there is none for its chip, or GitHub's registry does not answer.
set -eu
cd "$(dirname "$0")"
here=$(pwd)
state=update/state

# Both are read by the server. A new file takes the place of the old one in one step.
tell() { # $1: the phase, $2: why it failed, $3: how much of the download is done, in percent
	phase=$1
	printf 'phase=%s\nreason=%s\nprogress=%s\nat=%s\n' "$1" "${2:-}" "${3:-}" "$(date +%s)" >$state/.status
	mv $state/.status $state/status
}

server() { docker compose ps -q server; }
image() { docker inspect -f '{{.Image}}' "$(server)"; }
name() { docker inspect -f '{{.Config.Image}}' "$(server)"; }

ready() { # the newest of these commits that GitHub has built
	name=$(name)
	docker manifest inspect "$name:latest" >/dev/null 2>&1 || return 1
	for commit in $(git rev-list -n 60 "$@"); do
		if docker manifest inspect "$name:$commit" >/dev/null 2>&1; then echo "$commit"; return; fi
	done
	return 1
}

newest() { # what to update to
	if git merge-base --is-ancestor HEAD FETCH_HEAD; then
		if ready --ancestry-path HEAD..FETCH_HEAD || ready HEAD; then return; fi
	fi
	git rev-parse FETCH_HEAD
}

layers() { # reads what "docker pull" says: each new part of the image is first downloaded, then unpacked
	all=0 did=0
	while read -r _ what; do
		case $what in
		'Pulling fs layer') all=$((all + 1)) ;;
		'Download complete' | 'Pull complete')
			did=$((did + 1))
			[ "${phase:-}" != fetching ] || [ $all = 0 ] || tell fetching '' $((did * 50 / all))
			;;
		esac
	done
}

download() { # $1: the commit, $2: the name of the image in compose.yaml
	docker pull "$2:$1" | layers
	docker image inspect "$2:$1" >/dev/null 2>&1 && docker tag "$2:$1" "$2" || return 1
	docker image rm "$2:$1" >/dev/null || true
}

mark() { # which commit runs, and in which image
	printf '%s %s\n' "${1:-$(git rev-parse HEAD)}" "$(image)" >$state/.running
	mv $state/.running $state/running
}

check() {
	# Somebody updated by hand: what they built is what the folder holds.
	if [ ! -s $state/running ] || [ "$(cut -d' ' -f2 $state/running)" != "$(image)" ]; then mark; fi
	running=$(cut -d' ' -f1 $state/running)
	git fetch -q origin main
	latest=$(newest)
	# The app shows the notes of versions that it does not have yet.
	git ls-tree "$latest" "$here/../../server/releases/" | while read -r _ _ file _; do git cat-file blob "$file"; done >$state/.releases
	mv $state/.releases $state/releases
	{
		echo "checked=$(date +%s)"
		echo "running=$(git log -1 --format='%h %ct' "$running")"
		echo "latest=$(git log -1 --format='%h %ct' "$latest" -- "$here" "$here/../../server")"
		git log --no-merges -n 30 --format='change=%s' "$running..$latest" -- "$here" "$here/../../server"
	} >$state/.versions
	mv $state/.versions $state/versions
}

answers() { # five times in a row, so that a server which keeps restarting doesn't count
	left=90 good=0
	while [ $left -gt 0 ]; do
		if docker compose exec -T server wget -qO /dev/null http://127.0.0.1:8080/healthz 2>/dev/null; then good=$((good + 1)); else good=0; fi
		[ $good -lt 5 ] || return 0
		left=$((left - 1))
		sleep 2
	done
	return 1
}

start() { # $1: the commit before
	docker compose up -d --no-build || return 1
	# Caddy reads its file only when it starts, and git puts a new file in the old one's place.
	git diff --quiet "$1" HEAD -- Caddyfile caddy || docker compose up -d --no-build --force-recreate --no-deps caddy
}

zigbee() {
	rm -rf update/ask/zigbee
	printf 'phase=fetching\nat=%s\n' "$(date +%s)" >$state/zigbee
	if docker compose --profile zigbee up -d --no-deps zigbee; then phase=started; else phase=failed; fi
	printf 'phase=%s\nat=%s\n' $phase "$(date +%s)" >$state/zigbee
}

update() {
	# Told before the question is gone: in between, the app would read how the update before this one ended.
	tell fetching
	rm -rf update/ask/*
	trap 'case $phase in done | failed) ;; *) tell failed stopped ;; esac' EXIT
	trap 'exit 1' TERM INT
	before=$(git rev-parse HEAD) name=$(name) old=buddy-vision:previous
	# An image without a name may be gone as soon as nothing runs it. It is gone already when the same version was built
	# twice, and then the name leads to its twin.
	docker tag "$(image)" $old || docker tag "$name" $old
	git fetch -q origin main || { tell failed network; return; }
	target=$(newest)
	git merge -q --ff-only "$target" || { tell failed changed; return; }
	if ! download "$target" "$name" && { target='' && tell building && ! docker compose build; } ||
		{ ! git diff --quiet "$before" HEAD -- caddy/Dockerfile && ! docker compose build caddy; }; then
		git reset -q --keep "$before"
		docker tag $old "$name"
		tell failed build
		return
	fi
	tell restarting
	sleep 3 # so that open pages hear it before the server is gone
	if start "$before" && answers; then
		mark "$target"
		docker image rm $old >/dev/null 2>&1 || true
		check || true
		tell done
		if [ -s $state/zigbee ]; then # a new version of it may have come along
			git diff --quiet "$before" HEAD -- zigbee.sh || docker compose --profile zigbee rm -sf zigbee
			zigbee
		fi
		return
	fi
	echo "The new version does not answer. Going back to $before." >&2
	docker compose logs --tail 50 server >&2 || true
	after=$(git rev-parse HEAD)
	git reset -q --keep "$before"
	docker tag $old "$name"
	if start "$after" && answers; then tell failed back; else tell failed down; fi
}

install() {
	for tool in git docker systemctl; do
		command -v $tool >/dev/null || { echo "Cần có $tool trên máy này." >&2; exit 1; }
	done
	[ -n "$(server)" ] || { echo "Buddy Vision chưa chạy, hoặc tài khoản này không dùng được Docker. Hãy dùng tài khoản vẫn chạy docker compose." >&2; exit 1; }
	sudo mkdir -p update/ask $state
	# 10001 is the server in its container. It may write to ask, and only read state.
	sudo chown "10001:$(id -g)" update/ask
	sudo chmod 770 update/ask
	sudo chown "$(id -u):$(id -g)" $state
	sudo chmod 755 update $state
	if commit=$(ready HEAD) && download "$commit" "$(name)"; then
		docker compose up -d --no-build
		mark "$commit"
	else
		echo "Chưa có bản dựng sẵn cho máy này nên máy tự dựng. Trên Raspberry Pi việc này có thể mất hơn một giờ."
		docker compose up -d --build
	fi
	sudo tee /etc/systemd/system/buddy-vision-update.service >/dev/null <<UNIT
[Unit]
Description=Buddy Vision: look for a new version, or install it when asked in the app
Wants=network-online.target
After=network-online.target docker.service

[Service]
Type=oneshot
User=$(id -un)
Environment="PATH=$PATH"
ExecStart=/bin/sh "$here/updater.sh" run
TimeoutStartSec=3h
UNIT
	sudo tee /etc/systemd/system/buddy-vision-update.path >/dev/null <<UNIT
[Unit]
Description=Buddy Vision: an admin asked for an update in the app

[Path]
PathExistsGlob=$here/update/ask/*

[Install]
WantedBy=multi-user.target
UNIT
	sudo tee /etc/systemd/system/buddy-vision-update.timer >/dev/null <<UNIT
[Unit]
Description=Buddy Vision: look for a new version every hour

[Timer]
OnCalendar=hourly
RandomizedDelaySec=10min

[Install]
WantedBy=timers.target
UNIT
	sudo systemctl daemon-reload
	check
	sudo systemctl enable -q --now buddy-vision-update.path buddy-vision-update.timer
	echo "Xong. Từ nay hãy cập nhật trong app: Cài đặt, Cập nhật."
}

case ${1:-} in
install) install ;;
run)
	if [ -e update/ask/zigbee ]; then zigbee; fi
	if [ -e update/ask/update ]; then
		update
	else
		rm -rf update/ask/*
		check
	fi
	;;
*) echo "sh updater.sh install" >&2; exit 2 ;;
esac
