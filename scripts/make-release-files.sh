#!/bin/sh
# Makes the files a release attaches in FOLDER, which must be empty or
# missing: FILE, the operator's Compose file, as compose.yaml with DIGEST
# after amplop's version, and unchanged the settings example and Caddy's
# file from beside FILE. Example:
#   scripts/make-release-files.sh docker/compose.yaml sha256:<digest> release
set -eu

if [ "$#" -ne 3 ] || [ -z "$1" ] || [ -z "$2" ] || [ -z "$3" ]; then
	echo "usage: scripts/make-release-files.sh <Compose file> <digest> <folder>" >&2
	exit 1
fi
file=$1
digest=$2
folder=$3

fail() {
	echo "make-release-files.sh: $*" >&2
	exit 1
}

printf '%s\n' "$digest" | grep -q -x -E 'sha256:[0-9a-f]{64}' || fail "$digest is no digest"
image=$("$(dirname "$0")/amplop-image.sh" "$file")
case $image in *@*) fail "$file already names a digest: $image" ;; esac

mkdir -p "$folder"
held=$(ls -A "$folder")
[ -z "$held" ] || fail "$folder is not empty"

IMAGE=$image DIGEST=$digest awk '
	{ at = index($0, ENVIRON["IMAGE"] "}") }
	at { end = at + length(ENVIRON["IMAGE"]); $0 = substr($0, 1, end - 1) "@" ENVIRON["DIGEST"] substr($0, end) }
	{ print }' "$file" > "$folder/compose.yaml"

# The one line of amplop's image may differ: anything else would be a file no
# check ran.
changed=$(diff "$file" "$folder/compose.yaml" | grep -c '^>' || true)
[ "$changed" = 1 ] || fail "$changed lines of $file changed, not amplop's image alone"
made=$("$(dirname "$0")/amplop-image.sh" "$folder/compose.yaml")
[ "$made" = "$image@$digest" ] || fail "the made file does not run $image@$digest"

cp "$(dirname "$file")/example.env" "$folder/example.env"
# compose.yaml mounts it (https://github.com/akhdanfadh/amplop/issues/36
# removes the proxy, and this file with it).
cp "$(dirname "$file")/caddy/Caddyfile" "$folder/Caddyfile"
