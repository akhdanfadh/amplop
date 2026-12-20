#!/usr/bin/env bats
# Tests that each rule of check-pnpm-policy.sh still fails on the
# weakening it guards against: every test copies the four projects'
# pnpm-workspace.yaml and package.json files into a temporary git
# repository, changes the copy, and runs the copied script, which reads
# the copy since it starts from its own folder's parent. web/node_modules
# is a link to the checkout's, for yaml, semver, npm-package-arg, and
# web's Node where its packages installed it. Every run must leave the
# copy's files as they were. Needs web's packages installed and git. make
# check-scripts runs it.

load on-failure

setup() {
	# A pipeline fails when any command in it fails, not only its last.
	set -o pipefail

	# A git hook or a rebase -x sets these, which would point the copy's git
	# commands at the real repository.
	unset GIT_DIR GIT_INDEX_FILE GIT_WORK_TREE
	ROOT="$BATS_TEST_DIRNAME/.."
	WORK="$BATS_TEST_TMPDIR/repo"
	# The Node the script runs, as it finds it.
	NODE="$ROOT/web/node_modules/.bin/node"
	if [ ! -x "$NODE" ]; then
		NODE=$(command -v node)
	fi
	mkdir -p "$WORK/scripts"
	cp "$ROOT/scripts/check-pnpm-policy.sh" "$WORK/scripts/"
	for project in web site/landing google-emulator .github/renovate; do
		mkdir -p "$WORK/$project"
		cp "$ROOT/$project/pnpm-workspace.yaml" "$ROOT/$project/package.json" "$WORK/$project/"
	done
	git -C "$WORK" init -q
	git -C "$WORK" add .
	ln -s "$ROOT/web/node_modules" "$WORK/web/node_modules"
}

# project DIR [SETTINGS] adds a pnpm project to the copy and to git: an
# empty package.json, and a pnpm-workspace.yaml holding SETTINGS if
# given.
project() {
	mkdir -p "$WORK/$1"
	printf '{}\n' > "$WORK/$1/package.json"
	if [ -n "${2:-}" ]; then
		printf '%s\n' "$2" > "$WORK/$1/pnpm-workspace.yaml"
	fi
	git -C "$WORK" add "$1"
}

# check runs the copied script, then fails the test if the run changed any
# file in the copy: the script must never write.
check() {
	local before after
	before=$(cd "$WORK" && find . -type f -exec cksum {} + | sort)
	run /bin/sh "$WORK/scripts/check-pnpm-policy.sh"
	after=$(cd "$WORK" && find . -type f -exec cksum {} + | sort)
	[ "$after" = "$before" ]
}

# failed_with passes if the last check failed and printed $1.
failed_with() {
	[ "$status" -eq 1 ]
	[[ "$output" == *"$1"* ]]
}

# set_setting FILE KEY [VALUE...] sets KEY in the copy's FILE. One VALUE
# is read as YAML, e.g. 1440 or false. Several become a list. None
# deletes KEY.
set_setting() {
	(cd "$WORK" && "$NODE" -e '
		const fs = require("fs");
		const { parse, parseDocument } = require("./web/node_modules/yaml");
		const [file, key, ...values] = process.argv.slice(1);
		const doc = parseDocument(fs.readFileSync(file, "utf8"));
		if (values.length === 0) doc.delete(key);
		else if (values.length === 1) doc.set(key, parse(values[0]));
		else doc.set(key, values);
		fs.writeFileSync(file, doc.toString());' "$@")
}

# set_dependency FILE GROUP NAME SPEC sets NAME's entry in GROUP, e.g.
# devDependencies, of package.json FILE in the copy.
set_dependency() {
	(cd "$WORK" && "$NODE" -e '
		const fs = require("fs");
		const [file, group, name, spec] = process.argv.slice(1);
		const json = JSON.parse(fs.readFileSync(file, "utf8"));
		json[group] = { ...json[group], [name]: spec };
		fs.writeFileSync(file, JSON.stringify(json, null, 2) + "\n");' "$@")
}

# set_manifest FILE KEY [JSON] sets KEY of package.json FILE in the copy
# to JSON, or deletes KEY given no JSON.
set_manifest() {
	(cd "$WORK" && "$NODE" -e '
		const fs = require("fs");
		const [file, key, value] = process.argv.slice(1);
		const json = JSON.parse(fs.readFileSync(file, "utf8"));
		if (value === undefined) delete json[key];
		else json[key] = JSON.parse(value);
		fs.writeFileSync(file, JSON.stringify(json, null, 2) + "\n");' "$@")
}

# pnpm_engine VERSION is devEngines naming pnpm VERSION, as JSON.
pnpm_engine() {
	printf '{"packageManager": {"name": "pnpm", "version": "%s", "onFail": "download"}}' "$1"
}

@test "the repository's settings pass" {
	check
	[ "$status" -eq 0 ]
	[ -z "$output" ]
}

@test "a project without the 7-day wait fails" {
	set_setting site/landing/pnpm-workspace.yaml minimumReleaseAge
	check
	failed_with "site/landing/pnpm-workspace.yaml has no minimumReleaseAge"
}

@test "a wait shorter than 7 days fails" {
	set_setting google-emulator/pnpm-workspace.yaml minimumReleaseAge 1440
	check
	failed_with "google-emulator/pnpm-workspace.yaml has minimumReleaseAge 1440"
}

# pnpm reads a quoted number as the number.
@test "a quoted wait shorter than 7 days fails" {
	set_setting google-emulator/pnpm-workspace.yaml minimumReleaseAge '"60"'
	check
	failed_with 'google-emulator/pnpm-workspace.yaml has minimumReleaseAge 60'
}

@test "a wait longer than 7 days passes" {
	set_setting web/pnpm-workspace.yaml minimumReleaseAge 20160
	check
	[ "$status" -eq 0 ]
	[ -z "$output" ]
}

@test "a project that skips both checks for an undated release fails" {
	set_setting site/landing/pnpm-workspace.yaml minimumReleaseAgeIgnoreMissingTime
	check
	failed_with "site/landing/pnpm-workspace.yaml has minimumReleaseAgeIgnoreMissingTime unset"
}

@test "skipping both checks for an undated release fails" {
	set_setting .github/renovate/pnpm-workspace.yaml minimumReleaseAgeIgnoreMissingTime true
	check
	failed_with ".github/renovate/pnpm-workspace.yaml has minimumReleaseAgeIgnoreMissingTime true"
}

@test "a project without the trust policy fails" {
	set_setting .github/renovate/pnpm-workspace.yaml trustPolicy
	check
	failed_with ".github/renovate/pnpm-workspace.yaml has trustPolicy unset"
}

@test "the trust policy switched off fails" {
	set_setting web/pnpm-workspace.yaml trustPolicy off
	check
	failed_with "web/pnpm-workspace.yaml has trustPolicy off"
}

@test "allowing a release younger than the wait as a fallback fails" {
	set_setting site/landing/pnpm-workspace.yaml minimumReleaseAgeStrict false
	check
	failed_with "site/landing/pnpm-workspace.yaml sets minimumReleaseAgeStrict"
}

@test "trusting the lockfile unchecked fails" {
	set_setting google-emulator/pnpm-workspace.yaml trustLockfile true
	check
	failed_with "google-emulator/pnpm-workspace.yaml sets trustLockfile"
}

@test "allowing a dependency's dependency from git or a URL fails" {
	set_setting .github/renovate/pnpm-workspace.yaml blockExoticSubdeps false
	check
	failed_with ".github/renovate/pnpm-workspace.yaml sets blockExoticSubdeps"
}

@test "the trust policy skipped for older releases fails" {
	set_setting web/pnpm-workspace.yaml trustPolicyIgnoreAfter 525600
	check
	failed_with "web/pnpm-workspace.yaml sets trustPolicyIgnoreAfter"
}

# pnpm applies a YAML merge key, which copies a block's settings in.
@test "a setting copied in by a merge key fails" {
	printf 'x-shared: &shared\n  trustLockfile: true\n<<: *shared\n' >> "$WORK/site/landing/pnpm-workspace.yaml"
	check
	failed_with "site/landing/pnpm-workspace.yaml sets trustLockfile"
}

@test "the safe values written out pass" {
	set_setting web/pnpm-workspace.yaml minimumReleaseAgeStrict true
	set_setting web/pnpm-workspace.yaml trustLockfile false
	set_setting web/pnpm-workspace.yaml blockExoticSubdeps true
	check
	[ "$status" -eq 0 ]
	[ -z "$output" ]
}

# The entries vp migrate adds, by name and by scope, after a versioned
# one, which a wrong flag would then name first.
@test "an exemption from the 7-day wait without a version fails" {
	set_setting web/pnpm-workspace.yaml minimumReleaseAgeExclude tsrs@7.1.0-beta.tsrs7 vite-plus "@voidzero-dev/*"
	check
	failed_with "minimumReleaseAgeExclude in web/pnpm-workspace.yaml exempts more than exact versions: vite-plus @voidzero-dev/*"
}

# An entry without an @ past the start is a name alone, even one that
# reads as a version.
@test "an exemption of a name that reads as a version fails" {
	set_setting web/pnpm-workspace.yaml minimumReleaseAgeExclude '["1.2.3"]'
	check
	failed_with "exempts more than exact versions: 1.2.3"
}

# A space before the entry could hide its leading !.
@test "an exemption with a space around it fails" {
	set_setting web/pnpm-workspace.yaml minimumReleaseAgeExclude '[" !vite-plus@1.9.0"]'
	check
	failed_with "exempts more than exact versions:  !vite-plus@1.9.0"
}

# A negated entry exempts every other package at its versions.
@test "a negated exemption fails" {
	set_setting site/landing/pnpm-workspace.yaml minimumReleaseAgeExclude "!astro@7.4.14" astro@7.4.14
	check
	failed_with "exempts more than exact versions: !astro@7.4.14"
}

@test "an exemption of a name pattern at a version fails" {
	set_setting google-emulator/pnpm-workspace.yaml minimumReleaseAgeExclude "@myorg/tool-*@1.2.3" "@myorg/to?l@1.2.3"
	check
	failed_with "exempts more than exact versions: @myorg/tool-*@1.2.3 @myorg/to?l@1.2.3"
}

@test "an exemption of a range or a tag fails" {
	set_setting web/pnpm-workspace.yaml minimumReleaseAgeExclude "vite@^1.0.0" "vite@*" "vite@latest" "oxlint@1.0.0 || 1.x"
	check
	failed_with "exempts more than exact versions: vite@^1.0.0 vite@* vite@latest oxlint@1.0.0 || 1.x"
}

# Renovate joins a second security fix to an entry with ||.
@test "an exemption of exact versions passes" {
	set_setting web/pnpm-workspace.yaml minimumReleaseAgeExclude vite-plus@1.9.0 "@voidzero-dev/vite-plus-core@8.4.0" "oxlint@1.0.0 || 1.0.1"
	check
	[ "$status" -eq 0 ]
	[ -z "$output" ]
}

@test "a trust policy exemption without a version fails" {
	set_setting .github/renovate/pnpm-workspace.yaml trustPolicyExclude "@yarnpkg/libzip@3.2.2" "@yarnpkg/*"
	check
	failed_with "trustPolicyExclude in .github/renovate/pnpm-workspace.yaml exempts more than exact versions: @yarnpkg/*"
}

# Each group with another kind of source outside npm, and a tag.
@test "a dependency in package.json from outside npm fails" {
	set_dependency web/package.json dependencies left-pad "github:x/left-pad#main"
	set_dependency web/package.json devDependencies tool https://x.example/tool.tgz
	set_dependency web/package.json optionalDependencies local file:../local
	set_dependency web/package.json peerDependencies latest-only latest
	check
	failed_with "web has dependencies that are not an npm version range"
	failed_with "package.json dependencies left-pad: github:x/left-pad#main"
	failed_with "package.json devDependencies tool: https://x.example/tool.tgz"
	failed_with "package.json optionalDependencies local: file:../local"
	failed_with "package.json peerDependencies latest-only: latest"
}

@test "a catalog entry from outside npm fails" {
	set_setting web/pnpm-workspace.yaml catalog '{left-pad: "git+https://x.example/left-pad.git"}'
	set_setting web/pnpm-workspace.yaml catalogs '{old: {tool: "link:../tool"}}'
	check
	failed_with "pnpm-workspace.yaml catalog left-pad: git+https://x.example/left-pad.git"
	failed_with "pnpm-workspace.yaml catalogs.old tool: link:../tool"
}

# overrides holds its selectors directly, or under rules.
@test "an override from outside npm fails" {
	set_setting web/pnpm-workspace.yaml overrides '{"a>left-pad": "github:x/left-pad"}'
	set_setting site/landing/pnpm-workspace.yaml overrides '{unused: ignore, rules: {tool: "https://x.example/tool.tgz"}}'
	check
	failed_with "pnpm-workspace.yaml overrides a>left-pad: github:x/left-pad"
	failed_with "pnpm-workspace.yaml overrides tool: https://x.example/tool.tgz"
}

# A key named rules is a package unless it holds the selectors.
@test "an override beside a key named rules fails" {
	set_setting web/pnpm-workspace.yaml overrides '{rules: "1.0.0", left-pad: "github:x/left-pad"}'
	check
	failed_with "pnpm-workspace.yaml overrides left-pad: github:x/left-pad"
}

@test "overrides in packageConfigs fail" {
	set_setting web/pnpm-workspace.yaml packageConfigs '{web: {overrides: {left-pad: "1.0.0"}}}'
	check
	failed_with "web/pnpm-workspace.yaml sets overrides in packageConfigs"
}

@test "a package extension from outside npm fails" {
	set_setting google-emulator/pnpm-workspace.yaml packageExtensions '{react-redux: {dependencies: {left-pad: "github:x/left-pad"}}}'
	check
	failed_with "pnpm-workspace.yaml packageExtensions.react-redux dependencies left-pad: github:x/left-pad"
}

# npm's parser reads what an alias wraps.
@test "an npm alias of another source or of a tag fails" {
	set_dependency web/package.json dependencies wrapped "npm:github:x/y@1.0.0"
	set_dependency web/package.json devDependencies tagged "npm:tool@latest"
	check
	failed_with "package.json dependencies wrapped: npm:github:x/y@1.0.0"
	failed_with "package.json devDependencies tagged: npm:tool@latest"
}

# A range, a catalog of either kind, an npm alias, and an override that
# removes a dependency.
@test "dependencies from npm pass" {
	set_dependency site/landing/package.json dependencies alias "npm:@scope/tool@^1.2.3"
	set_dependency site/landing/package.json devDependencies either "npm:tool@1.2.3 || 2.0.0"
	set_setting site/landing/pnpm-workspace.yaml catalog '{unused: ignore, entries: {a: "1.2.3", b: "*"}}'
	set_setting site/landing/pnpm-workspace.yaml catalogs '{old: {c: "~1.0.0"}}'
	set_setting site/landing/pnpm-workspace.yaml overrides '{a: "catalog:", c: "catalog:old", "x>y": "-"}'
	check
	[ "$status" -eq 0 ]
	[ -z "$output" ]
}

# pnpm 10.15 knows neither setting and installed a 6-day-old release.
@test "a pnpm too old for the settings fails" {
	engine=$(pnpm_engine 10.15.0)
	set_manifest site/landing/package.json devEngines "$engine"
	check
	failed_with "site/landing/package.json lets pnpm 10.15.0 run the install"
}

@test "a pnpm range that allows an old pnpm fails" {
	engine=$(pnpm_engine '>=10.0.0')
	set_manifest web/package.json devEngines "$engine"
	check
	failed_with "web/package.json lets pnpm 10.0.0 run the install"
}

@test "an old pnpm in packageManager fails" {
	set_manifest google-emulator/package.json devEngines
	set_manifest google-emulator/package.json packageManager '"pnpm@10.15.0+sha512.abc"'
	check
	failed_with "google-emulator/package.json lets pnpm 10.15.0 run the install"
}

# With no version named, whichever pnpm a machine has runs the install.
@test "a project that names no pnpm fails" {
	set_manifest .github/renovate/package.json devEngines
	check
	failed_with ".github/renovate/package.json names no pnpm version"
}

@test "a runtime other than node fails" {
	set_manifest web/package.json devEngines "$(printf '{"packageManager": {"name": "pnpm", "version": "12.26.0"}, "runtime": {"name": "deno", "version": "2.9.9"}}')"
	set_manifest site/landing/package.json engines '{"runtime": [{"name": "node"}, {"name": "bun"}]}'
	check
	failed_with "web/package.json names the runtime deno"
	failed_with "site/landing/package.json names the runtime bun"
}

@test "a newer pnpm passes" {
	engine=$(pnpm_engine 12.29.0)
	set_manifest site/landing/package.json devEngines "$engine"
	set_manifest google-emulator/package.json packageManager '"pnpm@12.26.0"'
	check
	[ "$status" -eq 0 ]
	[ -z "$output" ]
}

# Committed without its lockfile, it still installs, with pnpm's defaults.
@test "a package.json without a pnpm-workspace.yaml fails" {
	project site/docs
	check
	failed_with "site/docs/package.json has no pnpm-workspace.yaml beside it"
}

# A member of a workspace has its own package.json and no settings file.
@test "a workspace member fails until the check reads members" {
	set_setting web/pnpm-workspace.yaml packages '["packages/*"]'
	project web/packages/a
	check
	failed_with "web/packages/a/package.json has no pnpm-workspace.yaml beside it"
}

@test "a package.json5 or package.yaml fails" {
	workspace=$(cat "$WORK/web/pnpm-workspace.yaml")
	project tools/demo "$workspace"
	git -C "$WORK" mv tools/demo/package.json tools/demo/package.json5
	project tools/other "$workspace"
	git -C "$WORK" mv tools/other/package.json tools/other/package.yaml
	check
	failed_with "tools/demo/package.json5, which this check does not read"
	failed_with "tools/other/package.yaml, which this check does not read"
}

@test "a project added later is checked" {
	project tools/demo "$(printf 'minimumReleaseAge: 60\ntrustPolicy: no-downgrade')"
	check
	failed_with "tools/demo/pnpm-workspace.yaml has minimumReleaseAge 60"
}

# What CI checks is what is committed, not a local experiment.
@test "a project not added to git is not checked" {
	project tools/demo "minimumReleaseAge: 60"
	git -C "$WORK" rm -q --cached -r tools/demo
	check
	[ "$status" -eq 0 ]
	[ -z "$output" ]
}

@test "a project at the repository's root is checked" {
	project .
	check
	failed_with "package.json has no pnpm-workspace.yaml beside it"
}

@test "a project deleted but not yet staged is not read" {
	rm "$WORK/site/landing/package.json" "$WORK/site/landing/pnpm-workspace.yaml"
	rm "$WORK/google-emulator/package.json"
	check
	[ "$status" -eq 0 ]
	[ -z "$output" ]
}

@test "missing web packages fail" {
	rm "$WORK/web/node_modules"
	mkdir "$WORK/web/node_modules"
	check
	failed_with "web's packages are missing"
}
