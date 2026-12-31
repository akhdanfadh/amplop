#!/bin/sh
# Fails if versions that must move together differ, or two paths that must
# be one, or PostgreSQL's and Meilisearch's settings that must be the same
# in both Compose files, or if a step of the image's build would run
# emulated, or if the operator's file names no exact release of amplop,
# another release's guide, or a build, or if GitHub's web jobs leave test
# files out, checks-passed leaves a job out, or a release could be published
# unasked or with a job red, and prints each problem and how to fix it; never
# edits files.
# Renovate moves Go, pnpm, Playwright, and Meilisearch in one pull request
# each, but Vite+ only in part (.github/renovate.jsonc), and a change by
# hand can miss a place, so the checks hold each upgrade to all its places:
# - Go in docker/Dockerfile's golang image and backend/go.mod
# - the golang image in docker/Dockerfile and measure/Dockerfile
# - pnpm in the devEngines of web's, google-emulator's, and
#   site/landing's package.json
# - Vite+ and the Vite and Vitest it bundles in web/pnpm-workspace.yaml's
#   catalog
# - Playwright's packages in web/pnpm-workspace.yaml's catalog and its
#   image in scripts/compose.playwright.yaml
# - PostgreSQL's image, and Meilisearch's, in both Compose files
# The one path is the content folder's, in config.go and
# docker/compose.yaml. PostgreSQL's setting is its init process;
# Meilisearch's are its upgrade option, its indexing memory option, and the
# volume that holds its data.
# Runs from any folder. Example:
#   scripts/check-versions.sh
set -eu

# An exported CDPATH could send cd to another folder with a scripts/.
CDPATH='' cd "$(dirname "$0")/.."

failed=0

# fail prints its arguments as one problem, a line each.
fail() {
	failed=1
	printf '%s\n' "$@" "" >&2
}

# from_image FILE IMAGE prints IMAGE as Dockerfile FILE's FROM line names
# it, tag and digest included, or nothing if no FROM line names IMAGE.
from_image() {
	# Docker has no command that reads a Dockerfile without building it, so
	# this matches the line:
	# FROM [--platform=<type>] <image>:<tag>[@sha256:<digest>] [AS <stage>]
	sed -n "s|^FROM \(--platform=[^ ]* \)\{0,1\}\($2:[^ ]*\).*|\2|p" "$1"
}

# from_tag FILE IMAGE prints the tag alone of what from_image prints, e.g.
# 1.27.4-trixie for from_tag docker/Dockerfile golang.
from_tag() {
	image=$(from_image "$1" "$2") || return
	printf '%s\n' "$image" | sed 's/^[^:]*://; s/@.*//'
}

# The files are read with the Node that web's packages install, not with
# pnpm: pnpm started in a folder whose devEngines names another pnpm
# downloads that one and writes it into the folder's lockfile, and pnpm
# exec installs web's packages first when they are out of date. On
# GitHub, pnpm/setup installs that Node for the whole machine and web's
# packages without it (pnpm install --no-runtime), so it is the node on
# PATH there.
node=web/node_modules/.bin/node
if [ ! -x "$node" ]; then
	node=node
fi
if [ ! -d web/node_modules/yaml ] || ! command -v "$node" > /dev/null; then
	echo "web's packages are missing. Install them first: cd web && pnpm install" >&2
	exit 1
fi

if ! command -v docker > /dev/null; then
	echo "docker is missing: the checks read the Compose files with docker compose config. Install Docker, or its CLI with the Compose plugin." >&2
	exit 1
fi

# json FILE PATH prints the value at PATH in JSON file FILE, e.g.
# json web/package.json .version.
json() {
	"$node" -p "require('./$1')$2"
}

# Go: the image builds the binary amplop ships, and GitHub's checks test
# with go.mod's version (setup-go reads it), so both name one release.
go_tag=$(from_tag docker/Dockerfile golang)
go_image=${go_tag%%-*}
go_app=$(go -C backend list -m -f '{{.GoVersion}}')
if [ -z "$go_image" ]; then
	fail "docker/Dockerfile has no FROM line for the golang image; this check reads its tag."
elif [ "$go_image" != "$go_app" ]; then
	fail "Go differs: docker/Dockerfile's golang image has $go_image, backend/go.mod has $go_app." \
		"Set backend/go.mod's to the image's:" \
		"  cd backend && go get go@$go_image" \
		"Or change the image's tag and digest in docker/Dockerfile's FROM line to match it."
fi

# Emulation: build-image.sh builds the image for two processor types, and
# BuildKit's image runs a step of the other type under an emulator without a
# word, only slowly. So every stage but the last, which is the image itself,
# runs on the builder's own type, and the last has the target's and runs
# nothing (https://docs.docker.com/build/building/multi-platform/,
# "Cross-compilation").
emulated=$(awk '
	toupper($1) == "FROM" {
		if (stage != "") print stage
		stage = $2 == "--platform=$BUILDPLATFORM" ? "" : $0
		image = $2 ~ /^--platform/ ? $0 "\n" : ""
		last = ""
		next
	}
	toupper($1) == "RUN" { last = last $0 "\n" }
	END { printf "%s%s", image, last }' docker/Dockerfile)
if [ -n "$emulated" ]; then
	fail "These lines of docker/Dockerfile do not fit an image for two processor types:" \
		"$emulated" \
		"Give every FROM but the last --platform=\$BUILDPLATFORM, and the last none; move a RUN of the last stage to an earlier one."
fi

# The seeding tool's image builds the same backend/, so with the same Go.
go_amplop=$(from_image docker/Dockerfile golang)
go_seed=$(from_image measure/Dockerfile golang)
if [ "$go_amplop" != "$go_seed" ]; then
	fail "Go differs: docker/Dockerfile has ${go_amplop:-no golang image}, measure/Dockerfile ${go_seed:-no golang image}." \
		"Give measure/Dockerfile's FROM line docker/Dockerfile's tag and digest."
fi

# pnpm: the three projects name the same pnpm, so one update moves them
# all: amplop's own choice. Renovate's folder is left out: its pnpm is
# in its own lockfile, so it moves with Renovate in one pull request,
# and pnpm switches to each project's own pnpm to write that project's
# lockfile. The Dockerfiles' pnpm image only starts the install, which
# switches to the pnpm devEngines names; each Dockerfile fails if it did
# not.
pnpm_web=$(json web/package.json .devEngines.packageManager.version)
# One line for each place that differs from web's, and its version for
# the message. The install records the new pnpm in the folder's lockfile.
fix=""
versions=""
for place in google-emulator site/landing; do
	version=$(json "$place/package.json" .devEngines.packageManager.version)
	versions="$versions, $place/package.json $version"
	if [ "$version" != "$pnpm_web" ]; then
		fix="$fix
  (cd $place && pnpm pkg set devEngines.packageManager.version=$pnpm_web && pnpm install --lockfile-only)"
	fi
done
if [ -n "$fix" ]; then
	fail "pnpm differs: devEngines.packageManager in web/package.json has $pnpm_web$versions." \
		"Set each to web's, from the repository root:${fix}"
fi

# Vite+: web's catalog names the Vite+ build twice (vite-plus, and the
# vite alias every vite import resolves to) and the Vitest it bundles twice
# (vitest, and the browser provider, which asks for that exact Vitest).
# web/pnpm-workspace.yaml's NOTE says why each import must get them.
# catalog NAME prints NAME's entry in web/pnpm-workspace.yaml's catalog,
# parsed by yaml, a dev package web declares for this check.
catalog() {
	"$node" -e '
		const { parse } = require("./web/node_modules/yaml");
		const text = require("fs").readFileSync("web/pnpm-workspace.yaml", "utf8");
		console.log(parse(text).catalog[process.argv[1]] ?? "missing");' "$1"
}
vite_plus=$(catalog vite-plus)
vite_alias=$(catalog vite)
vitest=$(catalog vitest)
browser_playwright=$(catalog @vitest/browser-playwright)
# The Vite build and the Vitest a Vite+ release bundles are the exact
# versions its package asks for: its own vite alias, which names Vite's
# version since Vite+ 1.7 (vite-plus 1.8.0 asks for
# npm:@voidzero-dev/vite-plus-core@8.3.8001), and vitest. Only an
# installed copy says them without asking the registry.
vite_plus_installed=$(json web/node_modules/vite-plus/package.json .version 2>/dev/null || true)
vite_bundled=$(json web/node_modules/vite-plus/package.json .dependencies.vite 2>/dev/null || true)
vitest_bundled=$(json web/node_modules/vite-plus/package.json .dependencies.vitest 2>/dev/null || true)
# The vite alias and the Vitest the catalog must name: the ones the
# installed vite-plus bundles, or the catalog's own when that install is
# out of date or names no vite.
if [ "$vite_plus_installed" = "$vite_plus" ]; then
	vite_wanted=$vite_bundled
	vitest_wanted=$vitest_bundled
	if [ "$vite_bundled" = undefined ]; then
		vite_wanted=$vite_alias
		fail "web/node_modules/vite-plus/package.json has no vite dependency, so the Vite build it bundles is unknown." \
			"This check reads it there: see which package vite-plus $vite_plus now names for Vite, and read that one instead."
	fi
else
	vite_wanted=$vite_alias
	vitest_wanted=$vitest
	fail "web/node_modules has vite-plus ${vite_plus_installed:-missing}, the catalog $vite_plus, so the Vite and Vitest it bundles are unknown." \
		"Install the catalog's: cd web && pnpm install"
fi
# One line for each catalog entry that differs from vite-plus's.
differs=""
if [ "$vite_alias" != "$vite_wanted" ]; then
	differs="$differs
  vite is $vite_alias, but vite-plus $vite_plus bundles $vite_wanted"
fi
if [ "$vitest" != "$vitest_wanted" ]; then
	differs="$differs
  vitest is $vitest, but vite-plus $vite_plus bundles $vitest_wanted"
fi
if [ -n "$differs" ]; then
	if [ "$browser_playwright" != "$vitest_wanted" ]; then
		differs="$differs
  @vitest/browser-playwright is $browser_playwright, not $vitest_wanted"
	fi
	fail "web/pnpm-workspace.yaml's catalog has vite-plus $vite_plus, but:$differs" \
		"Upgrade Vite+ as one, in web/:" \
		"  pnpm update vite-plus@$vite_plus" \
		"  pnpm exec vp migrate --no-interactive" \
		"then, in pnpm-workspace.yaml, keep only the catalog lines vp migrate changed: delete the minimumReleaseAgeExclude entries it adds, since pnpm's 7-day wait covers the toolchain too, and run pnpm install, which checks every locked version against that wait again."
elif [ "$browser_playwright" != "$vitest_wanted" ]; then
	fail "web/pnpm-workspace.yaml's catalog has @vitest/browser-playwright $browser_playwright, but vitest $vitest_wanted." \
		"Set @vitest/browser-playwright in the catalog to $vitest_wanted."
fi

# Playwright: a version drives only the browsers of its own release, which
# its image holds, and web's two packages are one release.
playwright=$(catalog playwright)
playwright_test=$(catalog @playwright/test)
# Not with --no-interpolate, as Meilisearch's are read below: docker
# compose then refuses --images here, since a variable is no port yet.
playwright_image=$(docker compose -f scripts/compose.playwright.yaml config --images)
# mcr.microsoft.com/playwright:v1.66.0-noble@sha256:<digest> has version 1.66.0.
playwright_tag=${playwright_image%@*}
playwright_tag=${playwright_tag##*:v}
if [ "${playwright_tag%%-*}" != "$playwright" ] || [ "$playwright_test" != "$playwright" ]; then
	fail "Playwright differs: web/pnpm-workspace.yaml's catalog has playwright $playwright and @playwright/test $playwright_test, scripts/compose.playwright.yaml's image ${playwright_tag%%-*}." \
		"Set all three to one version: the two in the catalog, then pnpm install in web/, and the image's tag and digest. This prints the digest:" \
		"  docker buildx imagetools inspect mcr.microsoft.com/playwright:v$playwright-noble"
fi

# PostgreSQL: development runs the image docker/compose.yaml does, under an
# init process as there. The Go tests read both there, so nothing else
# checks docker/compose.dev.yaml's.
# postgres FILE prints, with a | between them, the postgres service's image
# in Compose file FILE and its init, each "missing" if the file has none, as
# Compose itself reads the file. Without interpolation Compose needs none of
# the file's settings.
postgres() {
	config=$(docker compose -f "$1" config --no-interpolate --format json)
	printf '%s' "$config" | "$node" -e '
		let text = "";
		process.stdin.on("data", (chunk) => (text += chunk));
		process.stdin.on("end", () => {
			const service = JSON.parse(text).services.postgres;
			console.log([service?.image, service?.init].map((field) => field ?? "missing").join("|"));
		});'
}
# Assigned before they are split, so that a failure stops the script.
postgres_dev=$(postgres docker/compose.dev.yaml)
postgres_deploy=$(postgres docker/compose.yaml)
IFS='|' read -r dev_image dev_init <<EOF
$postgres_dev
EOF
IFS='|' read -r deploy_image deploy_init <<EOF
$postgres_deploy
EOF
if [ "$dev_image" != "$deploy_image" ]; then
	fail "PostgreSQL differs: docker/compose.dev.yaml runs $dev_image, docker/compose.yaml $deploy_image." \
		"Set both to one tag and digest."
fi
if [ "$dev_init" != "$deploy_init" ]; then
	fail "PostgreSQL's init process differs: init is $dev_init in docker/compose.dev.yaml, $deploy_init in docker/compose.yaml." \
		"Give both files the same line, init: true: without it, a process a killed health check leaves behind can end every connection."
fi

# Meilisearch: development runs the image docker/compose.yaml does, with
# the same upgrade and indexing memory options. The Go tests read all three
# there, so nothing else checks docker/compose.dev.yaml's. In both files
# its data is in the volume meilisearch. At another path each new
# container would start with an empty index, and another volume would
# start empty once, with nothing said. make services-wipe-search and
# docker/README.md also delete the volume by this name.
# meili FILE prints, with a | between them, the meilisearch service's image
# in Compose file FILE, its MEILI_UPGRADE_DB, its
# MEILI_EXPERIMENTAL_REDUCE_INDEXING_MEMORY_USAGE, and the volume at
# /meili_data, where Meilisearch keeps its data, each "missing" if the file
# has none, as Compose itself reads the file. Without interpolation Compose
# needs none of the file's settings.
meili() {
	config=$(docker compose -f "$1" config --no-interpolate --format json)
	printf '%s' "$config" | "$node" -e '
		let text = "";
		process.stdin.on("data", (chunk) => (text += chunk));
		process.stdin.on("end", () => {
			const service = JSON.parse(text).services.meilisearch;
			const data = service.volumes?.find((volume) => volume.target === "/meili_data");
			const { MEILI_UPGRADE_DB: upgrade, MEILI_EXPERIMENTAL_REDUCE_INDEXING_MEMORY_USAGE: memory } = service.environment;
			const fields = [service.image, upgrade, memory, data?.source];
			console.log(fields.map((field) => field ?? "missing").join("|"));
		});'
}
# Assigned before they are split, so that a failure stops the script.
meili_dev=$(meili docker/compose.dev.yaml)
meili_deploy=$(meili docker/compose.yaml)
IFS='|' read -r dev_image dev_option dev_memory dev_volume <<EOF
$meili_dev
EOF
IFS='|' read -r deploy_image deploy_option deploy_memory deploy_volume <<EOF
$meili_deploy
EOF
if [ "$dev_image" != "$deploy_image" ]; then
	fail "Meilisearch differs: docker/compose.dev.yaml runs $dev_image, docker/compose.yaml $deploy_image." \
		"Set both to one tag and digest."
fi
if [ "$dev_option" != "$deploy_option" ]; then
	fail "Meilisearch's upgrade option differs: MEILI_UPGRADE_DB is $dev_option in docker/compose.dev.yaml, $deploy_option in docker/compose.yaml." \
		"Give both files the same line, MEILI_UPGRADE_DB: \"true\": without it, a newer Meilisearch refuses the data an older one wrote."
fi
if [ "$dev_memory" != "$deploy_memory" ]; then
	fail "Meilisearch's indexing memory option differs: MEILI_EXPERIMENTAL_REDUCE_INDEXING_MEMORY_USAGE is $dev_memory in docker/compose.dev.yaml, $deploy_memory in docker/compose.yaml." \
		"Give both files the same line, MEILI_EXPERIMENTAL_REDUCE_INDEXING_MEMORY_USAGE: \"true\": without it, its memory adds up over the members."
fi
for place in "docker/compose.dev.yaml $dev_volume" "docker/compose.yaml $deploy_volume"; do
	if [ "${place#* }" != meilisearch ]; then
		fail "Meilisearch's volume at /meili_data is ${place#* } in ${place%% *}, not meilisearch." \
			"Give the meilisearch service there the volume line - meilisearch:/meili_data. At another path" \
			"the index is lost with the container. Another volume starts empty, and make services-wipe-search" \
			"and docker/README.md delete the volume by this name."
	fi
done

# The content folder: amplop has a default, and docker/compose.yaml mounts
# the content volume there. On another path amplop would start and keep
# members' mail in the container's own disk, which every upgrade throws
# away.
folder=$(sed -n 's|.*defaultContentFolder = "\(.*\)"$|\1|p' backend/internal/infra/config/config.go)
config=$(docker compose -f docker/compose.yaml config --no-interpolate --format json)
mounted=$(printf '%s' "$config" | "$node" -e '
	let text = "";
	process.stdin.on("data", (chunk) => (text += chunk));
	process.stdin.on("end", () => {
		const volumes = JSON.parse(text).services.amplop.volumes ?? [];
		console.log(volumes.find((v) => v.source === "content")?.target ?? "nowhere");
	});')
if [ "$folder" != "$mounted" ]; then
	fail "The content folder differs: config.go's defaultContentFolder is ${folder:-missing}, docker/compose.yaml mounts the content volume at $mounted." \
		"Set both to one path, and docker/Dockerfile's COPY that makes the folder too."
fi

# The operator's file, docker/compose.yaml. It names amplop at one release's
# exact version, and the guide of that same release, both of which the
# release's pull request writes. And it builds nothing: an operator has no
# checkout to build from, and AMPLOP_IMAGE, which the other checks set, hides
# a build from them.
# operators_file prints, of the file in $config, three lines: the version
# of amplop's image, the versions in the guide's addresses, and the
# services that are built, or none for each. The addresses stand in
# comments, which $config lacks, so they come from the file itself.
# Docker has no command that splits an image reference, so a pattern reads
# ${AMPLOP_IMAGE:-<name>:vX.Y.Z}. A digest is refused: it does not exist before
# the build, and scripts/make-release-files.sh writes it into the file a
# release attaches.
operators_file() {
	printf '%s' "$config" | "$node" -e '
		const { readFileSync } = require("node:fs");
		const { services } = JSON.parse(readFileSync(0, "utf8"));
		const image = services.amplop.image ?? "";
		console.log(/^\$\{AMPLOP_IMAGE:-[^:@]+:(v\d+\.\d+\.\d+)\}$/.exec(image)?.[1] ?? "none");
		const text = readFileSync("docker/compose.yaml", "utf8");
		const guides = [...text.matchAll(/\/blob\/([^/]+)\/docker\/README\.md/g)].map((match) => match[1]);
		console.log([...new Set(guides)].join(" ") || "none");
		console.log(Object.keys(services).filter((name) => services[name].build).join(" ") || "none");'
}
# Assigned before it is split, so that a failure stops the script.
operators=$(operators_file)
amplop_version=$(printf '%s\n' "$operators" | sed -n 1p)
guide_version=$(printf '%s\n' "$operators" | sed -n 2p)
built=$(printf '%s\n' "$operators" | sed -n 3p)
if [ "$amplop_version" = none ]; then
	fail "docker/compose.yaml does not name amplop at an exact version." \
		"Write its image as \${AMPLOP_IMAGE:-<name>:vX.Y.Z}, without a digest: only a release's own file names one."
elif [ "$guide_version" != "$amplop_version" ]; then
	fail "docker/compose.yaml runs amplop $amplop_version and links the guide of $guide_version." \
		"Write $amplop_version in the guide's address."
fi
if [ "$built" != none ]; then
	fail "docker/compose.yaml builds: $built." \
		"An operator has no checkout: name a published image. A check sets AMPLOP_IMAGE, and measure/compose.yaml has a build of its own."
fi

# GitHub's web jobs: each runs the shard of the test files its WEB_SHARD
# names, so together they must name every one, 1/n to n/n: the files of a
# shard no job names would run nowhere, with every check green.
# checks-passed must need every other job: it is the one check a pull
# request must pass, so a red job it does not need would not stop a merge.
# github_jobs prints three lines: the shards the jobs name, those as many
# jobs must name, and the jobs checks-passed does not need.
github_jobs() {
	"$node" -e '
		const { parse } = require("./web/node_modules/yaml");
		const { jobs } = parse(require("fs").readFileSync(".github/workflows/checks.yml", "utf8"));
		const { "checks-passed": gate, ...others } = jobs;
		const shards = Object.values(others).flatMap((job) => job.env?.WEB_SHARD ?? []);
		console.log(shards.sort().join(" "));
		console.log(shards.map((_, i) => i + 1 + "/" + shards.length).sort().join(" "));
		console.log(Object.keys(others).filter((name) => !gate.needs.includes(name)).join(" "));'
}
# Assigned before it is split, so that a failure stops the script.
jobs=$(github_jobs)
shards=$(printf '%s\n' "$jobs" | sed -n 1p)
wanted=$(printf '%s\n' "$jobs" | sed -n 2p)
not_needed=$(printf '%s\n' "$jobs" | sed -n 3p)
if [ -z "$shards" ]; then
	fail "No job in .github/workflows/checks.yml sets WEB_SHARD in its env; this check reads the web tests' shards there."
elif [ "$shards" != "$wanted" ]; then
	fail "The web jobs in .github/workflows/checks.yml run the shards $shards, not $wanted, so not every test file runs exactly once." \
		"Set each job's WEB_SHARD, and its name, to one of $wanted."
fi
if [ -n "$not_needed" ]; then
	fail "checks-passed in .github/workflows/checks.yml does not need: $not_needed. A pull request could merge with it red." \
		"Add it to checks-passed's needs."
fi

# The release run: its job publish names and publishes, so it waits for the
# owner in the environment release, and it needs every other job. A red check
# it does not need would not stop the release.
# release_jobs prints two lines: publish's environment, and the jobs it does
# not need.
release_jobs() {
	"$node" -e '
		const { parse } = require("./web/node_modules/yaml");
		const { jobs } = parse(require("fs").readFileSync(".github/workflows/release.yml", "utf8"));
		const { publish, ...others } = jobs;
		console.log(publish?.environment ?? "none");
		console.log(Object.keys(others).filter((name) => !publish?.needs?.includes(name)).join(" "));'
}
# Assigned before it is split, so that a failure stops the script.
jobs=$(release_jobs)
environment=$(printf '%s\n' "$jobs" | sed -n 1p)
not_needed=$(printf '%s\n' "$jobs" | sed -n 2p)
if [ "$environment" != release ]; then
	fail "The job publish in .github/workflows/release.yml has the environment $environment, so nobody is asked before a release." \
		"Give it the line environment: release."
fi
if [ -n "$not_needed" ]; then
	fail "The job publish in .github/workflows/release.yml does not need: $not_needed. A release could be published with it red." \
		"Add it to publish's needs."
fi

exit "$failed"
