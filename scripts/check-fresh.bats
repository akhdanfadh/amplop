#!/usr/bin/env bats
# Tests that check-fresh.sh fails for each stale path a command writes,
# e.g. both of make generate-web's, and for each file it writes outside
# them, and that every run leaves the paths as they were. Each test runs a
# copy of the script in a temporary git repository with a fake generator.
# make check-scripts runs it.

load on-failure

setup() {
	# A pipeline fails when any command in it fails, not only its last.
	set -o pipefail

	WORK="$BATS_TEST_TMPDIR/repo"
	mkdir -p "$WORK/client" "$WORK/lib" "$WORK/theme"
	cp "$BATS_TEST_DIRNAME/check-fresh.sh" "$WORK/"

	# generate is the fake generator. It writes a file in a folder, and two
	# files named tables.ts, for paths that share a name. Running it once
	# makes every path fresh.
	cat > "$WORK/generate" <<-'EOF'
		#!/bin/sh
		echo fresh > client/api.ts
		echo fresh > lib/tables.ts
		echo fresh > theme/tables.ts
	EOF
	chmod +x "$WORK/generate"
	(cd "$WORK" && ./generate)

	# The script asks git what the command wrote, so the copy is a
	# repository with every file committed. git's variables that name a
	# repository go first: set by a hook or `git rebase -x`, they would
	# point git at amplop's own. The developer's git settings stay out,
	# e.g. commit signing, and commits need a name, which GitHub's runner
	# lacks.
	variables=$(git rev-parse --local-env-vars)
	# shellcheck disable=SC2086 # One variable name a word.
	unset $variables
	export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
	export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.com
	export GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.com
	git -C "$WORK" init -q
	commit "fresh"

	# The script's mktemp makes its folder of copies in temp, so check can
	# see that a run leaves none behind.
	mkdir "$BATS_TEST_TMPDIR/bin" "$BATS_TEST_TMPDIR/temp"
	mktemp=$(command -v mktemp)
	cat > "$BATS_TEST_TMPDIR/bin/mktemp" <<-EOF
		#!/bin/sh
		exec $mktemp -d "$BATS_TEST_TMPDIR/temp/saved.XXXXXX"
	EOF
	chmod +x "$BATS_TEST_TMPDIR/bin/mktemp"
	PATH="$BATS_TEST_TMPDIR/bin:$PATH"
	cd "$WORK"
}

# commit MESSAGE commits every file in the copy.
commit() {
	git -C "$WORK" add -A
	git -C "$WORK" commit -q -m "$1"
}

# fingerprint prints a checksum of every file in the copy, outside git's
# own folder.
fingerprint() {
	find . -path ./.git -prune -o -type f -exec cksum {} + | sort
}

# check runs the copied script with the given arguments, then fails the
# test if the run changed any file or left its folder of copies.
check() {
	local before after left
	before=$(fingerprint)
	run /bin/sh ./check-fresh.sh "$@"
	after=$(fingerprint)
	[ "$after" = "$before" ]
	left=$(find "$BATS_TEST_TMPDIR/temp" -mindepth 1)
	[ -z "$left" ]
}

# failed_with passes if the last check failed and printed $1.
failed_with() {
	[ "$status" -eq 1 ]
	[[ "$output" == *"$1"* ]]
}

@test "fresh paths pass" {
	check client lib/tables.ts -- ./generate
	[ "$status" -eq 0 ]
}

@test "a stale folder fails" {
	echo stale > client/api.ts
	check client lib/tables.ts -- ./generate
	failed_with "client is out of date. Update it with: ./generate"
}

@test "a stale second path fails, and only it is named" {
	echo stale > lib/tables.ts
	check client lib/tables.ts -- ./generate
	failed_with "lib/tables.ts is out of date. Update it with: ./generate"
	[[ "$output" != *"client is out of date"* ]]
}

@test "two stale files of the same name are each named and put back" {
	echo stale > lib/tables.ts
	echo old > theme/tables.ts
	check lib/tables.ts theme/tables.ts -- ./generate
	failed_with "lib/tables.ts is out of date"
	failed_with "theme/tables.ts is out of date"
}

@test "a stale committed path is named once, as out of date" {
	echo stale > client/api.ts
	commit "stale"
	check client lib/tables.ts -- ./generate
	failed_with "client is out of date"
	[[ "$output" != *"changed while"* ]]
}

@test "a committed file the command changes outside its paths fails and is named" {
	echo stale > theme/tables.ts
	commit "stale"
	run /bin/sh ./check-fresh.sh client lib/tables.ts -- ./generate
	failed_with "These files changed while ./generate ran"
	failed_with "Until then, a second run passes."
	failed_with " M theme/tables.ts"
}

@test "a file the command adds beside an uncommitted one of a like name fails and is named" {
	echo 'echo fresh > extra/api.ts.map' >> generate
	commit "generate extra/api.ts.map"
	mkdir extra
	echo draft > extra/api.ts
	run /bin/sh ./check-fresh.sh client lib/tables.ts theme/tables.ts -- ./generate
	failed_with "?? extra/api.ts.map"
}

@test "a file changed before the run is not held against the command" {
	# A name with brackets is matched as text, not as a pattern.
	echo draft > 'notes[1].txt'
	echo '# draft' >> generate
	check client lib/tables.ts theme/tables.ts -- ./generate
	[ "$status" -eq 0 ]
}

@test "a generator that fails prints its log and leaves the paths as they were" {
	echo stale > lib/tables.ts
	cat > broken <<-'EOF'
		#!/bin/sh
		./generate
		echo "theme not found"
		exit 3
	EOF
	chmod +x broken
	check client lib/tables.ts -- ./broken
	failed_with "theme not found"
}

@test "a path that does not exist fails as a wrong call, with what to do" {
	check client missing.ts -- ./generate
	[ "$status" -eq 2 ]
	[[ "$output" == *"missing.ts does not exist. Create it with: ./generate, and commit it, or correct the path."* ]]
}

@test "a call without -- fails with its usage" {
	check client make generate
	[ "$status" -eq 2 ]
	[[ "$output" == *"Usage: scripts/check-fresh.sh path... -- command"* ]]
}
