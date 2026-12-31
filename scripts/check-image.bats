#!/usr/bin/env bats
# Tests what scripts/check-image.sh does where a run on real Docker does not
# show it: each answer of a registry but the pinned one's, a cleanup that
# fails, a signal, and a CDPATH from the terminal. A fake docker and curl,
# first on PATH, build and ask nothing; make check-image runs the real ones.
# make check-scripts runs it.

load on-failure

bats_require_minimum_version 1.5.0

setup() {
	unset GITHUB_OUTPUT

	# docker adds each call to $FAKE/calls as a line, fails a call that holds
	# a line of $FAKE/failing, and first sends check-image.sh $SIGNAL in one
	# that holds $FAKE/signalling's line. The image it plays has no labels, so
	# the check fails while its container exists.
	export FAKE="$BATS_TEST_TMPDIR/fake"
	mkdir -p "$FAKE/bin" "$FAKE/tmp"
	touch "$FAKE/calls" "$FAKE/failing"
	echo none > "$FAKE/signalling"
	cat > "$FAKE/bin/docker" <<-'END'
		#!/bin/sh
		echo "docker $*" >> "$FAKE/calls"
		read -r call < "$FAKE/signalling"
		case $* in
		*"$call"*)
			# The registry's project ends with the script's process number.
			kill -"$SIGNAL" "$(sed -n 's/^docker compose -p amplop-check-image-\([0-9]*\) .* up .*/\1/p' "$FAKE/calls")"
			;;
		esac
		while read -r call; do
			case $* in
			*"$call"*) exit 1 ;;
			esac
		done < "$FAKE/failing"
		case $* in
		*" port registry 5000") echo 127.0.0.1:5555 ;;
		"buildx build "*)
			while [ "$1" != --metadata-file ]; do shift; done
			echo '{"containerimage.digest": "sha256:1234"}' > "$2"
			;;
		"buildx imagetools inspect "*)
			echo '{"manifests": [{"digest": "sha256:5678", "platform": {"os": "linux", "architecture": "amd64"}}]}'
			;;
		"inspect "*) echo '[{"Config": {"Labels": {}}}]' ;;
		esac
	END
	# curl writes an empty list of tags to --output's file, and prints the
	# registry's status, as --write-out asks.
	echo 404 > "$FAKE/status"
	cat > "$FAKE/bin/curl" <<-'END'
		#!/bin/sh
		while [ "$1" != --output ]; do shift; done
		echo '{"name": "amplop", "tags": []}' > "$2"
		cat "$FAKE/status"
	END
	# macOS's own ignores TMPDIR, and the tests look for what is left.
	cat > "$FAKE/bin/mktemp" <<-'END'
		#!/bin/sh
		exec /usr/bin/mktemp -d "$FAKE/tmp/work.XXXXXX"
	END
	chmod +x "$FAKE/bin/docker" "$FAKE/bin/curl" "$FAKE/bin/mktemp"
	PATH="$FAKE/bin:$PATH"
}

# check runs the script.
check() {
	run "$BATS_TEST_DIRNAME/check-image.sh"
}

@test "a registry that does not say whether the image has a tag fails the check" {
	# Given
	echo 500 > "$FAKE/status"

	# When
	check

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"the registry answered 500 when asked for the image's tags"* ]]
}

@test "an empty list of tags is no tag" {
	# Given
	echo 200 > "$FAKE/status"

	# When
	check

	# Then it comes as far as the image, which has no labels.
	[[ "$output" == *"label org.opencontainers.image.version is missing"* ]]
}

@test "what the cleanup cannot remove is named, and the check's failure stays" {
	# Given
	printf '%s\n' "rm --force amplop-check-image" "image rm --force" " down --volumes" > "$FAKE/failing"

	# When
	check

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"label org.opencontainers.image.version is missing"* ]]
	[[ "$output" == *"Could not remove the container amplop-check-image-"*"-amd64"* ]]
	[[ "$output" == *"Could not remove the image localhost:5555/amplop@sha256:5678"* ]]
	[[ "$output" == *"Could not remove the registry. Remove it with: docker compose -p amplop-check-image-"*" down --volumes"* ]]
}

@test "a signal during the build ends the check, and its registry is removed" {
	# Given
	echo "buildx build" > "$FAKE/signalling"
	for SIGNAL in HUP INT TERM; do
		export SIGNAL
		: > "$FAKE/calls"

		# When
		check

		# Then
		[ "$status" -eq 130 ]
		grep -q '^docker compose -p amplop-check-image-.* down --volumes$' "$FAKE/calls"
	done
}

@test "a container Docker made before docker create said so is removed after a signal" {
	# Given
	echo "create --name amplop-check-image" > "$FAKE/signalling"
	export SIGNAL=INT

	# When
	check

	# Then
	[ "$status" -eq 130 ]
	name=$(sed -n 's/^docker create --name \([^ ]*\) .*/\1/p' "$FAKE/calls")
	grep -q "^docker rm --force $name\$" "$FAKE/calls"
}

@test "a CDPATH from the terminal does not send the script to another folder" {
	# Given: cd searches CDPATH for scripts/.. first, and this folder has one.
	mkdir -p "$BATS_TEST_TMPDIR/other/scripts"
	cd "$BATS_TEST_DIRNAME/.."

	# When
	run env CDPATH="$BATS_TEST_TMPDIR/other" scripts/check-image.sh

	# Then it comes as far as the image, which has no labels.
	[[ "$output" == *"label org.opencontainers.image.version is missing"* ]]
}

@test "a signal during the cleanup does not keep it from removing the rest" {
	# Given
	echo "rm --force amplop-check-image" > "$FAKE/signalling"
	for SIGNAL in HUP INT TERM; do
		export SIGNAL
		: > "$FAKE/calls"

		# When
		check

		# Then
		[ "$status" -eq 1 ]
		grep -q '^docker image rm --force localhost:5555/amplop@sha256:5678$' "$FAKE/calls"
		grep -q '^docker compose -p amplop-check-image-.* down --volumes$' "$FAKE/calls"
		left=$(ls -A "$FAKE/tmp")
		[ -z "$left" ]
	done
}
