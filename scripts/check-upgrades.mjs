// Keeps one GitHub issue, labelled `upgrade`, open for each upgrade a
// person makes by hand while a newer version is out:
// - what .github/dependabot.yml skips, at its newest version
// - each major of the npm packages, of the images the Dockerfiles and
//   Compose files pin, of the GitHub Actions in
//   .github/workflows/actions.lock, and of the Go tools the Makefile pins
// - each newer version of the tools the Makefile pins
// A dependency whose minors Dependabot skips, e.g. golang, counts each
// minor as a major. The majors of backend/go.mod's own modules are left
// out: a Go major is a new import path, which no tool here can move. It
// prints
// what it would open, edit, reopen, and close, and writes on GitHub only
// with UPGRADES_WRITE=1, in a run of GitHub's on the default branch.
// Every version is looked up before anything is written, so a failed
// lookup writes nothing.
// The arguments are the Makefile's tool commands as NAME=command, and
// CRANE is the crane command, so run it with make upgrades. It needs gh
// signed in, Go, pnpm, npm, and web's packages. Example:
//   make upgrades
import { execFile } from "node:child_process";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
process.chdir(root);
// yaml, a dev package web declares, as scripts/check-versions.sh reads it.
const { parse, parseDocument } = createRequire(import.meta.url)("../web/node_modules/yaml");
const execFileAsync = promisify(execFile);
// gh issue list returns at most this many issues.
const issueLimit = 1000;

// output runs command with args in folder cwd and returns what it prints.
// An exit code in exitCodes counts as success only when the command
// printed something, e.g. pnpm outdated's 1 with its list; any other
// failure throws, naming the command and what it printed on stderr.
async function output(command, args, { cwd = ".", exitCodes = [] } = {}) {
  try {
    return (await execFileAsync(command, args, { cwd, maxBuffer: 64 << 20 })).stdout;
  } catch (error) {
    if (exitCodes.includes(error.code) && error.stdout.trim()) return error.stdout;
    const detail = error.stderr?.trim() || error.message;
    throw new Error(`${[command, ...args].join(" ")} failed in ${cwd}: ${detail}`);
  }
}

// numbers returns each run of digits in text as a number, e.g. [18, 6]
// for 18.6-trixie.
const numbers = (text) => (text.match(/\d+/g) ?? []).map(Number);
// shape returns text with each run of digits replaced by #, e.g. #.#-trixie
// for 18.6-trixie, so 19.0-trixie has its shape and 19beta4-trixie and
// 18.6-bookworm do not.
const shape = (text) => text.replace(/\d+/g, "#");

// compareNumbers returns a negative number, zero, or a positive number as
// list a is lower than, equal to, or higher than list b, number by number.
function compareNumbers(a, b) {
  for (let i = 0; i < Math.max(a.length, b.length); i++) {
    const difference = (a[i] ?? -1) - (b[i] ?? -1);
    if (difference !== 0) return difference;
  }
  return 0;
}

// comparePrerelease compares two semver prereleases, e.g. beta.5 and rc.1,
// as semver's precedence rule 11 does: identifier by identifier, numbers
// as numbers and below text, text in ASCII order, and a shorter list
// lower when the rest is equal.
function comparePrerelease(a, b) {
  const [left, right] = [a.split("."), b.split(".")];
  for (let i = 0; i < Math.max(left.length, right.length); i++) {
    if (left[i] === undefined) return -1;
    if (right[i] === undefined) return 1;
    // Semver's numeric identifier: digits only.
    const [leftNumber, rightNumber] = [/^\d+$/.test(left[i]), /^\d+$/.test(right[i])];
    if (leftNumber && rightNumber && left[i] !== right[i])
      return Number(left[i]) - Number(right[i]);
    if (leftNumber !== rightNumber) return leftNumber ? -1 : 1;
    if (left[i] !== right[i]) return left[i] < right[i] ? -1 : 1;
  }
  return 0;
}

// compare returns a negative number, zero, or a positive number as version
// a is older than, as new as, or newer than b. A version is semver, with
// or without a v, or an image tag of one shape. What follows the first -
// is a prerelease, older than its release, or, in a tag, a variant both
// share, e.g. -trixie.
function compare(a, b) {
  const [coreA, preA] = splitPrerelease(a);
  const [coreB, preB] = splitPrerelease(b);
  if (compareNumbers(numbers(coreA), numbers(coreB)) !== 0) {
    return compareNumbers(numbers(coreA), numbers(coreB));
  }
  if (preA === undefined || preB === undefined) return (preA === undefined) - (preB === undefined);
  return comparePrerelease(preA, preB);
}

// splitPrerelease returns version's part before the first - and the part
// after it, undefined when it has none.
function splitPrerelease(version) {
  const dash = version.indexOf("-");
  return dash < 0 ? [version, undefined] : [version.slice(0, dash), version.slice(dash + 1)];
}

// prerelease returns version's prerelease, what follows its first -, or
// undefined when it has none. What follows the first - in pinned as well
// is a variant both share in an image tag, e.g. trixie in 18.6.0-trixie,
// not a prerelease.
function prerelease(version, pinned) {
  const part = splitPrerelease(version)[1];
  return part === splitPrerelease(pinned)[1] ? undefined : part;
}

// line returns the first numbers of a version, as many as parts: its
// release line, the major for 1, e.g. [19] for 19.0-trixie, or the major
// and minor for 2.
const line = (version, parts) => numbers(version).slice(0, parts);

// Dependabot's settings: the folders it reads and what it skips.
const dependabotPath = ".github/dependabot.yml";
const dependabotText = readFileSync(dependabotPath, "utf8");
const dependabot = parseDocument(dependabotText);
// lineAt returns the line number of the character at offset in
// .github/dependabot.yml.
const lineAt = (offset) => dependabotText.slice(0, offset).split("\n").length;
// The lines of the file's first paragraph, which says why majors are left
// to a person.
const headerLines = [1, dependabotText.split("\n").findIndex((text) => text.trim() === "#")];

// Each folder Dependabot reads, and the files there it reads images from.
const npmFolders = [];
const imageFiles = [];
// Each skip: a comment in an ignore list and the entries under it, keyed
// by its first entry's name; that entry's version names the issue, and
// the rest move with it.
const skips = new Map();
// Every skipped name, left out of the majors: its skip has an issue.
const skipped = new Set();
// The names whose minors Dependabot skips, e.g. golang: each minor is a
// major for them.
const minorsSkipped = new Set();
for (const update of dependabot.get("updates").items) {
  const ecosystem = update.get("package-ecosystem");
  const folder = update.get("directory").replace(/^\//, "") || ".";
  if (ecosystem === "npm") npmFolders.push(folder);
  if (ecosystem === "docker") imageFiles.push(join(folder, "Dockerfile"));
  if (ecosystem === "docker-compose") imageFiles.push(join(folder, "compose.yaml"));
  // The skip the entries below join, and whether they extend its lines:
  // a skip repeated in another folder keeps its first folder's.
  let open;
  const ignore = update.get("ignore");
  for (const [index, entry] of (ignore?.items ?? []).entries()) {
    const name = entry.get("dependency-name");
    const at = lineAt(entry.range[0]);
    // yaml gives a comment above a list's first item to the list.
    const comment = entry.commentBefore ?? (index === 0 ? ignore.commentBefore : undefined);
    // An entry with update-types skips some updates only, e.g. majors,
    // which the majors below cover.
    const updateTypes = entry.get("update-types")?.toJSON();
    if (updateTypes) {
      if (updateTypes.includes("version-update:semver-minor")) minorsSkipped.add(name);
      open = undefined;
      continue;
    }
    if (comment) {
      const first = at - comment.split("\n").length;
      const skip = skips.get(name) ?? { name, ecosystem, folder, members: [], lines: [first, at] };
      open = { skip, own: !skips.has(name) };
      skips.set(name, skip);
    } else if (!open) {
      throw new Error(
        `${dependabotPath} line ${at}: ${name} has no comment above it and follows no skip. Give it a comment saying why it is skipped, or move it under the skip it moves with.`,
      );
    } else if (open.own) {
      open.skip.lines[1] = at;
    }
    if (!open.skip.members.includes(name)) open.skip.members.push(name);
    skipped.add(name);
  }
}

// local says whether an image is built here (amplop*), so no registry has
// it; Dependabot's settings skip each such image too.
const local = (name) => name.startsWith("amplop");

// dependabotName returns an image's name as Dependabot writes it, without
// the registry, e.g. pnpm/pnpm for ghcr.io/pnpm/pnpm.
function dependabotName(image) {
  const [first, ...rest] = image.split("/");
  const registry =
    rest.length > 0 && (first.includes(".") || first.includes(":") || first === "localhost");
  return registry ? rest.join("/") : image;
}

// majorParts returns how many of a version's first numbers make its
// release line for the dependency name: 2 when Dependabot skips its
// minors, else 1.
const majorParts = (name) => (minorsSkipped.has(name) ? 2 : 1);

// imageRefs returns the image references in a Dockerfile's FROM lines or
// a Compose file's services. A reference built from a variable is
// skipped: only amplop's own images use one.
function imageRefs(file) {
  const text = readFileSync(file, "utf8");
  if (file.endsWith("compose.yaml")) {
    return Object.values(parse(text).services ?? {})
      .map((service) => service.image)
      .filter((image) => image && !image.includes("${"));
  }
  return text
    .split("\n")
    .filter((text) => text.startsWith("FROM "))
    .map((text) => text.split(" ").filter((word) => word && !word.startsWith("--"))[1]);
}

// Each image the files pin by tag, with the files that pin it. A FROM
// line naming an earlier stage has no tag.
const images = new Map();
for (const file of imageFiles) {
  for (const ref of imageRefs(file)) {
    const withoutDigest = ref.split("@")[0];
    const colon = withoutDigest.lastIndexOf(":");
    if (colon <= withoutDigest.lastIndexOf("/")) continue;
    const name = withoutDigest.slice(0, colon);
    if (local(dependabotName(name))) continue;
    const image = images.get(name) ?? { name, tag: withoutDigest.slice(colon + 1), files: [] };
    image.files.push(file);
    images.set(name, image);
  }
}

// newestTag returns the newest of an image's tags with the shape of tag,
// or tag itself if none is newer.
// NOTE: An image that stops publishing tag's shape, e.g. no -trixie tag
// once Debian moves on, makes this quiet: no issue and no failure. crane
// lists tags without dates, and other shapes' numbers do not compare
// (a Windows tag carries a year), so nothing here can tell; CONTRIBUTING.md,
// "Dependency updates", says when to check by hand.
async function newestTag(name, tag) {
  const [command, ...args] = (process.env.CRANE ?? "").split(" ");
  if (!command) throw new Error("CRANE is not set. Run this with make upgrades, which sets it.");
  const tags = (await output(command, [...args, "ls", name])).split("\n");
  return tags
    .filter((candidate) => shape(candidate) === shape(tag))
    .reduce(
      (newest, candidate) =>
        compareNumbers(numbers(candidate), numbers(newest)) > 0 ? candidate : newest,
      tag,
    );
}

// The repository's address, for the links in an issue, and its default
// branch, the only one a run writes from.
const repository = JSON.parse(
  await output("gh", ["repo", "view", "--json", "url,defaultBranchRef"]),
);
const dependabotURL = `${repository.url}/blob/HEAD/${dependabotPath}`;
const defaultBranch = repository.defaultBranchRef.name;
// A hand run of the weekly workflow from another branch, e.g. to try a
// change to it, must not edit the issues dev's runs keep.
const write = process.env.UPGRADES_WRITE === "1" && process.env.GITHUB_REF_NAME === defaultBranch;
if (process.env.UPGRADES_WRITE === "1" && !write) {
  console.log(
    `UPGRADES_WRITE=1 writes only in GitHub's run on ${defaultBranch}, and this run is on ${process.env.GITHUB_REF_NAME || "no GitHub branch"}: a dry run.`,
  );
}

// skipKey returns the key of a skip's issue: its entries' names, sorted,
// so reordering the entries in .github/dependabot.yml keeps the issue.
const skipKey = (skip) => [...skip.members].sort().join(",");

// skipWhy returns the line of an issue that links the reason for skip.
function skipWhy(skip) {
  const others = skip.members.filter((name) => name !== skip.name);
  const verb = others.length === 1 ? "moves" : "move";
  const moves = others.length > 0 ? ` ${others.join(", ")} ${verb} with it.` : "";
  return `Dependabot skips it: [why](${dependabotURL}#L${skip.lines[0]}-L${skip.lines[1]}).${moves}`;
}

// majorWhy returns the line of an issue that links why Dependabot leaves
// majors to a person.
function majorWhy() {
  return `Dependabot leaves majors to a person: [why](${dependabotURL}#L${headerLines[0]}-L${headerLines[1]}).`;
}

// Each upgrade found, keyed by its issue's marker. An item has the name
// and pinned version its title shows, where the version is pinned, the
// newest, what to do, and why a person does it. A key starting major:
// names a release line, e.g. major:postgres:19.
const items = new Map();

// The images: a skipped one's newest tag, and every other one's major.
const imageLookups = [...images.values()].map(async ({ name, tag, files }) => {
  const where = files.join(", ");
  const how = `Set ${name}'s tag in ${where} to the newest, with its digest (Dockerfile's comment says how to read one), then run make lint, which names any place that must follow.`;
  const skip = skips.get(dependabotName(name));
  if (skip) {
    // pnpm's image carries pnpm's own version, and devEngines in the three
    // package.json files must name the same; npm has each pnpm release.
    const newest =
      skip.name === "pnpm/pnpm"
        ? JSON.parse(await output("npm", ["view", "pnpm", "version", "--json"]))
        : await newestTag(name, tag);
    if (compare(newest, tag) > 0) {
      items.set(skipKey(skip), {
        key: skipKey(skip),
        members: skip.members,
        name,
        pinned: tag,
        newest,
        where,
        how,
        why: skipWhy(skip),
      });
    }
    return;
  }
  // A tag with no number, e.g. distroless's nonroot, has no newer version
  // to find: Dependabot's digest updates are all it gets.
  if (numbers(tag).length === 0) return;
  const newest = await newestTag(name, tag);
  const parts = majorParts(dependabotName(name));
  if (compareNumbers(line(newest, parts), line(tag, parts)) > 0) {
    const key = `major:${dependabotName(name)}:${line(newest, parts).join(".")}`;
    items.set(key, { key, name, pinned: tag, newest, where, how, why: majorWhy() });
  }
});

// catalogEntry returns the version a pnpm catalog spec resolves to in the
// folder's pnpm-workspace.yaml, e.g. 1.6.0 for catalog: in web.
function catalogEntry(workspace, name, spec) {
  const catalog =
    spec === "catalog:" ? workspace.catalog : workspace.catalogs?.[spec.slice("catalog:".length)];
  return catalog?.[name];
}

// npmOutdated returns each outdated package of an npm folder, from pnpm
// outdated, which reads the lockfile and exits 1 when it lists any, with
// the name it is judged by and the file that pins it.
async function npmOutdated(folder) {
  const outdated = JSON.parse(
    (await output("pnpm", ["outdated", "--format", "json"], { cwd: folder, exitCodes: [1] })) ||
      "{}",
  );
  const manifest = JSON.parse(readFileSync(join(folder, "package.json"), "utf8"));
  let workspace = {};
  try {
    workspace = parse(readFileSync(join(folder, "pnpm-workspace.yaml"), "utf8")) ?? {};
  } catch (error) {
    if (error.code !== "ENOENT") throw error;
  }
  // Where each package is pinned, by the name pnpm outdated lists: a
  // package installed under an alias, e.g. web's vite as
  // npm:@voidzero-dev/vite-plus-core@1.6.0, is listed under its own name,
  // but judged by the alias, whose versions it follows.
  const pinned = new Map();
  for (const [name, spec] of Object.entries({
    ...manifest.dependencies,
    ...manifest.devDependencies,
  })) {
    const resolved = spec.startsWith("catalog:") ? catalogEntry(workspace, name, spec) : spec;
    const where = join(
      folder,
      spec.startsWith("catalog:") ? "pnpm-workspace.yaml" : "package.json",
    );
    const listed = resolved?.startsWith("npm:")
      ? resolved.slice(4, resolved.lastIndexOf("@"))
      : name;
    pinned.set(listed, { name, where });
  }
  return Object.entries(outdated).map(([listed, { current, latest }]) => ({
    folder,
    current,
    latest,
    ...(pinned.get(listed) ?? { name: listed, where: join(folder, "package.json") }),
  }));
}

// npmItems adds the npm packages' items, from every folder's outdated
// packages in npmFolders' order, so an upgrade due in two folders, a
// major or a skip repeated there, lists both, each with its own step.
function npmItems(outdatedByFolder) {
  for (const { folder, name, where, current, latest } of outdatedByFolder.flat()) {
    const skip = skips.get(name);
    let key, why, members;
    if (skip?.ecosystem === "npm") {
      if (compare(latest, current) <= 0) continue;
      [key, why, members] = [skipKey(skip), skipWhy(skip), skip.members];
    } else if (!skipped.has(name)) {
      const parts = majorParts(name);
      if (compareNumbers(line(latest, parts), line(current, parts)) <= 0) continue;
      [key, why] = [`major:${name}:${line(latest, parts).join(".")}`, majorWhy()];
    } else {
      continue;
    }
    const step = `In ${folder}: pnpm update ${name}@${latest}.`;
    const item = items.get(key);
    if (item) {
      item.where += `, ${where}`;
      item.steps.push(step);
    } else {
      items.set(key, {
        key,
        members,
        name,
        pinned: current,
        newest: latest,
        where,
        steps: [step],
        why,
      });
    }
  }
  for (const item of items.values()) {
    if (item.steps) {
      item.how = `${item.steps.join(" ")} Then run make lint, which names any place that must follow.`;
    }
  }
}

// goLatest returns a Go module's latest version.
async function goLatest(module) {
  return JSON.parse(await output("go", ["list", "-m", "-json", `${module}@latest`])).Version;
}

// goNextMajor returns the latest version of a Go module's next major, or
// undefined when Go finds none: no such version yet, or only tags whose
// go.mod lacks the /vN path, which Go refuses to use as that major, e.g.
// oasdiff's v2 betas.
async function goNextMajor(module) {
  try {
    return await goLatest(module);
  } catch (error) {
    const none = ["no matching versions", "go.mod has non-.../v"];
    if (none.some((text) => error.message.includes(text))) return undefined;
    throw error;
  }
}

// The Makefile's tools, each given as NAME=command, e.g.
// SQLC=go -C backend run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1 or
// BATS=npx --yes bats@1.13.0: the word with an @ after its first
// character is the package and its version.
const toolLookups = process.argv.slice(2).map(async (argument) => {
  const variable = argument.slice(0, argument.indexOf("="));
  const words = argument.slice(variable.length + 1).split(" ");
  const pinnedWord = words.find((word) => word.lastIndexOf("@") > 0);
  if (!variable || !pinnedWord)
    throw new Error(`${argument} is not NAME=command with a package@version in it.`);
  const at = pinnedWord.lastIndexOf("@");
  const [path, pinned] = [pinnedWord.slice(0, at), pinnedWord.slice(at + 1)];
  const name = path.split("/").pop();
  const tool = (key, newest, pkg) => ({
    key,
    name,
    pinned,
    newest,
    where: `the Makefile's ${variable}`,
    how: `Set ${variable} in the Makefile to ${pkg}@${newest}, then run the make targets that use it.`,
    why: "Dependabot does not read the Makefile.",
  });
  let newest;
  if (words[0] === "npx") {
    newest = JSON.parse(await output("npm", ["view", path, "version", "--json"]));
  } else {
    // Each Go tool here is its module's root package or <module>/cmd/<name>.
    const module = path.split("/cmd/")[0];
    // A Go major is another module, <module>/vN, which @latest of this
    // one never names: ask for the next one too.
    const major = Math.max(numbers(pinned)[0] ?? 0, 1);
    const base = module.endsWith(`/v${major}`) ? module.slice(0, -`/v${major}`.length) : module;
    const nextModule = `${base}/v${major + 1}`;
    const [latest, nextLatest] = await Promise.all([goLatest(module), goNextMajor(nextModule)]);
    newest = latest;
    // Go's @latest names a prerelease only when the module has no release.
    if (nextLatest && splitPrerelease(nextLatest)[1] === undefined) {
      const key = `major:${name}:${major + 1}`;
      items.set(key, tool(key, nextLatest, nextModule + path.slice(module.length)));
    }
  }
  if (compare(newest, pinned) > 0) {
    items.set(`tool:${name}`, tool(`tool:${name}`, newest, path));
  }
});

// The GitHub Actions the workflows use, as gh actions-lock pins them, e.g.
// actions/checkout@v7.0.1: each one's highest release, and its major.
// GitHub's "latest" release is a flag a maintainer sets, not the highest
// version (actions/cache published v5.1.0 after v6.1.0), so the list is
// read, without drafts and prereleases. A repository with no release
// has no major to announce.
const actionsLock = ".github/workflows/actions.lock";
const actions = new Map();
for (const pinned of Object.keys(parse(readFileSync(actionsLock, "utf8")).dependencies ?? {})) {
  const [path, version] = [
    pinned.slice(0, pinned.lastIndexOf("@")),
    pinned.slice(pinned.lastIndexOf("@") + 1),
  ];
  // owner/repo, without the folder of an action that lives in one.
  const repo = path.split("/").slice(0, 2).join("/");
  if (!actions.has(repo)) actions.set(repo, version);
}
const actionLookups = [...actions].map(async ([repo, version]) => {
  const releases = JSON.parse(
    await output("gh", [
      "release",
      "list",
      "-R",
      repo,
      "--exclude-drafts",
      "--exclude-pre-releases",
      "--json",
      "tagName",
      "-L",
      "100",
    ]),
  );
  // A tag with no number, or a prerelease's, is no release version.
  const newest = releases
    .map((release) => release.tagName)
    .filter((tag) => numbers(tag).length > 0 && splitPrerelease(tag)[1] === undefined)
    .reduce((highest, tag) => (highest && compare(highest, tag) >= 0 ? highest : tag), undefined);
  if (!newest || compareNumbers(line(newest, 1), line(version, 1)) <= 0) return;
  const key = `major:${repo}:${line(newest, 1)}`;
  items.set(key, {
    key,
    name: repo,
    pinned: version,
    newest,
    where: `.github/workflows (${actionsLock})`,
    how: `Set the workflows' uses of ${repo} to ${newest}, read its release notes for what changed, then run gh actions-lock, which pins the new version.`,
    why: majorWhy(),
  });
});

// The issues this run keeps, read while the versions are looked up: those
// GitHub's Actions app wrote, which the weekly run's token writes as, so a
// renamed or deleted label loses none.
const [issueList, , outdatedByFolder] = await Promise.all([
  output("gh", [
    "issue",
    "list",
    "--app",
    "github-actions",
    "--state",
    "all",
    "--limit",
    String(issueLimit),
    "--json",
    "number,title,body,state,stateReason",
  ]),
  Promise.all(imageLookups),
  Promise.all(npmFolders.map(npmOutdated)),
  Promise.all(toolLookups),
  Promise.all(actionLookups),
]);
npmItems(outdatedByFolder);

// marker returns the value of an issue body's hidden line
// <!-- name:value -->, or undefined if it has none. A body edited on
// GitHub's page comes back with CRLF line ends.
function marker(body, name) {
  const start = `<!-- ${name}:`;
  const found = body.split(/\r?\n/).find((text) => text.startsWith(start) && text.endsWith(" -->"));
  return found?.slice(start.length, -" -->".length);
}

const listed = JSON.parse(issueList);
if (listed.length >= issueLimit) {
  throw new Error(
    `gh issue list returned ${listed.length} issues GitHub's Actions app wrote, its limit, so some upgrade issues may be missing. Raise issueLimit in scripts/check-upgrades.mjs.`,
  );
}

// itemOf returns the item an issue's key belongs to: the item with that
// key, or a skip's that shares an entry's name with it, so a skip that
// gains or loses an entry in .github/dependabot.yml keeps its issue.
function itemOf(key) {
  if (items.has(key)) return items.get(key);
  if (key.startsWith("major:") || key.startsWith("tool:")) return undefined;
  const names = key.split(",");
  return [...items.values()].find((item) => item.members?.some((name) => names.includes(name)));
}

// The issues of each item, by its key, newest first, and the open issues
// no item has any more.
const issuesByItem = new Map();
const unmatched = [];
for (const issue of listed.sort((a, b) => b.number - a.number)) {
  const key = marker(issue.body, "upgrade");
  if (!key) continue;
  const found = {
    ...issue,
    key,
    newest: marker(issue.body, "newest"),
    pinned: marker(issue.body, "pinned"),
    where: marker(issue.body, "where"),
  };
  const item = itemOf(key);
  if (item) issuesByItem.set(item.key, [...(issuesByItem.get(item.key) ?? []), found]);
  else if (found.state === "OPEN") unmatched.push(found);
}

// title and body return what an item's issue says.
const title = (item) => `Upgrade ${item.name}: ${item.pinned} → ${item.newest}`;
function body(item) {
  const until = item.key.startsWith("major:")
    ? `for ${item.name} ${item.key.split(":").pop()}`
    : prerelease(item.newest, item.pinned) !== undefined
      ? `until any version newer than ${item.newest}`
      : `until a release past ${line(item.newest, 2).join(".")}`;
  const silenced = `closed as not planned or as a duplicate it stays closed ${until}`;
  return [
    `<!-- upgrade:${item.key} -->`,
    `<!-- newest:${item.newest} -->`,
    `<!-- pinned:${item.pinned} -->`,
    `<!-- where:${item.where} -->`,
    `${item.name} is pinned at ${item.pinned} in ${item.where}; the newest release is ${item.newest}.`,
    "",
    item.how,
    "",
    item.why,
    "",
    `The weekly run (make upgrades) keeps this issue: it closes it once the upgrade is made, and ${silenced}. It rewrites this text when the versions or the places change, so notes go in comments.`,
  ].join("\n");
}

// silenced says whether an issue a person closed as not planned or as a
// duplicate still holds for item: a major's for its whole release line,
// which its key names; any other's until the newest version's first two
// numbers pass the ones it named, e.g. v1.60.0 after v1.59.0, not
// v1.59.3, or, when it named a prerelease, until any newer version, e.g.
// 1.0.0 after 1.0.0-rc.1.7.
function silenced(issue, item) {
  if (issue.state !== "CLOSED" || !["NOT_PLANNED", "DUPLICATE"].includes(issue.stateReason)) {
    return false;
  }
  if (item.key.startsWith("major:")) return true;
  if (issue.newest === undefined) return false;
  if (prerelease(issue.newest, item.pinned) !== undefined) {
    return compare(item.newest, issue.newest) <= 0;
  }
  return compareNumbers(line(item.newest, 2), line(issue.newest, 2)) <= 0;
}

// The changes on GitHub, each printed, and run only when writing. Items in
// order of their titles, as lookups end in any order.
const changes = [];
const edit = (issue, item) => [
  `edit #${issue.number}: ${title(item)}`,
  ["issue", "edit", String(issue.number), "--title", title(item), "--body", body(item)],
];
for (const item of [...items.values()].sort((a, b) => title(a).localeCompare(title(b)))) {
  const issues = issuesByItem.get(item.key) ?? [];
  // The newest open issue, else the newest closed one.
  const issue = issues.find((candidate) => candidate.state === "OPEN") ?? issues[0];
  if (!issue) {
    changes.push([
      `open: ${title(item)}`,
      ["issue", "create", "--title", title(item), "--body", body(item), "--label", "upgrade"],
    ]);
  } else if (issue.state === "OPEN") {
    // A title or body a person edited stays until a marker differs: the
    // skip's entries, the newest or pinned version, or where the upgrade
    // is due.
    if (
      issue.key !== item.key ||
      issue.newest !== item.newest ||
      issue.pinned !== item.pinned ||
      issue.where !== item.where
    ) {
      changes.push(edit(issue, item));
    }
  } else if (silenced(issue, item)) {
    console.log(`stays closed, not planned: #${issue.number} ${issue.title}`);
  } else {
    changes.push([
      `reopen #${issue.number}: ${title(item)}`,
      ["issue", "reopen", String(issue.number)],
    ]);
    changes.push(edit(issue, item));
  }
}
for (const issues of issuesByItem.values()) {
  const [kept, ...duplicates] = issues.filter((issue) => issue.state === "OPEN");
  for (const duplicate of duplicates) {
    changes.push([
      `close #${duplicate.number}, a duplicate of #${kept.number}: ${duplicate.title}`,
      ["issue", "close", String(duplicate.number), "--duplicate-of", String(kept.number)],
    ]);
  }
}
for (const issue of unmatched) {
  const comment =
    "The weekly run finds this upgrade made, or a newer one with an issue of its own.";
  changes.push([
    `close #${issue.number}: ${issue.title}`,
    ["issue", "close", String(issue.number), "--reason", "completed", "--comment", comment],
  ]);
}

for (const [summary] of changes) console.log(summary);
if (changes.length === 0) console.log("Nothing to open, edit, reopen, or close.");
if (!write) {
  if (changes.length > 0) console.log("Dry run: nothing written.");
} else if (changes.length > 0) {
  // --force sets the label's color and text when the label exists, where
  // create alone would fail.
  await output("gh", [
    "label",
    "create",
    "upgrade",
    "--force",
    "--color",
    "0e8a16",
    "--description",
    "A newer version to upgrade to by hand; the weekly run keeps it",
  ]);
  // One at a time, in order: a reopen comes before its edit.
  for (const [, args] of changes) await output("gh", args);
}
