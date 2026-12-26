#!/usr/bin/env bash
# Builds the demo into site/demo/dist: amplop's web app at the commit in
# PINNED_COMMIT, patched by app.patch to start the fake API in src/ before
# the app, laid out for the amplop-demo Worker (wrangler.jsonc), which
# serves it at /demo/. Needs git, Node, npx, and the npm registry, and
# refuses a commit that is not on amplop's dev branch.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
commit="$(tr -d '[:space:]' <"$here/PINNED_COMMIT")"
work="$here/.build"
out="$here/dist"
repo="$(git -C "$here" rev-parse --show-toplevel)"

# 1. Accept only a full commit hash, which git reads as nothing else: not
# an option, a branch, or a short hash that could come to name another
# commit.
if [[ ! "$commit" =~ ^[0-9a-f]{40}$ ]]; then
  echo "PINNED_COMMIT must hold a full 40-character commit hash." >&2
  exit 1
fi

# 2. Refuse a commit that is not on dev. GitHub serves any commit of the
# repository's network by hash, a fork's pull request too, so a hash alone
# could build code no one reviewed. A shallow clone, as Cloudflare's build
# makes, holds too little history to tell, so take all of dev's.
shallow="$(git -C "$repo" rev-parse --is-shallow-repository)"
if [[ "$shallow" == true ]]; then
  git -C "$repo" fetch --quiet --unshallow origin dev
else
  git -C "$repo" fetch --quiet origin dev
fi
dev="$(git -C "$repo" rev-parse FETCH_HEAD)"
if ! git -C "$repo" merge-base --is-ancestor "$commit" "$dev" 2>/dev/null; then
  echo "PINNED_COMMIT $commit is not a commit of amplop's dev branch." >&2
  exit 1
fi

# 3. Check the seed against files/ before the long steps.
node "$here/check-seed.mjs"

rm -rf "$work" "$out"
mkdir -p "$work" "$out/demo"

# 4. Get the pinned commit's web app, and the contract its type check
# reads, into a repository of its own, committed as it is, so git apply
# reads the patch's paths from there and git diff there shows what the
# patch changes. What steps 5 and 7 add stays out of that diff.
git -C "$repo" archive "$commit" web api/generated/openapi.json | tar -x -C "$work"
git -C "$work" init --quiet
git -C "$work" add -A
git -C "$work" -c user.name=build -c user.email=build@localhost -c commit.gpgsign=false \
  commit --quiet --no-verify -m "amplop $commit"
printf '%s\n' /web/src/demo/ /web/public/files/ /web/public/mockServiceWorker.js \
  >>"$work/.git/info/exclude"

# 5. Patch it, and add the fake and the files its messages carry.
git -C "$work" apply "$here/app.patch"
cp -R "$here/src" "$work/web/src/demo"
mkdir -p "$work/web/public"
cp -R "$here/files" "$work/web/public/files"

# 6. Install from the patched lockfile, with the pnpm the app pins: an
# older one ignores settings in the app's pnpm-workspace.yaml. npx runs
# from the work folder, as npm refuses to run inside web/, whose
# devEngines names pnpm.
cd "$work"
pnpm_version="$(node -p 'require("./web/package.json").devEngines.packageManager.version')"
# No pnpm on PATH is fine: npx then fetches the pinned one.
installed="$(pnpm --version 2>/dev/null || true)"
if [[ "$installed" == "$pnpm_version" ]]; then
  pnpm=(pnpm -C web)
else
  pnpm=(npx --yes "pnpm@$pnpm_version" -C web)
fi
"${pnpm[@]}" install --frozen-lockfile

# 7. MSW's service worker, from the installed version, without
# recording its folder in the app's package.json.
"${pnpm[@]}" exec msw init public --no-save

# 8. Type-check, so a fake answer that no longer fits the contract's
# generated types fails the build.
"${pnpm[@]}" exec tsc --noEmit -p .

# 9. Run the fake's own tests, in Node and without the app's, so a search
# that finds something else than they say fails the build too; then build.
"${pnpm[@]}" exec vp test run --project unit src/demo
"${pnpm[@]}" run build

# 10. Lay out the Worker's assets. The Worker sees whole paths, so the
# app goes under demo/. Its shell is the root index.html, which
# not_found_handling serves for every path no file has. Its inline
# scripts change with each build, so the policy's hashes come last.
cp -R web/dist/client/. "$out/demo/"
mv "$out/demo/_shell.html" "$out/index.html"
cp "$here/_headers" "$out/_headers"
node "$here/csp.mjs" "$out/index.html" "$out/_headers"

# 11. Link the install beside src/, so an editor resolves the fake's
# packages as Node does; tsconfig.json adds the app's @/ alias. Nothing
# in the build reads it.
ln -sfn .build/web/node_modules "$here/node_modules"
echo "Built the demo of $commit into $out"
