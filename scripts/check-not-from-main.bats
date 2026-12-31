#!/usr/bin/env bats
# Tests which pull requests scripts/check-not-from-main.sh lets into dev, or
# into the branch below in a stack, in a repository of each test's own. make check-scripts runs it.

load on-failure
load release-history

setup_file() {
	first_release
}

setup() {
	SCRIPT="$BATS_TEST_DIRNAME/check-not-from-main.sh"
	new_history
}

# into_dev BRANCH leaves HEAD on the merge GitHub makes for a pull request of
# BRANCH into dev, and dev as it was.
into_dev() {
	git update-ref refs/remotes/origin/main main
	git checkout -q -B pull dev
	git merge -q --no-ff -m "Merge $1 into dev" "$1"
}

# feature NAME [COMMIT] makes the branch feature with the file NAME, from
# COMMIT, or from dev without one.
feature() {
	git checkout -q -B feature "${2:-dev}"
	touch "$1"
	git add -A
	git commit -q -m "$1"
}

# lone_fix rejects v0.2.0, with the file inbox, and releases v0.1.1, a fix
# that ships alone.
lone_fix() {
	add inbox
	branch_from dev
	send
	add fix
	branch_from v0.1.0^2
	copy "$MERGE"
	send
	git tag v0.1.1
}

# check_pull runs the script on HEAD.
check_pull() {
	run "$SCRIPT"
}

# refused passes if the last check failed, and said what to do for a release
# and for any other branch.
refused() {
	[ "$status" -eq 1 ]
	[[ "$output" == *"nothing goes from main into dev"*"change its base to main, then close and reopen it"*"make the branch anew from dev."* ]]
}

@test "a feature's pull request passes" {
	# Given
	feature search
	into_dev feature

	# When
	check_pull

	# Then
	[ "$status" -eq 0 ]
	[ -z "$output" ]
}

@test "a feature's pull request passes after a rejected release and a fix that shipped alone" {
	# Given a feature that began before both
	feature search
	lone_fix
	into_dev feature

	# When
	check_pull

	# Then
	[ "$status" -eq 0 ]
}

@test "a feature's pull request passes after dev took main in by mistake" {
	# Given
	add inbox
	branch_from dev
	send
	git checkout -q dev
	git merge -q --no-ff -m "main, by mistake" main
	feature search
	into_dev feature

	# When
	check_pull

	# Then
	[ "$status" -eq 0 ]
}

@test "a release's branch is refused, since the merge would delete a fix that shipped" {
	# Given v0.2.0 with the fix, then a branch from before the fix
	add old
	old=$MERGE
	add fix
	branch_from dev
	send
	git tag v0.2.0
	branch_from "$old"
	take_in_main
	into_dev release

	# When
	check_pull

	# Then
	refused
	# And git made the merge with no conflict, without the fix.
	[ -e old ]
	[ ! -e fix ]
}

@test "main itself is refused, since the merge would delete what was rejected" {
	# Given
	lone_fix
	into_dev main

	# When
	check_pull

	# Then
	refused
	# And git made the merge with no conflict, without the rejected work.
	[ -e fix ]
	[ ! -e inbox ]
}

@test "a branch cut from main is refused, also after main moved on" {
	# Given
	feature search main
	lone_fix
	into_dev feature

	# When
	check_pull

	# Then
	refused
}

@test "a feature that took in a branch cut from main is refused" {
	# Given
	lone_fix
	git checkout -q -b cut main
	git commit -q --allow-empty -m "cut from main"
	feature search
	git merge -q --no-ff -m "cut" cut
	into_dev feature

	# When
	check_pull

	# Then
	refused
}

@test "a release's branch is refused also when dev holds the main it took in" {
	# Given dev, which took main in by mistake before
	add inbox
	branch_from dev
	send
	git checkout -q dev
	git merge -q --no-ff -m "main, by mistake" main
	add fix
	branch_from v0.1.0^2
	copy "$MERGE"
	take_in_main
	into_dev release

	# When
	check_pull

	# Then
	refused
	# And git made the merge with no conflict, without the rejected work.
	[ ! -e inbox ]
}

@test "a stack's upper part answers only for what it adds to the part below" {
	# Given a lower part that took main in, and one above it
	lone_fix
	git checkout -q -b lower dev
	git merge -q --no-ff -m "main" main
	feature search lower
	git update-ref refs/remotes/origin/main main
	git checkout -q -B pull lower
	git merge -q --no-ff -m "Merge feature into lower" feature

	# When
	check_pull

	# Then
	[ "$status" -eq 0 ]
}

# main was made from a commit of dev, and has none of its own until its first
# merge. Until then a release's branch takes nothing in, and can delete nothing.
@test "the first release's branch passes, since main has no commit of its own yet" {
	# Given
	start=$(git rev-list --max-parents=0 dev)
	git checkout -q dev
	git branch -f main "$start"
	git tag -d v0.1.0
	add fix
	branch_from "$start"
	copy "$MERGE"
	take_in_main
	into_dev release

	# When
	check_pull

	# Then
	[ "$status" -eq 0 ]
}

@test "a commit that is no merge is refused" {
	# Given
	feature search

	# When
	check_pull

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"HEAD is not the merge of a pull request."* ]]
}

@test "a git command that fails never passes main" {
	# Given main itself, and a git that counts its calls and fails number
	# $FAILING
	lone_fix
	into_dev main
	REAL_GIT=$(command -v git)
	export REAL_GIT COUNT="$BATS_TEST_TMPDIR/count"
	mkdir "$BATS_TEST_TMPDIR/bin"
	cat > "$BATS_TEST_TMPDIR/bin/git" <<-'END'
		#!/bin/sh
		count=$(($(cat "$COUNT") + 1))
		echo "$count" > "$COUNT"
		[ "$count" -ne "$FAILING" ] || { echo "git failed" >&2; exit 128; }
		exec "$REAL_GIT" "$@"
	END
	chmod +x "$BATS_TEST_TMPDIR/bin/git"
	for failing in 0 1 2 3; do
		echo 0 > "$COUNT"

		# When
		run env PATH="$BATS_TEST_TMPDIR/bin:$PATH" FAILING="$failing" "$SCRIPT"

		# Then
		[ "$status" -ne 0 ]
		if [ "$failing" -eq 0 ]; then
			# And the script makes no other call than the three.
			count=$(cat "$COUNT")
			[ "$count" -eq 3 ]
		else
			[[ "$output" == *"git failed"* ]]
		fi
	done
}
