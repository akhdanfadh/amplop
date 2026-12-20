#!/bin/sh
# Fails if api/generated/openapi.json, as the working tree has it, may
# break a client built against the last release, and prints each such
# change and what to do; never edits files. The last release is the
# highest version tag that does not contain HEAD, published or not (a
# failed release keeps its tag), so a release tag's own run compares with
# the release before it. With no such tag it passes.
# OASDIFF is the oasdiff command the Makefile pins, so run it with make.
# Runs from any folder. Example:
#   make lint-api
set -eu

# An exported CDPATH could send cd to another folder with a scripts/.
CDPATH='' cd "$(dirname "$0")/.."

if [ -z "${OASDIFF:-}" ]; then
	echo "OASDIFF is not set. Run this check with make lint-api, which sets it." >&2
	exit 1
fi

# Each git command runs on its own, so that outside a repository it stops
# the check instead of reading as "no release yet". A shallow clone has no
# tags, and the check would pass as if nothing had been released.
shallow=$(git rev-parse --is-shallow-repository)
if [ "$shallow" = true ]; then
	printf '%s\n' "This clone is shallow, so it lacks the release tags the API is compared with. Fetch the whole history and the tags:" \
		"  git fetch --unshallow --tags" >&2
	exit 1
fi

# Release tags are vX.Y.Z; version:refname sorts v0.10.0 above v0.2.0.
tags=$(git tag --list 'v[0-9]*' --sort=-version:refname --no-contains HEAD)
tag=$(printf '%s\n' "$tags" | sed -n 1p)
if [ -z "$tag" ]; then
	echo "No release tag yet, so there is no API to compare with. A clone made without tags gets them with: git fetch --tags"
	exit 0
fi
echo "Comparing api/generated/openapi.json with release $tag."

# Node reads the problem types below: the one web's packages install, else
# the node on PATH, as on GitHub, where pnpm/setup installs it for the
# machine.
node=web/node_modules/.bin/node
if [ ! -x "$node" ]; then
	node=node
fi
if ! command -v "$node" > /dev/null; then
	echo "Node is missing: the check reads the problem types with it. Install web's packages (cd web && pnpm install), or Node." >&2
	exit 1
fi

# --fail-on WARN fails on a change oasdiff calls breaking (ERR) or one
# that may break a client (WARN). api/oasdiff-levels.txt raises to ERR
# the changes oasdiff calls safe (INFO) that break a client on the wire,
# each with its reason; oasdiff refuses comments and blank lines in it, so
# it reads a copy without them.
# A removal after an x-sunset date, which oasdiff reports not at all, is
# held by a test of the contract (backend/internal/server,
# TestCompatibilityBlindSpots).
# api/accepted-changes.md names the flagged changes accepted, each with
# its reason.
# --allow-external-refs=false keeps oasdiff from reading a file or address
# a $ref in the contract names: ours has none.
# Known gaps: oasdiff does not check the limits on the items of a query
# parameter's array (e.g. maxLength), nor a rule the server holds only in
# its code, e.g. a new reason to refuse a request.
# OASDIFF may run in another folder (the Makefile's runs in backend), so
# the files are named by their absolute path, and the contract comes on
# standard input: a printed line then names no folder of this machine, and
# an entry copied from it fits on any other.
root=$(pwd)
levels=$(mktemp)
trap 'rm -f "$levels"' EXIT
grep -v -e '^#' -e '^$' api/oasdiff-levels.txt > "$levels"
status=0
# shellcheck disable=SC2086 # OASDIFF is a command and its arguments
changes=$($OASDIFF breaking "$tag:api/generated/openapi.json" - \
	--format singleline \
	--fail-on WARN \
	--severity-levels "$levels" \
	--err-ignore "$root/api/accepted-changes.md" \
	--warn-ignore "$root/api/accepted-changes.md" \
	--allow-external-refs=false \
	< api/generated/openapi.json) || status=$?
# oasdiff prints its own errors, e.g. a missing file, to standard error
# alone; go run reports every failure as status 1, so the empty output
# tells an error from a listed change.
if [ -z "$changes" ]; then
	exit "$status"
fi

# oasdiff does not compare ProblemType, the list of problem types the
# contract documents, and a client may compare a refusal's type with it
# to act on the reason, so a type the release listed that is gone, e.g.
# renamed, is a break too. Each gone type prints a line that an entry in
# api/accepted-changes.md accepts as it accepts oasdiff's.
released=$(git show "$tag:api/generated/openapi.json")
# shellcheck disable=SC2016 # ${type} is the Node program's, not the shell's
gone=$(printf '%s\n' "$released" | "$node" -e '
	const fs = require("fs");
	const types = (doc) => doc.components?.schemas?.ProblemType?.enum ?? [];
	const now = types(JSON.parse(fs.readFileSync("api/generated/openapi.json", "utf8")));
	const accepted = fs.readFileSync("api/accepted-changes.md", "utf8");
	for (const type of types(JSON.parse(fs.readFileSync(0, "utf8")))) {
		const line = `components removed the problem type \`${type}\` from ProblemType`;
		if (!now.includes(type) && !accepted.includes(line)) console.log(line);
	}')
# oasdiff's own lines, unless all they say is that it found nothing while
# a type is gone.
if [ "$status" -ne 0 ] || [ -z "$gone" ]; then
	printf '%s\n' "$changes"
fi
if [ -n "$gone" ]; then
	printf '%s\n' "$gone"
elif [ "$status" -eq 0 ]; then
	exit 0
fi

printf '%s\n' "" \
	"The changes above may break a client built against release $tag." \
	"Undo each one, or, if api/accepted-changes.md allows it, add the line" \
	"printed for it to that list, whole, with the reason." >&2
# A branch that forked before the release lacks what the release added,
# which reads as removed.
if ! git merge-base --is-ancestor "$tag" HEAD; then
	echo "HEAD does not contain release $tag, so some changes above may be its own. Rebase onto it first." >&2
fi
exit 1
