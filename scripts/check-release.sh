#!/bin/sh
# The first job of a release run, but for the branch: fails unless this commit
# may be released, before anything is built, and prints its version, the only
# line on standard output. The branch is check-release-branch.sh's to check,
# and make check-release runs both. In a GitHub step it also sets the outputs
# name, the image's name, and version. It changes nothing. gh needs GH_TOKEN,
# and GITHUB_REPOSITORY and GITHUB_SHA name the repository and the commit.
# Example:
#   GITHUB_REPOSITORY=akhdanfadh/amplop GITHUB_SHA=<commit> make check-release
set -eu

# An exported CDPATH could send cd to another folder with a scripts/.
CDPATH='' cd "$(dirname "$0")/.."

fail() {
	echo "check-release.sh: $*" >&2
	exit 1
}

repository=${GITHUB_REPOSITORY:?}
image=$(scripts/amplop-image.sh)
name=${image%:*}
version=${image##*:}

# SemVer 2.0.0, item 2, allows no zero in front of a number
# (https://semver.org/#semantic-versioning-specification-semver). It does
# allow a pre-release, e.g. v0.2.0-rc.1: that one is refused by amplop's own
# choice, since v0 and latest would move to it.
printf '%s\n' "$version" | grep -q -x -E 'v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)' ||
	fail "docker/compose.yaml names amplop $version, not a version vX.Y.Z."
# The run signs in to the registry this name starts with, so a typing mistake
# would send its token to another host.
[ "$name" = "ghcr.io/$repository" ] ||
	fail "docker/compose.yaml names the image $name, not ghcr.io/$repository."

# GitHub makes an environment that a workflow names and nobody made, with no
# rule, and the publishing would then wait for no one
# (https://docs.github.com/en/actions/how-tos/deploy/configure-and-manage-deployments/manage-environments).
rules=$(gh api "repos/$repository/environments/release" \
	--jq '"\([.protection_rules[] | select(.type == "required_reviewers") | .reviewers[]] | length) \(.can_admins_bypass)"') ||
	fail "GitHub did not give the rules of the environment release. CONTRIBUTING.md, \"Cutting a release\", says how to make it."
[ "${rules% *}" -gt 0 ] ||
	fail "the environment release has no required reviewer, so nobody would be asked before publishing. CONTRIBUTING.md, \"Cutting a release\", says how to set it."
# "By default, administrators can bypass the protection rules"
# (https://docs.github.com/en/actions/reference/workflows-and-actions/deployments-and-environments).
[ "${rules#* }" = false ] ||
	fail "an administrator can skip the rules of the environment release. CONTRIBUTING.md, \"Cutting a release\", says how to turn that off."

branches=$(gh api "repos/$repository/environments/release/deployment-branch-policies" --jq '[.branch_policies[].name] | join(" ")') || branches=any
[ "$branches" = main ] ||
	fail "the environment release takes runs of these branches: ${branches:-any}. CONTRIBUTING.md, \"Cutting a release\", says how to leave main alone."

scripts/check-unreleased.sh "$version"

[ -s "docker/release-notes/$version.md" ] ||
	fail "docker/release-notes/$version.md is missing or empty: it is what operators read before they upgrade."
grep -q -x '## Before you upgrade' "docker/release-notes/$version.md" ||
	fail "docker/release-notes/$version.md has no section \"## Before you upgrade\". Say there what an operator does by hand, or \"Nothing to do.\""

printf 'name=%s\nversion=%s\n' "$name" "$version" >> "${GITHUB_OUTPUT:-/dev/null}"
echo "$version"
