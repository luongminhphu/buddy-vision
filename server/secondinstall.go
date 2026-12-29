package main

import (
	"runtime"
	script "text/template"
)

// machineKind is what "uname -m" says on a machine of the same kind. A copy of the database only fits that.
func machineKind() string {
	return map[string]string{"arm64": "aarch64", "amd64": "x86_64"}[runtime.GOARCH]
}

var secondInstall = script.Must(script.New("").Funcs(script.FuncMap{"t": func(text string) string { return text + " " + english(text) }}).Parse(`#!/bin/sh
# Makes this machine the second hub of Buddy Vision. The .env below holds the keys of your server: keep it to yourself.
set -eu
main() {
fail() { echo "$1" >&2; exit 1; }
[ "$(id -u)" = 0 ] || fail "{{t "Hãy chạy lệnh này với sudo."}}"
command -v systemctl >/dev/null || fail "{{t "Máy này không có systemd."}}"
command -v apt-get >/dev/null || command -v git >/dev/null || fail "{{t "Hãy cài git trước."}}"
[ "$(uname -m)" = '{{.Machine}}' ] || fail "{{t "Hub phụ phải cùng loại chip với Hub chính."}} {{.Machine}} / $(uname -m)"
own=$(ip -4 route get '{{.Leader}}' | sed -n 's/.* src \([0-9.]*\).*/\1/p' | head -n 1)
[ -n "$own" ] || fail "{{t "Máy này chưa có mạng."}}"
[ "$own" != '{{.Leader}}' ] || fail "{{t "Đây là Hub chính. Hãy chạy lệnh trên máy khác."}}"
dir=/opt/buddy-vision
if [ ! -f $dir/second-hub ]; then
  [ ! -e $dir ] || fail "{{t "Thư mục này đã có sẵn nên chưa cài gì."}} $dir"
  if command -v ss >/dev/null && ss -Hltn | awk '{print $4}' | grep -Eq "^(\*|0\.0\.0\.0|\[::\]|$own):443$|127\.0\.0\.1:8080$"; then
    fail "{{t "Cổng 443 hoặc 8080 của máy này đang có chương trình khác dùng."}}"
  fi
fi
command -v git >/dev/null || { apt-get update -q && apt-get install -yq git; }
command -v docker >/dev/null || curl -fsSL https://get.docker.com | sh
docker compose version >/dev/null 2>&1 || fail "{{t "Docker trên máy này thiếu Compose."}}"
if [ ! -d $dir/.git ]; then
  git clone -q -b main https://github.com/luongminhphu/buddy-vision.git $dir
  touch $dir/second-hub
fi
cd $dir/deploy/docker
state=$(docker volume inspect -f '{{"{{"}}.Mountpoint}}' docker_hub 2>/dev/null || true)/state.json
if [ -f "$state" ] && grep -q '"second":false' "$state"; then
  fail "{{t "Máy này đang là Hub chính nên không cài lại."}}"
fi
# Running the command again, such as after the code ran out, starts over: what this machine had was only a copy.
docker compose down -v >/dev/null 2>&1 || true
umask 077
cat > .env <<'{{.End}}'
{{.Env}}{{.End}}
echo "BV_BIND=$own" >> .env
umask 022
docker compose pull -q server db
docker compose build -q caddy
docker compose up -d --no-build
sh updater.sh install
echo
echo "{{t "Xong. Máy này đang chép dữ liệu, xem tiếp trong Quản trị."}}"
}
main # only once all of it has arrived
`))
