#!/usr/bin/env bats
# Tests the docker compose calls of make's services- targets: each acts on
# the stack ENV_FILE names, and Compose reads no other settings file.
# services-stop deletes none of the stack's volumes, services-wipe all of
# them, and services-wipe-search only the search index's. Only this machine
# reaches the services. A settings file that does not exist stops these
# targets and every other that needs one, so none acts on another stack. It
# runs a copy of the Makefile and compose.yaml in a temporary folder, with a
# fake docker that records its calls and hands only docker compose config,
# which changes nothing, to the real one. make check-scripts runs it.

load on-failure

setup() {
	# A pipeline fails when any command in it fails, not only its last.
	set -o pipefail

	WORK="$BATS_TEST_TMPDIR/repo"
	mkdir "$WORK"
	cp "$BATS_TEST_DIRNAME/../Makefile" "$BATS_TEST_DIRNAME/../compose.yaml" "$WORK/"
	# The path with no symbolic link in it, as Make prints it.
	WORK=$(cd "$WORK" && pwd -P)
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
		"compose "*" config "*) exec "$DOCKER" "$@" ;;
		esac
	END
	chmod +x "$BATS_TEST_TMPDIR/bin/docker"
	PATH="$BATS_TEST_TMPDIR/bin:$PATH"
}

@test "start, stop, and wipe act on the stack ENV_FILE names, and only wipe deletes its volumes" {
	# Given setup's trial.env

	# When
	run make -C "$WORK" ENV_FILE=trial.env services-start services-stop services-wipe

	# Then
	[ "$status" -eq 0 ]
	diff -u - "$CALLS" <<-END
		docker compose --env-file $WORK/trial.env up -d --wait --build
		docker compose --env-file $WORK/trial.env down
		docker compose --env-file $WORK/trial.env down -v
	END
}

@test "only the search index's volume of the stack is deleted" {
	# Given setup's trial.env

	# When
	run make -C "$WORK" ENV_FILE=trial.env services-wipe-search

	# Then
	[ "$status" -eq 0 ]
	diff -u - "$CALLS" <<-END
		docker compose --env-file $WORK/trial.env rm --stop --force meilisearch
		docker compose --env-file $WORK/trial.env config --format json
		docker volume rm trial_meilisearch
	END
}

@test "a line the services need and the settings file lacks is named, not taken from another .env" {
	# Given every line in the root's .env
	cp "$BATS_TEST_DIRNAME/../.env.example" "$WORK/.env"

	for name in AMPLOP_POSTGRES_USER AMPLOP_POSTGRES_PASSWORD AMPLOP_POSTGRES_DB AMPLOP_POSTGRES_PORT AMPLOP_MEILISEARCH_KEY; do
		# and a settings file without this one
		grep -v "^$name=" "$WORK/.env" > "$WORK/gap.env"
		unset "$name"

		# When
		run make -C "$WORK" ENV_FILE=gap.env services-wipe-search

		# Then
		grep -F "$name" <<< "$output" | grep -F 'set it in gap.env, as .env.example does'
	done
}

@test "without ENV_FILE, the root's .env is the settings file, and a line it lacks is named" {
	# Given a root .env without one line
	grep -v '^AMPLOP_MEILISEARCH_KEY=' "$BATS_TEST_DIRNAME/../.env.example" > "$WORK/.env"
	unset AMPLOP_MEILISEARCH_KEY ENV_FILE

	# When
	run make -C "$WORK" services-wipe-search

	# Then
	grep -F AMPLOP_MEILISEARCH_KEY <<< "$output" | grep -F 'set it in .env at the repository root, as .env.example does'
}

# The development passwords are public, so a port open to the network would
# let anyone on it read the data.
@test "only this machine reaches the services" {
	# Given setup's trial.env

	# When
	run "$DOCKER" compose --env-file "$WORK/trial.env" -f "$WORK/compose.yaml" config --format json

	# Then every published port has this machine's own address
	[ "$status" -eq 0 ]
	addresses=$(jq -r '[.services[].ports[]? | .host_ip // "every address"] | unique | join(" ")' <<< "$output")
	[ "$addresses" = 127.0.0.1 ]
}

@test "a settings file that does not exist stops services-wipe before it touches a stack" {
	# Given a mistyped name, and the example a copy would come from
	cp "$BATS_TEST_DIRNAME/../.env.example" "$WORK/"

	# When
	run make -C "$WORK" ENV_FILE=trail.env services-wipe

	# Then
	[ "$status" -ne 0 ]
	grep -F 'trail.env does not exist. Check its name, or copy .env.example to it' <<< "$output"
	[ ! -e "$CALLS" ]
	[ ! -e "$WORK/trail.env" ]
}

@test "a settings file that does not exist stops db-reset before it touches a database" {
	# Given a mistyped name, the example a copy would come from, and a fake
	# go beside the fake docker
	cp "$BATS_TEST_DIRNAME/../.env.example" "$WORK/"
	cat > "$BATS_TEST_TMPDIR/bin/go" <<-'END'
		#!/bin/sh
		echo "go $*" >> "$CALLS"
	END
	chmod +x "$BATS_TEST_TMPDIR/bin/go"

	# When
	run make -C "$WORK" ENV_FILE=trail.env db-reset

	# Then
	[ "$status" -ne 0 ]
	grep -F 'trail.env does not exist. Check its name, or copy .env.example to it' <<< "$output"
	[ ! -e "$CALLS" ]
	[ ! -e "$WORK/trail.env" ]
}

@test "a missing .env at the root is made from .env.example" {
	# Given no .env
	cp "$BATS_TEST_DIRNAME/../.env.example" "$WORK/"
	unset ENV_FILE

	# When
	run make -C "$WORK" services-stop

	# Then
	[ "$status" -eq 0 ]
	diff -u "$WORK/.env.example" "$WORK/.env"
}
