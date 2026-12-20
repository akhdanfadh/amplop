#!/usr/bin/env bats
# Tests that check-shell.sh hands ShellCheck every shell file and nothing
# else, and fails when ShellCheck does or when it finds no file. Each test
# runs a copy of the script in a temporary git repository, with a fake
# docker that records its arguments. make check-scripts runs it.

load on-failure

setup() {
	# A pipeline fails when any command in it fails, not only its last.
	set -o pipefail

	WORK="$BATS_TEST_TMPDIR/repo"
	mkdir -p "$WORK/scripts"
	cp "$BATS_TEST_DIRNAME/check-shell.sh" "$WORK/scripts/"

	# The script asks git for the files, so the copy is a repository. git's
	# variables that name a repository go first: set by a hook or `git
	# rebase -x`, they would point git at amplop's own. The developer's git
	# settings stay out, e.g. a global ignore file.
	variables=$(git rev-parse --local-env-vars)
	# shellcheck disable=SC2086 # One variable name a word.
	unset $variables
	export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
	export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.com
	export GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.com
	git -C "$WORK" init -q

	# docker writes each argument on a line of its own to $ARGS, and exits
	# with $STATUS.
	export ARGS="$BATS_TEST_TMPDIR/args" STATUS=0
	mkdir "$BATS_TEST_TMPDIR/bin"
	cat > "$BATS_TEST_TMPDIR/bin/docker" <<-'EOF'
		#!/bin/sh
		printf '%s\n' "$@" > "$ARGS"
		exit "$STATUS"
	EOF
	chmod +x "$BATS_TEST_TMPDIR/bin/docker"
	PATH="$BATS_TEST_TMPDIR/bin:$PATH"
	export SHELLCHECK_IMAGE=shellcheck-image
}

# file PATH FIRST_LINE writes a file in the copy whose first line is
# FIRST_LINE.
file() {
	mkdir -p "$(dirname "$WORK/$1")"
	printf '%s\necho\n' "$2" > "$WORK/$1"
}

# commit commits every file in the copy.
commit() {
	git -C "$WORK" add -A
	git -C "$WORK" commit -q -m files
}

@test "every shell file goes to ShellCheck, committed or new, and nothing else" {
	file a.sh '#!/bin/sh'
	file lib/load.bash '# loaded by the tests, so no #! line'
	file a.bats '#!/usr/bin/env bats'
	file bin/tool '#!/bin/sh'
	file bin/suite '#!/usr/bin/env bats'
	file 'with space.sh' '#!/bin/sh'
	file 'a*.sh' '#!/bin/sh'
	file 'café.sh' '#!/bin/sh'
	file gone.sh '#!/bin/sh'
	file run.js '#!/usr/bin/env node'
	file README.md '# Read me'
	echo ignored.sh > "$WORK/.gitignore"
	commit
	# New, not yet added: still checked.
	file bin/new '#!/usr/bin/env bash'
	# Ignored by git: not checked.
	file ignored.sh '#!/bin/sh'
	# Deleted but not staged: git still lists it, the script skips it.
	rm "$WORK/gone.sh"

	run "$WORK/scripts/check-shell.sh"
	[ "$status" -eq 0 ]

	# First how ShellCheck runs, then the files, in any order.
	root=$(cd "$WORK" && pwd)
	cat > "$BATS_TEST_TMPDIR/expected" <<-EOF
		run
		--rm
		--network=none
		--mount
		type=bind,source=$root,target=/mnt,readonly
		--workdir
		/mnt
		shellcheck-image
		--norc
		--severity=style
		--enable=check-extra-masked-returns,avoid-nullary-conditions,deprecate-which
		--
	EOF
	head -n 12 "$ARGS" | diff -u "$BATS_TEST_TMPDIR/expected" -
	cat > "$BATS_TEST_TMPDIR/expected" <<-'EOF'
		a*.sh
		a.bats
		a.sh
		bin/new
		bin/suite
		bin/tool
		café.sh
		lib/load.bash
		scripts/check-shell.sh
		with space.sh
	EOF
	# Sorted byte by byte, the same in every locale.
	tail -n +13 "$ARGS" | LC_ALL=C sort | diff -u "$BATS_TEST_TMPDIR/expected" -
}

@test "a finding fails the script" {
	file a.sh '#!/bin/sh'
	commit
	STATUS=1

	run "$WORK/scripts/check-shell.sh"
	[ "$status" -eq 1 ]
}

@test "no shell file fails the script, as a broken search would" {
	# Ignored by git, the script itself is not listed either.
	echo scripts/ > "$WORK/.gitignore"
	file README.md '# Read me'
	commit

	run "$WORK/scripts/check-shell.sh"
	[ "$status" -eq 1 ]
	[ "$output" = "check-shell.sh found no shell files, so it checked nothing." ]
	[ ! -e "$ARGS" ]
}

@test "a file name git quotes fails the script, not skipped" {
	file 'a"b.sh' '#!/bin/sh'
	commit

	run "$WORK/scripts/check-shell.sh"
	[ "$status" -eq 1 ]
	[ "$output" = 'check-shell.sh cannot read the file name "a\"b.sh"; rename it.' ]
	[ ! -e "$ARGS" ]
}

@test "a CDPATH from the terminal does not send the script to another folder" {
	file a.sh '#!/bin/sh'
	commit
	# cd searches CDPATH for scripts/.. first, and this folder has one.
	mkdir -p "$BATS_TEST_TMPDIR/other/scripts"

	cd "$WORK"
	run env CDPATH="$BATS_TEST_TMPDIR/other" scripts/check-shell.sh
	[ "$status" -eq 0 ]
	cat > "$BATS_TEST_TMPDIR/expected" <<-'EOF'
		a.sh
		scripts/check-shell.sh
	EOF
	tail -n +13 "$ARGS" | LC_ALL=C sort | diff -u "$BATS_TEST_TMPDIR/expected" -
}
