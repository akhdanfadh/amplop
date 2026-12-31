#!/usr/bin/env bats
# Tests what scripts/release-summary.sh shows the owner before the approval,
# the pull requests a release brings above all, in a repository of each test's
# own and with a fake gh. Needs Docker's CLI. make check-scripts runs it.

load on-failure
load fake-release
load release-history

setup_file() {
	first_release
}

setup() {
	fake_release
	RELEASE="$BATS_TEST_TMPDIR/release"
	"$WORK/scripts/make-release-files.sh" "$WORK/docker/compose.yaml" "$DIGEST" "$RELEASE"
	new_history
}

# summary runs the script on HEAD, the merge into main.
summary() {
	run "$WORK/scripts/release-summary.sh" registry/amplop "$DIGEST" v0.2.0 "$RELEASE"
}

# listed passes if the summary ends with the heading for the release $1 and
# the lines $2.
listed() {
	[ "$status" -eq 0 ]
	[ "${output#*## Pull requests since "$1"}" = "

$2" ]
}

@test "the owner sees the version, the commit, the image, and the whole note" {
	# Given
	add inbox
	branch_from dev
	send
	commit=$(git rev-parse HEAD)

	# When
	summary

	# Then
	[ "$status" -eq 0 ]
	[[ "$output" == "# v0.2.0

Commit \`$commit\`, image \`registry/amplop@$DIGEST\`. The note:

Words of v0.2.0."*"## Images"* ]]
}

@test "the first release brings every pull request, and lists none" {
	# Given
	git tag -d v0.1.0

	# When
	summary

	# Then
	[ "$status" -eq 0 ]
	[[ "$output" == *"The first release: every pull request so far." ]]
}

@test "a release from dev lists each pull request since the last release" {
	# Given
	add inbox
	add search
	branch_from dev
	send

	# When
	summary

	# Then
	listed v0.1.0 "- #4 search
- #3 inbox"
}

@test "a rejected release sent again lists what it first brought, and not itself" {
	# Given
	add inbox
	branch_from dev
	send
	add later
	add fix
	branch_from main^2
	copy "$MERGE"
	send

	# When
	summary

	# Then
	listed v0.1.0 "- #6 fix
- #3 inbox"
}

@test "a fix that ships alone lists itself, not the rejected release main took in" {
	# Given
	add inbox
	branch_from dev
	send
	add fix
	branch_from v0.1.0^2
	copy "$MERGE"
	send

	# When
	summary

	# Then
	listed v0.1.0 "- #5 fix"
}

@test "a release from dev after a fix that shipped alone lists what was rejected before it" {
	# Given
	add inbox
	branch_from dev
	send
	add fix
	branch_from v0.1.0^2
	copy "$MERGE"
	send
	git tag v0.1.1
	add search
	branch_from dev
	send

	# When
	summary

	# Then
	listed v0.1.1 "- #7 search
- #5 fix
- #3 inbox"
}

@test "the last release is v0.10.0, not v0.9.0" {
	# Given
	git tag v0.9.0 v0.1.0
	add inbox
	branch_from dev
	send
	git tag v0.10.0
	add search
	branch_from dev
	send

	# When
	summary

	# Then
	listed v0.10.0 "- #5 search"
}

@test "a merge with another title and a commit pushed alone are listed by their titles" {
	# Given
	git checkout -q -B topic dev
	touch renamed
	git add -A
	git commit -q -m "renamed"
	git checkout -q dev
	git merge -q --no-ff -m "An edited title (#90)" topic
	renamed=$(git rev-parse --short HEAD)
	touch alone
	git add -A
	git commit -q -m "pushed alone" -m "Merge pull request #91 from o/topic came before it"
	alone=$(git rev-parse --short HEAD)
	branch_from dev
	send

	# When
	summary

	# Then
	listed v0.1.0 "- $alone pushed alone
- $renamed An edited title (#90)"
}

@test "a git command that fails is not told as a release with less in it" {
	# Given a git that fails the command $FAILING
	add inbox
	branch_from dev
	send
	REAL_GIT=$(command -v git)
	export REAL_GIT
	cat > "$FAKE/bin/git" <<-'END'
		#!/bin/sh
		[ "$1" != "$FAILING" ] || { echo "git failed" >&2; exit 128; }
		exec "$REAL_GIT" "$@"
	END
	chmod +x "$FAKE/bin/git"
	for command in tag rev-list log; do
		export FAILING=$command

		# When
		summary

		# Then
		[ "$status" -ne 0 ] || { echo "passed with git $command failing"; return 1; }
		[[ "$output" == *"git failed"* ]]
	done
}

@test "a commit copied by itself is listed by its title" {
	# Given
	add inbox
	add fix
	branch_from v0.1.0^2
	git cherry-pick -x "$MERGE^2" > /dev/null
	send

	# When
	summary

	# Then
	copied=$(git rev-parse --short HEAD^2^1)
	listed v0.1.0 "- $copied fix"
}

@test "a shallow clone is refused, since every pull request would read as new" {
	# Given
	git clone -q --depth 1 --branch main "file://$PWD" "$BATS_TEST_TMPDIR/shallow"
	cd "$BATS_TEST_TMPDIR/shallow"

	# When
	summary

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"this clone is shallow."*"git fetch --unshallow --tags"* ]]
}

@test "a missing argument is refused" {
	# When
	run "$WORK/scripts/release-summary.sh" registry/amplop "$DIGEST" v0.2.0

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == "usage: "* ]]
}
