#!/bin/sh
# Prints, as Markdown, what the owner approves: VERSION at DIGEST, the note
# operators read, and each pull request and every other commit on the
# release's own line, but for main taken in, so that one the note leaves out is
# seen. Runs on the release's merge into main, and needs the whole history with
# its tags, and what release-note.sh needs. Example:
#   scripts/release-summary.sh ghcr.io/akhdanfadh/amplop sha256:<digest> v0.2.0 release
set -eu

if [ "$#" -ne 4 ] || [ -z "$1" ] || [ -z "$2" ] || [ -z "$3" ] || [ -z "$4" ]; then
	echo "usage: scripts/release-summary.sh <name> <digest> <version> <folder>" >&2
	exit 1
fi

# Without the tags every pull request would read as new.
shallow=$(git rev-parse --is-shallow-repository)
if [ "$shallow" = true ]; then
	echo "release-summary.sh: this clone is shallow. Fetch the whole history and the tags: git fetch --unshallow --tags" >&2
	exit 1
fi

note=$("$(dirname "$0")/release-note.sh" "$3" "$4")
commit=$(git rev-parse HEAD)
# shellcheck disable=SC2016 # the backticks are Markdown's
printf '# %s\n\nCommit `%s`, image `%s@%s`. The note:\n\n%s\n\n' "$3" "$commit" "$1" "$2" "$note"

# The highest version tag is the last release's: the run's first job refuses a
# version tag that no published release has (check-unreleased.sh).
tags=$(git tag --list 'v[0-9]*' --sort=-version:refname)
last=$(printf '%s\n' "$tags" | sed -n 1p)
if [ -z "$last" ]; then
	echo "The first release: every pull request so far."
	exit 0
fi
# A release is the second parent of its merge into main. Its own line, first
# parents alone, holds the merges into dev and the ones copied from there, and
# never what main took in and nobody approved. Read before it is cut, so that a
# failure stops the script.
main=$(git rev-list --first-parent HEAD^1)
commits=$(git log --first-parent --exclude-first-parent-only --format='%x1e%h%x09%P%x09%s%x09%b' HEAD^2 "^$last^2")
printf '## Pull requests since %s\n\n' "$last"
# One record for main's commits, then one for each commit: its hash, its
# parents, its title, and its body. GitHub's merge commit names the number in
# its title, and the pull request's title in its body's first line. Every other
# commit is listed by its own title, but for a merge that took main in.
printf '%s\n' "$main" "$commits" | awk '
	BEGIN { RS = "\036"; FS = "\t" }
	NR == 1 { split($0, hashes, "\n"); for (at in hashes) main[hashes[at]]; next }
	{ parents = split($2, parent, " "); title = $4; sub(/\n.*/, "", title) }
	$3 ~ /^Merge pull request #[0-9]+ from / { split($3, word, " "); print "- " word[4] " " title; next }
	parents == 2 && parent[2] in main { next }
	{ print "- " $1 " " $3 }'
