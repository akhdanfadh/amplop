# Loaded by every bats file of the scripts' tests with `load`.

# bats::on_failure prints the last run's exit status and output. bats
# calls it only for a failing test, before teardown.
# shellcheck disable=SC2154 # bats' run sets $status and $output.
bats::on_failure() {
	# A test that failed before its first run has nothing to print.
	[ -n "${status+set}" ] || return 0

	# bats keeps both in $status and $output but shows only the line that
	# failed, and a failure the machine or the network caused cannot be
	# run again to see them.
	printf 'Last run: exit status %s, output:\n%s\n' "$status" "$output"
}
