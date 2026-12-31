#!/bin/sh
# Fails unless FOLDER holds the three files release VERSION attaches, and its
# compose.yaml runs amplop at that version, PostgreSQL, and Meilisearch, and
# names every image by version and digest. That these files are all an operator
# needs is check-app.sh's to show, which starts the stack from them. Example:
#   scripts/check-release-files.sh v0.2.0 release
set -eu

if [ "$#" -ne 2 ] || [ -z "$1" ] || [ -z "$2" ]; then
	echo "usage: scripts/check-release-files.sh <version> <folder>" >&2
	exit 1
fi
version=$1
folder=$2
failed=0
fail() {
	failed=1
	echo "check-release-files.sh: $*" >&2
}

# Caddyfile until https://github.com/akhdanfadh/amplop/issues/36 removes the
# proxy.
for file in compose.yaml example.env Caddyfile; do
	[ -s "$folder/$file" ] || { echo "check-release-files.sh: $folder/$file is missing or empty" >&2; exit 1; }
done

amplop=$("$(dirname "$0")/amplop-image.sh" "$folder/compose.yaml")
case $amplop in
*:"$version"@*) ;;
*) fail "compose.yaml runs amplop from $amplop, not at $version with a digest" ;;
esac

# Assigned before it is read, so that a failure stops the script.
config=$(docker compose -f "$folder/compose.yaml" config --no-interpolate --format json)
images=$(printf '%s' "$config" | jq --raw-output --arg amplop "$amplop" '.services | to_entries[] | [.key, if .key == "amplop" then $amplop else .value.image // "none" end] | join(" ")')
for service in amplop postgres meilisearch; do
	printf '%s\n' "$images" | grep -q "^$service " || fail "compose.yaml has no service $service"
done
while read -r service image; do
	printf '%s\n' "$image" | grep -q -E '^[^@]+:[^:@/]+@sha256:[0-9a-f]{64}$' ||
		fail "$service runs from $image, which lacks a version or a digest"
done <<IMAGES
$images
IMAGES
exit "$failed"
