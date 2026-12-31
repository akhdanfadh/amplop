#!/usr/bin/env bats
# Tests what scripts/release-note.sh adds to a release's own words, with a
# fake gh that holds the release before. Needs Docker's CLI. make
# check-scripts runs it.

load on-failure
load fake-release

setup() {
	fake_release
	RELEASE="$BATS_TEST_TMPDIR/release"
	"$WORK/scripts/make-release-files.sh" "$WORK/docker/compose.yaml" "$DIGEST" "$RELEASE"
	OLD="$FAKE/files/v0.1.0/compose.yaml"
}

# note runs the script on the made files.
note() {
	run "$WORK/scripts/release-note.sh" v0.2.0 "$RELEASE"
}

# before SCRIPT changes the published v0.1.0's file with sed, and fails the
# test if nothing changed.
before() {
	sed "$1" "$OLD" > "$OLD.new"
	if cmp -s "$OLD" "$OLD.new"; then return 1; fi
	mv "$OLD.new" "$OLD"
}

RESTART="This release restarts the database once."

@test "the first release's note is its own words, then every image" {
	# Given no release

	# When
	note

	# Then
	[ "$status" -eq 0 ]
	[[ "$output" == "Words of v0.2.0."*"## Before you upgrade"*"## Images"* ]]
	[[ "$output" == *"- \`amplop\`: \`ghcr.io/akhdanfadh/amplop:v0.2.0@$DIGEST\`"* ]]
	for service in postgres meilisearch caddy; do
		[[ "$output" == *"- \`$service\`: \`"*"@sha256:"* ]]
	done
	[[ "$output" != *", before "* ]]
	[[ "$output" != *"$RESTART"* ]]
}

@test "a release that changes amplop alone lists it with the image before, and no restart" {
	# Given
	published v0.1.0

	# When
	note

	# Then
	[ "$status" -eq 0 ]
	images=${output#*## Changed images}
	[ "$images" = "

- \`amplop\`: \`ghcr.io/akhdanfadh/amplop:v0.2.0@$DIGEST\`, before \`ghcr.io/akhdanfadh/amplop:v0.1.0@$OLD_DIGEST\`" ]
}

@test "the newest release is the one before, not the last published" {
	# Given
	published v0.1.1 v0.1.0

	# When
	note

	# Then
	[[ "$output" == *", before \`ghcr.io/akhdanfadh/amplop:v0.1.1@"* ]]
}

@test "a new PostgreSQL is listed, with the restart" {
	# Given
	published v0.1.0
	before 's|postgres:18[^@]*@|postgres:18.0-trixie@|'

	# When
	note

	# Then
	[[ "$output" == *"- \`postgres\`: \`postgres:18"*", before \`postgres:18.0-trixie@"* ]]
	[[ "$output" == *"$RESTART" ]]
}

@test "a changed setting of PostgreSQL restarts it with the same image" {
	# Given
	published v0.1.0
	before 's|POSTGRES_DB: amplop|POSTGRES_DB: other|'

	# When
	note

	# Then
	[[ "$output" != *"- \`postgres\`"* ]]
	[[ "$output" == *"$RESTART" ]]
}

@test "a changed network or volume alone tells no restart" {
	for change in \
		's|internal: true|internal: false|' \
		'/^volumes:/,$ s|^  postgres:$|  postgres: {driver_opts: {type: none}}|'; do
		# Given
		published v0.1.0
		before "$change"

		# When
		note

		# Then
		[ "$status" -eq 0 ]
		[[ "$output" != *"$RESTART"* ]]
	done
}

@test "a service that left is listed as gone" {
	# Given
	published v0.1.0
	before 's|^services:$|&\
  proxy:\
    image: proxy:1|'

	# When
	note

	# Then
	[[ "$output" == *"- \`proxy\` is gone"* ]]
}

@test "a release before that cannot be read is not taken for none" {
	for call in "gh release list" "gh release download"; do
		# Given
		published v0.1.0
		echo "$call" > "$FAKE/failing"

		# When
		note

		# Then
		[ "$status" -ne 0 ]
		[[ "$output" != *"## Images"* ]]
	done
}

@test "a missing argument is refused" {
	# When
	run "$WORK/scripts/release-note.sh" v0.2.0

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == "usage: "* ]]
}
