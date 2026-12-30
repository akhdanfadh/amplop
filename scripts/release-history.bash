# A small repository with the branches dev and main, for the tests of the
# scripts that read them. Loaded with `load release-history`; the functions
# do what CONTRIBUTING.md, "Cutting a release", has a person do.
# In it, compose holds amplop's version, and notes/ a note for each release.

# new_history enters a copy of the repository first_release made.
new_history() {
	git_settings
	cp -R "$BATS_FILE_TMPDIR/history" "$BATS_TEST_TMPDIR/history"
	cd "$BATS_TEST_TMPDIR/history" || return
	NUMBER=2
}

# git_settings keeps the developer's git out of the repository.
git_settings() {
	# The developer's git settings stay out, e.g. commit signing, and commits
	# need a name, which GitHub's runner lacks.
	export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
	export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.com
	export GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.com
}

# first_release makes the repository and releases v0.1.0 in it. Called once, in
# setup_file, since git takes a moment for each step.
first_release() {
	git_settings
	git init -q -b dev "$BATS_FILE_TMPDIR/history"
	cd "$BATS_FILE_TMPDIR/history" || return
	NUMBER=0
	mkdir notes
	printf 'top\nimage: v0.0.0\nend\n' > compose
	git add -A
	git commit -q -m "the start"
	git branch main

	version v0.1.0
	branch_from dev
	take_in_main
	merge_into_main
	git tag v0.1.0
}

# pull_request TITLE COMMAND... merges a pull request into dev that runs
# COMMAND, and sets MERGE to its merge, as GitHub writes it.
pull_request() {
	local title=$1
	shift
	git checkout -q -B topic dev
	"$@"
	git add -A
	git commit -q -m "$title"
	git checkout -q dev
	NUMBER=$((NUMBER + 1))
	git merge -q --no-ff -m "Merge pull request #$NUMBER from o/topic" -m "$title" topic
	# shellcheck disable=SC2034 # the tests read it
	MERGE=$(git rev-parse HEAD)
	git update-ref refs/remotes/origin/dev dev
}

# add NAME is a pull request that adds the file NAME.
add() {
	pull_request "$1" touch "$1"
}

# version VERSION is the pull request that writes a release's version.
version() {
	pull_request "version $1" write_version "$1"
}

write_version() {
	sed "s/^image: .*/image: $1/" compose > compose.new
	mv compose.new compose
	echo "words of $1" > "notes/$1"
}

# branch_from COMMIT starts a release's branch there.
branch_from() {
	git checkout -q -B release "$1"
}

# copy MERGE... copies pull requests of dev onto the branch. Where dev names a
# rejected version, dev's line is taken.
copy() {
	git cherry-pick -x -m 1 -X theirs "$@" > /dev/null
}

# take_in_main ends a release's branch.
take_in_main() {
	git merge -q -s ours -m "main, replaced by this branch" main
}

# merge_into_main merges the branch's pull request, which leaves HEAD on main.
merge_into_main() {
	git checkout -q main
	NUMBER=$((NUMBER + 1))
	git merge -q --no-ff -m "Merge pull request #$NUMBER from o/release" -m "Release" release
}

# send ends a branch and merges it.
send() {
	take_in_main
	merge_into_main
}
