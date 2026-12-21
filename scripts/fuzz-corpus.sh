#!/bin/sh
# Downloads the newest fuzz corpus a weekly run of this repository kept on
# the default branch, its fuzz-corpus artifact, into Go's cache, where
# make fuzz-backend reads it, so each week's fuzz builds on the last.
# Fails only when it cannot enter the repository's root: with no such
# corpus, or a failed download, it says so and the fuzz starts from its
# seeds. Go skips a kept input whose types no longer match the fuzz
# function, so a changed function starts afresh.
# In a GitHub Actions step it also sets the step's output corpus to the
# folder, which .github/workflows/weekly.yml uploads. Needs gh with a
# token that may read the repository's Actions. Runs from any folder.
# Example:
#   scripts/fuzz-corpus.sh
set -u

# An exported CDPATH could send cd to another folder with a scripts/.
CDPATH='' cd "$(dirname "$0")/.." || exit 1

# seeds prints why there is no corpus to download, and ends the script.
seeds() {
	echo "$1 Fuzzing from the seeds."
	exit 0
}

# Go's corpus of FuzzSanitize: Go keeps the inputs it generates in
# $GOCACHE/fuzz (https://go.dev/doc/security/fuzz), under the package's
# import path and the fuzz test's name.
# The script runs without set -e, so a failure of go, which prints its
# own error, stops it here.
cache=$(go -C backend env GOCACHE) || exit 1
package=$(go -C backend list ./internal/mail/messagecontent) || exit 1
corpus="$cache/fuzz/$package/FuzzSanitize"
if [ -n "${GITHUB_OUTPUT:-}" ]; then
	echo "corpus=$corpus" >> "$GITHUB_OUTPUT"
fi

branch=$(gh repo view --json defaultBranchRef --jq .defaultBranchRef.name) ||
	seeds "gh cannot read the repository, so no corpus is downloaded."
# The run of the newest unexpired artifact, chosen by artifact, not by the
# run's result: a week with another job red still kept its corpus. Only
# this repository's own runs on the default branch: a fork's pull request
# from a branch named like it runs here with that head branch. Every
# page, since others' artifacts of that name could fill the first. Newest
# by created_at, since GitHub's list does not follow it.
kept=$(gh api "repos/{owner}/{repo}/actions/artifacts?name=fuzz-corpus&per_page=100" --jq "
	.artifacts[] | select((.expired | not)
		and .workflow_run.head_branch == \"$branch\"
		and .workflow_run.head_repository_id == .workflow_run.repository_id)
	| \"\\(.created_at) \\(.workflow_run.id)\"" --paginate) ||
	seeds "gh cannot list the repository's artifacts, so no corpus is downloaded."
sorted=$(printf '%s\n' "$kept" | sort)
# The last word: the newest run's ID.
run=${sorted##* }
if [ -z "$run" ]; then
	seeds "No weekly run on $branch has kept a fuzz corpus, so there is none to download."
fi
mkdir -p "$corpus"
gh run download "$run" --name fuzz-corpus --dir "$corpus" ||
	seeds "Run $run's fuzz-corpus artifact could not be downloaded."
echo "Downloaded run $run's fuzz corpus into $corpus."
