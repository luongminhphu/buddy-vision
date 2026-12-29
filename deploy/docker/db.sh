#!/bin/sh
# Starts PostgreSQL. On a second hub it first takes a whole copy of the leading hub's database, when the server asked for
# one in /hub/copy. The leader is reached through the server's socket in /hub, see server/pair.go.
set -eu
home=/var/lib/postgresql data=${PGDATA:-/var/lib/postgresql/19/docker}
if [ -s /hub/copy ] && [ "$(cat /hub/copy)" != "$(cat $home/copied 2>/dev/null)" ]; then
	trap 'exit 0' TERM INT
	want=$(cat /hub/copy)
	mkdir -p "$(dirname "$data")"
	next=$(dirname "$data")/next
	while
		rm -rf "$next"
		install -d -o postgres -g postgres -m 700 "$next"
		! gosu postgres pg_basebackup -d "host=/hub port=5433 user=${POSTGRES_USER:-postgres} application_name=buddy-second" -D "$next" -R -X stream -c fast
	do
		echo "The copy did not finish. Trying again in 10 seconds." >&2
		sleep 10 &
		wait $!
	done
	# What was here goes only now. If the power fails in between, the copy is simply taken again.
	rm -rf "$data"
	mv "$next" "$data"
	echo "$want" >$home/copied
	sync
	trap - TERM INT
fi
exec docker-entrypoint.sh "$@"
