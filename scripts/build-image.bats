#!/usr/bin/env bats
# Tests scripts/build-image.sh: what it refuses, what it prints, how it
# makes its builder, what it asks of the build, and how it cleans up. Some
# tests run make push-image. Others run the script itself: make replaces a
# failure's exit status, and changes to the folder it is given. A fake
# docker, first on PATH, records each call and builds nothing; make
# check-image runs the real one. make check-scripts runs it.

load on-failure

bats_require_minimum_version 1.5.0

setup() {
	ROOT="$BATS_TEST_DIRNAME/.."

	# make check-scripts hands its own flags and variables down, which must
	# not reach the run here.
	unset MAKEFLAGS MFLAGS MAKELEVEL NAME VERSION BUILDER_NETWORK
	# Not the outputs of a GitHub step that runs these tests.
	export GITHUB_OUTPUT="$BATS_TEST_TMPDIR/output"

	# docker adds each call to $FAKE/calls as a line, fails a call that
	# starts with a line of $FAKE/failing, and first sends the script
	# $SIGNAL in one that starts with $FAKE/signalling's line. BUILDER in
	# $FAKE/containers, all stopped, and $FAKE/volumes is the builder's name.
	export FAKE="$BATS_TEST_TMPDIR/fake"
	mkdir -p "$FAKE/bin" "$FAKE/tmp"
	touch "$FAKE/calls" "$FAKE/failing" "$FAKE/containers" "$FAKE/volumes"
	echo none > "$FAKE/signalling"
	echo '{"containerimage.digest": "sha256:1234"}' > "$FAKE/metadata"
	cat > "$FAKE/bin/docker" <<-'END'
		#!/bin/sh
		echo "docker $*" >> "$FAKE/calls"
		read -r call < "$FAKE/signalling"
		case $* in
		"$call"*) kill -"$SIGNAL" "$PPID" ;;
		esac
		while read -r call; do
			case $* in
			"$call"*)
				echo "$call failed" >&2
				exit 1
				;;
			esac
		done < "$FAKE/failing"
		# list FILE ARGUMENT... prints the names in FILE that hold the text of
		# the arguments' name filter, every name without one, as Docker does.
		list() {
			file=$FAKE/$1 filter=
			for argument; do
				case $argument in name=*) filter=${argument#name=} ;; esac
			done
			builder=$(sed -n 's/^docker buildx create --name \([^ ]*\) .*/\1/p' "$FAKE/calls")
			sed "s/BUILDER/$builder/" "$file" | grep -F -e "$filter" || true
		}
		case $* in
		"compose "*" config --images buildkit") echo buildkit:pinned ;;
		"buildx create "*) echo "the builder's name" ;;
		"buildx build "*)
			while [ "$1" != --metadata-file ]; do shift; done
			cat "$FAKE/metadata" > "$2"
			echo "the build's output"
			;;
		"ps --all "*) list containers "$@" ;;
		"volume ls "*) list volumes "$@" ;;
		esac
	END
	# macOS's own ignores TMPDIR, and the tests look for what is left. bats
	# makes files of its own with it, never a folder.
	cat > "$FAKE/bin/mktemp" <<-'END'
		#!/bin/sh
		[ "$*" = -d ] || exec /usr/bin/mktemp "$@"
		exec /usr/bin/mktemp -d "$FAKE/tmp/work.XXXXXX"
	END
	chmod +x "$FAKE/bin/docker" "$FAKE/bin/mktemp"
	PATH="$FAKE/bin:$PATH"
}

# push runs make push-image with its arguments, standard error apart.
push() {
	run --separate-stderr make -C "$ROOT" --no-print-directory push-image "$@"
}

# called passes if docker was called with a line that holds $1.
called() {
	grep -F -q -e "$1" "$FAKE/calls"
}

@test "a missing or empty name or version is refused before Docker is asked" {
	# Given setup's fake docker
	for arguments in "" "NAME=registry/amplop" "VERSION=v0.2.0" "NAME= VERSION=v0.2.0" "NAME=registry/amplop VERSION="; do
		# When
		# shellcheck disable=SC2086 # One argument a word.
		push $arguments

		# Then
		[ "$status" -ne 0 ]
		[ -z "$output" ]
		[[ "$stderr" == *"usage: scripts/build-image.sh <name without a tag> <version>"* ]]
		[ ! -s "$FAKE/calls" ]
	done
}

@test "a direct call with fewer or more than two arguments is refused" {
	# Given setup's fake docker
	for arguments in "" "registry/amplop" "registry/amplop v0.2.0 latest"; do
		# When
		# shellcheck disable=SC2086 # One argument a word.
		run --separate-stderr "$ROOT/scripts/build-image.sh" $arguments

		# Then
		[ "$status" -eq 1 ]
		[[ "$stderr" == "usage: "* ]]
		[ ! -s "$FAKE/calls" ]
	done
}

@test "the shell runs nothing in the name make hands it" {
	# Given setup's fake docker

	# When
	push NAME='registry/a"; echo ran; "' VERSION=v0.2.0

	# Then
	[ "$status" -eq 0 ]
	[ "$output" = sha256:1234 ]
	called 'name=registry/a"; echo ran; ",push-by-digest=true'
}

@test "a CDPATH from the terminal does not send the script to another folder" {
	# Given: cd searches CDPATH for scripts/.. first, and this folder has one.
	mkdir -p "$BATS_TEST_TMPDIR/other/scripts"
	cd "$ROOT"

	# When
	run --separate-stderr env CDPATH="$BATS_TEST_TMPDIR/other" scripts/build-image.sh registry/amplop v0.2.0

	# Then
	[ "$status" -eq 0 ]
	[ "$output" = sha256:1234 ]
}

@test "the digest is all it prints, and the GitHub step's output" {
	# Given setup's fake docker

	# When
	push NAME=registry/amplop VERSION=v0.2.0

	# Then
	[ "$status" -eq 0 ]
	[ "$output" = sha256:1234 ]
	step=$(cat "$GITHUB_OUTPUT")
	[ "$step" = digest=sha256:1234 ]
	called "name=registry/amplop,push-by-digest=true,push=true"
	called "--build-arg VERSION=v0.2.0"
	called "org.opencontainers.image.version=v0.2.0"
}

@test "the image gets a record of what it was built from, without the build arguments" {
	# Given setup's fake docker

	# When
	push NAME=registry/amplop VERSION=v0.2.0

	# Then
	[ "$status" -eq 0 ]
	called "--provenance mode=min"
}

# A network of the machine's own would let a build step reach what listens
# on the machine's localhost.
@test "the builder is the pinned one, on a network of its own" {
	# Given setup's fake docker

	# When
	push NAME=registry/amplop VERSION=v0.2.0

	# Then
	[ "$status" -eq 0 ]
	created=$(grep '^docker buildx create ' "$FAKE/calls")
	[[ "$created" == *"image=buildkit:pinned"* ]]
	[[ "$created" == *"restart-policy=no"* ]]
	[[ "$created" != *network* ]]
}

@test "BUILDER_NETWORK sets the builder's network" {
	# Given
	export BUILDER_NETWORK=container:1234

	# When
	push NAME=registry/amplop VERSION=v0.2.0

	# Then
	[ "$status" -eq 0 ]
	called "--driver-opt network=container:1234"
}

@test "a failed build fails, prints no digest, and removes its builder" {
	# Given
	echo "buildx build" > "$FAKE/failing"

	# When
	run --separate-stderr "$ROOT/scripts/build-image.sh" registry/amplop v0.2.0

	# Then
	[ "$status" -eq 1 ]
	[ -z "$output" ]
	[ ! -s "$GITHUB_OUTPUT" ]
	name=$(sed -n 's/^docker buildx create --name \([^ ]*\) .*/\1/p' "$FAKE/calls")
	called "docker buildx rm --force $name"
	[[ "$stderr" != *"Could not remove"* ]]
	left=$(ls -A "$FAKE/tmp")
	[ -z "$left" ]
}

@test "a build that reports no digest fails, and gives the step none" {
	# Given
	echo '{}' > "$FAKE/metadata"

	# When
	run --separate-stderr "$ROOT/scripts/build-image.sh" registry/amplop v0.2.0

	# Then
	[ "$status" -ne 0 ]
	[ -z "$output" ]
	[ ! -s "$GITHUB_OUTPUT" ]
}

# The names buildx gives a builder's container and volume, beside another
# project's.
@test "a builder that cannot be removed is named, with the commands that remove it" {
	# Given
	echo "buildx rm" > "$FAKE/failing"
	printf '%s\n' other-db buildx_buildkit_BUILDER0 > "$FAKE/containers"
	printf '%s\n' other-data buildx_buildkit_BUILDER0_state > "$FAKE/volumes"

	# When
	push NAME=registry/amplop VERSION=v0.2.0

	# Then
	[ "$status" -eq 0 ]
	[ "$output" = sha256:1234 ]
	[[ "$stderr" == *"buildx rm failed"* ]]
	name=$(sed -n 's/^docker buildx create --name \([^ ]*\) .*/\1/p' "$FAKE/calls")
	[[ "$stderr" == *"Run docker buildx rm --force $name,"*"
buildx_buildkit_${name}0
buildx_buildkit_${name}0_state"* ]]
	[[ "$stderr" != *other-* ]]
}

@test "when Docker does not say what is left, it says where to look" {
	for listing in "ps" "volume ls"; do
		# Given
		echo "$listing" > "$FAKE/failing"

		# When
		push NAME=registry/amplop VERSION=v0.2.0

		# Then
		[ "$status" -eq 0 ]
		[[ "$stderr" == *"Docker did not say. Look for amplop-"*" in docker ps --all and docker volume ls."* ]]
	done
}

@test "a signal during the build ends the script, and its builder is removed" {
	# Given
	echo "buildx build" > "$FAKE/signalling"
	for SIGNAL in HUP INT TERM; do
		export SIGNAL
		: > "$FAKE/calls"

		# When
		run --separate-stderr "$ROOT/scripts/build-image.sh" registry/amplop v0.2.0

		# Then
		[ "$status" -eq 130 ]
		[ -z "$output" ]
		called "docker buildx rm --force amplop-"
	done
}

@test "a signal during the cleanup does not keep it from saying what is left" {
	# Given
	echo "buildx rm" > "$FAKE/signalling"
	echo buildx_buildkit_BUILDER0 > "$FAKE/containers"
	for SIGNAL in HUP INT TERM; do
		export SIGNAL
		: > "$FAKE/calls"

		# When
		run --separate-stderr "$ROOT/scripts/build-image.sh" registry/amplop v0.2.0

		# Then
		[ "$status" -eq 0 ]
		[[ "$stderr" == *"Could not remove the whole builder."*"buildx_buildkit_amplop-"* ]]
	done
}
