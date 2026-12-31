#!/bin/sh
# Publishes release VERSION from this commit: the image DIGEST, which NAME
# holds with no tag, and the files of FOLDER. Each step may run again, so a
# run that stopped is started again from its page. gh needs GH_TOKEN, and
# GITHUB_REPOSITORY and GITHUB_SHA name the repository and the commit.
# Example, as the release workflow runs it:
#   scripts/publish-release.sh ghcr.io/akhdanfadh/amplop sha256:<digest> v0.2.0 release
set -eu

if [ "$#" -ne 4 ] || [ -z "$1" ] || [ -z "$2" ] || [ -z "$3" ] || [ -z "$4" ]; then
	echo "usage: scripts/publish-release.sh <name> <digest> <version> <folder>" >&2
	exit 1
fi
name=$1
digest=$2
version=$3
folder=$4
repository=${GITHUB_REPOSITORY:?}
commit=${GITHUB_SHA:?}
scripts=$(dirname "$0")

fail() {
	echo "publish-release.sh: $*" >&2
	exit 1
}

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# state prints published, draft, or none for the release of VERSION.
state() {
	gh release list --repo "$repository" --limit 1000 --json tagName,isDraft \
		--jq "[.[] | select(.tagName == \"$version\") | if .isDraft then \"draft\" else \"published\" end] | first // \"none\""
}

# refused ends the run after GitHub refused the draft or its publishing. The
# one reason it names is GitHub's documented rule for a run's token. In a
# trial in a private repository, on 31 December 2026, GitHub refused no such
# commit, so gh's own words come first.
refused() {
	fail "GitHub refused the release, for the reason above, and nothing is published. If that reason is the token's rights: GitHub's docs say that a run's token may not release a commit that adds or changes a workflow file beside the default branch's (https://docs.github.com/en/rest/releases/releases#create-a-release). Then make the release's branch anew from dev (CONTRIBUTING.md, \"Cutting a release\")."
}

before=$(state)
if [ "$before" != published ]; then
	# 1. An image nobody may pull would make a release nobody can install, and
	# its files and tag can never change again. An empty configuration holds
	# no login, so this asks as an operator does.
	mkdir "$work/docker"
	docker --config "$work/docker" pull --quiet "$name@$digest" >&2 ||
		fail "docker could not pull $name@$digest without a login, for the reason above, and nothing is published. If the package is private, make it public first. CONTRIBUTING.md, \"A run that stopped\", says how to go on."

	# 2. The draft, which only the repository's own people see. One that a
	# stopped run left may hold other files.
	"$scripts/release-note.sh" "$version" "$folder" > "$work/note.md"
	[ "$before" = none ] || gh release delete "$version" --repo "$repository" --yes
	gh release create "$version" --repo "$repository" --draft --target "$commit" \
		--title "$version" --notes-file "$work/note.md" "$folder"/* || refused

	# 3. Asked again, since the approval may have taken days, in which a newer
	# release or a fix that this one lacks may have shipped. Not asked of a
	# published release: its run may give the names after main has moved. Then
	# published: this makes the tag and locks the files.
	"$scripts/check-unreleased.sh" "$version"
	if ! gh release edit "$version" --repo "$repository" --draft=false --latest; then
		# An answer that got lost is no refusal, so the state decides. Assigned
		# before it is compared: a state nobody could read stops the script,
		# and is not told as "nothing is published".
		now=$(state)
		[ "$now" = published ] || refused
	fi
fi

# 4. Before any name: a release that is wrong here can still be deleted, and
# no server follows it yet.
tagged=$(gh api "repos/$repository/git/ref/tags/$version" --jq .object.sha)
# A rejected run of the same number can be started again after the good one.
[ "$tagged" = "$commit" ] || [ "$before" != published ] ||
	fail "$version is published from $tagged, and this run built $commit. If another run published it, leave it as it is: nothing is left to do here. If this run did, its tag was made by hand meanwhile: delete the release and its tag. GitHub never gives a locked release's tag name again, so release the next version."
[ "$tagged" = "$commit" ] ||
	fail "the tag $version is on $tagged, not on $commit, which was built. Delete the release and its tag. GitHub never gives a locked release's tag name again, so release the next version."
immutable=$(gh release view "$version" --repo "$repository" --json isImmutable --jq .isImmutable)
[ "$immutable" = true ] ||
	fail "$version is published, but its tag and files can still change. Turn on immutable releases in the repository's settings, delete the release $version and its tag, then run this job again."

# 5. The exact name, for the image the locked file pins, so it is never moved.
# That is not always this run's: GitHub can run the job build again alone, and
# then this one, with another digest
# (https://docs.github.com/en/actions/how-tos/manage-workflow-runs/re-run-workflows-and-jobs).
# An operator's file pins the digest and works before this.
gh release download "$version" --repo "$repository" --pattern compose.yaml --dir "$work" >&2
locked=$("$scripts/amplop-image.sh" "$work/compose.yaml")
locked=${locked##*@}
[ "$locked" = "$digest" ] ||
	echo "publish-release.sh: this run built $digest, but the files of $version name $locked, so that image gets the names." >&2
"$scripts/name-image.sh" "$name" "$locked" "$version"

# 6. Last, since servers that follow these names upgrade by themselves:
# latest is the newest release, v0 the newest 0.x. A run of an older release
# that is run again must not take them back.
newest=$("$scripts/newest-release.sh")
if [ "$newest" = "$version" ]; then
	"$scripts/name-image.sh" "$name" "$locked" "${version%%.*}"
	"$scripts/name-image.sh" "$name" "$locked" latest
else
	echo "publish-release.sh: ${version%%.*} and latest were not moved: $newest is newer than $version." >&2
fi
