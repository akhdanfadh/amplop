#!/usr/bin/env bats
# Tests which files and images make check-upgrade-file and make
# check-oldest-file hand to scripts/check-release-file.sh, and which images
# they build first. It runs a copy of the Makefile in a temporary folder,
# with a fake docker and fake scripts that record their calls. make
# check-scripts runs it.

load on-failure

setup() {
	WORK="$BATS_TEST_TMPDIR/repo"
	mkdir -p "$WORK/scripts" "$BATS_TEST_TMPDIR/bin"
	cp "$BATS_TEST_DIRNAME/../Makefile" "$WORK/"

	# make check-scripts hands its own flags and variables down, which must
	# not reach the run here.
	unset MAKEFLAGS MFLAGS MAKELEVEL OLDER_FILE NEWER_FILE OLDER_IMAGE NEWER_IMAGE EXAMPLE_ENV

	# Each call is a line of $CALLS, with each argument in brackets, so an
	# empty one shows.
	export CALLS="$BATS_TEST_TMPDIR/calls"
	for command in "$BATS_TEST_TMPDIR/bin/docker" "$WORK/scripts/build-newer-image.sh" "$WORK/scripts/check-release-file.sh"; do
		cat > "$command" <<-'END'
			#!/bin/sh
			{
				printf '%s' "${0##*/}"
				printf ' [%s]' "$@"
				echo "${EXAMPLE_ENV:+ with $EXAMPLE_ENV}"
			} >> "$CALLS"
		END
		chmod +x "$command"
	done
	PATH="$BATS_TEST_TMPDIR/bin:$PATH"
}

@test "with no argument the repository's file and two images built from the checkout stand in" {
	# Given setup's fakes

	# When
	run make -C "$WORK" check-upgrade-file check-oldest-file

	# Then
	[ "$status" -eq 0 ]
	diff -u - "$CALLS" <<-'END'
		docker [build] [--tag] [amplop:check-older] [--file] [docker/Dockerfile] [.]
		build-newer-image.sh [amplop:check-newer]
		check-release-file.sh [upgrade] [docker/compose.yaml] [docker/compose.yaml] [amplop:check-older] [amplop:check-newer]
		docker [build] [--tag] [amplop:check-older] [--file] [docker/Dockerfile] [.]
		build-newer-image.sh [amplop:check-newer]
		check-release-file.sh [oldest] [docker/compose.yaml] [amplop:check-older] [amplop:check-newer]
	END
}

@test "a file given without an image runs the image it names, and nothing is built for it" {
	# Given setup's fakes

	# When
	run make -C "$WORK" OLDER_FILE=older/compose.yaml NEWER_FILE=newer/compose.yaml check-upgrade-file

	# Then
	[ "$status" -eq 0 ]
	diff -u - "$CALLS" <<-'END'
		check-release-file.sh [upgrade] [older/compose.yaml] [newer/compose.yaml] [] []
	END
}

@test "check-upgrade-file runs a given image in place of the file's, and hands on a given example" {
	# Given setup's fakes

	# When
	run make -C "$WORK" OLDER_FILE=older/compose.yaml OLDER_IMAGE=amplop:1 NEWER_IMAGE=amplop:2 \
		EXAMPLE_ENV=first/example.env check-upgrade-file

	# Then
	[ "$status" -eq 0 ]
	diff -u - "$CALLS" <<-'END'
		check-release-file.sh [upgrade] [older/compose.yaml] [docker/compose.yaml] [amplop:1] [amplop:2] with first/example.env
	END
}

@test "check-oldest-file runs a given image in place of the file's" {
	# Given setup's fakes

	# When
	run make -C "$WORK" OLDER_FILE=older/compose.yaml OLDER_IMAGE=amplop:1 NEWER_IMAGE=amplop:2 check-oldest-file

	# Then
	[ "$status" -eq 0 ]
	diff -u - "$CALLS" <<-'END'
		check-release-file.sh [oldest] [older/compose.yaml] [amplop:1] [amplop:2]
	END
}

@test "check-oldest-file runs the newer image also when a NEWER_FILE is given or exported" {
	for how in given exported; do
		# Given
		: > "$CALLS"
		arguments=(OLDER_FILE=older/compose.yaml)
		if [ "$how" = given ]; then
			arguments+=(NEWER_FILE=newer/compose.yaml)
		else
			export NEWER_FILE=newer/compose.yaml
		fi

		# When
		run make -C "$WORK" "${arguments[@]}" check-oldest-file

		# Then
		[ "$status" -eq 0 ]
		diff -u - "$CALLS" <<-'END'
			build-newer-image.sh [amplop:check-newer]
			check-release-file.sh [oldest] [older/compose.yaml] [] [amplop:check-newer]
		END
	done
}
