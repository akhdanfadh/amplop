#!/usr/bin/env bats
# Tests that make test-web and make check-web pull the browser tests' image
# on Linux before the tests start, pull nothing where no container is used,
# and start the tests even when the pull fails, and that make check-web
# hands the tests the shard WEB_SHARD names. Each test runs a copy of the
# Makefile in a temporary folder, with a fake uname that names the system,
# and a fake docker and pnpm that record their calls. make check-scripts
# runs it.

load on-failure

setup() {
	# A pipeline fails when any command in it fails, not only its last.
	set -o pipefail

	WORK="$BATS_TEST_TMPDIR/repo"
	mkdir -p "$WORK/web"
	cp "$BATS_TEST_DIRNAME/../Makefile" "$WORK/"

	# make check-scripts hands its own flags and variables down, and a
	# developer may have chosen a browser: neither may reach the runs here.
	unset MAKEFLAGS MFLAGS MAKELEVEL TEST_BROWSER WEB_SHARD

	# docker and pnpm add each call to $CALLS as a line; docker exits with
	# $PULL_STATUS. uname prints $SYSTEM.
	export CALLS="$BATS_TEST_TMPDIR/calls" PULL_STATUS=0 SYSTEM=Linux
	mkdir "$BATS_TEST_TMPDIR/bin"
	cat > "$BATS_TEST_TMPDIR/bin/uname" <<-'EOF'
		#!/bin/sh
		echo "$SYSTEM"
	EOF
	cat > "$BATS_TEST_TMPDIR/bin/docker" <<-'EOF'
		#!/bin/sh
		echo "docker $*" >> "$CALLS"
		exit "$PULL_STATUS"
	EOF
	cat > "$BATS_TEST_TMPDIR/bin/pnpm" <<-'EOF'
		#!/bin/sh
		echo "pnpm $*" >> "$CALLS"
	EOF
	chmod +x "$BATS_TEST_TMPDIR"/bin/*
	PATH="$BATS_TEST_TMPDIR/bin:$PATH"
}

pull="docker compose -f scripts/compose.playwright.yaml pull --policy missing"
format="pnpm exec vp fmt --check"
tests="pnpm test"

# makes TARGET CALL... runs make TARGET in the copy, and fails the test
# unless make passes and the CALLs are what it ran, in that order. -o leaves
# out the generated code's check, which check-web runs first.
makes() {
	local target=$1
	shift
	rm -f "$CALLS"
	run make -C "$WORK" -o fresh-web "$target"
	[ "$status" -eq 0 ]
	printf '%s\n' "$@" | diff -u - "$CALLS"
}

# One test a target, since the first to fail would hide the other.

@test "on Linux make test-web pulls the image before its tests start" {
	makes test-web "$pull" "$tests"
}

@test "on Linux make check-web pulls the image before its tests start" {
	makes check-web "$format" "$pull" "$tests"
}

@test "with TEST_BROWSER=local make test-web pulls nothing" {
	export TEST_BROWSER=local
	makes test-web "$tests"
}

@test "with TEST_BROWSER=local make check-web pulls nothing" {
	export TEST_BROWSER=local
	makes check-web "$format" "$tests"
}

@test "on macOS make test-web pulls nothing" {
	SYSTEM=Darwin
	makes test-web "$tests"
}

@test "on macOS make check-web pulls nothing" {
	SYSTEM=Darwin
	makes check-web "$format" "$tests"
}

@test "a failed pull still starts make test-web's tests" {
	PULL_STATUS=1
	makes test-web "$pull" "$tests"
}

@test "a failed pull still starts make check-web's tests" {
	PULL_STATUS=1
	makes check-web "$format" "$pull" "$tests"
}

@test "make check-web with WEB_SHARD runs only that shard's tests" {
	export WEB_SHARD=2/3
	makes check-web "$format" "$pull" "$tests --shard=2/3"
}
