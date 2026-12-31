#!/bin/sh
# Prints the note of release VERSION: its own words, from
# docker/release-notes, then what FOLDER's compose.yaml changes since the
# newest published release's: the images, and whether the upgrade restarts the
# database. For the first release it lists every image. gh needs GH_TOKEN,
# and GITHUB_REPOSITORY names the repository. Example:
#   scripts/release-note.sh v0.2.0 release
set -eu

if [ "$#" -ne 2 ] || [ -z "$1" ] || [ -z "$2" ]; then
	echo "usage: scripts/release-note.sh <version> <folder>" >&2
	exit 1
fi
version=$1
new=$2/compose.yaml
repository=${GITHUB_REPOSITORY:?}
scripts=$(dirname "$0")

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
latest=$("$scripts/newest-release.sh")
previous=
if [ -n "$latest" ]; then
	gh release download "$latest" --repo "$repository" --pattern compose.yaml --dir "$work" >&2
	previous=$work/compose.yaml
fi

# model FILE prints the file as Compose reads it, with the image amplop runs
# from in place of its variable.
model() {
	amplop=$("$scripts/amplop-image.sh" "$1") || return
	config=$(docker compose -f "$1" config --no-interpolate --format json) || return
	printf '%s' "$config" | jq --arg amplop "$amplop" '.services.amplop.image = $amplop'
}

new_model=$(model "$new")
old_model='{"services": {}}'
[ -z "$previous" ] || old_model=$(model "$previous")

cat "$scripts/../docker/release-notes/$version.md"
if [ -z "$previous" ]; then
	printf '\n## Images\n\n'
else
	printf '\n## Changed images\n\n'
fi
# Compose recreates a container whose service changed, the image or a setting
# (https://docs.docker.com/reference/cli/docker/compose/up/). A changed
# network alone is not told: Compose restarts the container then too, but no
# page of its docs says so, so the release's own words tell it.
jq --null-input --raw-output --argjson new "$new_model" --argjson old "$old_model" '
	($new.services | to_entries[] | select(.value.image != $old.services[.key].image)
		| "- `\(.key)`: `\(.value.image)`" + (if $old.services[.key].image then ", before `\($old.services[.key].image)`" else "" end)),
	(($old.services | keys) - ($new.services | keys) | .[] | "- `\(.)` is gone"),
	(if $old.services.postgres and $new.services.postgres != $old.services.postgres
		then "\nThis release restarts the database once." else empty end)'
