#!/usr/bin/env bats
# Tests that check-fresh.sh fails for each stale path a command writes,
# e.g. both of make generate-web's, and that every run leaves the paths as
# they were. Each test runs a copy of the script in a temporary folder
# with a fake generator. make check-scripts runs it.

load on-failure

setup() {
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
	cd "$WORK"
}

# fingerprint prints a checksum of every file in the copy.
fingerprint() {
	find . -type f -exec cksum {} + | sort
}

# check runs the copied script with the given arguments, then fails the
# test if the run changed any file.
check() {
	local before
	before=$(fingerprint)
	run /bin/sh ./check-fresh.sh "$@"
	[ "$(fingerprint)" = "$before" ]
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

@test "a call without -- fails with its usage" {
	check client make generate
	[ "$status" -eq 2 ]
	[[ "$output" == *"Usage: scripts/check-fresh.sh path... -- command"* ]]
}
