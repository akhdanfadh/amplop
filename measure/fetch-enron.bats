#!/usr/bin/env bats
# Tests that measure/fetch-enron.sh downloads the archive once, goes on with
# a stopped download, and never names half of one as the archive. Each test
# has a home folder of its own and a fake curl, which logs its calls and
# adds to the output file what a download would. make check-scripts runs it.

load ../scripts/on-failure

setup() {
	# A pipeline fails when any command in it fails, not only its last.
	set -o pipefail

	FAKE="$BATS_TEST_TMPDIR/fake"
	mkdir -p "$FAKE/bin" "$BATS_TEST_TMPDIR/home"
	touch "$FAKE/calls"
	ARCHIVE="$BATS_TEST_TMPDIR/home/.cache/amplop/enron_mail_20150507.tar.gz"

	# curl adds "one " to the file after --output and fails, as a connection
	# that breaks does, while the file breaks exists, and else adds "two".
	cat > "$FAKE/bin/curl" <<-'EOF'
		#!/bin/sh
		echo "curl $*" >> "$FAKE/calls"
		while [ "$1" != --output ]; do shift; done
		if [ -f "$FAKE/breaks" ]; then
			printf 'one ' >> "$2"
			exit 56
		fi
		printf 'two' >> "$2"
	EOF
	chmod +x "$FAKE/bin/curl"
	export FAKE
}

# archive_holds passes if the archive holds $1.
archive_holds() {
	printf '%s' "$1" | diff - "$ARCHIVE"
}

# fetch runs the script with the fake curl and the test's home folder.
fetch() {
	run env PATH="$FAKE/bin:$PATH" HOME="$BATS_TEST_TMPDIR/home" "$BATS_TEST_DIRNAME/fetch-enron.sh"
}

@test "the archive is downloaded, and its path printed" {
	fetch

	[ "$status" -eq 0 ]
	[ "$output" = "$ARCHIVE" ]
	archive_holds two
	grep -q -F "https://www.cs.cmu.edu/~enron/enron_mail_20150507.tar.gz" "$FAKE/calls"
	grep -q -e "--fail" "$FAKE/calls"
	# The server may name another address (curl(1), --location).
	grep -q -e "--location" "$FAKE/calls"
}

@test "an archive that is there is not downloaded again" {
	mkdir -p "${ARCHIVE%/*}"
	printf there > "$ARCHIVE"

	fetch

	[ "$status" -eq 0 ]
	[ "$output" = "$ARCHIVE" ]
	archive_holds there
	[ ! -s "$FAKE/calls" ]
}

@test "a stopped download names no archive, and the next run goes on with it" {
	touch "$FAKE/breaks"

	fetch

	[ "$status" -eq 56 ]
	[ -z "$output" ]
	[ ! -e "$ARCHIVE" ]

	rm "$FAKE/breaks"
	fetch

	[ "$status" -eq 0 ]
	[ "$output" = "$ARCHIVE" ]
	archive_holds "one two"
	# Go on from the size of what is there (curl(1), --continue-at -).
	calls=$(grep -c -e '--continue-at -' "$FAKE/calls")
	[ "$calls" -eq 2 ]
}
