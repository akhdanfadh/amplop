#!/usr/bin/env bats
# Tests the message content folder that the Makefile's WITH_ENV gives the
# commands it starts: one for each Compose project, since two stacks on one
# folder delete each other's files. Each test adds its lines to a copy of
# .env.example, the file a developer starts from. make check-scripts runs
# it.

load on-failure

setup() {
	# The path Make's CURDIR gives, with no symbolic link in it.
	ROOT=$(cd "$BATS_TEST_DIRNAME/.." && pwd -P)
	ENV_COPY="$BATS_TEST_TMPDIR/trial.env"
	cp "$ROOT/.env.example" "$ENV_COPY"

	# The developer's own values, and the flags of the make that runs these
	# tests, would reach the make under test.
	unset AMPLOP_CONTENT_FOLDER COMPOSE_PROJECT_NAME MAKEFLAGS MFLAGS MAKELEVEL

	# printenv is a program of its own, as amplop is, so it sees only what
	# WITH_ENV exports.
	cat > "$BATS_TEST_TMPDIR/print.mk" <<-'EOF'
		include Makefile
		print-content-folder: ; $(WITH_ENV) printenv AMPLOP_CONTENT_FOLDER
	EOF
}

# content_folder runs a command with WITH_ENV that prints its folder.
content_folder() {
	cd "$ROOT" || return
	run make -s -f "$BATS_TEST_TMPDIR/print.mk" ENV_FILE="$ENV_COPY" print-content-folder
}

@test "no project gets the folder named default" {
	content_folder

	[ "$status" -eq 0 ]
	[ "$output" = "$ROOT/.content/default" ]
}

@test "a project named first gets a folder of its name" {
	echo COMPOSE_PROJECT_NAME=trial > "$ENV_COPY"
	cat "$ROOT/.env.example" >> "$ENV_COPY"

	content_folder

	[ "$status" -eq 0 ]
	[ "$output" = "$ROOT/.content/trial" ]
}

@test "a project named below every other line gets a folder of its name" {
	echo COMPOSE_PROJECT_NAME=trial >> "$ENV_COPY"

	content_folder

	[ "$status" -eq 0 ]
	[ "$output" = "$ROOT/.content/trial" ]
}

@test "a folder the file sets wins over the project's" {
	printf '%s\n' COMPOSE_PROJECT_NAME=trial AMPLOP_CONTENT_FOLDER=/srv/own >> "$ENV_COPY"

	content_folder

	[ "$status" -eq 0 ]
	[ "$output" = /srv/own ]
}
