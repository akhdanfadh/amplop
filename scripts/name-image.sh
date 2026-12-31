#!/bin/sh
# Gives the image DIGEST, already in the registry under NAME, the tag TAG,
# with no new build, and fails unless the tag then names that digest. It may
# run again, and moves a tag that names another image. Example:
#   scripts/name-image.sh ghcr.io/akhdanfadh/amplop sha256:<digest> v0.2.0
set -eu

if [ "$#" -ne 3 ] || [ -z "$1" ] || [ -z "$2" ] || [ -z "$3" ]; then
	echo "usage: scripts/name-image.sh <name> <digest> <tag>" >&2
	exit 1
fi

# From one index, create makes a copy, so the digest stays
# (https://docs.docker.com/reference/cli/docker/buildx/imagetools/create/).
docker buildx imagetools create --tag "$1:$3" "$1@$2" >&2
named=$(docker buildx imagetools inspect --format '{{.Manifest.Digest}}' "$1:$3")
[ "$named" = "$2" ] || {
	echo "name-image.sh: $1:$3 names $named, not $2" >&2
	exit 1
}
