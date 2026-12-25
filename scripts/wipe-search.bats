#!/usr/bin/env bats
# Tests that make services-wipe-search deletes the search index's volume of
# the stack ENV_FILE names, and nothing else. It runs a copy of the Makefile
# and compose.yaml in a temporary folder, with a fake docker that records
# its calls and hands only docker compose config, which changes nothing, to
# the real one. make check-scripts runs it.

load on-failure

setup() {
	# A pipeline fails when any command in it fails, not only its last.
	set -o pipefail

	WORK="$BATS_TEST_TMPDIR/repo"
	mkdir "$WORK"
	cp "$BATS_TEST_DIRNAME/../Makefile" "$BATS_TEST_DIRNAME/../compose.yaml" "$WORK/"
	cp "$BATS_TEST_DIRNAME/../.env.example" "$WORK/trial.env"
	echo COMPOSE_PROJECT_NAME=trial >> "$WORK/trial.env"

	# make check-scripts hands its own flags and variables down, which must
	# not reach the run here.
	unset MAKEFLAGS MFLAGS MAKELEVEL

	# docker adds each call to $CALLS as a line.
	export CALLS="$BATS_TEST_TMPDIR/calls"
	DOCKER=$(command -v docker)
	export DOCKER
	mkdir "$BATS_TEST_TMPDIR/bin"
	cat > "$BATS_TEST_TMPDIR/bin/docker" <<-'END'
		#!/bin/sh
		echo "docker $*" >> "$CALLS"
		case $* in
		"compose config "*) exec "$DOCKER" "$@" ;;
		esac
	END
	chmod +x "$BATS_TEST_TMPDIR/bin/docker"
	PATH="$BATS_TEST_TMPDIR/bin:$PATH"
}

@test "only the search index's volume of the stack is deleted" {
	run make -C "$WORK" ENV_FILE=trial.env services-wipe-search
	[ "$status" -eq 0 ]
	diff -u - "$CALLS" <<-'END'
		docker compose rm --stop --force meilisearch
		docker compose config --format json
		docker volume rm trial_meilisearch
	END
}
