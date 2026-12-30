#!/usr/bin/env bats
# Tests what scripts/check-release-file.sh refuses before it starts a
# container, and which settings it refuses with. Its docker hands only
# docker compose config, which changes nothing, to the real one, and says
# that a stack is there already, so the script stops there at the latest,
# whatever it gets wrong. make check-scripts runs it.

load on-failure

setup() {
	WORK="$BATS_TEST_TMPDIR/files"
	mkdir -p "$WORK/older" "$WORK/newer" "$BATS_TEST_TMPDIR/bin"
	cd "$BATS_TEST_DIRNAME/.." || return
	cp -R docker/compose.yaml docker/example.env docker/caddy "$WORK/older/"
	cp docker/compose.yaml "$WORK/newer/"
	cp docker/example.env "$WORK/first.env"

	# make check-scripts hands down the caller's, which must not reach the
	# run here.
	unset EXAMPLE_ENV

	DOCKER=$(command -v docker)
	export DOCKER
	cat > "$BATS_TEST_TMPDIR/bin/docker" <<-'END'
		#!/bin/sh
		case $* in
		"compose config "* | "compose "*" config "*) exec "$DOCKER" "$@" ;;
		"ps "*) echo abc ;;
		"volume ls "* | "network ls "*) ;;
		*) echo "unexpected: docker $*" >&2; exit 1 ;;
		esac
	END
	chmod +x "$BATS_TEST_TMPDIR/bin/docker"
	PATH="$BATS_TEST_TMPDIR/bin:$PATH"
}

# require SETTING makes the newer file require SETTING.
require() {
	sed "s|^      MEILI_ENV: production\$|&\\
      NEW: \${$1:?set it in .env}|" docker/compose.yaml > "$WORK/newer/compose.yaml"
	grep -q "NEW: \${$1:?" "$WORK/newer/compose.yaml"
}

# upgrade runs the case upgrade on the two files, with the images they name.
upgrade() {
	run scripts/check-release-file.sh upgrade "$WORK/older/compose.yaml" "$WORK/newer/compose.yaml" '' ''
}

# reached_the_stack passes if the last run refused nothing, and stopped at
# the stack that docker says is there.
reached_the_stack() {
	[ "$status" -eq 1 ]
	[[ "$output" == "The amplop-check-file stack is running or was left behind."* ]]
}

# newer_file_refused SETTING passes if the last run stopped at the newer
# file, for the setting it requires.
newer_file_refused() {
	[ "$status" -eq 1 ]
	[[ "$output" == *"$1"*"$WORK/newer/compose.yaml does not work with the settings of an older release."* ]]
}

@test "two files that keep the promises reach the stack" {
	# Given setup's two files

	# When
	upgrade

	# Then
	reached_the_stack
}

@test "a setting only the example beside the older file has is enough for the newer file" {
	# Given a setting the checkout's own example lacks
	require AMPLOP_NEW
	echo AMPLOP_NEW=1 >> "$WORK/older/example.env"

	# When
	upgrade

	# Then
	reached_the_stack
}

@test "a setting the example EXAMPLE_ENV names lacks is refused, though the older file's own example has it" {
	# Given
	require AMPLOP_NEW
	echo AMPLOP_NEW=1 >> "$WORK/older/example.env"
	export EXAMPLE_ENV="$WORK/first.env"

	# When
	upgrade

	# Then
	newer_file_refused AMPLOP_NEW
}

@test "a newer file that requires the setup token, which an operator empties, is refused" {
	# Given
	require AMPLOP_SETUP_TOKEN

	# When
	upgrade

	# Then
	newer_file_refused AMPLOP_SETUP_TOKEN
}

@test "a newer file that lacks a name of the older one is refused" {
	# Given
	sed 's/^name: amplop$/name: other/' docker/compose.yaml > "$WORK/newer/compose.yaml"

	# When
	upgrade

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"$WORK/newer/compose.yaml lacks "*"project amplop"* ]]
}

@test "a case that is neither upgrade nor oldest is refused, and named" {
	# Given setup's two files

	# When
	run scripts/check-release-file.sh other "$WORK/older/compose.yaml" '' ''

	# Then
	[ "$status" -eq 1 ]
	[ "$output" = "check-release-file.sh: the case is upgrade or oldest, not other" ]
}

@test "the oldest file's settings are made from the example beside it, whatever EXAMPLE_ENV names" {
	# Given a name no file has, which the script would refuse
	export EXAMPLE_ENV="$WORK/no-such.env"

	# When
	run scripts/check-release-file.sh oldest "$WORK/older/compose.yaml" '' amplop:trial

	# Then
	reached_the_stack
}
