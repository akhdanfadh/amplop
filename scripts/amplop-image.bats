#!/usr/bin/env bats
# Tests how scripts/amplop-image.sh reads the image amplop runs from: in this
# checkout's Compose file and in copies of it with that one line changed.
# Needs Docker's CLI. make check-scripts runs it.

load on-failure

setup() {
	SCRIPT="$BATS_TEST_DIRNAME/amplop-image.sh"
	FILE="$BATS_TEST_TMPDIR/compose.yaml"
}

# image_line TEXT copies the Compose file with TEXT as amplop's image, or
# without the line if TEXT is empty.
image_line() {
	awk -v image="$1" '
		index($0, "image: ${AMPLOP_IMAGE:-") { if (image != "") print "    image: " image; else print "    pull_policy: always"; next }
		{ print }' "$BATS_TEST_DIRNAME/../docker/compose.yaml" > "$FILE"
}

@test "this checkout's file names amplop at a version" {
	# Given no file, and AMPLOP_IMAGE set, as in a check's shell

	# When
	run env AMPLOP_IMAGE=other:local "$SCRIPT"

	# Then
	[ "$status" -eq 0 ]
	[[ "$output" == ghcr.io/akhdanfadh/amplop:v* ]]
}

@test "a release's file names amplop with its digest" {
	# Given
	# shellcheck disable=SC2016 # the file's own text
	image_line '${AMPLOP_IMAGE:-registry:5000/amplop:v0.2.0@sha256:1234}'

	# When
	run "$SCRIPT" "$FILE"

	# Then
	[ "$status" -eq 0 ]
	[ "$output" = registry:5000/amplop:v0.2.0@sha256:1234 ]
}

@test "any other form of the line is refused, and told how to write it" {
	# shellcheck disable=SC2016 # the file's own text
	for line in '' 'amplop:v0.2.0' '${AMPLOP_IMAGE}' '${AMPLOP_IMAGE:-amplop:v0.2.0}-suffix' '${OTHER:-amplop:v0.2.0}'; do
		# Given
		image_line "$line"

		# When
		run "$SCRIPT" "$FILE"

		# Then
		[ "$status" -eq 1 ]
		[[ "$output" == *"runs amplop from ${line:-missing}. Write it as \${AMPLOP_IMAGE:-<name>:vX.Y.Z}"* ]]
	done
}

@test "a file Compose cannot read is refused" {
	# Given
	echo 'services: [' > "$FILE"

	# When
	run "$SCRIPT" "$FILE"

	# Then
	[ "$status" -ne 0 ]
}
