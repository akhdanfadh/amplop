# What the tests of a release's scripts share: a checkout to run them in, and
# a gh and a docker that play GitHub and the registry. Loaded with
# `load fake-release`; setup then calls fake_release.

# fake_release makes the checkout $WORK, with this one's scripts and
# operator's files at version v0.2.0, and a note for that version, and puts a
# fake gh and docker first on PATH. Their state is in $FAKE:
# - releases.json: the releases, newest first, with the fields gh release
#   list and view name.
# - refs.json: the version tags, as GitHub's API lists refs
#   (https://docs.github.com/en/rest/git/refs).
# - main: the commit GitHub's branch main is at, this run's own at first.
# - environment.json and branch-policies.json: the environment release, with
#   the fields the scripts read of the API's answer
#   (https://docs.github.com/en/rest/deployments/environments).
# - files/<version>/: the files attached to a release: those gh release create
#   was given, or the compose.yaml that published makes.
# - tags/<tag>: the digest a tag of the image names.
# - tmp: the folders the scripts make with mktemp -d.
# - calls: each call of gh and docker, a line each, but docker compose's.
# - failing: a call of gh that starts with a line of it fails. A line that starts
#   with "published: " counts only once v0.2.0 is published.
# - lost: gh release edit publishes, then fails, when it exists.
# - not-immutable: a release stays open to changes when it exists.
# - aims-elsewhere: a draft's tag goes to another commit when it exists.
# - named/<tag>: the digest that tag then names, in place of its own.
# - private: a pull without a login fails when it exists.
# gh runs the scripts' --jq with jq, as it does with its own copy, and docker
# hands docker compose to the real one.
fake_release() {
	export FAKE="$BATS_TEST_TMPDIR/fake" WORK="$BATS_TEST_TMPDIR/checkout"
	mkdir -p "$FAKE/bin" "$FAKE/tags" "$FAKE/files" "$FAKE/named" "$FAKE/tmp" "$WORK/docker/release-notes"
	cp -R "$BATS_TEST_DIRNAME" "$WORK/scripts"
	cp -R "$BATS_TEST_DIRNAME/../docker/caddy" "$BATS_TEST_DIRNAME/../docker/example.env" "$WORK/docker/"
	compose_at v0.2.0 > "$WORK/docker/compose.yaml"
	printf '%s\n' "Words of v0.2.0." "" "## Before you upgrade" "" "Nothing to do." > "$WORK/docker/release-notes/v0.2.0.md"

	touch "$FAKE/calls" "$FAKE/failing"
	echo '[]' > "$FAKE/releases.json"
	echo '[]' > "$FAKE/refs.json"
	echo built > "$FAKE/main"
	echo '{"can_admins_bypass": false, "protection_rules": [{"type": "required_reviewers", "reviewers": [{"type": "User"}]}, {"type": "branch_policy"}]}' > "$FAKE/environment.json"
	echo '{"branch_policies": [{"name": "main", "type": "branch"}]}' > "$FAKE/branch-policies.json"

	# This release's image, the one a published release names, and another.
	DIGEST=$(digest 1)
	OLD_DIGEST=$(digest 9)
	OTHER_DIGEST=$(digest 2)
	export DIGEST OLD_DIGEST OTHER_DIGEST

	# Only bash finds the real docker before the fake is on PATH.
	REAL_DOCKER=$(command -v docker)
	export REAL_DOCKER
	export GITHUB_REPOSITORY=akhdanfadh/amplop GITHUB_SHA=built
	unset GITHUB_OUTPUT GITHUB_STEP_SUMMARY

	cat > "$FAKE/bin/gh" <<-'END'
		#!/bin/sh
		set -eu
		echo "gh $*" >> "$FAKE/calls"
		published() { jq -e 'any(.[]; .tagName == "v0.2.0" and (.isDraft | not))' "$FAKE/releases.json" > /dev/null; }
		while read -r call; do
			case $call in
			"published: "*) published || continue; call=${call#published: } ;;
			esac
			case "gh $*" in
			"$call"*) echo "HTTP 502: $call" >&2; exit 1 ;;
			esac
		done < "$FAKE/failing"

		command="$1 $2" version=${3:-}
		# gh lists 30 releases unless --limit says more (gh release list --help).
		filter=. target= notes= folder= drafts=true limit=30
		[ "$command" != "release create" ] || mkdir -p "$FAKE/files/$version"
		while [ $# -gt 0 ]; do
			case $1 in
			--jq) filter=$2 ;;
			--target)
				target=$2
				[ ! -e "$FAKE/aims-elsewhere" ] || target=elsewhere
				;;
			--notes-file)
				notes=$2
				shift
				;;
			--dir) folder=$2 ;;
			--exclude-drafts) drafts=false ;;
			--limit) limit=$2 ;;
			*)
				# What is left and is a file is one to attach.
				[ "$command" != "release create" ] || [ ! -f "$1" ] || cp "$1" "$FAKE/files/$version/"
				;;
			esac
			shift
		done
		# answer FILE prints it through the call's --jq.
		answer() { jq -r "$filter" "$1"; }
		# change FILE FILTER [ARGUMENT...] rewrites FILE with jq.
		change() {
			file=$1 change=$2
			shift 2
			jq "$@" "$change" "$file" > "$file.new" && mv "$file.new" "$file"
		}
		case $command in
		"release list")
			jq --argjson drafts "$drafts" --argjson limit "$limit" 'map(select($drafts or (.isDraft | not))) | .[:$limit]' "$FAKE/releases.json" | jq -r "$filter"
			;;
		"release view") jq --arg v "$version" '.[] | select(.tagName == $v)' "$FAKE/releases.json" | jq -r "$filter" ;;
		"release download") cp "$FAKE/files/$version/compose.yaml" "$folder/" ;;
		"release create")
			cp "$notes" "$FAKE/note.md"
			change "$FAKE/releases.json" '[{tagName: $v, isDraft: true, isImmutable: false, target: $target}] + .' --arg v "$version" --arg target "$target"
			;;
		"release delete")
			change "$FAKE/releases.json" 'map(select(.tagName != $v))' --arg v "$version"
			rm -rf "$FAKE/files/$version"
			;;
		"release edit")
			immutable=true
			[ ! -e "$FAKE/not-immutable" ] || immutable=false
			change "$FAKE/releases.json" 'map(if .tagName == $v then .isDraft = false | .isImmutable = $immutable else . end)' --arg v "$version" --argjson immutable "$immutable"
			sha=$(jq -r --arg v "$version" '.[] | select(.tagName == $v).target' "$FAKE/releases.json")
			change "$FAKE/refs.json" '. + [{ref: "refs/tags/\($v)", object: {sha: $sha}}]' --arg v "$version" --arg sha "$sha"
			[ ! -e "$FAKE/lost" ] || { echo timeout >&2; exit 1; }
			;;
		"api "*/environments/release) answer "$FAKE/environment.json" ;;
		"api "*/deployment-branch-policies) answer "$FAKE/branch-policies.json" ;;
		# It answers with every ref that starts so.
		"api "*/git/matching-refs/tags/*)
			jq --arg start "refs/tags/${command##*/}" 'map(select(.ref | startswith($start)))' "$FAKE/refs.json" | jq -r "$filter"
			;;
		"api "*/git/ref/heads/main) jq --raw-input '{object: {sha: .}}' "$FAKE/main" | jq -r "$filter" ;;
		"api "*/git/ref/tags/*)
			jq -e --arg ref "refs/tags/${command##*/}" '.[] | select(.ref == $ref)' "$FAKE/refs.json" | jq -r "$filter"
			;;
		*) echo "the fake gh does not know: $command" >&2; exit 1 ;;
		esac
	END
	cat > "$FAKE/bin/docker" <<-'END'
		#!/bin/sh
		set -eu
		[ "$1" != compose ] || exec "$REAL_DOCKER" "$@"
		echo "docker $*" >> "$FAKE/calls"
		case $* in
		*" pull "* | "pull "*)
			# A login is in the configuration folder, the user's own unless
			# --config names another.
			if [ "$1" = --config ] && [ ! -e "$2/config.json" ] && [ -e "$FAKE/private" ]; then
				echo unauthorized >&2
				exit 1
			fi
			;;
		"buildx imagetools create --tag "*) echo "${6##*@}" > "$FAKE/tags/${5##*:}" ;;
		"buildx imagetools inspect "*)
			for name; do :; done
			cat "$FAKE/named/${name##*:}" 2> /dev/null || cat "$FAKE/tags/${name##*:}"
			;;
		"login "*) cat > "$FAKE/password" ;;
		*) echo "the fake docker does not know: $*" >&2; exit 1 ;;
		esac
	END
	# macOS's own ignores TMPDIR, and the tests look for what is left.
	cat > "$FAKE/bin/mktemp" <<-'END'
		#!/bin/sh
		[ "$*" = -d ] || exec /usr/bin/mktemp "$@"
		exec /usr/bin/mktemp -d "$FAKE/tmp/work.XXXXXX"
	END
	chmod +x "$FAKE/bin/gh" "$FAKE/bin/docker" "$FAKE/bin/mktemp"
	PATH="$FAKE/bin:$PATH"
}

# compose_at VERSION prints this checkout's compose.yaml with amplop, and its
# guide's address, at VERSION.
compose_at() {
	sed "s|\(amplop:\)v[0-9.]*}|\1$1}|; s|/blob/v[0-9.]*/|/blob/$1/|" "$BATS_TEST_DIRNAME/../docker/compose.yaml"
}

# digest NUMBER prints a digest that differs for each NUMBER.
digest() {
	printf 'sha256:%064d' "$1"
}

# published VERSION... adds each to GitHub's releases, with its tag on the
# commit "built-<version>", and a compose.yaml that names it by
# $OLD_DIGEST.
published() {
	local version
	for version; do
		jq --arg v "$version" '[{tagName: $v, isDraft: false, isImmutable: true}] + .' "$FAKE/releases.json" > "$FAKE/new.json"
		mv "$FAKE/new.json" "$FAKE/releases.json"
		tagged "$version" "built-$version"
		mkdir -p "$FAKE/files/$version"
		compose_at "$version" > "$FAKE/new.yaml"
		sed "s|\(amplop:$version\)}|\1@$OLD_DIGEST}|" "$FAKE/new.yaml" > "$FAKE/files/$version/compose.yaml"
	done
}

# tagged TAG COMMIT adds the tag alone.
tagged() {
	jq --arg ref "refs/tags/$1" --arg sha "$2" '. + [{ref: $ref, object: {sha: $sha}}]' "$FAKE/refs.json" > "$FAKE/new.json"
	mv "$FAKE/new.json" "$FAKE/refs.json"
}
