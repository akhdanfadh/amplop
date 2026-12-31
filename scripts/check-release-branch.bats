#!/usr/bin/env bats
# Tests which release branches scripts/check-release-branch.sh lets into
# main, in a repository of each test's own. make check-scripts runs it.

load on-failure
load release-history

setup_file() {
	first_release
}

setup() {
	SCRIPT="$BATS_TEST_DIRNAME/check-release-branch.sh"
	new_history
}

# check_branch runs the script on HEAD, the merge into main.
check_branch() {
	run "$SCRIPT"
}

# accepted passes if the last check did.
accepted() {
	[ "$status" -eq 0 ]
	[ -z "$output" ]
}

# refused_with TEXT passes if the last check failed and said TEXT.
refused_with() {
	[ "$status" -eq 1 ]
	[[ "$output" == *"$1"* ]]
}

# rejected_release sends v0.2.0, with the file inbox, which is not published.
rejected_release() {
	add inbox
	version v0.2.0
	branch_from dev
	send
}

# lone_fix releases v0.1.1, the fix of a hole that shipped alone while dev has
# the rejected v0.2.0, whose branch is main^1^2 then. FIX and VERSION are its
# merges in dev.
lone_fix() {
	rejected_release
	add fix
	FIX=$MERGE
	version v0.1.1
	VERSION=$MERGE
	branch_from v0.1.0^2
	copy "$FIX" "$VERSION"
	send
}

# merge_into_dev merges a release's pull request into dev by mistake.
merge_into_dev() {
	git checkout -q dev
	git merge -q --no-ff -m "Merge pull request #90 from o/release" -m "Release" release
	git update-ref refs/remotes/origin/dev dev
}

@test "the first release passes, with no version tag yet" {
	# Given
	git tag -d v0.1.0

	# When
	check_branch

	# Then
	accepted
}

@test "a release from dev passes, and a tag that names no version does not count" {
	# Given
	git tag vendored dev^2
	add inbox
	version v0.2.0
	branch_from dev
	send

	# When
	check_branch

	# Then
	accepted
}

@test "a rejected release sent again from dev passes, twice in a row" {
	# Given
	rejected_release
	for fix in first second; do
		add "$fix"
		branch_from dev
		send

		# When
		check_branch

		# Then
		accepted
	done
}

@test "a rejected release sent again with the fix alone passes, without what came to dev since" {
	# Given
	rejected_release
	add later
	add fix
	branch_from main^2
	copy "$MERGE"
	send

	# When
	check_branch

	# Then
	accepted
	[ -e inbox ]
	[ -e fix ]
	[ ! -e later ]
}

@test "a fix that ships alone passes, over a rejected release it leaves out" {
	# Given
	lone_fix

	# When
	check_branch

	# Then
	accepted
	[ -e fix ]
	[ ! -e inbox ]
}

@test "a fix copied by its own commit passes" {
	# Given
	rejected_release
	add fix
	fix=$MERGE
	version v0.1.1
	branch_from v0.1.0^2
	git cherry-pick -x "$fix^2" > /dev/null
	copy "$MERGE"
	send

	# When
	check_branch

	# Then
	accepted
}

@test "a copy of a commit of dev that is itself a copy passes" {
	# Given
	git checkout -q -b elsewhere dev
	touch feature
	git add -A
	git commit -q -m "a feature"
	git checkout -q dev
	git cherry-pick -x elsewhere > /dev/null
	git update-ref refs/remotes/origin/dev dev
	branch_from v0.1.0^2
	git cherry-pick -x dev > /dev/null
	send

	# When
	check_branch

	# Then
	accepted
}

@test "a second fix that ships alone after a first passes" {
	# Given
	lone_fix
	git tag v0.1.1
	add second
	branch_from v0.1.1^2
	copy "$MERGE"
	send

	# When
	check_branch

	# Then
	accepted
}

@test "a release from dev passes after a fix that shipped alone" {
	# Given
	lone_fix
	git tag v0.1.1
	version v0.2.0
	branch_from dev
	send

	# When
	check_branch

	# Then
	accepted
}

@test "a commit that is no merge is refused" {
	# Given
	git checkout -q --detach HEAD^2^2

	# When
	check_branch

	# Then
	refused_with "is not the merge of a release's branch."
}

@test "a branch that took main in with its files is refused" {
	# Given
	rejected_release
	add fix
	branch_from v0.1.0^2
	copy "$MERGE"
	git merge -q -m "an ordinary merge" main
	merge_into_main

	# When
	check_branch

	# Then
	refused_with "brings in more than the branch's own files."
}

@test "a branch that took main in with its files is refused, also with -s ours after it" {
	# Given
	rejected_release
	add fix
	fix=$MERGE
	add more
	branch_from v0.1.0^2
	copy "$fix"
	git merge -q -m "an ordinary merge" main
	copy "$MERGE"
	send

	# When
	check_branch

	# Then
	refused_with "brings in more than the branch's own files."
}

@test "a branch started from main is refused" {
	# Given
	rejected_release
	add fix
	branch_from main
	copy "$MERGE"
	merge_into_main

	# When
	check_branch

	# Then
	refused_with "brings in more than the branch's own files."
}

@test "a branch that takes in another branch than main is refused, also with -s ours" {
	# Given
	git checkout -q -b elsewhere dev
	touch feature
	git add -A
	git commit -q -m "a feature"
	add inbox
	branch_from dev
	git merge -q -s ours -m "elsewhere, replaced by this branch" elsewhere
	send

	# When
	check_branch

	# Then
	refused_with "brings in more than the branch's own files."
}

@test "a feature's own branch is refused, also when dev took it in" {
	# Given
	add inbox
	add search
	branch_from topic
	send

	# When
	check_branch

	# Then
	refused_with "is no copy of a commit in dev"
}

@test "a commit dev does not have is refused" {
	# Given
	branch_from dev
	touch feature
	git add -A
	git commit -q -m "a feature"
	send

	# When
	check_branch

	# Then
	refused_with "is no copy of a commit in dev, made with git cherry-pick -x."
}

@test "a copy that names no commit of dev is refused" {
	# Given
	git checkout -q -b elsewhere dev
	touch feature
	git add -A
	git commit -q -m "a feature"
	branch_from dev
	git cherry-pick -x elsewhere > /dev/null
	send

	# When
	check_branch

	# Then
	refused_with "is no copy of a commit in dev"
}

@test "a merge that keeps files of a rejected release is refused" {
	# Given a smaller v0.2.0, whose branch did not take main in
	rejected_release
	version_merge=$MERGE
	branch_from v0.1.0^2
	copy "$version_merge"
	merge_into_main

	# When
	check_branch

	# Then
	refused_with "main would differ from the branch in: inbox. Run git fetch and git merge -s ours origin/main"
}

@test "a rejected release sent again without the fix that shipped since is refused" {
	# Given
	lone_fix
	git tag v0.1.1
	branch_from main^1^2
	send

	# When
	check_branch

	# Then
	refused_with "v0.1.1 has \"Merge pull request #"
}

@test "a rejected release sent again with the last release's version, but not its fix, is refused" {
	# Given
	lone_fix
	git tag v0.1.1
	branch_from main^1^2
	copy "$VERSION"
	send

	# When
	check_branch

	# Then
	refused_with "($FIX), and this release does not. Make the branch anew from dev."
}

@test "a branch that left dev before the last release did is refused" {
	# Given
	add inbox
	version v0.2.0
	branch_from dev
	send
	git tag v0.2.0
	add fix
	branch_from v0.1.0^2
	copy "$MERGE"
	send

	# When
	check_branch

	# Then
	refused_with "this branch left dev before v0.2.0 did. Make the branch anew from dev. If no published release has v0.2.0, delete that tag."
}

@test "a version tag on no release is refused, not passed over" {
	# Given
	version v0.2.0
	branch_from dev
	send
	git tag v9-try dev^2

	# When
	check_branch

	# Then
	refused_with "the tag v9-try is not on the merge of a release's branch. If no published release has v9-try, delete that tag."
}

@test "a rejected release without the fix that shipped since is refused, also when dev took its branch in by mistake" {
	# Given
	lone_fix
	git tag v0.1.1
	branch_from main^1^2
	take_in_main
	merge_into_dev
	merge_into_main

	# When
	check_branch

	# Then
	refused_with "and this release does not. Make the branch anew from dev. If no published release has v0.1.1, delete that tag."
}

@test "a branch made anew after a release's pull request was merged into dev by mistake passes" {
	# Given v0.3.0's branch, merged into dev, and with it v0.2.0's
	add inbox
	version v0.2.0
	branch_from dev
	send
	git tag v0.2.0
	version v0.3.0
	version_merge=$MERGE
	branch_from dev
	take_in_main
	merge_into_dev
	# And the branch made anew, at another time: in the same second it would be
	# the very same commit.
	export GIT_COMMITTER_DATE="2000000000 +0000"
	branch_from "$version_merge"
	send

	# When
	check_branch

	# Then
	accepted
}

@test "a version tag by hand above the last release does not hide the fix that one brought" {
	# Given the rejected v0.2.0, tagged by hand, and sent again without the fix
	# of v0.1.1
	lone_fix
	git tag v0.1.1
	git tag v0.3.0 main^1
	branch_from main^1^2
	send

	# When
	check_branch

	# Then
	refused_with "v0.1.1 has \"Merge pull request #"
}

# The release lacks v0.1.1's fix, so each answer it gives must be a refusal.
@test "a git command that fails never passes a wrong release" {
	# Given
	lone_fix
	git tag v0.1.1
	branch_from main^1^2
	copy "$VERSION"
	send
	# A git that counts its calls in $COUNT and fails number $FAILING.
	REAL_GIT=$(command -v git)
	export REAL_GIT
	mkdir "$BATS_TEST_TMPDIR/bin"
	cat > "$BATS_TEST_TMPDIR/bin/git" <<-'END'
		#!/bin/sh
		count=$(($(cat "$COUNT") + 1))
		echo "$count" > "$COUNT"
		[ "$count" -ne "$FAILING" ] || { echo "git failed" >&2; exit 128; }
		exec "$REAL_GIT" "$@"
	END
	chmod +x "$BATS_TEST_TMPDIR/bin/git"
	# failing NUMBER runs the script with that call failing, and keeps its
	# output and exit status.
	failing() {
		local code=0
		echo 0 > "$BATS_TEST_TMPDIR/count-$1"
		env PATH="$BATS_TEST_TMPDIR/bin:$PATH" COUNT="$BATS_TEST_TMPDIR/count-$1" FAILING="$1" \
			"$SCRIPT" > "$BATS_TEST_TMPDIR/output-$1" 2>&1 || code=$?
		echo "$code" > "$BATS_TEST_TMPDIR/code-$1"
	}
	failing 0
	calls=$(cat "$BATS_TEST_TMPDIR/count-0")
	[ "$calls" -gt 10 ]

	# When: eight at once, since a run changes nothing.
	for ((call = 1; call <= calls; call++)); do
		failing "$call" &
		[ $((call % 8)) -ne 0 ] || wait
	done
	wait

	# Then
	for ((call = 0; call <= calls; call++)); do
		code=$(cat "$BATS_TEST_TMPDIR/code-$call")
		[ "$code" -ne 0 ] || { echo "accepted with call $call failing"; return 1; }
		[ "$call" -eq 0 ] || grep -q "git failed" "$BATS_TEST_TMPDIR/output-$call"
	done
}
