#!/usr/bin/env bats
# Tests what make's release targets hand the scripts behind them, as the
# release run calls them: with the values in the environment. A fake gh and
# docker play GitHub and the registry. Needs Docker's CLI. make check-scripts
# runs it.

load on-failure
load fake-release
load release-history

setup_file() {
	first_release
}

setup() {
	fake_release
	# make check-scripts hands its own flags and variables down, which must
	# not reach the run here.
	unset MAKEFLAGS MFLAGS MAKELEVEL RELEASE_FOLDER
	cp "$BATS_TEST_DIRNAME/../Makefile" "$WORK/"
	CHECKOUT=$WORK
	export NAME=registry.example.com/owner/amplop VERSION=v0.2.0
}

# target NAME runs make NAME in the checkout.
target() {
	run make -C "$CHECKOUT" --no-print-directory "$1"
}

# enter_history puts the checkout's files into a repository with dev and main,
# which is the checkout from then on.
enter_history() {
	new_history
	cp -R "$WORK/." .
	CHECKOUT=$PWD
}

@test "the registry's login gets the token on standard input, never as an argument" {
	# Given
	export REGISTRY_TOKEN=secret-token GITHUB_ACTOR=someone

	# When
	target registry-login

	# Then
	[ "$status" -eq 0 ]
	[ -z "$output" ]
	call=$(cat "$FAKE/calls")
	[ "$call" = "docker login registry.example.com --username someone --password-stdin" ]
	password=$(cat "$FAKE/password")
	[ "$password" = secret-token ]
}

@test "the release's files are made in the folder release, and checked" {
	# Given setup's checkout

	# When
	target release-files

	# Then
	[ "$status" -eq 0 ]
	grep -q "amplop:v0.2.0@$DIGEST}" "$WORK/release/compose.yaml"
}

@test "a release's files at another version than the run's fail, in the folder that was named" {
	# Given
	export VERSION=v0.3.0 RELEASE_FOLDER="$BATS_TEST_TMPDIR/files"

	# When
	target release-files

	# Then
	[ "$status" -ne 0 ]
	[[ "$output" == *"not at v0.3.0 with a digest"* ]]
	[ -s "$RELEASE_FOLDER/compose.yaml" ]
}

@test "a release run checks, makes the files, shows the summary, and publishes" {
	# Given the checkout as the merge of a release's branch
	enter_history
	version v0.2.0
	branch_from dev
	send
	published v0.1.0
	export GITHUB_STEP_SUMMARY="$BATS_TEST_TMPDIR/page"
	# And the steps before the last one
	target check-release
	checked=$status
	target release-files
	made=$status
	target release-summary
	shown=$status

	# When
	target publish-release

	# Then
	[ "$checked$made$shown$status" = 0000 ]
	grep -q "^# v0.2.0\$" "$GITHUB_STEP_SUMMARY"
	grep -q "^## Pull requests since v0.1.0\$" "$GITHUB_STEP_SUMMARY"
	named=$(cat "$FAKE/tags/latest")
	[ "$named" = "$DIGEST" ]
}

@test "a wrong branch stops the release before GitHub is asked" {
	# Given
	enter_history
	git add -A
	git commit -q -m "a commit on main"

	# When
	target check-release

	# Then
	[ "$status" -ne 0 ]
	[[ "$output" == *"is not the merge of a release's branch."* ]]
	[ ! -s "$FAKE/calls" ]
}
