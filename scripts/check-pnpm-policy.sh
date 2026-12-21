#!/bin/sh
# Fails if a pnpm project weakens pnpm's 7-day wait or its trust policy,
# or names a dependency by something other than an npm version range,
# and prints each problem and how to fix it; never edits files. pnpm
# installs from a weakened project without an error, and amplop promises
# both protections (CONTRIBUTING.md, "What a green check promises").
# Runs from any folder. Example:
#   scripts/check-pnpm-policy.sh
set -eu

# An exported CDPATH could send cd to another folder with a scripts/.
CDPATH='' cd "$(dirname "$0")/.."

# The shortest wait a project may set before pnpm installs a new release,
# in minutes: 7 days, amplop's own choice (pnpm's default is 1 day).
MINIMUM_RELEASE_AGE=10080

# The oldest pnpm a project may let run its install: the first that
# applies the wait to a Node runtime it downloads, as well as to npm
# packages. An older pnpm ignores settings it does not know, e.g. 10.15
# installed a release 6 days old.
MINIMUM_PNPM=12.26.0

# The files are read with web's Node, for the reason
# scripts/check-versions.sh gives.
node=web/node_modules/.bin/node
if [ ! -x "$node" ]; then
	node=node
fi
# npm-package-arg came last, so a checkout without it predates the others
# too; one pnpm install brings all three.
if [ ! -d web/node_modules/npm-package-arg ] || ! command -v "$node" > /dev/null; then
	echo "web's packages are missing. Install them first: cd web && pnpm install" >&2
	exit 1
fi

# shellcheck disable=SC2016 # Node, not the shell, expands ${...}.
"$node" -e '
	const { execFileSync } = require("child_process");
	const fs = require("fs");
	const path = require("path");
	const { parse } = require("./web/node_modules/yaml");
	const npa = require("./web/node_modules/npm-package-arg");
	const { gte, minVersion, valid } = require("./web/node_modules/semver");
	const [minimum, minimumPnpm] = process.argv.slice(1);

	// fail prints its arguments as one problem, a line each.
	const fail = (...lines) => {
		process.exitCode = 1;
		console.error(lines.join("\n") + "\n");
	};

	// exact tells whether an exemption names one package at exact versions,
	// e.g. webpack@4.47.0 || 5.102.1 (pnpm docs, minimumReleaseAgeExclude).
	const exact = (entry) => {
		// A space before the entry could hide a leading !.
		if (entry !== entry.trim()) return false;

		// pnpm reads the version after the first @ past the start, since an
		// @ in first place opens a scope. A leading ! exempts every other
		// name.
		const at = entry.indexOf("@", 1);
		if (entry.startsWith("!") || at === -1) return false;

		// * or ? in the name exempts every package it matches, added later
		// too.
		const name = entry.slice(0, at);
		if (name.includes("*") || name.includes("?")) return false;

		// valid() is null for a range, a tag, or *.
		return entry.slice(at + 1).split("||").every((version) => valid(version) !== null);
	};

	// fromNpm tells whether a dependency spec is an npm version range,
	// alone or in an npm alias such as npm:@scope/name@^1.2.3, a catalog
	// entry (checked too), or - (an override that removes it).
	const fromNpm = (spec) => {
		// pnpm'"'"'s own forms, which npm'"'"'s parser does not know.
		if (spec === "-" || spec.startsWith("catalog:")) return true;

		// A source in git, at a URL, or in a folder has no npm release
		// record, so pnpm installs it with neither the wait nor the trust
		// policy, and no warning. A tag such as latest moves.
		try {
			const parsed = npa.resolve("dependency", spec);
			const target = parsed.type === "alias" ? parsed.subSpec : parsed;
			return target.type === "range" || target.type === "version";
		} catch {
			// A protocol npm does not know, e.g. link: or jsr:, or an alias of
			// something outside the registry, e.g. npm:github:x/y@1.0.0.
			return false;
		}
	};

	// unwrap returns the map under key when there is one, else map itself.
	// overrides keeps its selectors under rules, and the default catalog its
	// entries under entries, when it also sets an option such as unused
	// (pnpm docs).
	const unwrap = (map, key) => {
		const inner = map?.[key];
		return inner !== null && typeof inner === "object" ? inner : map;
	};

	// pnpmVersions returns the lowest version of each pnpm a package.json
	// names, in devEngines.packageManager or packageManager, e.g.
	// ["12.26.0"]; null for a range that names no version.
	const pnpmVersions = (manifest) => {
		const ranges = [manifest.devEngines?.packageManager ?? []]
			.flat()
			.filter((engine) => engine?.name === "pnpm")
			.map((engine) => String(engine.version ?? "*"));
		if (String(manifest.packageManager ?? "").startsWith("pnpm@")) ranges.push(manifest.packageManager.slice("pnpm@".length));
		return ranges.map((range) => {
			try {
				return minVersion(range)?.version ?? null;
			} catch {
				return null;
			}
		});
	};

	// dependencies lists each dependency in a project'"'"'s package.json and
	// pnpm-workspace.yaml, as ["where name", spec] pairs (pnpm docs,
	// "Dependency resolution" settings).
	const dependencies = (manifest, settings) => {
		const found = [];
		const add = (where, map) => {
			for (const [name, spec] of Object.entries(map ?? {})) found.push([`${where} ${name}`, String(spec)]);
		};
		const groups = ["dependencies", "devDependencies", "optionalDependencies", "peerDependencies"];
		for (const group of groups) add(`package.json ${group}`, manifest[group]);

		add("pnpm-workspace.yaml catalog", unwrap(settings.catalog, "entries"));
		for (const [name, catalog] of Object.entries(settings.catalogs ?? {})) add(`pnpm-workspace.yaml catalogs.${name}`, catalog);
		add("pnpm-workspace.yaml overrides", unwrap(settings.overrides, "rules"));
		for (const [selector, extension] of Object.entries(settings.packageExtensions ?? {})) {
			for (const group of groups) add(`pnpm-workspace.yaml packageExtensions.${selector} ${group}`, extension?.[group]);
		}
		return found;
	};

	// Each of these weakens the wait, the trust policy, or what they cover.
	// Its default is safe, so a file may leave it out or write the default
	// (pnpm docs, "Dependency resolution" settings).
	const switches = {
		minimumReleaseAgeStrict: { safe: true, harm: "installs a release younger than the wait when no older one fits" },
		trustLockfile: { safe: false, harm: "installs the lockfile without checking its versions against the wait and the trust policy" },
		blockExoticSubdeps: { safe: true, harm: "lets a dependency of a dependency come from git or a URL instead of the registry" },
		trustPolicyIgnoreAfter: { safe: undefined, harm: "skips the trust policy for every release older than that many minutes" },
	};

	// Each exemption list, and what to do instead of a broad entry.
	const exemptions = {
		minimumReleaseAgeExclude: "To take one release before its 7 days, exempt its exact version, e.g. vite-plus@1.9.0, under a comment giving the day it turns 7 days old, and drop it that day.",
		trustPolicyExclude: "To take one release with weaker trust evidence, exempt its exact version, e.g. @yarnpkg/libzip@3.2.2, under a comment giving the reason.",
	};

	// committed returns the files of that name that git tracks and the
	// disk still has.
	const committed = (name) =>
		// Tracked files are what CI checks out, unlike a local experiment.
		execFileSync("git", ["ls-files", "-z", `:(glob)**/${name}`], { encoding: "utf8" })
			.split("\0")
			// A file deleted but not yet staged is still tracked.
			.filter((file) => fs.existsSync(file));

	// pnpm installs a project from its package.json, and reads its settings
	// only from a pnpm-workspace.yaml beside it (pnpm docs, "Settings").
	const files = committed("pnpm-workspace.yaml");
	for (const manifest of committed("package.json")) {
		if (files.includes(path.join(path.dirname(manifest), "pnpm-workspace.yaml"))) continue;
		fail(`${manifest} has no pnpm-workspace.yaml beside it, so pnpm installs it with its defaults: a 1-day wait and no trust policy.`,
			"Add one with the minimumReleaseAge, minimumReleaseAgeIgnoreMissingTime, and trustPolicy of web/pnpm-workspace.yaml, and git add it. For a member of a workspace (packages), extend this check to read members.");
	}

	// pnpm also reads a project from these (pnpm docs, "package.json").
	for (const manifest of [...committed("package.json5"), ...committed("package.yaml")]) {
		fail(`pnpm reads ${manifest}, which this check does not read.`, "Use a package.json instead.");
	}

	for (const file of files) {
		// pnpm applies YAML merge keys (<<), which yaml leaves out by default
		// as YAML 1.2 does.
		const settings = parse(fs.readFileSync(file, "utf8"), { merge: true }) ?? {};

		const age = settings.minimumReleaseAge;
		if (age === undefined) {
			fail(`${file} has no minimumReleaseAge.`, `Set minimumReleaseAge: ${minimum} (7 days, in minutes).`);
		} else if (!(age >= Number(minimum))) {
			fail(`${file} has minimumReleaseAge ${age}, below ${minimum} (7 days, in minutes).`,
				`Set it to ${minimum} or more. ${exemptions.minimumReleaseAgeExclude}`);
		}

		if (settings.trustPolicy !== "no-downgrade") {
			fail(`${file} has trustPolicy ${settings.trustPolicy ?? "unset"}.`,
				`Set trustPolicy: no-downgrade. ${exemptions.trustPolicyExclude}`);
		}

		// minimumReleaseAgeIgnoreMissingTime defaults to true, which skips the
		// wait and the trust policy for a release whose registry gives no
		// publish date (pnpm docs, "Dependency resolution" settings).
		if (settings.minimumReleaseAgeIgnoreMissingTime !== false) {
			fail(`${file} has minimumReleaseAgeIgnoreMissingTime ${settings.minimumReleaseAgeIgnoreMissingTime ?? "unset"}.`,
				"Set minimumReleaseAgeIgnoreMissingTime: false, so an install fails on a release its registry does not date.");
		}

		for (const [key, { safe, harm }] of Object.entries(switches)) {
			if (settings[key] === undefined || settings[key] === safe) continue;
			fail(`${file} sets ${key}: ${JSON.stringify(settings[key])}, which ${harm}.`, "Delete the setting.");
		}

		for (const [key, instead] of Object.entries(exemptions)) {
			// amplop exempts only exact versions, its own choice
			// (CONTRIBUTING.md, "Dependency updates"), but each vp migrate run
			// exempts the Vite+ toolchain by name and by scope.
			const broad = (settings[key] ?? []).filter((entry) => !exact(String(entry)));
			if (broad.length === 0) continue;
			fail(`${key} in ${file} exempts more than exact versions: ${broad.join(" ")}`, `Delete those entries. ${instead}`);
		}

		// packageConfigs can set overrides per project, in two forms (pnpm
		// docs, "packageConfigs"); nothing here uses them.
		if (Object.values(settings.packageConfigs ?? {}).some((config) => config?.overrides !== undefined)) {
			fail(`${file} sets overrides in packageConfigs, which this check does not read.`, "Set them in overrides instead.");
		}

		const project = path.dirname(file);
		const manifestFile = path.join(project, "package.json");
		const manifest = fs.existsSync(manifestFile) ? JSON.parse(fs.readFileSync(manifestFile, "utf8")) : {};

		// devEngines.packageManager names the pnpm every install switches to
		// (pnpm docs, "package.json").
		const versions = pnpmVersions(manifest);
		if (fs.existsSync(manifestFile) && versions.length === 0) {
			fail(`${manifestFile} names no pnpm version, so whichever pnpm a machine has runs the install.`,
				`Set devEngines.packageManager to pnpm ${minimumPnpm} or newer, as web/package.json does.`);
		}
		for (const version of versions) {
			if (version !== null && gte(version, minimumPnpm)) continue;
			fail(`${manifestFile} lets pnpm ${version ?? "of any version"} run the install, older than ${minimumPnpm}, which may ignore the wait or the trust policy.`,
				`Set devEngines.packageManager.version to ${minimumPnpm} or newer.`);
		}

		// pnpm applies the wait to a Node runtime it downloads, and promises
		// it for no other, e.g. Deno (pnpm docs, minimumReleaseAge).
		const runtimes = [manifest.devEngines?.runtime ?? [], manifest.engines?.runtime ?? []].flat();
		const others = runtimes.filter((runtime) => runtime?.name !== "node").map((runtime) => runtime?.name);
		if (others.length > 0) {
			fail(`${manifestFile} names the runtime ${others.join(", ")}, which pnpm may download inside the wait.`,
				"Name node, as web/package.json does, or no runtime.");
		}

		const outside = dependencies(manifest, settings).filter(([, spec]) => !fromNpm(spec));
		if (outside.length > 0) {
			fail(`${project} has dependencies that are not an npm version range. One from git, a URL, or a folder gets neither the wait nor the trust policy:`,
				...outside.map(([where, spec]) => `  ${where}: ${spec}`),
				"Name the npm release with a version range instead, such as ^1.2.3.");
		}
	}' "$MINIMUM_RELEASE_AGE" "$MINIMUM_PNPM"
