#!/bin/sh
# Runs build-image.sh against a registry of its own, and fails unless the
# image it pushed has no tag, its labels, for each processor type a program
# built for it, and, in the program of this machine's own type, its version.
# Then names the image as a release does, and makes a release's files from
# this checkout's. Two runs at once do not meet. Example:
#   scripts/check-image.sh
set -eu

# An exported CDPATH could send cd to another folder with a scripts/.
CDPATH='' cd "$(dirname "$0")/.."

version=v0.0.0
project=amplop-check-image-$$
work=$(mktemp -d)
image=
container=

compose() {
	docker compose -p "$project" -f scripts/compose.build-image.yaml "$@"
}

finish() {
	status=$?
	# As in build-image.sh: after a Ctrl-C during the cleanup, say what could
	# not be removed.
	trap '' HUP INT TERM
	[ -z "$container" ] || docker rm --force "$container" > /dev/null || echo "Could not remove the container $container" >&2
	[ -z "$image" ] || docker image rm --force "$image" > /dev/null || echo "Could not remove the image $image" >&2
	compose down --volumes >&2 || echo "Could not remove the registry. Remove it with: docker compose -p $project down --volumes" >&2
	rm -rf "$work"
	exit "$status"
}
trap finish EXIT
trap 'exit 130' HUP INT TERM

fail() {
	echo "check-image.sh: $*" >&2
	exit 1
}

# Read before the build, as build-image.sh does: an edit during the minutes
# it takes would make this another commit than the label's.
commit=$(measure/commit.sh)
compose up --detach --wait registry >&2
address=$(compose port registry 5000)
registry=localhost:${address##*:}
# The builder shares the registry's network, where the registry is
# localhost:5000, which Docker's tools reach without HTTPS. It is this run's
# own, so runs at once do not meet, and a step's 127.0.0.1 is not this
# machine's.
registry_container=$(compose ps --quiet registry)
digest=$(BUILDER_NETWORK=container:$registry_container scripts/build-image.sh localhost:5000/amplop "$version")

# A tag would publish the image before anyone approved it. For an image with
# none, the OCI Distribution Specification, "Listing Tags", has an empty list
# (https://github.com/opencontainers/distribution-spec/blob/main/spec.md#listing-tags);
# the registry image answers 404.
status=$(curl --silent --show-error --output "$work/tags.json" --write-out '%{http_code}' "http://$registry/v2/amplop/tags/list")
case $status in
404) ;;
200)
	tags=$(jq --raw-output '.tags | join(" ")' "$work/tags.json")
	[ -z "$tags" ] || fail "the image was pushed with the tags: $tags"
	;;
*) fail "the registry answered $status when asked for the image's tags" ;;
esac

# expect_label TYPE NAME VALUE fails unless the container's image has it.
expect_label() {
	found=$(jq --raw-output --arg name "$2" '.[0].Config.Labels[$name] // "missing"' "$work/container.json")
	[ "$found" = "$3" ] || fail "the $1 image's label $2 is $found, not $3"
}

docker buildx imagetools inspect --raw "$registry/amplop@$digest" > "$work/index.json"
machine=$(docker version --format '{{.Server.Arch}}')
for type in amd64 arm64; do
	# NOTE: Each type by its own digest: Docker's classic image store refuses a
	# second type under a digest it already has.
	type_digest=$(jq --raw-output --arg type "$type" '.manifests[] | select(.platform.os == "linux" and .platform.architecture == $type) | .digest' "$work/index.json")
	[ -n "$type_digest" ] || fail "the image has no $type"
	image=$registry/amplop@$type_digest
	docker pull --quiet --platform "linux/$type" "$image" >&2
	# Named before it exists: Docker may have made it before docker create
	# says so, and the cleanup then knows its name.
	container=$project-$type
	docker create --name "$container" --platform "linux/$type" "$image" migrate > /dev/null
	docker inspect "$container" > "$work/container.json"
	expect_label "$type" org.opencontainers.image.version "$version"
	expect_label "$type" org.opencontainers.image.revision "$commit"
	expect_label "$type" org.opencontainers.image.source https://github.com/akhdanfadh/amplop
	# The image's own type says only what was asked for. The program's says
	# what Go built, also where this machine cannot run it.
	docker cp --quiet "$container:/usr/local/bin/amplop" "$work/amplop"
	go version -m "$work/amplop" > "$work/program.txt"
	grep -q "GOARCH=$type\$" "$work/program.txt" || fail "the $type image holds a program for another processor type"
	# Only this machine's own type can run. Without settings amplop logs its
	# version and stops, so its exit status says nothing.
	if [ "$type" = "$machine" ]; then
		docker start --attach "$container" > "$work/log.txt" 2>&1 || true
		grep -q "msg=\"starting amplop\" version=$version\$" "$work/log.txt" || fail "the $type program does not log the version $version"
	fi
	docker rm "$container" > /dev/null
	container=
	docker image rm "$image" > /dev/null
	image=
done

# The names, as a release gives them. v0 and latest first name another image,
# as after an earlier release: here the last type's alone.
docker buildx imagetools create --tag "$registry/amplop:v0" --tag "$registry/amplop:latest" "$registry/amplop@$type_digest" >&2
# Twice: a run that stopped is started again.
scripts/name-image.sh "$registry/amplop" "$digest" "$version"
scripts/name-image.sh "$registry/amplop" "$digest" "$version"
scripts/name-image.sh "$registry/amplop" "$digest" v0
scripts/name-image.sh "$registry/amplop" "$digest" latest
curl --silent --show-error --fail --output "$work/tags.json" "http://$registry/v2/amplop/tags/list"
tags=$(jq --raw-output '.tags | sort | join(" ")' "$work/tags.json")
[ "$tags" = "latest v0 $version" ] || fail "the image has the tags $tags, not latest, v0, and $version alone"
for tag in "$version" v0 latest; do
	named=$(docker buildx imagetools inspect --format '{{.Manifest.Digest}}' "$registry/amplop:$tag")
	[ "$named" = "$digest" ] || fail "$tag names $named, not $digest"
done

# The files a release attaches, made from this checkout's, so that a line the
# release run could not read fails here and not there.
line=$(scripts/amplop-image.sh)
scripts/make-release-files.sh docker/compose.yaml "$digest" "$work/release"
scripts/check-release-files.sh "${line##*:}" "$work/release"

echo "check-image.sh: $digest holds amd64 and arm64, and is named $version, v0, and latest"
