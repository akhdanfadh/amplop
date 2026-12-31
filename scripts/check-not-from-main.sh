#!/bin/sh
# Fails if a pull request brings main in. HEAD is its merge, as GitHub makes
# it, into dev or, in a stack, into the branch below, and only what it adds to
# that one is read. A release's branch takes main in with none of its
# files, so in dev the merge could delete what that release left out, e.g. a
# fix that shipped. No later check sees that, since dev still holds the fix's
# commit. Needs the whole history with origin/main. Example:
#   scripts/check-not-from-main.sh
set -eu

fail() {
	echo "check-not-from-main.sh: $*" >&2
	exit 1
}

branch=$(git rev-parse --verify --quiet HEAD^2) ||
	fail "HEAD is not the merge of a pull request."

# main's own commits, each the merge of a release's branch. The older ones,
# from before main was made, are on dev's own line too.
main=$(git rev-list --first-parent --exclude-first-parent-only origin/main ^HEAD^1)
# What the pull request brings, each commit with its parents: a branch that
# took main in is seen by the parent, also when dev already holds that one.
brought=$(git rev-list --parents "$branch" ^HEAD^1)
for commit in $main; do
	case $brought in
	*"$commit"*)
		fail "this branch holds main's commit $commit, and nothing goes from main into dev: the merge could delete work there. If this is a release's pull request, change its base to main, then close and reopen it, so that the checks run again. If not, make the branch anew from dev."
		;;
	esac
done
