#!/usr/bin/env bats
# Tests that measure/commit.sh names the code a build or a record is of: the
# whole commit, never a tag, with "-dirty" once a file differs from it. Each
# test has a repository of its own. Needs git. make check-scripts runs it.

load ../scripts/on-failure

setup() {
	# A pipeline fails when any command in it fails, not only its last.
	set -o pipefail

	# Not the repository of a hook that runs these tests, nor the developer's
	# own settings, e.g. to sign each commit.
	for name in $(compgen -v GIT_); do
		unset "$name"
	done
	export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1

	CHECKOUT="$BATS_TEST_TMPDIR/checkout"
	mkdir -p "$CHECKOUT/measure"
	cp "$BATS_TEST_DIRNAME/commit.sh" "$CHECKOUT/measure/"
	echo one > "$CHECKOUT/code"
	in_checkout init -q
	in_checkout add -A
	in_checkout commit -q -m "One"
	COMMIT=$(in_checkout rev-parse HEAD)
}

# in_checkout runs git in the test's repository.
in_checkout() {
	git -C "$CHECKOUT" -c user.name=test -c user.email=test@example.com "$@"
}

@test "an unchanged checkout is its whole commit, from any folder" {
	cd "$BATS_TEST_TMPDIR"

	run "$CHECKOUT/measure/commit.sh"

	[ "$status" -eq 0 ]
	[ "$output" = "$COMMIT" ]
}

@test "a changed checkout says so" {
	echo two > "$CHECKOUT/code"

	run "$CHECKOUT/measure/commit.sh"

	[ "$status" -eq 0 ]
	[ "$output" = "$COMMIT-dirty" ]
}

@test "a tag does not stand for the commit" {
	in_checkout tag -a -m "Release" v1.0.0

	run "$CHECKOUT/measure/commit.sh"

	[ "$status" -eq 0 ]
	[ "$output" = "$COMMIT" ]
}
