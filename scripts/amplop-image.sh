#!/bin/sh
# Prints the image a release's Compose file runs amplop from when
# AMPLOP_IMAGE is not set, as <name>:<version>, with @<digest> once it has
# one: what follows the last colon is the version only while there is no
# digest. FILE is this checkout's without an argument. Example:
#   scripts/amplop-image.sh docker/compose.yaml
set -eu

file=${1:-$(dirname "$0")/../docker/compose.yaml}

config=$(docker compose -f "$file" config --no-interpolate --format json)
line=$(printf '%s' "$config" | jq --raw-output '.services.amplop.image // "missing"')
# shellcheck disable=SC2016 # the file's own text, not a variable of this script
prefix='${AMPLOP_IMAGE:-'
image=${line#"$prefix"}
if [ "$image" = "$line" ] || [ "${image%\}}" = "$image" ]; then
	echo "amplop-image.sh: $file runs amplop from $line. Write it as $prefix<name>:vX.Y.Z}" >&2
	exit 1
fi
echo "${image%\}}"
