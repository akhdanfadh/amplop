#!/bin/sh
# Builds amplop's image for amd64 and arm64 from this checkout, pushes it to
# NAME with no tag, and prints its digest, the only line on standard output.
# In a GitHub step it also sets the output digest. VERSION goes into the
# program, and with the commit on the image as labels.
#
# BUILDER_NETWORK, which only check-image.sh sets, is the network mode of the
# builder's container, to reach a registry of this machine.
#
# Ctrl-C stops the build at once. A signal to this script alone takes effect
# once the build ends. Example:
#   scripts/build-image.sh ghcr.io/akhdanfadh/amplop v0.2.0
set -eu

if [ "$#" -ne 2 ] || [ -z "$1" ] || [ -z "$2" ]; then
	echo "usage: scripts/build-image.sh <name without a tag> <version>" >&2
	exit 1
fi
name=$1
version=$2

# An exported CDPATH could send cd to another folder with a scripts/.
CDPATH='' cd "$(dirname "$0")/.."

commit=$(measure/commit.sh)
buildkit=$(docker compose -f scripts/compose.build-image.yaml config --images buildkit)

work=$(mktemp -d)
# Named before it exists, so that the cleanup knows its name at any moment.
# The number is in the middle: at the end, 12 would also match run 123's.
builder=amplop-$$-build-image
finish() {
	status=$?
	# A Ctrl-C from here on still stops Docker's commands, which listen for it
	# themselves, but not this script, which then says what is left.
	trap '' HUP INT TERM
	docker buildx rm --force "$builder" > "$work/rm.txt" 2>&1 || true
	# Asked of Docker: buildx forgets a builder before its container is gone.
	left=$(docker ps --all --filter "name=$builder" --format '{{.Names}}' && docker volume ls --quiet --filter "name=$builder") ||
		left="Docker did not say. Look for $builder in docker ps --all and docker volume ls."
	if [ -n "$left" ]; then
		cat "$work/rm.txt" >&2
		echo "Could not remove the whole builder. Run docker buildx rm --force $builder, then docker rm --force and docker volume rm on what is left of:" >&2
		echo "$left" >&2
	fi
	rm -rf "$work"
	exit "$status"
}
trap finish EXIT
trap 'exit 130' HUP INT TERM

# NOTE: Docker's built-in builder cannot push without a tag, so this one is
# BuildKit's image. It is new, so the build meets no cache, which another job
# could have written.
# NOTE: never network=host: the build's steps run downloaded code, which would
# then reach what listens on this machine's localhost.
docker buildx create --name "$builder" --driver docker-container \
	--driver-opt "image=$buildkit" --driver-opt restart-policy=no \
	${BUILDER_NETWORK:+--driver-opt "network=$BUILDER_NETWORK"} >&2

# --provenance: Docker's default, a record beside the image of the commit and
# the base images it was built from, without the values of build arguments.
docker buildx build --builder "$builder" \
	--platform linux/amd64,linux/arm64 \
	--build-arg "VERSION=$version" \
	--label "org.opencontainers.image.version=$version" \
	--label "org.opencontainers.image.revision=$commit" \
	--provenance mode=min \
	--output "type=image,name=$name,push-by-digest=true,push=true" \
	--metadata-file "$work/metadata.json" --file docker/Dockerfile . >&2

digest=$(jq --exit-status --raw-output '."containerimage.digest" // empty' "$work/metadata.json")
echo "digest=$digest" >> "${GITHUB_OUTPUT:-/dev/null}"
echo "$digest"
