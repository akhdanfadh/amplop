#!/usr/bin/env bats
# Tests make seed, which runs the seeding tool on the development stack,
# with a fake go: the tool itself does not run here. make check-scripts
# runs it.

load ../scripts/on-failure

setup() {
	ROOT=$(cd "$BATS_TEST_DIRNAME/.." && pwd -P)
	export HOME="$BATS_TEST_TMPDIR/home"

	# The developer's own values, and the flags of the make that runs these
	# tests, would reach what is under test.
	unset COMPOSE_PROJECT_NAME MAKEFLAGS MFLAGS MAKELEVEL
	for name in $(compgen -v AMPLOP_); do
		unset "$name"
	done
}

@test "make seed runs the tool on the development stack, with its commit and the archive" {
	mkdir -p "$HOME/.cache/amplop" "$BATS_TEST_TMPDIR/bin"
	archive="$HOME/.cache/amplop/enron_mail_20150507.tar.gz"
	touch "$archive"
	cat > "$BATS_TEST_TMPDIR/bin/go" <<-'EOF'
		#!/bin/sh
		echo "go $*"
		printenv AMPLOP_SEED_ARCHIVE
		printenv AMPLOP_CONTENT_FOLDER
	EOF
	chmod +x "$BATS_TEST_TMPDIR/bin/go"
	cp "$ROOT/.env.example" "$BATS_TEST_TMPDIR/trial.env"
	echo COMPOSE_PROJECT_NAME=trial >> "$BATS_TEST_TMPDIR/trial.env"

	# With no command named it is the laptop's size, never the target's, which
	# takes over an hour and tens of gigabytes.
	commit=$("$ROOT/measure/commit.sh")
	for seed in "" "SEED=change-mail"; do
		run env PATH="$BATS_TEST_TMPDIR/bin:$PATH" make -s -C "$ROOT" ENV_FILE="$BATS_TEST_TMPDIR/trial.env" ${seed:+"$seed"} seed

		[ "$status" -eq 0 ]
		[ -z "$seed" ] && does="fill --size laptop" || does=change-mail
		diff -u - /dev/fd/3 3<<<"$output" <<-EOF
			go -C backend run -ldflags -X main.commit=$commit ./cmd/amplop-seed $does
			$archive
			$ROOT/.content/trial
		EOF
	done
}
