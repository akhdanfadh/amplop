#!/bin/sh
# Fails unless a run may still release VERSION: it is above every published
# one, each version tag is a published release's, and main on GitHub is still
# at the run's commit. A release run asks before it builds and again right
# before it publishes, maybe days later. gh needs GH_TOKEN, and
# GITHUB_REPOSITORY and GITHUB_SHA name the repository and the commit. Example:
#   GITHUB_REPOSITORY=akhdanfadh/amplop GITHUB_SHA=<commit> scripts/check-unreleased.sh v0.2.0
set -eu

version=${1:?a version, e.g. v0.2.0}
repository=${GITHUB_REPOSITORY:?}
commit=${GITHUB_SHA:?}

fail() {
	echo "check-unreleased.sh: $*" >&2
	exit 1
}

newest=$("$(dirname "$0")/newest-release.sh")
if [ "$newest" = "$version" ]; then
	fail "$version is published already. For the next release, write its version in dev, then send it to main (CONTRIBUTING.md, \"Cutting a release\"). If $version's own run stopped after it published, run that run's failed job again."
fi
# A lower one would take v0 and latest back, and every server that follows
# them.
sorted=$(printf '%s\n' "$newest" "$version" | sort -V)
highest=$(printf '%s\n' "$sorted" | tail -n 1)
[ "$highest" = "$version" ] ||
	fail "$version is below $newest, which is published."

# Publishing makes the tag, so one with no release was made by hand. At this
# version it would stay where it is, maybe on another commit
# (https://docs.github.com/en/rest/releases/releases#create-a-release, target_commitish).
# At another it can pass for the last release in what reads the tags with git
# alone, e.g. release-summary.sh, whose list would then leave pull requests out.
# Not only the highest is asked about: git and sort do not order every name
# alike, e.g. v0.1.x and v0.1.1.
published=$(gh release list --repo "$repository" --exclude-drafts --limit 1000 --json tagName --jq '.[].tagName')
tags=$(gh api "repos/$repository/git/matching-refs/tags/v" --jq '.[] | "\(.ref | ltrimstr("refs/tags/")):\(.object.sha)" | select(test("^v[0-9]"))')
for tag in $tags; do
	printf '%s\n' "$published" | grep -q -x -F "${tag%%:*}" ||
		fail "the tag ${tag%%:*} exists, on ${tag#*:}, and no release has it. Delete the tag, then run this again."
done

# Every release goes through main, so whatever was sent since has moved it: a
# fix that shipped alone, or this version mended, which this commit may lack.
# GitHub is asked, since a checkout's own origin/main can be older.
main=$(gh api "repos/$repository/git/ref/heads/main" --jq .object.sha)
[ "$main" = "$commit" ] ||
	fail "main is at $main by now, and this run is of $commit: something was sent for release since, which this run may lack. Leave this run, and go on with the one of main's commit, or send $version again (CONTRIBUTING.md, \"Cutting a release\")."
