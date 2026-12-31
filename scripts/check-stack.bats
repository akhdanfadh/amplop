#!/usr/bin/env bats
# Tests scripts/check-stack.sh, the throwaway stack of check-app.sh,
# check-upgrade.sh, check-release-file.sh, and check-measure.sh: what it
# refuses, what it leaves behind however the script that reads it ends, what
# its settings hold, and that it notices a missing mounted file.
# A fake docker, first on PATH, keeps each call that changes or prints
# something. make check-scripts runs it.

load on-failure

bats_require_minimum_version 1.5.0

setup() {
	FAKE="$BATS_TEST_TMPDIR/fake"
	mkdir -p "$FAKE/bin" "$FAKE/tmp"
	: > "$FAKE/calls"
	cat > "$FAKE/bin/docker" <<-'EOF'
		#!/bin/sh
		case $* in
		"ps --all --quiet --filter label=com.docker.compose.project=trial")
			[ ! -e "$FAKE/docker-gone" ] || exit 1
			cat "$FAKE/containers" 2>/dev/null || true
			;;
		"volume ls --quiet --filter label=com.docker.compose.project=trial")
			[ ! -e "$FAKE/docker-gone" ] && [ ! -e "$FAKE/volumes-untold" ] || exit 1
			cat "$FAKE/volumes" 2>/dev/null || true
			;;
		"network ls --quiet --filter label=com.docker.compose.project=trial")
			[ ! -e "$FAKE/docker-gone" ] && [ ! -e "$FAKE/networks-untold" ] || exit 1
			cat "$FAKE/networks" 2>/dev/null || true
			;;
		"compose up")
			echo "$*" >> "$FAKE/calls"
			# What the stack would be made of.
			echo "$COMPOSE_FILE $COMPOSE_PROJECT_NAME" > "$FAKE/stack"
			env | grep '^AMPLOP_' > "$FAKE/shell" || true
			cp "$COMPOSE_ENV_FILES" "$FAKE/settings"
			ls -l "$COMPOSE_ENV_FILES" > "$FAKE/mode"
			echo abc | tee "$FAKE/containers" "$FAKE/volumes" > "$FAKE/networks"
			;;
		"compose up --detach")
			# It works until the stack is removed, and makes a container then.
			# Told to stop, it first makes the one it has begun, and gives a
			# script that does not wait for it a moment to go on.
			trap 'sleep 0.3; echo abc > "$FAKE/containers"; echo "compose up stopped" >> "$FAKE/calls"; exit 1' TERM
			echo "$*" >> "$FAKE/calls"
			until grep -q " down " "$FAKE/calls"; do sleep 0.01; done
			echo abc > "$FAKE/containers"
			;;
		"compose build") echo "$*" >> "$FAKE/calls" ;;
		"compose logs "*) echo "$*" >> "$FAKE/calls"; echo "a service's own log" ;;
		"compose -p trial --profile * down "*)
			echo "$*" >> "$FAKE/calls"
			[ ! -e "$FAKE/down-stopped" ] || kill -TERM "$PPID"
			[ ! -e "$FAKE/down-fails" ] && [ ! -e "$FAKE/docker-gone" ] || exit 1
			rm -f "$FAKE/containers"
			[ -e "$FAKE/network-stays" ] || rm -f "$FAKE/networks"
			# Compose ends with 0 also when a volume was in use and stays.
			if [ -e "$FAKE/volume-in-use" ]; then rm "$FAKE/volume-in-use"; exit 0; fi
			# With a file, it passes over a volume the file does not name.
			[ ! -e "$FAKE/volume-unnamed" ] || [ -z "${COMPOSE_FILE:-}" ] || exit 0
			[ -e "$FAKE/volume-stays" ] || rm -f "$FAKE/volumes"
			;;
		*) echo "unexpected: docker $*" >&2; exit 1 ;;
		esac
	EOF
	# macOS's own ignores TMPDIR, and the tests look for what is left.
	cat > "$FAKE/bin/mktemp" <<-'EOF'
		#!/bin/sh
		mkdir "$FAKE/tmp/work" && echo "$FAKE/tmp/work"
	EOF
	chmod +x "$FAKE/bin/docker" "$FAKE/bin/mktemp"
	export FAKE
}

# check runs a script that reads check-stack.sh, then the lines $1, in a
# folder with docker/example.env, the test's own if it made one. The
# script sets the variables of $given too, e.g. given='image='. Its standard
# error is in $stderr.
check() {
	mkdir -p "$FAKE/checkout/docker"
	[ -e "$FAKE/checkout/docker/example.env" ] ||
		cp "$BATS_TEST_DIRNAME/../docker/example.env" "$FAKE/checkout/docker/"
	cat > "$FAKE/check.sh" <<-EOF
		set -eu
		cd '$FAKE/checkout'
		project=trial image=amplop:trial url=https://localhost:8443
		COMPOSE_FILE=trial.yaml
		${given:-}
		. '$BATS_TEST_DIRNAME/check-stack.sh'
		$1
	EOF
	run --separate-stderr env PATH="$FAKE/bin:$PATH" sh "$FAKE/check.sh"
}

# calls_are passes if docker got the calls on stdin.
calls_are() {
	diff -u - "$FAKE/calls"
}

# secrets_gone passes if the settings, with the stack's secrets, are deleted.
secrets_gone() {
	left=$(find "$FAKE/tmp" -mindepth 1)
	[ -z "$left" ]
}

down="compose -p trial --profile * down --timeout 1 --volumes --remove-orphans"

# says_removal passes if standard error ends with $1 and the commands that
# remove what is left: first the containers, one of a docker compose run too,
# which the second passes over and which would keep the volumes. With no
# container left the first would end in an error, so it is not there.
says_removal() {
	expected="$1 Remove it with:"
	if [ -e "$FAKE/containers" ]; then
		expected+="
  docker rm --force \$(docker ps --all --quiet --filter label=com.docker.compose.project=trial)"
	fi
	expected+="
  docker compose -p trial down --volumes"
	[[ "$stderr" == *"$expected" ]]
}

@test "a stack left behind is refused and left alone, also when only its volumes or networks are" {
	for left in containers volumes networks; do
		rm -f "${FAKE:?}"/{containers,volumes,networks}
		echo abc > "$FAKE/$left"

		check 'claim_stack; docker compose up'

		[ "$status" -eq 1 ]
		says_removal "The trial stack is running or was left behind."
		calls_are < /dev/null
		secrets_gone
	done
}

@test "a script that passes leaves no stack, no secrets, and no logs" {
	check 'claim_stack; docker compose up'

	[ "$status" -eq 0 ]
	calls_are <<-EOF
		compose up
		$down
	EOF
	secrets_gone
}

@test "a script that fails shows the services' logs, then leaves nothing" {
	check 'claim_stack; docker compose up; exit 3'

	[ "$status" -eq 3 ]
	[ "$stderr" = "a service's own log" ]
	calls_are <<-EOF
		compose up
		compose logs --no-color --tail 100
		$down
	EOF
	secrets_gone
}

@test "a script that fails before it claims its stack touches none" {
	check 'exit 3; claim_stack'

	[ "$status" -eq 3 ]
	calls_are < /dev/null
	secrets_gone
}

@test "of two scripts started together, the second leaves the first one's stack alone" {
	# Both build first. The first makes its containers while the second does.
	check "docker compose build; echo abc > '$FAKE/containers'; claim_stack; docker compose up"

	[ "$status" -eq 1 ]
	[[ "$stderr" == *"The trial stack is running or was left behind."* ]]
	calls_are <<< "compose build"
	secrets_gone
}

@test "a volume that was still in use is removed by a second try" {
	touch "$FAKE/volume-in-use"

	check 'claim_stack; docker compose up'

	[ "$status" -eq 0 ]
	[ -z "$stderr" ]
	calls_are <<-EOF
		compose up
		$down
		$down
	EOF
	secrets_gone
}

@test "a volume that only an earlier Compose file named is removed by a third try, with no file" {
	# Given
	touch "$FAKE/volume-unnamed"

	# When
	check 'claim_stack; docker compose up'

	# Then
	[ "$status" -eq 0 ]
	[ -z "$stderr" ]
	calls_are <<-EOF
		compose up
		$down
		$down
		$down
	EOF
	secrets_gone
}

@test "a stack that cannot be removed is named, with the commands for what is left" {
	# Docker may also fail to say what is left, e.g. when it is gone by then.
	for reason in down-fails volume-stays network-stays volumes-untold networks-untold docker-gone; do
		rm -f "${FAKE:?}"/{containers,volumes,networks,down-fails,{volume,network}-stays,{volumes,networks}-untold}

		check "claim_stack; docker compose up; touch '$FAKE/$reason'"

		[ "$status" -eq 0 ]
		says_removal "Could not remove the trial stack."
		secrets_gone
	done
}

@test "a script that is stopped leaves no stack" {
	for signal in HUP INT TERM; do
		: > "$FAKE/calls"

		check "claim_stack; docker compose up; kill -$signal \$\$; docker compose up"

		[ "$status" -eq 130 ]
		calls_are <<-EOF
			compose up
			compose logs --no-color --tail 100
			$down
		EOF
		secrets_gone
	done
}

@test "a script that is stopped while it starts the stack in the background leaves no stack" {
	check "claim_stack; docker compose up --detach & until [ -s '$FAKE/calls' ]; do sleep 0.01; done; kill -TERM \$\$"

	[ "$status" -eq 130 ]
	calls_are <<-EOF
		compose up --detach
		compose logs --no-color --tail 100
		compose up stopped
		$down
	EOF
	[ ! -e "$FAKE/containers" ]
	secrets_gone
}

@test "a second stop, while the stack is removed, still deletes the secrets" {
	touch "$FAKE/down-stopped"

	check 'claim_stack; docker compose up'

	[ "$status" -eq 130 ]
	secrets_gone
}

@test "a setting of the shell never reaches the stack" {
	export AMPLOP_POSTGRES_PASSWORD=mine AMPLOP_GOOGLE_CLIENT_ID=mine

	check 'claim_stack; docker compose up'

	[ "$status" -eq 0 ]
	[ ! -s "$FAKE/shell" ]
	run grep mine "$FAKE/settings"
	[ "$status" -eq 1 ]
}

@test "the stack's ports are open to this computer alone" {
	check 'claim_stack; docker compose up'

	[ "$status" -eq 0 ]
	grep -qx "AMPLOP_CADDY_HTTP_PORT=127.0.0.1:8088" "$FAKE/settings"
	grep -qx "AMPLOP_CADDY_HTTPS_PORT=127.0.0.1:8443" "$FAKE/settings"
}

@test "docker compose alone means the script's stack, with secrets of its own" {
	check 'claim_stack; docker compose up'
	mv "$FAKE/settings" "$FAKE/first"
	check 'claim_stack; docker compose up'

	[ "$status" -eq 0 ]
	grep -qx "trial.yaml trial" "$FAKE/stack"
	grep -q "^-rw-------" "$FAKE/mode"
	grep -qx "AMPLOP_IMAGE=amplop:trial" "$FAKE/settings"
	grep -qx "AMPLOP_PUBLIC_URL=https://localhost:8443" "$FAKE/settings"
	for secret in POSTGRES_PASSWORD MEILISEARCH_KEY ENCRYPTION_KEYS SETUP_TOKEN; do
		now=$(grep -E "^AMPLOP_$secret=.{32,}" "$FAKE/settings")
		if grep -qxF "$now" "$FAKE/first"; then
			echo "AMPLOP_$secret is the same in both stacks"
			return 1
		fi
	done
}

@test "a setting the example lacks is named, and no stack is started" {
	# Given an example without one of them, and one that has it twice
	mkdir -p "$FAKE/checkout/docker"
	example="$FAKE/checkout/docker/example.env"
	for change in '/^AMPLOP_MEILISEARCH_KEY=/d' 's/^AMPLOP_MEILISEARCH_KEY=$/&\
&/'; do
		sed "$change" "$BATS_TEST_DIRNAME/../docker/example.env" > "$example"

		# When
		check 'claim_stack; docker compose up'

		# Then
		[ "$status" -eq 1 ]
		[ "$stderr" = "docker/example.env needs one line AMPLOP_MEILISEARCH_KEY=" ]
		calls_are < /dev/null
		secrets_gone
	done
}

@test "a setting the script does not fill in is the example's" {
	# Given an example with a setting of its own
	mkdir -p "$FAKE/checkout/docker"
	cp "$BATS_TEST_DIRNAME/../docker/example.env" "$FAKE/checkout/docker/"
	echo AMPLOP_NEW=theirs >> "$FAKE/checkout/docker/example.env"

	# When
	check 'claim_stack; docker compose up'

	# Then
	[ "$status" -eq 0 ]
	grep -qx "AMPLOP_NEW=theirs" "$FAKE/settings"
}

@test "with an empty image, the settings name none" {
	# Given
	given='image='

	# When
	check 'claim_stack; docker compose up'

	# Then
	[ "$status" -eq 0 ]
	run grep '^AMPLOP_IMAGE' "$FAKE/settings"
	[ "$status" -eq 1 ]
}

@test "the settings are made from the example the script names" {
	# Given another release's example, beside the checkout's own
	mkdir -p "$FAKE/checkout/older"
	cp "$BATS_TEST_DIRNAME/../docker/example.env" "$FAKE/checkout/older/"
	echo AMPLOP_OLD=theirs >> "$FAKE/checkout/older/example.env"
	given='example=older/example.env'

	# When
	check 'claim_stack; docker compose up'

	# Then
	[ "$status" -eq 0 ]
	grep -qx "AMPLOP_OLD=theirs" "$FAKE/settings"
}

@test "an example that is missing is named with where it belongs, and no stack is started" {
	# Given
	given='example=older/example.env'

	# When
	check 'claim_stack; docker compose up'

	# Then
	[ "$status" -eq 1 ]
	[ "$stderr" = "older/example.env is missing: keep a release's compose.yaml and example.env in one folder." ]
	calls_are < /dev/null
	secrets_gone
}

@test "a mount whose file is missing, in the operator's folder or beside it, fails the script" {
	for missing in install/extra.conf beside.conf; do
		# Given a stack for which Docker makes the missing file as a folder
		# When
		check "mkdir \"\$work/install\"; claim_stack; docker compose up; mkdir \"\$work/$missing\"; no_file_missing; echo passed"

		# Then
		[ "$status" -eq 1 ]
		[ -z "$output" ]
		[[ "$stderr" == *"mounts a file an operator does not have"*"and hold:"*"./$missing"* ]]
		secrets_gone
	done
}

@test "a stack that mounts only what is there passes" {
	# Given and When
	# shellcheck disable=SC2016 # The checked script's variable.
	check 'mkdir "$work/install"; : > "$work/install/compose.yaml"; claim_stack; docker compose up; no_file_missing; echo passed'

	# Then
	[ "$status" -eq 0 ]
	[ "$output" = passed ]
}

@test "a script that forgets its stack's name, image, or address is refused" {
	# An empty image is a choice, tested above; an empty name or address is
	# none.
	for forgotten in "unset image" "project=" "url="; do
		# Given
		given=$forgotten

		# When
		check 'claim_stack; docker compose up'

		# Then
		name=${forgotten#unset }
		[ "$status" -ne 0 ]
		[[ "$stderr" == *"${name%=}: parameter "* ]]
		calls_are < /dev/null
		secrets_gone
	done
}
