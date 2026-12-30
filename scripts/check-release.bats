#!/usr/bin/env bats
# Tests what scripts/check-release.sh refuses before a release is built, each
# with its own message, with a fake gh. make check-scripts runs it.

load on-failure

bats_require_minimum_version 1.5.0
load fake-release

setup() {
	fake_release
	export GITHUB_OUTPUT="$BATS_TEST_TMPDIR/output"
	NOTE="$WORK/docker/release-notes/v0.2.0.md"
}

# check_release runs the script, standard error apart.
check_release() {
	run --separate-stderr "$WORK/scripts/check-release.sh"
}

# refused_with TEXT passes if the last check failed, said TEXT, and gave the
# GitHub step no output.
refused_with() {
	[ "$status" -eq 1 ]
	[[ "$stderr" == *"$1"* ]]
	[ -z "$output" ]
	[ ! -s "$GITHUB_OUTPUT" ]
}

@test "a release that may go on gives its version, and the step its name too" {
	# Given
	published v0.1.0

	# When
	check_release

	# Then
	[ "$status" -eq 0 ]
	[ "$output" = v0.2.0 ]
	step=$(cat "$GITHUB_OUTPUT")
	[ "$step" = "name=ghcr.io/akhdanfadh/amplop
version=v0.2.0" ]
}

@test "a version that is not vX.Y.Z is refused" {
	for version in v0.2 v00.2.0 v0.02.0 v0.2.00 v0.2.0-rc.1 latest; do
		# Given
		compose_at v0.2.0 > "$BATS_TEST_TMPDIR/compose.yaml"
		sed "s|amplop:v0.2.0}|amplop:$version}|" "$BATS_TEST_TMPDIR/compose.yaml" > "$WORK/docker/compose.yaml"

		# When
		check_release

		# Then
		refused_with "docker/compose.yaml names amplop $version, not a version vX.Y.Z."
	done
}

@test "an image that is not the repository's own is refused, since its registry would get the token" {
	for name in registry.example/akhdanfadh/amplop ghcr.io/other/amplop; do
		# Given
		compose_at v0.2.0 > "$BATS_TEST_TMPDIR/compose.yaml"
		sed "s|ghcr.io/akhdanfadh/amplop:|$name:|" "$BATS_TEST_TMPDIR/compose.yaml" > "$WORK/docker/compose.yaml"

		# When
		check_release

		# Then
		refused_with "docker/compose.yaml names the image $name, not ghcr.io/akhdanfadh/amplop."
	done
}

@test "an environment nobody made is refused" {
	# Given
	echo "gh api repos/akhdanfadh/amplop/environments/release --jq" > "$FAKE/failing"

	# When
	check_release

	# Then
	refused_with "GitHub did not give the rules of the environment release."
}

@test "an environment that asks nobody is refused" {
	# Given
	echo '{"can_admins_bypass": false, "protection_rules": [{"type": "branch_policy"}]}' > "$FAKE/environment.json"

	# When
	check_release

	# Then
	refused_with "the environment release has no required reviewer"
}

@test "an environment whose rules an administrator can skip is refused" {
	# Given
	jq '.can_admins_bypass = true' "$FAKE/environment.json" > "$FAKE/new.json"
	mv "$FAKE/new.json" "$FAKE/environment.json"

	# When
	check_release

	# Then
	refused_with "an administrator can skip the rules of the environment release"
}

@test "an environment that takes runs of other branches is refused" {
	# Given
	echo '{"branch_policies": [{"name": "main"}, {"name": "dev"}]}' > "$FAKE/branch-policies.json"

	# When
	check_release

	# Then
	refused_with "the environment release takes runs of these branches: main dev."
}

@test "an environment that takes runs of any branch is refused" {
	# Given
	echo '{"branch_policies": []}' > "$FAKE/branch-policies.json"

	# When
	check_release

	# Then
	refused_with "the environment release takes runs of these branches: any."
}

@test "an environment whose branches GitHub does not give is refused" {
	# Given
	echo "gh api repos/akhdanfadh/amplop/environments/release/deployment-branch-policies" > "$FAKE/failing"

	# When
	check_release

	# Then
	refused_with "the environment release takes runs of these branches: any."
}

@test "a version that is published already is refused" {
	# Given
	published v0.2.0

	# When
	check_release

	# Then
	refused_with "v0.2.0 is published already."
}

@test "a release without a note is refused" {
	# Given
	: > "$NOTE"

	# When
	check_release

	# Then
	refused_with "docker/release-notes/v0.2.0.md is missing or empty"
}

@test "a note that does not say what to do before an upgrade is refused" {
	for heading in "## New" "### Before you upgrade"; do
		# Given
		echo "$heading" > "$NOTE"

		# When
		check_release

		# Then
		refused_with "docker/release-notes/v0.2.0.md has no section \"## Before you upgrade\"."
	done
}

@test "a CDPATH from the terminal does not send the script to another folder" {
	# Given: cd searches CDPATH for scripts/.. first, and this folder has one.
	mkdir -p "$BATS_TEST_TMPDIR/other/scripts"
	cd "$WORK"

	# When
	run --separate-stderr env CDPATH="$BATS_TEST_TMPDIR/other" scripts/check-release.sh

	# Then
	[ "$status" -eq 0 ]
	[ "$output" = v0.2.0 ]
}
