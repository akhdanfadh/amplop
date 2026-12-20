#!/usr/bin/env bats
# Tests that check-api.sh picks the right release and fails on each kind
# of change it must catch: every test copies the files the script reads
# into a temporary git repository, commits them, tags and changes the
# contract there, and runs the copied script, which reads the copy since
# it starts from its own folder's parent. The contract is the real one, so
# a test that names a schema or an operation the contract no longer has
# fails on its edit. make check-scripts runs it and sets OASDIFF.

load on-failure

setup() {
	# A pipeline fails when any command in it fails, not only its last.
	set -o pipefail

	ROOT="$BATS_TEST_DIRNAME/.."
	WORK="$BATS_TEST_TMPDIR/repo"
	# The edits run in Node, found as check-versions.bats finds it.
	NODE="$ROOT/web/node_modules/.bin/node"
	if [ ! -x "$NODE" ]; then
		NODE=$(command -v node)
	fi
	# The developer's git settings stay out, e.g. commit signing or a
	# version sort order, and commits need a name, which GitHub's runner
	# lacks.
	export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
	export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.com
	export GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.com
	# backend/go.mod picks the Go that builds oasdiff, as in the checkout.
	for file in scripts/check-api.sh api/generated/openapi.json \
		api/oasdiff-levels.txt api/accepted-changes.md backend/go.mod; do
		mkdir -p "$WORK/$(dirname "$file")"
		cp "$ROOT/$file" "$WORK/$file"
	done
	git -C "$WORK" init -q
	commit "the contract"
}

# commit MESSAGE commits everything in the copy, even nothing.
commit() {
	git -C "$WORK" add -A
	git -C "$WORK" commit -q --allow-empty -m "$1"
}

# tag NAME tags the copy's last commit.
tag() {
	git -C "$WORK" tag "$1"
}

# edit CODE runs the JavaScript CODE on the copy's contract, parsed as doc,
# and saves it; it fails the test if CODE changed nothing.
edit() {
	(cd "$WORK" && "$NODE" -e '
		const fs = require("fs");
		const file = "api/generated/openapi.json";
		const doc = JSON.parse(fs.readFileSync(file, "utf8"));
		const before = JSON.stringify(doc);
		new Function("doc", process.argv[1])(doc);
		if (JSON.stringify(doc) === before) throw new Error("the edit changed nothing");
		fs.writeFileSync(file, JSON.stringify(doc, null, 2) + "\n");' "$1")
}

# check runs the copied script, with the edits' Node first on PATH, since
# the copy has no web/node_modules, then fails the test if the run changed
# any file in the copy: the script must never write.
check() {
	local changes
	run env PATH="$(dirname "$NODE"):$PATH" /bin/sh "$WORK/scripts/check-api.sh"
	changes=$(git -C "$WORK" status --porcelain)
	[ -z "$changes" ]
}

# passed_with passes if the last check passed and printed $1.
passed_with() {
	[ "$status" -eq 0 ]
	[[ "$output" == *"$1"* ]]
}

# failed_with passes if the last check failed on a listed change and
# printed $1.
failed_with() {
	[ "$status" -eq 1 ]
	[[ "$output" == *"may break a client built against release"* ]]
	[[ "$output" == *"$1"* ]]
}

# Changes the tests make, each in one place of the contract.
add_response_enum_value='doc.components.schemas.AccountProviders.properties.offered.items.enum.push("yahoo")'
remove_request_field='delete doc.components.schemas.NewSystemEmailSettings.properties.username'
remove_optional_response_field='delete doc.components.schemas.SystemEmailTestMessageResult.properties.reason'

@test "with no release tag it passes" {
	check
	passed_with "No release tag yet"
}

@test "an unchanged contract passes" {
	tag v0.1.0
	commit "a later change"
	check
	passed_with "Comparing api/generated/openapi.json with release v0.1.0."
}

@test "a value added to a response enum fails" {
	tag v0.1.0
	edit "$add_response_enum_value"
	commit "the change"
	check
	failed_with "[response-property-enum-value-added]"
	[[ "$output" != *"HEAD does not contain"* ]]
}

@test "a request field removed fails" {
	tag v0.1.0
	edit "$remove_request_field"
	commit "the change"
	check
	failed_with "[request-property-removed]"
}

@test "a query parameter removed fails" {
	tag v0.1.0
	edit 'const get = doc.paths["/conversations"].get;
		get.parameters = get.parameters.filter((p) => p.name !== "account")'
	commit "the change"
	check
	failed_with "[request-parameter-removed]"
}

@test "an optional response field removed fails" {
	tag v0.1.0
	edit "$remove_optional_response_field"
	commit "the change"
	check
	failed_with "[response-optional-property-removed]"
}

@test "a query parameter's default changed fails" {
	tag v0.1.0
	edit 'doc.paths["/messages/{id}/bodies/{part}"].get.parameters
		.find((p) => p.name === "remote").schema.default = "allowed"'
	commit "the change"
	check
	failed_with "[request-parameter-default-value-changed]"
}

@test "a query parameter's default removed fails" {
	tag v0.1.0
	edit 'delete doc.paths["/messages/{id}/bodies/{part}"].get.parameters
		.find((p) => p.name === "remote").schema.default'
	commit "the change"
	check
	failed_with "[request-parameter-default-value-removed]"
}

@test "an operation renamed fails" {
	tag v0.1.0
	edit 'doc.paths["/labels"].post.operationId = "makeLabel"'
	commit "the change"
	check
	failed_with "[api-operation-id-removed]"
}

@test "compatible changes pass, a new problem type among them" {
	tag v0.1.0
	edit 'doc.components.schemas.ProblemType.enum.push("/api/v0/problems/new-problem");
		doc.paths["/conversations"].get.parameters.push({ name: "newParameter", in: "query", schema: { type: "string" } });
		doc.components.schemas.NewSystemEmailSettings.properties.newField = { type: "string" };
		const result = doc.components.schemas.SystemEmailTestMessageResult;
		result.properties.newField = { type: "string" };
		result.required.push("newField");
		doc.paths["/new-operation"] = { get: { operationId: "newOperation", responses: { 204: { description: "Done." } } } };'
	commit "the change"
	check
	passed_with "No breaking changes"
}

@test "a problem type removed fails, and passes with its entry" {
	tag v0.1.0
	edit 'const known = doc.components.schemas.ProblemType;
		known.enum = known.enum.filter((type) => type !== "/api/v0/problems/gmail-not-configured")'
	commit "the change"
	check
	# shellcheck disable=SC2016 # the backticks are the printed line's text
	failed_with 'components removed the problem type `/api/v0/problems/gmail-not-configured` from ProblemType'
	[[ "$output" != *"No breaking changes"* ]]
	# Only the whole printed line accepts the change, not a mention of the type.
	echo "- /api/v0/problems/gmail-not-configured is mentioned here." >> "$WORK/api/accepted-changes.md"
	commit "mention the type"
	check
	failed_with "problem type"
	line=$(printf '%s\n' "$output" | grep -F "problem type")
	printf '%s Reason: a test.\n' "$line" >> "$WORK/api/accepted-changes.md"
	commit "accept the change"
	check
	passed_with "No breaking changes"
}

@test "an accepted change passes, and fails without its entry" {
	tag v0.1.0
	edit "$add_response_enum_value"
	edit "$remove_request_field"
	commit "the change"
	check
	failed_with "[request-property-removed]"
	# One entry each for --err-ignore and --warn-ignore, which read the
	# same list: the printed line, whole, then the reason.
	printf '%s\n' "$output" |
		grep -F -e "[response-property-enum-value-added]" -e "[request-property-removed]" |
		sed 's/$/ Reason: a test./' >> "$WORK/api/accepted-changes.md"
	entries=$(grep -c "Reason: a test." "$WORK/api/accepted-changes.md")
	[ "$entries" -eq 2 ]
	commit "accept the change"
	check
	passed_with "No breaking changes"
}

@test "a commit carrying a tag compares with the tag before it" {
	tag v0.1.0
	edit "$add_response_enum_value"
	commit "the release"
	tag v0.2.0
	check
	failed_with "release v0.1.0."
}

# Each release changes the contract and the last one is HEAD's, so only a
# comparison with v0.10.0 passes. Sorted as text, v0.1.0 comes first and
# v0.2.0 last.
@test "v0.10.0 is a later release than v0.2.0" {
	tag v0.1.0
	edit "$remove_request_field"
	commit "the first change"
	tag v0.2.0
	edit "$add_response_enum_value"
	commit "the second change"
	tag v0.10.0
	commit "a later change"
	check
	passed_with "release v0.10.0."
}

@test "a branch without the release is told to rebase onto it" {
	git -C "$WORK" branch -q feature
	edit 'doc.components.schemas.SystemEmailTestMessageResult.properties.newField = { type: "string" }'
	commit "a release that adds a field"
	tag v0.1.0
	git -C "$WORK" switch -q feature
	commit "work on the branch"
	check
	failed_with "[response-optional-property-removed]"
	[[ "$output" == *"HEAD does not contain release v0.1.0"* ]]
}

@test "outside a git repository it fails" {
	mkdir "$BATS_TEST_TMPDIR/plain"
	cp -R "$WORK/scripts" "$WORK/api" "$BATS_TEST_TMPDIR/plain/"
	run /bin/sh "$BATS_TEST_TMPDIR/plain/scripts/check-api.sh"
	[ "$status" -ne 0 ]
	[[ "$output" == *"not a git repository"* ]]
}

# A PATH with the other commands the script runs, and without node.
@test "Node missing fails and says what to install" {
	tag v0.1.0
	commit "a later change"
	mkdir "$BATS_TEST_TMPDIR/bin"
	for tool in git sed dirname; do
		path=$(command -v "$tool")
		ln -s "$path" "$BATS_TEST_TMPDIR/bin/$tool"
	done
	run env PATH="$BATS_TEST_TMPDIR/bin" /bin/sh "$WORK/scripts/check-api.sh"
	[ "$status" -eq 1 ]
	[[ "$output" == *"Node is missing"* ]]
}

@test "a shallow clone fails and says how to fetch the tags" {
	tag v0.1.0
	commit "a later change"
	git clone -q --depth 1 "file://$WORK" "$BATS_TEST_TMPDIR/shallow"
	run /bin/sh "$BATS_TEST_TMPDIR/shallow/scripts/check-api.sh"
	[ "$status" -eq 1 ]
	[[ "$output" == *"git fetch --unshallow --tags"* ]]
}
