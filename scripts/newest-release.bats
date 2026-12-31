#!/usr/bin/env bats
# Tests which release scripts/newest-release.sh prints, with a fake gh. make
# check-scripts runs it.

load on-failure
load fake-release

setup() {
	fake_release
}

@test "v0.10.0 is newer than v0.9.0, whichever was published last" {
	# Given
	published v0.10.0 v0.9.0

	# When
	run "$WORK/scripts/newest-release.sh"

	# Then
	[ "$status" -eq 0 ]
	[ "$output" = v0.10.0 ]
}

@test "a release that 30 were published after is still found" {
	# Given more releases than gh lists by itself, the newest version last
	jq --null-input '[range(31) | {tagName: "v0.\(.).0", isDraft: false}]' > "$FAKE/releases.json"

	# When
	run "$WORK/scripts/newest-release.sh"

	# Then
	[ "$status" -eq 0 ]
	[ "$output" = v0.30.0 ]
}

@test "a draft is no release, and with none published it prints nothing" {
	# Given
	echo '[{"tagName": "v0.2.0", "isDraft": true}]' > "$FAKE/releases.json"

	# When
	run "$WORK/scripts/newest-release.sh"

	# Then
	[ "$status" -eq 0 ]
	[ -z "$output" ]
}

@test "releases that cannot be read are not taken for none" {
	# Given
	echo "gh release list" > "$FAKE/failing"

	# When
	run "$WORK/scripts/newest-release.sh"

	# Then
	[ "$status" -ne 0 ]
}
