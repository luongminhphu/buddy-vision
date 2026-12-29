#!/bin/sh
# Runs Zigbee2MQTT while the app wants it to. The server writes /ask/settings when an admin turns Zigbee on, removes it when
# they turn it off, and changes it when the stick got another name. What goes wrong is written to /ask/said, for the app.
set -u
settings=/ask/settings taken=/tmp/settings

say() { # $1: starting | gone | ended, $2: the errors
	printf 'state=%s\nat=%s\nerror=%s\n' "$1" "$(date +%s)" "${2:-}" >/ask/.said && mv /ask/.said /ask/said
}

# The first start makes a network key of its own. Without this file Zigbee2MQTT would use one that everybody knows.
mkdir -p "$ZIGBEE2MQTT_DATA"
[ -s "$ZIGBEE2MQTT_DATA/configuration.yaml" ] || cat >"$ZIGBEE2MQTT_DATA/configuration.yaml" <<YAML
version: 5
advanced:
  network_key: GENERATE
  pan_id: GENERATE
  ext_pan_id: GENERATE
YAML

child= last=
trap 'kill $child 2>/dev/null; wait; exit 0' TERM INT
nap() { sleep "$1" & wait $!; }

while :; do
	cmp -s $settings $taken || last=
	if ! cp $settings $taken 2>/dev/null; then nap 3; continue; fi
	port= adapter= baud= flow= key=
	while IFS='=' read -r name value; do # read, never run
		case $name in port) port=$value ;; adapter) adapter=$value ;; baud) baud=$value ;; flow) flow=$value ;; key) key=$value ;; esac
	done <$taken
	if [ ! -c "/host$port" ]; then say gone; nap 3; continue; fi
	say starting "$last"
	rm -f /tmp/log
	mkfifo /tmp/log
	# Both to "docker compose logs" and to the app, which tells why it ended.
	while IFS= read -r line; do
		printf '%s\n' "$line"
		case $line in *error*) printf '%s ' "${line#*error*:}" >>/tmp/error ;; esac
	done </tmp/log &
	: >/tmp/error
	ZIGBEE2MQTT_CONFIG_MQTT_PASSWORD=$key ZIGBEE2MQTT_CONFIG_SERIAL_PORT=/host$port ZIGBEE2MQTT_CONFIG_SERIAL_ADAPTER=$adapter \
		ZIGBEE2MQTT_CONFIG_SERIAL_BAUDRATE=$baud ZIGBEE2MQTT_CONFIG_SERIAL_RTSCTS=$flow node index.js >/tmp/log 2>&1 &
	child=$!
	while kill -0 $child 2>/dev/null; do
		if ! cmp -s $settings $taken || [ ! -c "/host$port" ]; then kill $child; break; fi
		nap 2
	done
	wait $child
	child=
	last=$(head -c 500 /tmp/error) # the first ones tell why, the last ones only that it ends
	say ended "$last"
	nap 10
done
