#!/usr/bin/env bats
# Tests that go-save-name.sh gives another name for each change that must
# keep a run from old test results, and the same name for any other. Each
# test runs a copy of the script in a temporary git repository that holds
# the files the script lists. make check-scripts runs it.

load on-failure

setup() {
	# Not the repository of a hook that runs these tests, nor the developer's
	# own settings.
	for name in $(compgen -v GIT_); do
		unset "$name"
	done
	export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1

	WORK="$BATS_TEST_TMPDIR/repo"
	mkdir -p "$WORK/scripts" "$WORK/deploy" "$WORK/google-emulator" "$WORK/measure"
	cp "$BATS_TEST_DIRNAME/go-save-name.sh" "$WORK/scripts/"
	for file in deploy/compose.yaml deploy/README.md google-emulator/control.mjs measure/index.sql measure/jobs.sql README.md; do
		echo "$file as it was" > "$WORK/$file"
	done
	git -C "$WORK" init -q
	git -C "$WORK" add -A

	export RUNNER_OS=Linux RUNNER_ARCH=X64 GO_VERSION=1.27.5
	# Not the outputs of a GitHub step that runs these tests.
	export GITHUB_OUTPUT="$BATS_TEST_TMPDIR/output"
	touch "$GITHUB_OUTPUT"

	names
	SAME_GO=$same_go
	SAME_FILES=$same_files
}

# names runs the copied script on what git's index holds, and sets
# same_go and same_files to the names it prints.
names() {
	git -C "$WORK" add -A
	run "$WORK/scripts/go-save-name.sh"
	[ "$status" -eq 0 ]
	same_go=$(sed -n 's/^same-go=//p' <<< "$output")
	same_files=$(sed -n 's/^same-files=//p' <<< "$output")
}

# no_names passes if the script fails, and prints and sets no name.
no_names() {
	: > "$GITHUB_OUTPUT"
	run "$WORK/scripts/go-save-name.sh"
	[ "$status" -ne 0 ]
	[[ "$output" != *same-* ]]
	[ ! -s "$GITHUB_OUTPUT" ]
}

@test "the names hold the runner, Go's version, and a hash, and are the step's outputs" {
	[ "$SAME_GO" = go-race-Linux-X64-1.27.5- ]
	[[ "$SAME_FILES" =~ ^go-race-Linux-X64-1\.27\.5-[0-9a-f]{64}-$ ]]
	outputs=$(cat "$GITHUB_OUTPUT")
	[ "$outputs" = "same-go=$SAME_GO
same-files=$SAME_FILES" ]
}

@test "outside a GitHub step the names are only printed, from any folder" {
	unset GITHUB_OUTPUT
	cd "$BATS_TEST_TMPDIR"

	names

	[ "$same_files" = "$SAME_FILES" ]
}

@test "a change to any file the Go tests read outside the module gives another name" {
	for file in deploy/compose.yaml deploy/README.md google-emulator/control.mjs measure/index.sql measure/jobs.sql; do
		before=$same_files
		echo "$file changed" > "$WORK/$file"

		names

		[ "$same_go" = "$SAME_GO" ]
		[ "$same_files" != "$before" ]
	done
}

@test "a renamed file gives another name, though the contents and their order stay" {
	mv "$WORK/measure/index.sql" "$WORK/measure/index2.sql"

	names

	[ "$same_files" != "$SAME_FILES" ]
}

@test "a new file in google-emulator gives another name" {
	echo new > "$WORK/google-emulator/new.mjs"

	names

	[ "$same_files" != "$SAME_FILES" ]
}

@test "a change to any other file keeps the name" {
	echo changed > "$WORK/README.md"
	echo new > "$WORK/measure/README.md"

	names

	[ "$same_files" = "$SAME_FILES" ]
}

@test "another version of Go changes both names" {
	GO_VERSION=1.28.0

	names

	[ "$same_go" = go-race-Linux-X64-1.28.0- ]
	[ "$same_files" = "$same_go${SAME_FILES#"$SAME_GO"}" ]
}

@test "a listed path without a file fails, and gives no name" {
	for path in deploy/compose.yaml deploy/README.md google-emulator 'measure/*.sql'; do
		git -C "$WORK" rm -r -q --cached "$path"

		no_names

		[[ "$output" == *"$path"* ]]
		git -C "$WORK" add -A
	done
}

@test "a hash that cannot be made fails, and gives no name" {
	mkdir "$BATS_TEST_TMPDIR/bin"
	printf '#!/bin/sh\nexit 3\n' > "$BATS_TEST_TMPDIR/bin/sha256sum"
	chmod +x "$BATS_TEST_TMPDIR/bin/sha256sum"
	PATH="$BATS_TEST_TMPDIR/bin:$PATH"

	no_names
}

@test "without Go's version it fails, and gives no name" {
	unset GO_VERSION

	no_names
}

@test "a CDPATH from the terminal does not send the script to another folder" {
	# cd searches CDPATH for scripts/.. first, and this folder has one.
	mkdir -p "$BATS_TEST_TMPDIR/other/scripts"
	cd "$WORK"

	run env CDPATH="$BATS_TEST_TMPDIR/other" scripts/go-save-name.sh

	[ "$status" -eq 0 ]
	[ "$output" = "same-go=$SAME_GO
same-files=$SAME_FILES" ]
}
