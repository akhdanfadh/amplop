#!/usr/bin/env bats
# Tests the docker build call of make image, with a fake docker that records
# it and builds nothing. make check-scripts runs it.

load on-failure

setup() {
	ROOT="$BATS_TEST_DIRNAME/.."

	# make check-scripts hands its own flags and variables down, which must
	# not reach the run here.
	unset MAKEFLAGS MFLAGS MAKELEVEL

	# docker adds each call to $CALLS as a line.
	export CALLS="$BATS_TEST_TMPDIR/calls"
	mkdir "$BATS_TEST_TMPDIR/bin"
	cat > "$BATS_TEST_TMPDIR/bin/docker" <<-'END'
		#!/bin/sh
		echo "docker $*" >> "$CALLS"
	END
	chmod +x "$BATS_TEST_TMPDIR/bin/docker"
	PATH="$BATS_TEST_TMPDIR/bin:$PATH"
}

@test "the image is built from amplop's Dockerfile, under the name IMAGE gives" {
	# Given setup's fake docker

	# When
	run make -C "$ROOT" IMAGE=amplop:trial image

	# Then
	[ "$status" -eq 0 ]
	diff -u - "$CALLS" <<-'END'
		docker build --tag amplop:trial --file docker/Dockerfile .
	END
	[ -f "$ROOT/docker/Dockerfile" ]
}
