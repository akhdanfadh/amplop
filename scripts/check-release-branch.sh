#!/bin/sh
# Fails unless HEAD is the merge of a release's branch into main, and:
# 1. the branch holds only what dev has, or main taken in with none of its
#    files: main also holds each release that was rejected, which must not come
#    along without a word;
# 2. the merge holds what the branch holds;
# 3. the branch holds what each release does: it left dev no earlier, and has
#    each change that was copied onto that one. Every version tag is asked
#    about, not only the highest: git cannot tell a tag made by hand from a
#    release's, and one could then hide the last release.
# Reads the branch's own line of commits (first parents), and needs the whole
# history with its tags and origin/dev. Example:
#   scripts/check-release-branch.sh
set -eu

fail() {
	echo "check-release-branch.sh: $*" >&2
	exit 1
}
anew='Make the branch anew (CONTRIBUTING.md, "Cutting a release").'

# origin_of COMMIT prints the commit of dev that COMMIT, a copy, names, or an
# empty line if it names none.
origin_of() {
	message=$(git log -1 --format=%B "$1") || return
	printf '%s\n' "$message" | sed -n '/^(cherry picked from commit \([0-9a-f]*\))$/ { s//\1/; h; }; $ { x; p; }'
}

# own_commits BRANCH prints the commits on BRANCH's own line since it left
# dev's own line, newest first. It takes more options of git rev-list.
# --exclude-first-parent-only leaves out dev's own line alone, not all that dev
# holds: dev holds a feature's own commits, and also a release's branch that
# was merged into it by mistake.
own_commits() {
	git rev-list --first-parent --exclude-first-parent-only "$@" ^origin/dev
}

branch=$(git rev-parse --verify --quiet HEAD^2) ||
	fail "HEAD is not the merge of a release's branch."

# 1. The branch's own commits. First, since step 2's advice would hide what an
# ordinary merge of main brought.
main=$(git rev-list --first-parent HEAD^1)
commits=$(own_commits --parents "$branch")
while read -r commit first second; do
	[ -n "$commit" ] || continue
	if [ -n "$second" ]; then
		if ! printf '%s\n' "$main" | grep -q -x "$second" || ! git diff --quiet "$first" "$commit"; then
			fail "$commit brings in more than the branch's own files. $anew"
		fi
	else
		from=$(origin_of "$commit")
		if [ -z "$from" ] || ! git merge-base --is-ancestor "$from" origin/dev; then
			fail "$commit is no copy of a commit in dev, made with git cherry-pick -x. $anew"
		fi
	fi
done <<EOF
$commits
EOF

# 2. What GitHub's merge added to it.
differing=$(git diff --name-only "$branch" HEAD)
if [ -n "$differing" ]; then
	differing=$(printf '%s\n' "$differing" | paste -s -d ' ' -)
	fail "main would differ from the branch in: $differing. Run git fetch and git merge -s ours origin/main on the branch, and push it."
fi

# 3. What each release brought, each change by its commit in dev: a copied fix
# is another commit there.
tags=$(git tag --list 'v[0-9]*')
# start_of BRANCH prints the commit where BRANCH left dev's line.
start_of() {
	own=$(own_commits --parents "$1") || return
	if [ -z "$own" ]; then
		echo "$1"
	else
		printf '%s\n' "$own" | sed -n '$s/^[^ ]* \([^ ]*\).*/\1/p'
	fi
}
# origins BRANCH prints the commit of dev behind each copy on BRANCH.
origins() {
	own=$(own_commits --no-merges "$1") || return
	for commit in $own; do
		origin_of "$commit" || return
	done
}
start=$(start_of "$branch")
copied=$(origins "$branch")
for tag in $tags; do
	by_hand="If no published release has $tag, delete that tag."
	released=$(git rev-parse --verify --quiet "$tag^2") ||
		fail "the tag $tag is not on the merge of a release's branch. $by_hand"
	released_start=$(start_of "$released")
	git merge-base --is-ancestor "$released_start" "$start" ||
		fail "this branch left dev before $tag did. Make the branch anew from dev. $by_hand"
	released_copied=$(origins "$released")
	for from in $released_copied; do
		if printf '%s\n' "$copied" | grep -q -x "$from" || git merge-base --is-ancestor "$from" "$start"; then
			continue
		fi
		title=$(git log -1 --format=%s "$from")
		fail "$tag has \"$title\" ($from), and this release does not. Make the branch anew from dev. $by_hand"
	done
done
