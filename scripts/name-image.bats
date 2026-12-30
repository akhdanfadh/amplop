#!/usr/bin/env bats
# Tests scripts/name-image.sh with a fake docker: the check of the name it
# gave, which no working registry fails. make check-image runs it on a real
# registry. make check-scripts runs it.

load on-failure
load fake-release

setup() {
	fake_release
}

@test "a tag names the digest it is given" {
	# When
	run "$WORK/scripts/name-image.sh" registry/amplop "$DIGEST" v0.2.0

	# Then
	[ "$status" -eq 0 ]
	named=$(cat "$FAKE/tags/v0.2.0")
	[ "$named" = "$DIGEST" ]
}

@test "a tag that then names another image fails" {
	# Given
	echo "$OTHER_DIGEST" > "$FAKE/named/v0.2.0"

	# When
	run "$WORK/scripts/name-image.sh" registry/amplop "$DIGEST" v0.2.0

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"registry/amplop:v0.2.0 names $OTHER_DIGEST, not $DIGEST"* ]]
}

@test "a missing argument is refused before Docker is asked" {
	for arguments in "" "registry/amplop $DIGEST" "registry/amplop $DIGEST v0 latest"; do
		# When
		# shellcheck disable=SC2086 # One argument a word.
		run "$WORK/scripts/name-image.sh" $arguments

		# Then
		[ "$status" -eq 1 ]
		[[ "$output" == "usage: "* ]]
		[ ! -s "$FAKE/calls" ]
	done
}
