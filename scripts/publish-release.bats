#!/usr/bin/env bats
# Tests the order in which scripts/publish-release.sh publishes and names a
# release, and what a run that is refused, stopped, or started again leaves,
# with a fake gh and docker. make check-image names an image in a real
# registry. Needs Docker's CLI. make check-scripts runs it.

load on-failure
load fake-release

setup() {
	fake_release
	RELEASE="$BATS_TEST_TMPDIR/release"
	"$WORK/scripts/make-release-files.sh" "$WORK/docker/compose.yaml" "$DIGEST" "$RELEASE"
	# The release before, which the moving names name.
	published v0.1.0
	echo "$OLD_DIGEST" > "$FAKE/tags/v0"
	echo "$OLD_DIGEST" > "$FAKE/tags/latest"
	: > "$FAKE/calls"
}

# publish runs the script for v0.2.0.
publish() {
	run "$WORK/scripts/publish-release.sh" registry/amplop "$DIGEST" v0.2.0 "$RELEASE"
}

# writes prints what the calls so far wrote, a word each: the draft and the
# release on GitHub, and the image's names.
writes() {
	local calls
	calls=$(sed -n -e 's/^gh release create .*/create/p' -e 's/^gh release delete .*/delete/p' -e 's/^gh release edit .*/publish/p' \
		-e 's/^docker buildx imagetools create --tag [^:]*:\([^ ]*\) .*/\1/p' "$FAKE/calls")
	# One line, a word each.
	# shellcheck disable=SC2086
	echo $calls
}

# names passes if the image's exact name, v0, and latest are on the digests $1,
# $2, and $3, with none for a name nobody gave.
names() {
	local tag
	for tag in v0.2.0 v0 latest; do
		found=$(cat "$FAKE/tags/$tag" 2> /dev/null || echo none)
		[ "$found" = "$1" ] || { echo "$tag names $found, not $1"; return 1; }
		shift
	done
}

# released passes if v0.2.0 is published.
released() {
	jq -e 'any(.[]; .tagName == "v0.2.0" and (.isDraft | not))' "$FAKE/releases.json" > /dev/null
}

@test "the release is published first, then named, and v0 and latest move last" {
	# Given setup's release before

	# When
	publish

	# Then
	[ "$status" -eq 0 ]
	written=$(writes)
	[ "$written" = "create publish v0.2.0 v0 latest" ]
	names "$DIGEST" "$DIGEST" "$DIGEST"
	# And the draft had the commit, the files, and the note.
	grep -q "^gh release create v0.2.0 --repo akhdanfadh/amplop --draft --target built --title v0.2.0 .* $RELEASE/Caddyfile $RELEASE/compose.yaml $RELEASE/example.env\$" "$FAKE/calls"
	grep -q "^Words of v0.2.0.\$" "$FAKE/note.md"
	grep -q "^## Changed images\$" "$FAKE/note.md"
	# And the address of the latest release's files leads to it.
	grep -q "^gh release edit v0.2.0 .* --latest\$" "$FAKE/calls"
	# And no temporary folder is left, the note's own among them.
	left=$(ls -A "$FAKE/tmp")
	[ -z "$left" ]
}

@test "an image nobody can pull without a login is not published" {
	# Given
	touch "$FAKE/private"

	# When
	publish

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"unauthorized"*"docker could not pull registry/amplop@$DIGEST without a login, for the reason above, and nothing is published. If the package is private, make it public first. CONTRIBUTING.md, \"A run that stopped\","* ]]
	written=$(writes)
	[ -z "$written" ]
}

@test "a draft a stopped run left is made anew" {
	# Given
	jq '[{tagName: "v0.2.0", isDraft: true, target: "old"}] + .' "$FAKE/releases.json" > "$FAKE/new.json"
	mv "$FAKE/new.json" "$FAKE/releases.json"

	# When
	publish

	# Then
	[ "$status" -eq 0 ]
	written=$(writes)
	[ "$written" = "delete create publish v0.2.0 v0 latest" ]
}

@test "when GitHub refuses the draft or its publishing, nothing is named" {
	for call in "gh release create" "gh release edit"; do
		# Given
		echo '[]' > "$FAKE/releases.json"
		published v0.1.0
		echo "$call" > "$FAKE/failing"

		# When
		publish

		# Then
		[ "$status" -eq 1 ]
		[[ "$output" == *"HTTP 502: $call"*"GitHub refused the release, for the reason above, and nothing is published."* ]]
		names none "$OLD_DIGEST" "$OLD_DIGEST"
	done
}

@test "a publishing whose answer got lost goes on" {
	# Given
	touch "$FAKE/lost"

	# When
	publish

	# Then
	[ "$status" -eq 0 ]
	names "$DIGEST" "$DIGEST" "$DIGEST"
}

@test "a publishing nobody can read the result of is not told as refused" {
	# Given
	touch "$FAKE/lost"
	echo "published: gh release list" > "$FAKE/failing"

	# When
	publish

	# Then
	[ "$status" -ne 0 ]
	[[ "$output" != *"nothing is published"* ]]
	names none "$OLD_DIGEST" "$OLD_DIGEST"
}

@test "a tag that came during the wait for the approval stops it" {
	# Given
	tagged v0.2.0 pushed-by-hand

	# When
	publish

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"the tag v0.2.0 exists, on pushed-by-hand"* ]]
	if released; then return 1; fi
	names none "$OLD_DIGEST" "$OLD_DIGEST"
}

@test "a newer release that came during the wait for the approval stops it" {
	# Given
	published v0.3.0

	# When
	publish

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"v0.2.0 is below v0.3.0, which is published."* ]]
	if released; then return 1; fi
	names none "$OLD_DIGEST" "$OLD_DIGEST"
}

@test "a fix that shipped alone during the wait for the approval stops an older run" {
	# Given
	published v0.1.1
	echo built-v0.1.1 > "$FAKE/main"

	# When
	publish

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"main is at built-v0.1.1 by now, and this run is of built: "* ]]
	if released; then return 1; fi
	names none "$OLD_DIGEST" "$OLD_DIGEST"
}

# GitHub puts the tag where the draft aims, unless the tag exists.
@test "a release whose tag is on another commit is not named" {
	# Given
	touch "$FAKE/aims-elsewhere"

	# When
	publish

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"the tag v0.2.0 is on elsewhere, not on built, which was built."* ]]
	names none "$OLD_DIGEST" "$OLD_DIGEST"
}

@test "a release whose files can still change is not named" {
	# Given
	touch "$FAKE/not-immutable"

	# When
	publish

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"v0.2.0 is published, but its tag and files can still change."* ]]
	names none "$OLD_DIGEST" "$OLD_DIGEST"
}

@test "a run that stopped after it published gives the names when started again" {
	# Given
	echo "published: gh api" > "$FAKE/failing"
	publish
	[ "$status" -ne 0 ]
	released
	names none "$OLD_DIGEST" "$OLD_DIGEST"
	: > "$FAKE/failing"
	: > "$FAKE/calls"

	# When
	publish

	# Then
	[ "$status" -eq 0 ]
	written=$(writes)
	[ "$written" = "v0.2.0 v0 latest" ]
	names "$DIGEST" "$DIGEST" "$DIGEST"
}

@test "a published release's run gives its name also after a newer fix moved main" {
	# Given a run that stopped after it published
	echo "published: gh api" > "$FAKE/failing"
	publish
	[ "$status" -ne 0 ]
	released
	: > "$FAKE/failing"
	published v0.2.1
	echo built-v0.2.1 > "$FAKE/main"

	# When
	publish

	# Then
	[ "$status" -eq 0 ]
	names "$DIGEST" "$OLD_DIGEST" "$OLD_DIGEST"
}

@test "the names go to the image the published files name, also when the run built another" {
	# Given a run that stopped after it published, whose build ran again
	echo "published: gh api" > "$FAKE/failing"
	publish
	[ "$status" -ne 0 ]
	released
	: > "$FAKE/failing"

	# When
	run "$WORK/scripts/publish-release.sh" registry/amplop "$OTHER_DIGEST" v0.2.0 "$RELEASE"

	# Then
	[ "$status" -eq 0 ]
	[[ "$output" == *"this run built $OTHER_DIGEST, but the files of v0.2.0 name $DIGEST, so that image gets the names."* ]]
	names "$DIGEST" "$DIGEST" "$DIGEST"
}

@test "a name that cannot be given stops the ones after it" {
	for tag in v0.2.0 v0; do
		# Given
		echo "$OTHER_DIGEST" > "$FAKE/named/$tag"

		# When
		publish

		# Then
		[ "$status" -eq 1 ]
		written=$(writes)
		[[ "$written" == *" $tag" ]]
		rm "$FAKE/named/$tag"
		: > "$FAKE/calls"
	done
}

# docker/README.md, "Upgrading by itself": v0 never moves to a v1 release.
@test "a v1 release moves v1 and latest, and leaves v0" {
	# Given
	compose_at v1.0.0 > "$WORK/docker/compose.yaml"
	cp "$WORK/docker/release-notes/v0.2.0.md" "$WORK/docker/release-notes/v1.0.0.md"
	"$WORK/scripts/make-release-files.sh" "$WORK/docker/compose.yaml" "$DIGEST" "$RELEASE-v1"

	# When
	run "$WORK/scripts/publish-release.sh" registry/amplop "$DIGEST" v1.0.0 "$RELEASE-v1"

	# Then
	[ "$status" -eq 0 ]
	names none "$OLD_DIGEST" "$DIGEST"
	v1=$(cat "$FAKE/tags/v1")
	[ "$v1" = "$DIGEST" ]
}

@test "a rejected run started again after another run's release leaves that release alone" {
	# Given
	published v0.2.0
	echo "$OTHER_DIGEST" > "$FAKE/tags/v0.2.0"

	# When
	publish

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"v0.2.0 is published from built-v0.2.0, and this run built built. If another run published it, leave it as it is"* ]]
	names "$OTHER_DIGEST" "$OLD_DIGEST" "$OLD_DIGEST"
}

@test "an older release's run started again, 31 releases later, does not take v0 and latest back" {
	# Given more releases than gh lists by itself, v0.10.0 to v0.40.0
	publish
	[ "$status" -eq 0 ]
	jq '[range(40; 9; -1) | {tagName: "v0.\(.).0", isDraft: false, isImmutable: true}] + .' "$FAKE/releases.json" > "$FAKE/new.json"
	mv "$FAKE/new.json" "$FAKE/releases.json"
	echo "$OLD_DIGEST" > "$FAKE/tags/v0"
	echo "$OLD_DIGEST" > "$FAKE/tags/latest"

	# When
	publish

	# Then
	[ "$status" -eq 0 ]
	[[ "$output" == *"v0 and latest were not moved: v0.40.0 is newer than v0.2.0."* ]]
	names "$DIGEST" "$OLD_DIGEST" "$OLD_DIGEST"
}

@test "releases that cannot be read at the end leave v0 and latest, and the run red" {
	# Given
	echo "published: gh release list --repo akhdanfadh/amplop --exclude-drafts" > "$FAKE/failing"

	# When
	publish

	# Then
	[ "$status" -ne 0 ]
	names "$DIGEST" "$OLD_DIGEST" "$OLD_DIGEST"
}

@test "a missing argument is refused before anything is asked" {
	# When
	run "$WORK/scripts/publish-release.sh" registry/amplop "$DIGEST" v0.2.0

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == "usage: "* ]]
	[ ! -s "$FAKE/calls" ]
}
