#!/usr/bin/env bats
# Tests that each rule of check-versions.sh still fails on its drift: every
# test copies only the files the script reads into a temporary repository,
# changes one value there, and runs the copied script, which reads the
# copy since it starts from its own folder's parent. web/node_modules is a
# link to the checkout's, for yaml, the installed vite-plus, and web's
# Node where its packages installed it. Every run must leave the copy's files as they were.
# It checks only that each rule fails with its message; whether the
# printed fix commands work is checked by hand. Needs what the script
# needs: web's packages installed, Go, and Docker's CLI. make
# check-scripts runs it.

load on-failure

setup() {
	# A pipeline fails when any command in it fails, not only its last.
	set -o pipefail

	ROOT="$BATS_TEST_DIRNAME/.."
	WORK="$BATS_TEST_TMPDIR/repo"
	# The Node the script runs, as it finds it.
	NODE="$ROOT/web/node_modules/.bin/node"
	if [ ! -x "$NODE" ]; then
		NODE=$(command -v node)
	fi
	for file in scripts/check-versions.sh \
		backend/go.mod backend/go.sum backend/internal/infra/config/config.go \
		docker/Dockerfile measure/Dockerfile docker/compose.dev.yaml docker/compose.yaml scripts/compose.playwright.yaml \
		google-emulator/Dockerfile google-emulator/package.json google-emulator/pnpm-lock.yaml \
		site/landing/package.json site/landing/pnpm-lock.yaml \
		web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml \
		.github/renovate/package.json .github/renovate/pnpm-lock.yaml \
		.github/workflows/checks.yml .github/workflows/release.yml; do
		mkdir -p "$WORK/$(dirname "$file")"
		cp "$ROOT/$file" "$WORK/$file"
	done
	ln -s "$ROOT/web/node_modules" "$WORK/web/node_modules"
}

# fingerprint prints a checksum of every file in the copy, and of the
# files pnpm writes when it installs into the linked web/node_modules,
# which find does not follow the link to.
fingerprint() {
	# Inside $(...), where bash stops only on the last command.
	(cd "$WORK" && find . -type f -exec cksum {} + | sort) || return
	for file in web/node_modules/.modules.yaml web/node_modules/.pnpm/lock.yaml; do
		if [ -f "$WORK/$file" ]; then
			cksum "$WORK/$file"
		fi
	done
}

# check runs the copied script, with CHECK_PATH as its PATH if set, then
# fails the test if the run changed any file fingerprint covers: the
# script must never write.
check() {
	local before after
	before=$(fingerprint)
	run env PATH="${CHECK_PATH:-$PATH}" /bin/sh "$WORK/scripts/check-versions.sh"
	after=$(fingerprint)
	[ "$after" = "$before" ]
}

# failed_with passes if the last check failed and printed $1.
failed_with() {
	[ "$status" -eq 1 ]
	[[ "$output" == *"$1"* ]]
}

# replace FILE PATTERN TEXT replaces the first match of the sed PATTERN on
# each line of FILE in the copy, and fails the test if nothing matched.
replace() {
	sed "s|$2|$3|" "$WORK/$1" > "$WORK/$1.new"
	# Not "! cmp": set -e, under which bats runs a test, ignores a negated
	# command.
	cmp -s "$WORK/$1" "$WORK/$1.new" && return 1
	mv "$WORK/$1.new" "$WORK/$1"
}

# set_json FILE VALUE KEY... sets the value under the KEYs in JSON file
# FILE in the copy, e.g. set_json web/package.json 1.0.0 version.
set_json() {
	(cd "$WORK" && "$NODE" -e '
		const fs = require("fs");
		const [file, value, ...keys] = process.argv.slice(1);
		const json = JSON.parse(fs.readFileSync(file, "utf8"));
		const last = keys.pop();
		keys.reduce((object, key) => object[key], json)[last] = value;
		fs.writeFileSync(file, JSON.stringify(json, null, 2) + "\n");' "$@")
}

# set_catalog NAME VALUE sets NAME's entry in web's catalog in the copy.
set_catalog() {
	(cd "$WORK" && "$NODE" -e '
		const fs = require("fs");
		const { parseDocument } = require("./web/node_modules/yaml");
		const file = "web/pnpm-workspace.yaml";
		const doc = parseDocument(fs.readFileSync(file, "utf8"));
		doc.setIn(["catalog", process.argv[1]], process.argv[2]);
		fs.writeFileSync(file, doc.toString());' "$1" "$2")
}

# vite_plus_names VITE replaces the copy's link to web/node_modules with a
# folder of links to what the script reads there, and an installed
# vite-plus whose vite dependency is VITE, or none if VITE is empty; the
# rest of its package.json is the checkout's.
vite_plus_names() {
	rm "$WORK/web/node_modules"
	mkdir -p "$WORK/web/node_modules/vite-plus"
	for entry in .bin yaml; do
		ln -s "$ROOT/web/node_modules/$entry" "$WORK/web/node_modules/$entry"
	done
	"$NODE" -e '
		const fs = require("fs");
		const [from, to, vite] = process.argv.slice(1);
		const json = JSON.parse(fs.readFileSync(from, "utf8"));
		if (vite) json.dependencies.vite = vite;
		else delete json.dependencies.vite;
		fs.writeFileSync(to, JSON.stringify(json, null, 2) + "\n");' \
		"$ROOT/web/node_modules/vite-plus/package.json" \
		"$WORK/web/node_modules/vite-plus/package.json" "$1"
}

@test "the repository's versions agree" {
	check
	[ "$status" -eq 0 ]
	[ -z "$output" ]
}

@test "Go in the golang image differs from go.mod's" {
	replace docker/Dockerfile '^\(FROM --platform=[^ ]* golang:\)[^-@]*' '\11.0.0'
	check
	failed_with "Go differs: docker/Dockerfile's golang image has 1.0.0"
}

@test "a golang image whose tag is its version alone agrees" {
	replace docker/Dockerfile '^\(FROM --platform=[^ ]* golang:[^-@]*\)[^@]*' '\1'
	replace measure/Dockerfile '^\(FROM golang:[^-@]*\)[^@]*' '\1'
	check
	[ "$status" -eq 0 ]
	[ -z "$output" ]
}

@test "a stage that builds the image would run emulated" {
	for platform in "" "--platform=\$TARGETPLATFORM "; do
		replace docker/Dockerfile '^FROM \(--platform=[^ ]* \)\{0,1\}golang:' "FROM ${platform}golang:"
		check
		failed_with "do not fit an image for two processor types:
FROM ${platform}golang:"
	done
}

@test "the image's own stage runs a command" {
	replace docker/Dockerfile '^EXPOSE 8080$' 'RUN ["/usr/local/bin/amplop", "check-health"]'
	check
	failed_with 'do not fit an image for two processor types:
RUN ["/usr/local/bin/amplop", "check-health"]'
}

@test "the image's own stage names a platform" {
	replace docker/Dockerfile '^FROM gcr.io' "FROM --platform=\$BUILDPLATFORM gcr.io"
	check
	failed_with "do not fit an image for two processor types:
FROM --platform=\$BUILDPLATFORM gcr.io"
}

@test "the seeding tool's golang image differs from the Dockerfile's" {
	replace measure/Dockerfile '^FROM golang:[^-@]*' 'FROM golang:1.0.0'
	check
	failed_with "Go differs: docker/Dockerfile has golang:"
	[[ "$output" == *"measure/Dockerfile golang:1.0.0-"* ]]
}

@test "the digest of the seeding tool's golang image differs" {
	replace measure/Dockerfile '^\(FROM golang:[^@]*@sha256:\)[0-9a-f]*' '\11234'
	check
	failed_with "Go differs: docker/Dockerfile has golang:"
	[[ "$output" == *"measure/Dockerfile golang:"*"@sha256:1234."* ]]
}

@test "the seeding tool's image names no golang image" {
	replace measure/Dockerfile '^FROM golang:' 'FROM other:'
	check
	failed_with "measure/Dockerfile no golang image."
}

@test "Go in go.mod differs from the image's" {
	go -C "$WORK/backend" mod edit -go=1.21.0
	check
	failed_with "backend/go.mod has 1.21.0."
}

@test "pnpm in site/landing's package.json differs from web's" {
	set_json site/landing/package.json 0.0.0 devEngines packageManager version
	check
	failed_with "(cd site/landing && pnpm pkg set devEngines.packageManager.version="
}

@test "pnpm in Renovate's package.json may differ from web's" {
	set_json .github/renovate/package.json 0.0.0 devEngines packageManager version
	check
	[ "$status" -eq 0 ]
}

@test "pnpm in web's package.json differs from the others'" {
	set_json web/package.json 0.0.0 devEngines packageManager version
	check
	failed_with "(cd google-emulator && pnpm pkg set devEngines.packageManager.version=0.0.0"
}

@test "the pnpm image may differ from devEngines" {
	replace docker/Dockerfile '^\(FROM --platform=[^ ]* ghcr.io/pnpm/pnpm:\)[^@]*' '\10.0.0'
	replace google-emulator/Dockerfile '^FROM ghcr.io/pnpm/pnpm:[^@]*' 'FROM ghcr.io/pnpm/pnpm:0.0.1'
	check
	[ "$status" -eq 0 ]
}

@test "the vite alias differs from vite-plus" {
	set_catalog vite npm:@voidzero-dev/vite-plus-core@0.0.0
	check
	failed_with "vite is npm:@voidzero-dev/vite-plus-core@0.0.0, but vite-plus"
}

# Since Vite+ 1.7, vite-plus's vite dependency names Vite's version, not
# its own, e.g. 8.3.8001 for vite-plus 1.8.0.
@test "the vite alias is the Vite version vite-plus names" {
	vite_plus_names npm:@voidzero-dev/vite-plus-core@8.3.8001
	set_catalog vite npm:@voidzero-dev/vite-plus-core@8.3.8001
	check
	[ "$status" -eq 0 ]
	[ -z "$output" ]
}

@test "the vite alias differs from the Vite version vite-plus names" {
	vite_plus_names npm:@voidzero-dev/vite-plus-core@8.3.8001
	check
	failed_with "bundles npm:@voidzero-dev/vite-plus-core@8.3.8001"
}

@test "the installed vite-plus names no vite" {
	vite_plus_names ""
	check
	failed_with "web/node_modules/vite-plus/package.json has no vite dependency"
}

@test "the installed vite-plus is not the catalog's" {
	set_catalog vite-plus 0.0.0
	check
	failed_with "the catalog 0.0.0, so the Vite and Vitest it bundles are unknown"
}

@test "vitest differs from the one vite-plus bundles" {
	set_catalog vitest 0.0.0
	check
	failed_with "vitest is 0.0.0, but vite-plus"
}

@test "@vitest/browser-playwright alone differs from vitest" {
	set_catalog @vitest/browser-playwright 0.0.0
	check
	failed_with "catalog has @vitest/browser-playwright 0.0.0, but vitest"
}

@test "Playwright's image differs from the catalog's playwright" {
	replace scripts/compose.playwright.yaml 'playwright:v[^-]*' 'playwright:v0.0.0'
	check
	failed_with "Playwright differs: "
}

@test "@playwright/test differs from playwright" {
	set_catalog @playwright/test 0.0.0
	check
	failed_with "@playwright/test 0.0.0"
}

@test "the Compose files run different PostgreSQL images" {
	replace docker/compose.yaml 'postgres:18[^@]*' 'postgres:0.0-trixie'
	check
	failed_with "PostgreSQL differs: docker/compose.dev.yaml runs postgres:18"
}

@test "PostgreSQL runs under an init process in one Compose file only" {
	replace docker/compose.dev.yaml '^    init: true$' '    init: false'
	check
	failed_with "init is false in docker/compose.dev.yaml, true in docker/compose.yaml"
}

@test "the Compose files run different Meilisearch images" {
	replace docker/compose.yaml 'getmeili/meilisearch:[^@]*' 'getmeili/meilisearch:v0.0.0'
	check
	failed_with "Meilisearch differs: docker/compose.dev.yaml runs"
}

@test "the Compose files give Meilisearch different upgrade options" {
	replace docker/compose.dev.yaml 'MEILI_UPGRADE_DB: "true"' 'MEILI_OTHER: "true"'
	check
	failed_with "MEILI_UPGRADE_DB is missing in docker/compose.dev.yaml, true in docker/compose.yaml"
}

@test "the Compose files give Meilisearch different indexing memory options" {
	replace docker/compose.dev.yaml 'MEILI_EXPERIMENTAL_REDUCE_INDEXING_MEMORY_USAGE: "true"' 'MEILI_OTHER: "true"'
	check
	failed_with "MEILI_EXPERIMENTAL_REDUCE_INDEXING_MEMORY_USAGE is missing in docker/compose.dev.yaml, true in docker/compose.yaml"
}

@test "Meilisearch's data is outside its volume" {
	replace docker/compose.dev.yaml 'meilisearch:/meili_data' 'postgres:/meili_data'
	replace docker/compose.yaml 'meilisearch:/meili_data' 'meilisearch:/data'
	check
	failed_with "Meilisearch's volume at /meili_data is postgres in docker/compose.dev.yaml, not meilisearch"
	failed_with "Meilisearch's volume at /meili_data is missing in docker/compose.yaml, not meilisearch"
}

# A PATH with the other commands the script runs, and without docker.
@test "Docker's CLI is missing" {
	mkdir "$BATS_TEST_TMPDIR/bin"
	for tool in go sed dirname; do
		path=$(command -v "$tool")
		ln -s "$path" "$BATS_TEST_TMPDIR/bin/$tool"
	done
	ln -s "$NODE" "$BATS_TEST_TMPDIR/bin/node"
	CHECK_PATH="$BATS_TEST_TMPDIR/bin" check
	failed_with "docker is missing"
}

@test "the content volume is mounted elsewhere than amplop's folder" {
	replace docker/compose.yaml '- content:.*' '- content:/data'
	check
	failed_with "defaultContentFolder is /var/lib/amplop/content, docker/compose.yaml mounts the content volume at /data"
}

@test "config.go has no default content folder" {
	replace backend/internal/infra/config/config.go 'defaultContentFolder = ' 'contentFolderDefault = '
	check
	failed_with "defaultContentFolder is missing, docker/compose.yaml mounts the content volume at /var/lib/amplop/content"
}

@test "amplop has no content volume" {
	replace docker/compose.yaml '- content:.*' '- other:/data'
	replace docker/compose.yaml '^  content:$' '  other:'
	check
	failed_with "mounts the content volume at nowhere"
}

@test "the operator's file names amplop's digest, which only a release's file does" {
	digest=$(printf '%064d' 0)
	replace docker/compose.yaml '\(amplop:v[0-9.]*\)}' "\\1@sha256:$digest}"
	check
	failed_with "without a digest: only a release's own file names one."
}

@test "the operator's file names amplop at no exact version" {
	for tag in latest v0 v0.1 v0.1.0@sha256:abc; do
		cp "$ROOT/docker/compose.yaml" "$WORK/docker/compose.yaml"
		replace docker/compose.yaml 'amplop:v[0-9.]*}' "amplop:$tag}"
		check
		failed_with "docker/compose.yaml does not name amplop at an exact version."
	done
}

@test "the operator's file links another release's guide" {
	replace docker/compose.yaml '/blob/v[0-9.]*/' '/blob/v9.8.7/'
	check
	failed_with "and links the guide of v9.8.7."
}

@test "the operator's file links the guides of two releases" {
	replace docker/compose.yaml '^name: amplop$' '# https://github.com/akhdanfadh/amplop/blob/v9.8.7/docker/README.md\
&'
	check
	failed_with " v9.8.7."
}

@test "the operator's file links no guide" {
	replace docker/compose.yaml '/docker/README.md' '/docker/OTHER.md'
	check
	failed_with "and links the guide of none."
}

@test "the operator's file builds a service" {
	replace docker/compose.yaml '^    image:' '    build: ..\
&'
	check
	failed_with "docker/compose.yaml builds: amplop caddy meilisearch postgres."
}

@test "two web jobs run the same shard" {
	replace .github/workflows/checks.yml 'WEB_SHARD: 3/3' 'WEB_SHARD: 2/3'
	check
	failed_with "run the shards 1/3 2/3 2/3, not 1/3 2/3 3/3"
}

@test "a shard of the web tests has no job" {
	replace .github/workflows/checks.yml 'WEB_SHARD: \(.\)/3' 'WEB_SHARD: \1/4'
	check
	failed_with "run the shards 1/4 2/4 3/4, not 1/3 2/3 3/3"
}

@test "no web job names a shard" {
	replace .github/workflows/checks.yml 'WEB_SHARD:' 'SHARD:'
	check
	failed_with "No job in .github/workflows/checks.yml sets WEB_SHARD"
}

@test "checks-passed does not need a job" {
	replace .github/workflows/checks.yml ' check-web-3, check-app,' ' check-app,'
	check
	failed_with "does not need: check-web-3."
}

@test "the release's job publish waits for nobody's approval" {
	replace .github/workflows/release.yml '^    environment: release$' '    # no environment'
	check
	failed_with "The job publish in .github/workflows/release.yml has the environment none, so nobody is asked before a release."
}

@test "the release's job publish does not need a job" {
	replace .github/workflows/release.yml 'needs: \[check-release, build\]' 'needs: [check-release]'
	check
	failed_with "The job publish in .github/workflows/release.yml does not need: build."
}
