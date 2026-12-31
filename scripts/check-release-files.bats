#!/usr/bin/env bats
# Tests that scripts/check-release-files.sh passes the files a release
# attaches, and fails on each way they can be wrong. Needs Docker's CLI. make
# check-scripts runs it.

load on-failure
load fake-release

setup() {
	fake_release
	RELEASE="$BATS_TEST_TMPDIR/release"
	"$WORK/scripts/make-release-files.sh" "$WORK/docker/compose.yaml" "$DIGEST" "$RELEASE"
}

# check_files VERSION runs the script on the made files.
check_files() {
	run "$WORK/scripts/check-release-files.sh" "$1" "$RELEASE"
}

# edit SCRIPT changes the made compose.yaml with sed, and fails the test if
# nothing changed.
edit() {
	sed "$1" "$RELEASE/compose.yaml" > "$BATS_TEST_TMPDIR/edited"
	if cmp -s "$RELEASE/compose.yaml" "$BATS_TEST_TMPDIR/edited"; then return 1; fi
	mv "$BATS_TEST_TMPDIR/edited" "$RELEASE/compose.yaml"
}

@test "the files a release attaches pass" {
	# Given setup's files

	# When
	check_files v0.2.0

	# Then
	[ "$status" -eq 0 ]
	[ -z "$output" ]
}

@test "amplop at another version than the release's fails" {
	# When
	check_files v0.3.0

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"runs amplop from ghcr.io/akhdanfadh/amplop:v0.2.0@"*", not at v0.3.0"* ]]
}

@test "amplop without a digest fails" {
	# Given
	edit 's|\(amplop:v0.2.0\)@sha256:[0-9a-f]*|\1|'

	# When
	check_files v0.2.0

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"not at v0.2.0 with a digest"* ]]
}

@test "any service without a version or a digest fails, and is named" {
	for service in postgres meilisearch caddy; do
		for change in "s|\(image: .*$service:[^@]*\)@.*|\1|" "s|\(image: .*$service\):[^@]*@|\1@|"; do
			# Given
			cp "$RELEASE/compose.yaml" "$BATS_TEST_TMPDIR/whole.yaml"
			edit "$change"

			# When
			check_files v0.2.0

			# Then
			[ "$status" -eq 1 ]
			[[ "$output" == *"$service runs from "*", which lacks a version or a digest"* ]]
			cp "$BATS_TEST_TMPDIR/whole.yaml" "$RELEASE/compose.yaml"
		done
	done
}

@test "a file without PostgreSQL or Meilisearch fails" {
	for service in postgres meilisearch; do
		# Given
		cp "$RELEASE/compose.yaml" "$BATS_TEST_TMPDIR/whole.yaml"
		edit "s|^\( *\)$service:\$|\1other:|"

		# When
		check_files v0.2.0

		# Then
		[ "$status" -eq 1 ]
		[[ "$output" == *"compose.yaml has no service $service"* ]]
		cp "$BATS_TEST_TMPDIR/whole.yaml" "$RELEASE/compose.yaml"
	done
}

@test "a missing or empty file fails" {
	for file in compose.yaml example.env Caddyfile; do
		mv "$RELEASE/$file" "$BATS_TEST_TMPDIR/kept"
		for left in none empty; do
			# Given
			[ "$left" = none ] || touch "$RELEASE/$file"

			# When
			check_files v0.2.0

			# Then
			[ "$status" -eq 1 ]
			[[ "$output" == *"$RELEASE/$file is missing or empty"* ]]
		done
		mv "$BATS_TEST_TMPDIR/kept" "$RELEASE/$file"
	done
}

@test "a missing argument is refused" {
	# When
	run "$WORK/scripts/check-release-files.sh" v0.2.0

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == "usage: "* ]]
}
