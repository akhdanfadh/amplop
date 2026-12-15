#!/bin/sh
# Fails if a command would change any of the given paths of generated
# code, i.e. its committed copy is out of date, and names each one that
# would. Leaves every path as it was either way. Also fails on each file
# outside the paths that changes, appears, or goes while the command runs,
# and names it, but leaves it as it is: it may hold an edit made meanwhile.
# Example:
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

# A path that does not exist cannot be compared: it was never generated
# and committed, or the call names it wrong. Like the usage, a call that
# cannot be checked exits 2, as diff does, so 1 keeps meaning stale.
for word in "$@"; do
	if [ "$word" = -- ]; then
		break
	fi
	if [ ! -e "$word" ]; then
		command=$(shift $((count + 1)) && echo "$*")
		echo "$word does not exist. Create it with: $command, and commit it, or correct the path." >&2
		exit 2
	fi
done

saved=$(mktemp -d)

# restore puts back each path that has a copy.
restore() {
	for folder in "$saved"/*/; do
		if [ ! -f "$folder/path" ]; then
			continue
		fi

		path=$(cat "$folder/path")
		rm -rf "$path"
		cp -R "$folder/copy" "$path"
	done
}

# changes lists each file git sees changed or new, one a line, e.g.
# " M web/src/routeTree.gen.ts". --untracked-files=all names each new file,
# not only its folder, so one added beside an uncommitted file shows.
changes() {
	git status --porcelain --untracked-files=all
}

# Put the paths back however this script ends, e.g. Ctrl+C.
trap 'restore; rm -rf "$saved"' EXIT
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

# What git sees before the command, e.g. a laptop's uncommitted edits, so
# that only a change made during the run counts. A file already listed here
# is not checked, since its line stays whatever the command writes; a fresh
# checkout, as on GitHub, has none.
changes > "$saved/before"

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

# The paths go back first, so git then sees only what changed outside
# them, e.g. a new generated file its Makefile line misses.
restore
changes > "$saved/after"
if grep -Fxv -f "$saved/before" "$saved/after" > "$saved/unlisted"; then
	echo "These files changed while $* ran, outside the paths before --, so nothing compared them:" >&2
	cat "$saved/unlisted" >&2
	echo "Add each the command wrote to the paths and put it back (git restore, or delete it if new). Until then, a second run passes." >&2
	stale=1
fi

if [ "$stale" -ne 0 ]; then
	exit 1
fi
