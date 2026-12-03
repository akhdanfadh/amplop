#!/usr/bin/env bats
# Tests each rule of check-upgrades.mjs: every test copies the script
# into a temporary repository, writes the files it reads there, a
# .github/dependabot.yml in the real one's shape among them, with versions
# of its own, and runs the copied
# script, which reads the copy since it starts from its own folder's
# parent. Fake gh, go, pnpm, npm, and crane come first on PATH: each
# answers from files the test writes and logs its call, so no test needs
# the network or GitHub. web/node_modules is a link to the checkout's, for
# yaml and web's Node. Run it with make check-upgrades.

setup() {
	ROOT="$BATS_TEST_DIRNAME/.."
	WORK="$BATS_TEST_TMPDIR/repo"
	FAKE="$BATS_TEST_TMPDIR/fake"
	# The Node the Makefile runs the script with, found as it finds it.
	NODE="$ROOT/web/node_modules/.bin/node"
	if [ ! -x "$NODE" ]; then
		NODE=$(command -v node)
	fi
	mkdir -p "$WORK/scripts" "$WORK/.github/workflows" "$WORK/google-emulator" "$WORK/deploy" \
		"$WORK/web" "$WORK/site/landing" "$FAKE/bin" "$FAKE/outdated" "$FAKE/tags" "$FAKE/releases"
	cp "$ROOT/scripts/check-upgrades.mjs" "$WORK/scripts/"
	# The real file's shape, so a normal edit of it, e.g. a skip removed,
	# fails no test here; one test reads the real file.
	cat > "$WORK/.github/dependabot.yml" <<-'EOF'
		# Why majors are left to a person.
		#
		# How the weekly run reads the skips.
		version: 2
		updates:
		  - package-ecosystem: github-actions
		    directory: /
		    ignore:
		      - dependency-name: "*"
		        update-types: ["version-update:semver-major"]
		  - package-ecosystem: docker
		    directory: /
		    ignore:
		      - dependency-name: "*"
		        update-types: ["version-update:semver-major"]
		      # pnpm's image moves with devEngines.
		      - dependency-name: pnpm/pnpm
		      # Patches only.
		      - dependency-name: golang
		        update-types: ["version-update:semver-minor"]
		  - package-ecosystem: docker
		    directory: /google-emulator
		    ignore:
		      - dependency-name: "*"
		        update-types: ["version-update:semver-major"]
		      # As in /.
		      - dependency-name: pnpm/pnpm
		  - package-ecosystem: docker-compose
		    directory: /
		    ignore:
		      - dependency-name: "*"
		        update-types: ["version-update:semver-major"]
		      # Built here.
		      - dependency-name: amplop-google-emulator
		      # A new volume for each version.
		      - dependency-name: getmeili/meilisearch
		  - package-ecosystem: docker-compose
		    directory: /deploy
		    ignore:
		      - dependency-name: "*"
		        update-types: ["version-update:semver-major"]
		      # Built here.
		      - dependency-name: amplop
		      # As in /.
		      - dependency-name: getmeili/meilisearch
		  - package-ecosystem: npm
		    directory: /web
		    ignore:
		      - dependency-name: "*"
		        update-types: ["version-update:semver-major"]
		      # Patched.
		      - dependency-name: "@tanstack/db"
		      - dependency-name: "@tanstack/react-db"
		      # Upgraded together.
		      - dependency-name: vite-plus
		      - dependency-name: vite
		      - dependency-name: vitest
		      - dependency-name: "@vitest/browser-playwright"
		  - package-ecosystem: npm
		    directory: /google-emulator
		    ignore:
		      - dependency-name: "*"
		        update-types: ["version-update:semver-major"]
		      # Patched.
		      - dependency-name: emulate
		  - package-ecosystem: npm
		    directory: /site/landing
		    ignore:
		      - dependency-name: "*"
		        update-types: ["version-update:semver-major"]
	EOF
	ln -s "$ROOT/web/node_modules" "$WORK/web/node_modules"
	touch "$FAKE/calls" "$FAKE/versions"
	echo '[]' > "$FAKE/issues.json"

	cat > "$WORK/.github/workflows/actions.lock" <<-'EOF'
		dependencies:
		    'actions/checkout@v7.0.1':
		        ref: 'v7.0.1'
		    'actions/cache/restore@v6.1.0':
		        ref: 'v6.1.0'
	EOF
	cat > "$WORK/Dockerfile" <<-'EOF'
		FROM ghcr.io/pnpm/pnpm:12.0.0@sha256:aaaa AS web
		FROM golang:1.27.0-trixie@sha256:bbbb AS backend
		FROM gcr.io/distroless/static-debian13:nonroot@sha256:cccc
		COPY --from=backend /out/amplop /usr/local/bin/amplop
	EOF
	cat > "$WORK/google-emulator/Dockerfile" <<-'EOF'
		FROM ghcr.io/pnpm/pnpm:12.0.0@sha256:aaaa AS install
		FROM install AS run
	EOF
	cat > "$WORK/compose.yaml" <<-'EOF'
		services:
		  postgres:
		    image: postgres:18.6-trixie@sha256:dddd
		  google-emulator:
		    image: amplop-google-emulator:local
		  meilisearch:
		    image: getmeili/meilisearch:v1.56.1@sha256:eeee
	EOF
	cat > "$WORK/deploy/compose.yaml" <<-'EOF'
		services:
		  amplop:
		    image: ${AMPLOP_IMAGE:-amplop:local}
		  meilisearch:
		    image: getmeili/meilisearch:v1.56.1@sha256:eeee
	EOF
	cat > "$WORK/web/package.json" <<-'EOF'
		{
		  "dependencies": { "@tanstack/db": "1.0.0-rc.1.4", "@tanstack/react-db": "1.0.0-rc.1.4", "zod": "^4.0.0" },
		  "devDependencies": { "vite": "catalog:", "vite-plus": "catalog:", "vitest": "catalog:" }
		}
	EOF
	cat > "$WORK/web/pnpm-workspace.yaml" <<-'EOF'
		catalog:
		  vite: npm:@voidzero-dev/vite-plus-core@1.6.0
		  vite-plus: 1.6.0
		  vitest: 5.1.0
	EOF
	echo '{ "dependencies": { "emulate": "0.13.0" } }' > "$WORK/google-emulator/package.json"
	echo '{ "dependencies": { "astro": "^7.0.0" } }' > "$WORK/site/landing/package.json"

	# gh logs each call on one line and answers the reads.
	cat > "$FAKE/bin/gh" <<-'EOF'
		#!/bin/sh
		# One write per call, its newlines made spaces: the script runs gh
		# calls side by side, and two writes could interleave.
		printf 'gh %s\n' "$(printf '%s' "$*" | tr '\n' ' ')" >> "$FAKE/calls"
		case "$1 $2" in
		"repo view") echo '{"url": "https://github.com/example/amplop", "defaultBranchRef": {"name": "dev"}}' ;;
		"issue list") cat "$FAKE/issues.json" ;;
		# gh release list -R <owner>/<repo> ...: the repository's file under
		# releases/, / written as _, else no release.
		"release list")
			cat "$FAKE/releases/$(echo "$4" | tr / _)" 2>/dev/null || echo '[]'
			;;
		esac
	EOF
	# go list -m -json <module>@latest: the version the test gave the
	# module, else v0.0.0, which is never newer, or, for a major's module
	# <path>/vN, Go's answer for one never released; INVALID gives Go's
	# answer for tags whose go.mod lacks the /vN path, and FAIL a failure.
	cat > "$FAKE/bin/go" <<-'EOF'
		#!/bin/sh
		module=${4%@latest}
		version=$(awk -v name="$module" '$1 == name { print $2 }' "$FAKE/versions")
		if [ "$version" = FAIL ]; then
			echo "go: $module: proxy unreachable" >&2
			exit 1
		fi
		if [ "$version" = INVALID ]; then
			echo "go: $module@v2.0.0-beta.1: invalid version: go.mod has non-.../v2 module path" >&2
			exit 1
		fi
		if [ -z "$version" ]; then
			case "$module" in
			*/v[0-9]*)
				echo "go: module $module: no matching versions for query \"latest\"" >&2
				exit 1
				;;
			esac
		fi
		printf '{"Path": "%s", "Version": "%s"}\n' "$module" "${version:-v0.0.0}"
	EOF
	# npm view <package> version --json, as go does.
	cat > "$FAKE/bin/npm" <<-'EOF'
		#!/bin/sh
		version=$(awk -v name="$2" '$1 == name { print $2 }' "$FAKE/versions")
		printf '"%s"\n' "${version:-0.0.0}"
	EOF
	# pnpm outdated --format json: the folder's file under outdated/, and
	# exit 1 as pnpm does when it lists anything; a file holding FAIL
	# exits 1 printing only an error, as pnpm does when it fails.
	cat > "$FAKE/bin/pnpm" <<-'EOF'
		#!/bin/sh
		file="$FAKE/outdated/$(basename "$PWD").json"
		if [ "$(cat "$file" 2>/dev/null)" = FAIL ]; then
			echo "pnpm: registry unreachable" >&2
			exit 1
		fi
		if [ -f "$file" ]; then
			cat "$file"
			exit 1
		fi
		echo '{}'
	EOF
	# crane ls <image>: the image's file under tags/, / written as _; a
	# file holding FAIL fails the lookup.
	cat > "$FAKE/bin/crane" <<-'EOF'
		#!/bin/sh
		echo "crane $*" >> "$FAKE/calls"
		file="$FAKE/tags/$(echo "$2" | tr / _)"
		if [ "$(cat "$file" 2>/dev/null)" = FAIL ]; then
			echo "crane: lookup failed" >&2
			exit 1
		fi
		cat "$file" 2>/dev/null || true
	EOF
	chmod +x "$FAKE/bin/"*
	export FAKE
}

# upgrades runs the copied script with the fakes and two of the
# Makefile's tools, as GitHub's run on the branch REF (dev unless set).
# UPGRADES_WRITE=1 before it lets it write.
upgrades() {
	run env PATH="$FAKE/bin:$PATH" CRANE=crane GITHUB_REF_NAME="${REF-dev}" \
		"$NODE" "$WORK/scripts/check-upgrades.mjs" \
		'SQLC=go -C backend run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1' \
		'BATS=npx --yes bats@1.13.0'
}

# called passes if a logged call contains $1.
called() {
	grep -q -F -e "$1" "$FAKE/calls"
}

# called_matching passes if a logged call matches the extended regular
# expression $1.
called_matching() {
	grep -q -E -e "$1" "$FAKE/calls"
}

# not_called passes if no logged call contains $1. Not "! called": set -e,
# under which bats runs a test, ignores a negated command.
not_called() {
	if called "$1"; then
		return 1
	fi
}

# wrote_nothing passes if no logged gh call writes.
wrote_nothing() {
	if grep -q -E '^gh (issue (create|edit|close|reopen)|label create)' "$FAKE/calls"; then
		return 1
	fi
}

# tags IMAGE TAG... gives crane ls IMAGE these tags.
tags() {
	local image=$1
	shift
	printf '%s\n' "$@" > "$FAKE/tags/$(echo "$image" | tr / _)"
}

# issue NUMBER STATE REASON KEY NEWEST TITLE adds an issue gh lists,
# pinned at PINNED and due in WHERE, Meilisearch's unless set.
issue() {
	"$NODE" -e '
		const fs = require("fs");
		const [file, pinned, where, number, state, stateReason, key, newest, title] = process.argv.slice(1);
		const body = `<!-- upgrade:${key} -->\n<!-- newest:${newest} -->\n<!-- pinned:${pinned} -->\n<!-- where:${where} -->\nOld text.`;
		const issues = JSON.parse(fs.readFileSync(file, "utf8"));
		issues.push({ number: Number(number), state, stateReason, title, body });
		fs.writeFileSync(file, JSON.stringify(issues));' \
		"$FAKE/issues.json" "${PINNED-v1.56.1}" "${WHERE-compose.yaml, deploy/compose.yaml}" "$@"
}

@test "nothing newer opens nothing" {
	upgrades
	[ "$status" -eq 0 ]
	[[ "$output" == *"Nothing to open, edit, reopen, or close."* ]]
	wrote_nothing
}

@test "a newer version of a skipped image opens its issue, labelled" {
	tags getmeili/meilisearch v1.56.1 v1.59.0 v1.60.0-rc.1
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	called "gh label create upgrade --force"
	called "gh issue create --title Upgrade getmeili/meilisearch: v1.56.1 → v1.59.0 --body <!-- upgrade:getmeili/meilisearch --> <!-- newest:v1.59.0 --> <!-- pinned:v1.56.1 --> <!-- where:compose.yaml, deploy/compose.yaml --> getmeili/meilisearch is pinned at v1.56.1 in compose.yaml, deploy/compose.yaml;"
	called "https://github.com/example/amplop/blob/HEAD/.github/dependabot.yml#L"
	called_matching '^gh issue create .*--label upgrade'
}

@test "an open issue that names an older version is edited" {
	tags getmeili/meilisearch v1.59.0
	issue 7 OPEN "" getmeili/meilisearch v1.58.0 "Upgrade getmeili/meilisearch: v1.56.1 → v1.58.0"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	called "gh issue edit 7 --title Upgrade getmeili/meilisearch: v1.56.1 → v1.59.0"
	not_called "gh issue create"
}

@test "an issue whose body was edited on GitHub's page is still found" {
	tags getmeili/meilisearch v1.59.0
	issue 7 OPEN "" getmeili/meilisearch v1.58.0 "Upgrade getmeili/meilisearch: v1.56.1 → v1.58.0"
	# GitHub's page saves line ends as CRLF.
	sed 's/\\n/\\r\\n/g' "$FAKE/issues.json" > "$FAKE/issues.crlf"
	mv "$FAKE/issues.crlf" "$FAKE/issues.json"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	called "gh issue edit 7"
	not_called "gh issue create"
}

@test "an open issue whose upgrade is made is closed" {
	issue 8 OPEN "" getmeili/meilisearch v1.59.0 "Upgrade getmeili/meilisearch: v1.56.1 → v1.59.0"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	called "gh issue close 8 --reason completed --comment"
}

@test "an issue closed as not planned stays closed through its version's patches" {
	tags getmeili/meilisearch v1.59.0 v1.59.3
	issue 9 CLOSED NOT_PLANNED getmeili/meilisearch v1.59.0 "Upgrade getmeili/meilisearch: v1.56.1 → v1.59.0"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	[[ "$output" == *"stays closed, not planned: #9"* ]]
	wrote_nothing
}

@test "a minor newer than a not-planned issue named reopens it" {
	tags getmeili/meilisearch v1.59.0
	issue 9 CLOSED NOT_PLANNED getmeili/meilisearch v1.58.0 "Upgrade getmeili/meilisearch: v1.56.1 → v1.58.0"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	called "gh issue reopen 9"
	called "gh issue edit 9 --title Upgrade getmeili/meilisearch: v1.56.1 → v1.59.0"
}

@test "a package installed under an alias is judged by the alias" {
	cat > "$FAKE/outdated/web.json" <<-'EOF'
		{
		  "@voidzero-dev/vite-plus-core": { "current": "1.6.0", "latest": "8.3.8001" },
		  "zod": { "current": "4.0.0", "latest": "5.0.0" }
		}
	EOF
	upgrades
	[ "$status" -eq 0 ]
	[[ "$output" == *"open: Upgrade zod: 4.0.0 → 5.0.0"* ]]
	[[ "$output" != *"vite-plus-core"* ]]
	[[ "$output" != *"Upgrade vite:"* ]]
}

@test "a skip's first entry names its issue and the rest move with it" {
	cat > "$FAKE/outdated/web.json" <<-'EOF'
		{
		  "@tanstack/db": { "current": "1.0.0-rc.1.4", "latest": "1.0.0-rc.1.6" },
		  "@tanstack/react-db": { "current": "1.0.0-rc.1.4", "latest": "2.0.0" },
		  "vitest": { "current": "5.1.0", "latest": "6.0.0" }
		}
	EOF
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	[ "$(grep -c '^gh issue create' "$FAKE/calls")" -eq 1 ]
	called "gh issue create --title Upgrade @tanstack/db: 1.0.0-rc.1.4 → 1.0.0-rc.1.6"
	called "@tanstack/react-db moves with it."
}

@test "a major is the newest tag of the pinned tag's shape" {
	tags postgres 18.6-trixie 18.7-trixie 19.9-trixie 19.10-trixie 19beta4-trixie 20beta1-trixie \
		18.6-bookworm 21.0-bookworm latest
	upgrades
	[ "$status" -eq 0 ]
	[[ "$output" == *"open: Upgrade postgres: 18.6-trixie → 19.10-trixie"* ]]
	[ "$(grep -c 'open:' <<< "$output")" -eq 1 ]
}

@test "a tag with no number is not looked up" {
	upgrades
	[ "$status" -eq 0 ]
	called "crane ls postgres"
	not_called "crane ls gcr.io/distroless/static-debian13"
}

@test "pnpm's image follows pnpm's release on npm" {
	echo "pnpm 12.9.0" >> "$FAKE/versions"
	upgrades
	[ "$status" -eq 0 ]
	[[ "$output" == *"open: Upgrade ghcr.io/pnpm/pnpm: 12.0.0 → 12.9.0"* ]]
	not_called "crane ls ghcr.io/pnpm/pnpm"
}

@test "a tool the Makefile pins is looked up by its module" {
	echo "github.com/sqlc-dev/sqlc v1.32.0" >> "$FAKE/versions"
	echo "bats 1.14.0" >> "$FAKE/versions"
	upgrades
	[ "$status" -eq 0 ]
	[[ "$output" == *"open: Upgrade sqlc: v1.31.1 → v1.32.0"* ]]
	[[ "$output" == *"open: Upgrade bats: 1.13.0 → 1.14.0"* ]]
}

@test "a dry run never calls a gh that writes" {
	tags getmeili/meilisearch v1.59.0
	tags postgres 19.0-trixie
	issue 8 OPEN "" emulate 0.15.0 "Upgrade emulate: 0.13.0 → 0.15.0"
	upgrades
	[ "$status" -eq 0 ]
	[[ "$output" == *"open: Upgrade getmeili/meilisearch"* ]]
	[[ "$output" == *"close #8: Upgrade emulate"* ]]
	[[ "$output" == *"Dry run: nothing written."* ]]
	called "gh issue list"
	wrote_nothing
}

@test "a failed lookup writes nothing" {
	tags getmeili/meilisearch FAIL
	issue 8 OPEN "" emulate 0.15.0 "Upgrade emulate: 0.13.0 → 0.15.0"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -ne 0 ]
	[[ "$output" == *"crane: lookup failed"* ]]
	wrote_nothing
}

@test "an open issue for the same version is left as a person edited it" {
	tags getmeili/meilisearch v1.59.0
	issue 7 OPEN "" getmeili/meilisearch v1.59.0 "Upgrade getmeili/meilisearch: v1.56.1 → v1.59.0"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	wrote_nothing
}

@test "a major closed as not planned stays closed for that whole major" {
	tags postgres 19.0-trixie 19.4-trixie
	issue 9 CLOSED NOT_PLANNED major:postgres:19 19.0-trixie "Upgrade postgres: 18.6-trixie → 19.0-trixie"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	[[ "$output" == *"stays closed, not planned: #9"* ]]
	wrote_nothing
}

@test "a failed pnpm outdated writes nothing" {
	echo FAIL > "$FAKE/outdated/google-emulator.json"
	issue 8 OPEN "" emulate 0.15.0 "Upgrade emulate: 0.13.0 → 0.15.0"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -ne 0 ]
	[[ "$output" == *"pnpm: registry unreachable"* ]]
	wrote_nothing
}

@test "a run on another branch does not write" {
	tags getmeili/meilisearch v1.59.0
	REF=try-weekly UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	[[ "$output" == *"writes only in GitHub's run on dev, and this run is on try-weekly"* ]]
	[[ "$output" == *"open: Upgrade getmeili/meilisearch"* ]]
	wrote_nothing
}

@test "an uncommented skip after an update-types entry fails" {
	# After golang's entry, which skips minors, in /'s docker ignore list.
	awk '{ print } /version-update:semver-minor/ { print "      - dependency-name: caddy" }' \
		"$WORK/.github/dependabot.yml" > "$WORK/.github/dependabot.new"
	mv "$WORK/.github/dependabot.new" "$WORK/.github/dependabot.yml"
	upgrades
	[ "$status" -ne 0 ]
	[[ "$output" == *"caddy has no comment above it and follows no skip"* ]]
}

@test "a major in two folders is one issue with a step for each" {
	echo '{ "typescript": { "current": "6.0.3", "latest": "7.0.2" } }' > "$FAKE/outdated/web.json"
	echo '{ "typescript": { "current": "6.0.3", "latest": "7.0.2" } }' > "$FAKE/outdated/landing.json"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	[ "$(grep -c '^gh issue create' "$FAKE/calls")" -eq 1 ]
	called "in web/package.json, site/landing/package.json;"
	called "In web: pnpm update typescript@7.0.2. In site/landing: pnpm update typescript@7.0.2."
}

@test "a second open issue of a key is closed as its duplicate" {
	tags getmeili/meilisearch v1.59.0
	issue 3 OPEN "" getmeili/meilisearch v1.59.0 "Upgrade getmeili/meilisearch: v1.56.1 → v1.59.0"
	issue 5 OPEN "" getmeili/meilisearch v1.59.0 "Upgrade getmeili/meilisearch: v1.56.1 → v1.59.0"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	called "gh issue close 3 --duplicate-of 5"
	not_called "gh issue close 5"
}

@test "prereleases compare as semver orders them" {
	# Text compares in ASCII order, beta below rc, and numbers as numbers,
	# beta.10 above beta.9.
	cat > "$FAKE/outdated/web.json" <<-'EOF'
		{
		  "@tanstack/db": { "current": "1.0.0-beta.5", "latest": "1.0.0-rc.1" },
		  "vite-plus": { "current": "1.0.0-beta.9", "latest": "1.0.0-beta.10" }
		}
	EOF
	# A numeric identifier is lower than a text one.
	echo '{ "emulate": { "current": "1.0.0-alpha.beta", "latest": "1.0.0-alpha.1" } }' > "$FAKE/outdated/google-emulator.json"
	upgrades
	[ "$status" -eq 0 ]
	[[ "$output" == *"open: Upgrade @tanstack/db: 1.0.0-beta.5 → 1.0.0-rc.1"* ]]
	[[ "$output" == *"open: Upgrade vite-plus: 1.0.0-beta.9 → 1.0.0-beta.10"* ]]
	[[ "$output" != *"emulate"* ]]
}

@test "a skip opens only for a version newer than the pinned one" {
	echo '{ "emulate": { "current": "0.13.0", "latest": "0.13.0" } }' > "$FAKE/outdated/google-emulator.json"
	upgrades
	[ "$status" -eq 0 ]
	[[ "$output" == *"Nothing to open, edit, reopen, or close."* ]]
}

@test "gh's issue limit reached fails" {
	"$NODE" -e 'console.log(JSON.stringify(Array.from({ length: 1000 }, (_, i) => ({ number: i + 1, state: "OPEN", stateReason: "", title: "t", body: "" }))))' \
		> "$FAKE/issues.json"
	upgrades
	[ "$status" -ne 0 ]
	[[ "$output" == *"its limit, so some upgrade issues may be missing"* ]]
}

@test "a Go release whose minors Dependabot skips is a major" {
	tags golang 1.27.0-trixie 1.27.9-trixie 1.28.2-trixie 1.28rc1-trixie 2.0.0-bookworm
	upgrades
	[ "$status" -eq 0 ]
	[[ "$output" == *"open: Upgrade golang: 1.27.0-trixie → 1.28.2-trixie"* ]]
	UPGRADES_WRITE=1 upgrades
	called "<!-- upgrade:major:golang:1.28 -->"
}

@test "a Go tool's next major is its own module" {
	echo "github.com/sqlc-dev/sqlc/v2 v2.0.1" >> "$FAKE/versions"
	upgrades
	[ "$status" -eq 0 ]
	[[ "$output" == *"open: Upgrade sqlc: v1.31.1 → v2.0.1"* ]]
	[[ "$output" != *"Upgrade sqlc: v1.31.1 → v0"* ]]
}

@test "a next major Go refuses for its go.mod's path is no major" {
	echo "github.com/sqlc-dev/sqlc/v2 INVALID" >> "$FAKE/versions"
	upgrades
	[ "$status" -eq 0 ]
	[[ "$output" == *"Nothing to open, edit, reopen, or close."* ]]
}

@test "a next major Go cannot look up fails" {
	echo "github.com/sqlc-dev/sqlc/v2 FAIL" >> "$FAKE/versions"
	upgrades
	[ "$status" -ne 0 ]
	[[ "$output" == *"proxy unreachable"* ]]
}

@test "a skip repeated in two npm folders is one issue with a step for each" {
	# @tanstack/db skipped in google-emulator too, with its own comment.
	awk '{ print } /dependency-name: emulate/ { print "      # As in /web; see there."; print "      - dependency-name: \"@tanstack/db\"" }' \
		"$WORK/.github/dependabot.yml" > "$WORK/.github/dependabot.new"
	mv "$WORK/.github/dependabot.new" "$WORK/.github/dependabot.yml"
	echo '{ "@tanstack/db": { "current": "1.0.0-rc.1.4", "latest": "1.0.0-rc.1.6" } }' > "$FAKE/outdated/web.json"
	echo '{ "@tanstack/db": { "current": "1.0.0-rc.1.4", "latest": "1.0.0-rc.1.6" } }' > "$FAKE/outdated/google-emulator.json"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	[ "$(grep -c '^gh issue create' "$FAKE/calls")" -eq 1 ]
	called "in web/package.json, google-emulator/package.json;"
	called "In web: pnpm update @tanstack/db@1.0.0-rc.1.6. In google-emulator: pnpm update @tanstack/db@1.0.0-rc.1.6."
}

@test "a Go tool's next major that is only a prerelease opens nothing" {
	echo "github.com/sqlc-dev/sqlc/v2 v2.0.0-beta.1" >> "$FAKE/versions"
	upgrades
	[ "$status" -eq 0 ]
	[[ "$output" == *"Nothing to open, edit, reopen, or close."* ]]
}

@test "an issue closed as completed reopens on the same version" {
	tags getmeili/meilisearch v1.59.0
	issue 9 CLOSED COMPLETED getmeili/meilisearch v1.59.0 "Upgrade getmeili/meilisearch: v1.56.1 → v1.59.0"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	called "gh issue reopen 9"
}

@test "a skip's comment above its ignore list's first entry counts" {
	# astro as the first entry of site/landing's ignore list.
	"$NODE" -e '
		const fs = require("fs");
		const file = process.argv[1];
		const text = fs.readFileSync(file, "utf8");
		const at = text.lastIndexOf("    ignore:\n") + "    ignore:\n".length;
		fs.writeFileSync(file, text.slice(0, at) + "      # Skipped for a test.\n      - dependency-name: astro\n" + text.slice(at));' \
		"$WORK/.github/dependabot.yml"
	echo '{ "astro": { "current": "7.4.13", "latest": "7.5.0" } }' > "$FAKE/outdated/landing.json"
	upgrades
	[ "$status" -eq 0 ]
	[[ "$output" == *"open: Upgrade astro: 7.4.13 → 7.5.0"* ]]
}

@test "an open issue is edited when where its upgrade is due changes" {
	tags getmeili/meilisearch v1.59.0
	WHERE=compose.yaml issue 7 OPEN "" getmeili/meilisearch v1.59.0 "Upgrade getmeili/meilisearch: v1.56.1 → v1.59.0"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	called "gh issue edit 7"
}

@test "a GitHub Action's highest release names its major" {
	# Newest first, as GitHub lists them: a backport after the major.
	echo '[{"tagName": "v7.9.0"}, {"tagName": "v8.0.0"}, {"tagName": "v7.0.1"}]' > "$FAKE/releases/actions_checkout"
	echo '[{"tagName": "v6.3.0"}]' > "$FAKE/releases/actions_cache"
	upgrades
	[ "$status" -eq 0 ]
	[[ "$output" == *"open: Upgrade actions/checkout: v7.0.1 → v8.0.0"* ]]
	[[ "$output" != *"actions/cache"* ]]
	called "gh release list -R actions/cache --exclude-drafts --exclude-pre-releases"
}

@test "a GitHub Action's prerelease tag opens nothing" {
	echo '[{"tagName": "v8.0.0-rc.1"}, {"tagName": "v7.0.1"}]' > "$FAKE/releases/actions_checkout"
	upgrades
	[ "$status" -eq 0 ]
	[[ "$output" == *"Nothing to open, edit, reopen, or close."* ]]
}

@test "a GitHub Action with no release opens nothing" {
	echo '[]' > "$FAKE/releases/actions_checkout"
	upgrades
	[ "$status" -eq 0 ]
	[[ "$output" == *"Nothing to open, edit, reopen, or close."* ]]
}

@test "an issue a person closed as a duplicate stays closed" {
	tags getmeili/meilisearch v1.59.0
	issue 9 CLOSED DUPLICATE getmeili/meilisearch v1.59.0 "Upgrade getmeili/meilisearch: v1.56.1 → v1.59.0"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	wrote_nothing
}

@test "a title a person changed stays while the markers hold" {
	tags getmeili/meilisearch v1.59.0
	issue 7 OPEN "" getmeili/meilisearch v1.59.0 "Meilisearch 1.59: plan the index rebuild first"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	wrote_nothing
}

@test "an issue is edited when its pinned version moves" {
	tags getmeili/meilisearch v1.59.0
	PINNED=v1.55.0 issue 7 OPEN "" getmeili/meilisearch v1.59.0 "Upgrade getmeili/meilisearch: v1.55.0 → v1.59.0"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	called "gh issue edit 7 --title Upgrade getmeili/meilisearch: v1.56.1 → v1.59.0"
}

@test "the issues are those GitHub's Actions app wrote, whatever their label" {
	upgrades
	[ "$status" -eq 0 ]
	called_matching '^gh issue list --app github-actions '
	if grep '^gh issue list' "$FAKE/calls" | grep -q -e '--label'; then
		return 1
	fi
}

@test "a skip keeps its issue when its entries are reordered" {
	echo '{ "vite-plus": { "current": "1.6.0", "latest": "1.8.0" } }' > "$FAKE/outdated/web.json"
	PINNED=1.6.0 WHERE=web/pnpm-workspace.yaml issue 7 OPEN "" "@vitest/browser-playwright,vite,vite-plus,vitest" 1.8.0 "Upgrade vite-plus: 1.6.0 → 1.8.0"
	# vitest above vite.
	"$NODE" -e '
		const fs = require("fs");
		const file = process.argv[1];
		const text = fs.readFileSync(file, "utf8");
		fs.writeFileSync(file, text.replace("- dependency-name: vite\n      - dependency-name: vitest\n", "- dependency-name: vitest\n      - dependency-name: vite\n"));' \
		"$WORK/.github/dependabot.yml"
	grep -A1 'dependency-name: vitest$' "$WORK/.github/dependabot.yml" | grep -q 'dependency-name: vite$'
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	wrote_nothing
}

@test "a not-planned issue naming a prerelease reopens at the release" {
	echo '{ "@tanstack/db": { "current": "1.0.0-rc.1.4", "latest": "1.0.0" } }' > "$FAKE/outdated/web.json"
	PINNED=1.0.0-rc.1.4 WHERE=web/package.json issue 9 CLOSED NOT_PLANNED "@tanstack/db,@tanstack/react-db" 1.0.0-rc.1.7 "Upgrade @tanstack/db: 1.0.0-rc.1.4 → 1.0.0-rc.1.7"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	called "gh issue reopen 9"
}

@test "the repository's dependabot.yml is read without error" {
	cp "$ROOT/.github/dependabot.yml" "$WORK/.github/dependabot.yml"
	upgrades
	[ "$status" -eq 0 ]
}

# tanstack_outdated makes @tanstack/db outdated in web, as the issues of
# the tests below name it.
tanstack_outdated() {
	echo '{ "@tanstack/db": { "current": "1.0.0-rc.1.4", "latest": "1.0.0-rc.1.6" } }' > "$FAKE/outdated/web.json"
}

@test "a skip that gained an entry keeps its open issue" {
	tanstack_outdated
	PINNED=1.0.0-rc.1.4 WHERE=web/package.json issue 7 OPEN "" "@tanstack/db" 1.0.0-rc.1.6 "Upgrade @tanstack/db: 1.0.0-rc.1.4 → 1.0.0-rc.1.6"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	called "gh issue edit 7 --title Upgrade @tanstack/db: 1.0.0-rc.1.4 → 1.0.0-rc.1.6 --body <!-- upgrade:@tanstack/db,@tanstack/react-db -->"
	not_called "gh issue create"
	not_called "gh issue close"
}

@test "a skip that lost an entry keeps its open issue" {
	tanstack_outdated
	PINNED=1.0.0-rc.1.4 WHERE=web/package.json issue 7 OPEN "" "@tanstack/db,@tanstack/gone,@tanstack/react-db" 1.0.0-rc.1.6 "Upgrade @tanstack/db: 1.0.0-rc.1.4 → 1.0.0-rc.1.6"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	called "gh issue edit 7"
	not_called "gh issue create"
	not_called "gh issue close"
}

@test "a skip that gained an entry stays closed as not planned" {
	tanstack_outdated
	PINNED=1.0.0-rc.1.4 WHERE=web/package.json issue 9 CLOSED NOT_PLANNED "@tanstack/db" 1.0.0-rc.1.6 "Upgrade @tanstack/db: 1.0.0-rc.1.4 → 1.0.0-rc.1.6"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	wrote_nothing
}

@test "a skip that lost an entry stays closed as not planned" {
	tanstack_outdated
	PINNED=1.0.0-rc.1.4 WHERE=web/package.json issue 9 CLOSED NOT_PLANNED "@tanstack/db,@tanstack/gone,@tanstack/react-db" 1.0.0-rc.1.6 "Upgrade @tanstack/db: 1.0.0-rc.1.4 → 1.0.0-rc.1.6"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	wrote_nothing
}

@test "an image tag's variant is no prerelease: not planned holds through patches" {
	sed 's/getmeili\/meilisearch:v1.56.1/getmeili\/meilisearch:v1.56.1-trixie/' "$WORK/compose.yaml" > "$WORK/compose.new"
	mv "$WORK/compose.new" "$WORK/compose.yaml"
	sed 's/getmeili\/meilisearch:v1.56.1/getmeili\/meilisearch:v1.56.1-trixie/' "$WORK/deploy/compose.yaml" > "$WORK/deploy/compose.new"
	mv "$WORK/deploy/compose.new" "$WORK/deploy/compose.yaml"
	tags getmeili/meilisearch v1.56.1-trixie v1.57.0-trixie v1.57.1-trixie
	PINNED=v1.56.1-trixie issue 9 CLOSED NOT_PLANNED getmeili/meilisearch v1.57.0-trixie "Upgrade getmeili/meilisearch: v1.56.1-trixie → v1.57.0-trixie"
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	[[ "$output" == *"stays closed, not planned: #9"* ]]
	wrote_nothing
}

@test "an issue naming a prerelease says any newer version reopens it" {
	tanstack_outdated
	UPGRADES_WRITE=1 upgrades
	[ "$status" -eq 0 ]
	called "stays closed until any version newer than 1.0.0-rc.1.6."
}
