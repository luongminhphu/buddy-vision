#!/bin/sh
# A hub on Docker leads, and one on Buddy OS takes the copy, follows, and then leads: copy.sh <the files of the image
# postgres:19-alpine> <what ../hub/build.sh made>. As root, on a machine with the same chip.
set -eu
docker=$1 ours=$2
if [ -z "${WORK:-}" ]; then
	# In a world of its own: when the first process there ends, so do the others, and what was mounted is gone.
	WORK=$(mktemp -d)
	export WORK
	unshare -mp --fork --mount-proc sh "$0" "$@" && how=0 || how=$?
	rm -rf --one-file-system "$WORK"
	exit $how
fi
work=$WORK
mkdir "$work/a" "$work/b"
mount -t tmpfs none "$work/a" && cp -a "$docker/." "$work/a/"
mount -t tmpfs none "$work/b" && cp -a "$ours/." "$work/b/"
for one in a b; do
	mkdir -p "$work/$one/dev" "$work/$one/proc" "$work/$one/data/hub" "$work/$one/run/db" "$work/$one/tmp"
	mount --rbind /dev "$work/$one/dev" && mount -t proc none "$work/$one/proc"
	chown 70:70 "$work/$one/run/db" && chmod 1777 "$work/$one/tmp"
done
in_docker() { chroot "$work/a" /usr/local/bin/gosu postgres "$@"; }
sql() { in_docker psql -qAt -v ON_ERROR_STOP=1 -h "$1" -U buddy -d "${3:-buddy}" -c "$2"; }
until_is() { # <host> <question> <answer>
	n=0
	while [ "$(sql "$1" "$2" 2>&1)" != "$3" ]; do
		n=$((n + 1))
		[ $n -lt 60 ] || { echo "$2 is $(sql "$1" "$2" 2>&1), not $3"; exit 1; }
		sleep 0.5
	done
}

# As deploy/docker/compose.yaml does.
mkdir "$work/a/db" && chown 70:70 "$work/a/db"
in_docker initdb -D /db -U buddy --auth=trust --encoding=UTF8 --locale=en_US.utf8 --locale-provider=icu --icu-locale=vi > /dev/null
mkdir -p "$work/a/run/postgresql" && chown 70:70 "$work/a/run/postgresql"
in_docker postgres -D /db -c listen_addresses= > "$work/a.log" 2>&1 &
n=0; until sql /run/postgresql "select 1" postgres > /dev/null 2>&1; do n=$((n + 1)); [ $n -lt 60 ]; sleep 0.5; done
sql /run/postgresql "create database buddy" postgres
sql /run/postgresql "create table names (id int generated always as identity, name text, more text); create index on names (name)"
sql /run/postgresql "insert into names (name, more) select x || n, repeat(md5(n::text), 300) from unnest(array['Đào', 'An', 'Ánh', 'Ăn', 'Bé', 'Dũng', 'ông', 'Ổi', 'zoo']) x, generate_series(1, 300) n"
echo "on Docker, long values are packed with $(sql /run/postgresql 'select pg_column_compression(more) from names limit 1')"

# The app carries the way between the two; here it is one folder that both see.
mkdir "$work/b/data/hub/x" && mount --bind "$work/a/run/postgresql" "$work/b/data/hub/x"
ln -s x/.s.PGSQL.5432 "$work/b/data/hub/.s.PGSQL.5433"
echo 1 > "$work/b/data/hub/copy"
mkdir -p "$work/b/data/db" && chown 70:70 "$work/b/data/db" && chmod 700 "$work/b/data/db"
mkdir "$work/a/second" && mount --bind "$work/b/run/db" "$work/a/second"
python3 - "$work/b" >> "$work/b.log" 2>&1 <<-'PY' &
	import os, sys
	os.chroot(sys.argv[1]); os.chdir("/")
	os.setgroups([]); os.setgid(70); os.setuid(70)
	os.execve("/bin/buddy-db", ["buddy-db"], {"HOME": "/data/db", "PATH": "/bin", "LOCPATH": "/lib/locale"})
PY
second=$!
until_is /second "select pg_is_in_recovery()" t || { cat "$work/b.log"; exit 1; }
same="select count(*), md5(string_agg(name || more, ',' order by name, id)) from names"
until_is /second "$same" "$(sql /run/postgresql "$same")"
sql /run/postgresql "insert into names (name, more) values ('Mới', 'x')"
until_is /second "select more from names where name = 'Mới'" x
echo "the copy is the same, and follows"
is_old="select datcollversion is distinct from pg_database_collation_actual_version(oid) from pg_database where datname = 'buddy'"
echo "the rules of sorting are of another edition there: $(sql /second "$is_old") ($(sql /second "select datcollversion || ', here ' || pg_database_collation_actual_version(oid) from pg_database where datname = 'buddy'"))"
sql /second "select pg_promote(true, 30)" > /dev/null
sql /second "insert into names (name, more) values ('Sau', 'y')"
sql /second "set enable_seqscan = off; select count(*) from names where name = any(array(select name from names))" > /dev/null
[ "$(sql /second "set enable_seqscan = off; select count(distinct name) from names where name in (select x || n from unnest(array['Đào', 'Ánh', 'Ổi']) x, generate_series(1, 300) n)")" = 900 ]
kill -INT $second
wait $second || true
[ ! -e "$work/b/data/db/db/postmaster.pid" ]
! grep -i "error\|fatal\|panic" "$work/b.log" | grep -v "due to administrator command" || exit 1
echo good
