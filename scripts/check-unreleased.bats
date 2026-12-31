#!/usr/bin/env bats
# Tests which versions scripts/check-unreleased.sh still lets become a
# release, with a fake gh. make check-scripts runs it.

load on-failure
load fake-release

setup() {
	fake_release
}

# check_version VERSION runs the script.
check_version() {
	run "$WORK/scripts/check-unreleased.sh" "$1"
}

@test "the first version passes" {
	# Given no release

	# When
	check_version v0.1.0

	# Then
	[ "$status" -eq 0 ]
}

@test "a version above every published one passes" {
	# Given
	published v0.9.0

	# When
	check_version v0.10.0

	# Then
	[ "$status" -eq 0 ]
}

@test "a published version is refused, with both ways on" {
	# Given
	published v0.1.0 v0.2.0

	# When
	check_version v0.2.0

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"v0.2.0 is published already."*"write its version in dev"*"run that run's failed job again"* ]]
}

@test "a version below a published one is refused" {
	# Given
	published v0.10.0

	# When
	check_version v0.9.0

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"v0.9.0 is below v0.10.0, which is published."* ]]
}

@test "a tag no release has is refused, and named with its commit" {
	# Given
	tagged v0.2.0 pushed-by-hand

	# When
	check_version v0.2.0

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"the tag v0.2.0 exists, on pushed-by-hand, and no release has it."* ]]
}

@test "a tag of another version that no release has is refused, since it could pass for the last release" {
	# The last is v0.1.1 to a pattern, and another name to git.
	for tag in v0.3.0 v0.2.0-try v0.1.x v0.1 'v0.1.1$'; do
		# Given
		echo '[]' > "$FAKE/releases.json"
		echo '[]' > "$FAKE/refs.json"
		published v0.1.1
		tagged "$tag" pushed-by-hand

		# When
		check_version v0.2.0

		# Then
		[ "$status" -eq 1 ]
		[[ "$output" == *"the tag $tag exists, on pushed-by-hand, and no release has it."* ]]
	done
}

@test "every release of a long list keeps its tag" {
	# Given 31 releases: gh lists 30 unless told more
	jq --null-input '[range(31) | {tagName: "v0.1.\(.)", isDraft: false}]' > "$FAKE/releases.json"
	jq --null-input '[range(31) | {ref: "refs/tags/v0.1.\(.)", object: {sha: "built"}}]' > "$FAKE/refs.json"

	# When
	check_version v0.2.0

	# Then
	[ "$status" -eq 0 ]
}

@test "a tag that names no version does not count" {
	# Given
	published v0.1.0
	tagged vendored-v2 elsewhere

	# When
	check_version v0.2.0

	# Then
	[ "$status" -eq 0 ]
}

@test "a run is refused once something newer was sent to main" {
	# Given
	echo newer > "$FAKE/main"

	# When
	check_version v0.2.0

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"main is at newer by now, and this run is of built: "*"or send v0.2.0 again"* ]]
}

@test "releases, tags, or a main that cannot be read fail it" {
	for call in "gh release list" "gh api repos/akhdanfadh/amplop/git/matching-refs/" "gh api repos/akhdanfadh/amplop/git/ref/heads/main"; do
		# Given
		echo "$call" > "$FAKE/failing"

		# When
		check_version v0.2.0

		# Then
		[ "$status" -ne 0 ]
	done
}
