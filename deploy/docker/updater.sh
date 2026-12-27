#!/bin/sh
# Updates Buddy Vision when an admin presses the button in the app. Install it once, as the person who runs docker compose:
#   sh updater.sh install
# The server can't do this itself, since whoever controls Docker controls the whole machine. All it can do is leave an empty
# file in update/ask. That file only says "now": what is installed is always the main branch of this repository.
set -eu
cd "$(dirname "$0")"
here=$(pwd)
state=update/state

# Both are read by the server. A new file takes the place of the old one in one step.
tell() {
	phase=$1
	printf 'phase=%s\nreason=%s\nat=%s\n' "$1" "${2:-}" "$(date +%s)" >$state/.status
	mv $state/.status $state/status
}

server() { docker compose ps -q server; }
image() { docker inspect -f '{{.Image}}' "$(server)"; }

mark() { # which commit runs, and in which image
	printf '%s %s\n' "$(git rev-parse HEAD)" "$(image)" >$state/.running
	mv $state/.running $state/running
}

check() {
	# Somebody updated by hand: what they built is what the folder holds.
	if [ ! -s $state/running ] || [ "$(cut -d' ' -f2 $state/running)" != "$(image)" ]; then mark; fi
	running=$(cut -d' ' -f1 $state/running)
	git fetch -q origin main
	latest=$(git rev-parse FETCH_HEAD)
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

update() {
	before=$(git rev-parse HEAD) name=$(docker inspect -f '{{.Config.Image}}' "$(server)") old=buddy-vision:previous
	docker tag "$(image)" $old # one without a name may be gone as soon as nothing runs it
	trap 'case $phase in done | failed) ;; *) tell failed stopped ;; esac' EXIT
	trap 'exit 1' TERM INT
	tell fetching
	git fetch -q origin main || { tell failed network; return; }
	git merge -q --ff-only FETCH_HEAD || { tell failed changed; return; }
	tell building
	if ! docker compose build; then
		git reset -q --keep "$before"
		docker tag $old "$name"
		tell failed build
		return
	fi
	tell restarting
	if start "$before" && answers; then
		mark
		docker image rm $old >/dev/null 2>&1 || true
		check || true
		tell done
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
TimeoutStartSec=45min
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
	if [ -e update/ask/update ]; then
		rm -rf update/ask/*
		update
	else
		rm -rf update/ask/*
		check
	fi
	;;
*) echo "sh updater.sh install" >&2; exit 2 ;;
esac
