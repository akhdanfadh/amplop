#!/bin/sh
# Fails if a command would change any of the given paths of generated
# code, i.e. its committed copy is out of date, and names each one that
# would. Leaves every path as it was either way. Example:
#   scripts/check-fresh.sh web/src/api/generated web/src/lib/generated/cn-tables.ts -- make generate-web
set -eu

# Check the call first, so one without -- prints the usage, not a copy
# error for its command's name.
count=0
for word in "$@"; do
	if [ "$word" = -- ]; then
		break
	fi
	count=$((count + 1))
done
if [ "$count" -eq 0 ] || [ "$count" -ge $(($# - 1)) ]; then
	echo "Usage: scripts/check-fresh.sh path... -- command" >&2
	exit 2
fi

saved=$(mktemp -d)

# restore puts back each path that has a copy, and deletes the copies.
restore() {
	for folder in "$saved"/*/; do
		if [ ! -f "$folder/path" ]; then
			continue
		fi

		path=$(cat "$folder/path")
		rm -rf "$path"
		cp -R "$folder/copy" "$path"
	done
	rm -rf "$saved"
}

# Put the paths back however this script ends, e.g. Ctrl+C.
trap restore EXIT
trap 'exit 130' INT TERM

# Save a copy of each path before --.
number=0
while [ "$1" != -- ]; do
	number=$((number + 1))
	# A folder each, so a/tables.ts and b/tables.ts keep their own copy.
	mkdir "$saved/$number"
	cp -R "$1" "$saved/$number/copy"
	# Written after the copy, so restore never deletes a path it cannot
	# put back.
	printf '%s\n' "$1" > "$saved/$number/path"
	shift
done
shift

# Generators print progress; show it only if the command fails.
if ! "$@" > "$saved/log" 2>&1; then
	cat "$saved/log" >&2
	exit 1
fi

stale=0
for folder in "$saved"/*/; do
	path=$(cat "$folder/path")
	# -N shows a file the command added or deleted as a whole-file change.
	if ! diff -ruN "$folder/copy" "$path"; then
		echo "$path is out of date. Update it with: $*" >&2
		stale=1
	fi
done
if [ "$stale" -ne 0 ]; then
	exit 1
fi
