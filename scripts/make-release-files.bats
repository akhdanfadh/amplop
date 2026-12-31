#!/usr/bin/env bats
# Tests the files scripts/make-release-files.sh makes from this checkout's,
# and what it refuses. Needs Docker's CLI. make check-scripts runs it.

load on-failure
load fake-release

setup() {
	fake_release
	COMPOSE="$WORK/docker/compose.yaml"
	RELEASE="$BATS_TEST_TMPDIR/release"
}

# make_files DIGEST runs the script on the copy.
make_files() {
	run "$WORK/scripts/make-release-files.sh" "$COMPOSE" "$1" "$RELEASE"
}

@test "a release's files are the operator's own, with amplop's digest" {
	# Given setup's checkout

	# When
	make_files "$DIGEST"

	# Then
	[ "$status" -eq 0 ]
	names=$(ls -A "$RELEASE")
	[ "$names" = "Caddyfile
compose.yaml
example.env" ]
	cmp "$WORK/docker/example.env" "$RELEASE/example.env"
	cmp "$WORK/docker/caddy/Caddyfile" "$RELEASE/Caddyfile"
	run diff "$COMPOSE" "$RELEASE/compose.yaml"
	[[ "$output" == *"
>     image: \${AMPLOP_IMAGE:-ghcr.io/akhdanfadh/amplop:v0.2.0@$DIGEST}" ]]
	[ "${#lines[@]}" -eq 4 ]
}

@test "what is no digest is refused" {
	for wrong in latest sha256:1234 "${DIGEST}0" "$DIGEST@"; do
		# When
		make_files "$wrong"

		# Then
		[ "$status" -eq 1 ]
		[[ "$output" == *"$wrong is no digest"* ]]
		[ ! -e "$RELEASE" ]
	done
}

@test "a folder that holds something is refused, so no old file is attached" {
	# Given
	mkdir "$RELEASE"
	touch "$RELEASE/.old"

	# When
	make_files "$DIGEST"

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"$RELEASE is not empty"* ]]
}

@test "a Compose file that names a digest already is refused" {
	# Given
	sed "s|\(amplop:v0.2.0\)}|\1@$OTHER_DIGEST}|" "$COMPOSE" > "$COMPOSE.new"
	mv "$COMPOSE.new" "$COMPOSE"

	# When
	make_files "$DIGEST"

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"already names a digest"* ]]
}

@test "a second line that names amplop's image is refused, since it would change too" {
	# Given
	echo "# \${AMPLOP_IMAGE:-ghcr.io/akhdanfadh/amplop:v0.2.0}" >> "$COMPOSE"

	# When
	make_files "$DIGEST"

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"2 lines of $COMPOSE changed"* ]]
}

# YAML reads \u0030 as 0, so Compose sees the version, and the text does not
# hold it. The one line that does is a comment.
@test "a file whose digest Compose would not read is refused" {
	# Given
	awk '
		index($0, "image: ${AMPLOP_IMAGE:-") { print "    # ghcr.io/akhdanfadh/amplop:v0.2.0}"; print "    image: \"${AMPLOP_IMAGE:-ghcr.io/akhdanfadh/amplop:v0.2.\\u0030}\""; next }
		{ print }' "$COMPOSE" > "$COMPOSE.new"
	mv "$COMPOSE.new" "$COMPOSE"

	# When
	make_files "$DIGEST"

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"the made file does not run ghcr.io/akhdanfadh/amplop:v0.2.0@$DIGEST"* ]]
}

@test "a missing argument is refused" {
	for arguments in "" "a b" "a b c d"; do
		# When
		# shellcheck disable=SC2086 # One argument a word.
		run "$WORK/scripts/make-release-files.sh" $arguments

		# Then
		[ "$status" -eq 1 ]
		[[ "$output" == "usage: "* ]]
	done
}
