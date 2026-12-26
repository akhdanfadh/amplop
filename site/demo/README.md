# The amplop demo

amplop's own web app, running in the visitor's browser with nothing behind
it. The landing page shows it in a frame; it is served at
`amplop.akhdan.dev/demo/`. Every request the app makes to amplop's API is
answered by a fake in the same tab, built on
[Mock Service Worker](https://mswjs.io/) (MSW), from a made-up mailbox. No
server, database, or Gmail account takes part.

This folder is a temporary design. It builds the demo from outside
`web/`, at a pinned commit and through a patch, so that `web/` stays
untouched while it is being reworked. The plan is to make the demo a
build mode of the web app itself, with the fake in `web/src/demo/` and
its logic tested with the app's; the patch, the pinned commit, and
`csp.mjs` then go away.

## What a visitor can do

The visitor is signed in as Alex, an administrator, with two Gmail
accounts connected: Personal and Studio, about 30 conversations between
them, with made-up people on reserved example domains.

- Read mail, including HTML mail with an inline image, and download
  attachments. Two messages show images from the web, which stay hidden
  until the visitor presses Show images.
- Archive, delete, star, mark read or unread, and report spam, and undo
  a move.
- Make, rename, nest, and delete labels, and put conversations in them.
- Search, with typos forgiven, `"phrases"`, `-words`, and the search
  filters (sender, date, attachments, places).
- Write a message or a reply. It waits in the Outbox, sends in a few
  seconds, and lands in Sent. Mail sent to the other account's address
  arrives in its inbox. Nothing leaves the browser.
- Open every settings page. Saving a change, connecting Gmail, and
  signing out are refused with a message that says so.

Reloading the page starts the mailbox over. In a browser with service
workers turned off, e.g. some private windows, the demo cannot run and
says so.

## How it is put together

The app is built from one commit of this repository's `dev` branch,
named by its full hash in `PINNED_COMMIT`, so the demo stays the same
while `web/` moves on. This folder holds only what the demo adds:

- `app.patch` changes six of the app's files:
  - `web/vite.config.ts` gets `base: "/demo/"`, so the app's files and
    its router live under `/demo/`.
  - a new `web/src/client.tsx` replaces TanStack Start's default client
    entry with the same code, after it starts the fake. The app's first
    request must find the fake already answering, so when the fake
    cannot start, the app does not either, and the page says why and
    carries `data-demo-stopped`, which the landing page reads as the
    demo showing a page. Its first import is `src/framed.ts`, described
    below.
  - `web/src/router.tsx` gives the router the history that
    `src/history.ts` makes in a frame.
  - `web/src/features/messages/frame.ts` adds `allow-scripts` to the
    sandbox of a message body's frame, which WebKit needs before the
    fake can answer the body; the body itself still runs nothing, and
    its DESIGN note says why.
  - `web/package.json` and `web/pnpm-lock.yaml` add the fake's
    dependencies, MSW and [MiniSearch](https://lucaong.github.io/minisearch/),
    at exact versions, with every package they bring locked as the app
    locks its own.
- `src/` is the fake, copied into the app as `web/src/demo/`. One module
  per API area answers its operations from the state in `store.ts`, which
  `seed.ts` fills at page load. Answers are typed with the app's generated
  client types, so `build.sh`'s type check fails on an answer that no
  longer fits the contract. The search has a test, `src/search.test.ts`,
  which `build.sh` runs before it builds, so a red test stops a deploy. A
  request with no fake answer gets a 404 problem and a `[demo]` warning in
  the console.
- `files/` holds the made-up images and PDFs the messages carry, and the
  images their HTML loads from the web, all made for the demo. A
  message's HTML names those as `https://<host>.example/<file>`;
  `src/remote.ts` answers such a request from `files/`, so they load
  like remote images, only once shown, and nothing on the real web is
  asked.
- `build.sh` builds it all into `dist/`. `check-seed.mjs` fails it when
  a message names a file that `files/` does not have, which the host
  would answer with the app's shell, and `csp.mjs` puts the hashes of
  the shell's inline scripts into the Content-Security-Policy.
- `_headers` and `wrangler.jsonc` configure the `amplop-demo` Worker,
  which serves `dist/` as static files. `_headers` gives the demo the
  protections amplop's server gives the app, with the one change that a
  page of the same host, the landing page, may frame it.

MSW's service worker is registered with scope `/`, wider than `/demo/`.
A message's HTML body loads in a frame from an `/api/` address, and only
a service worker whose scope holds that address can answer it. `_headers`
gives the service worker's file the `Service-Worker-Allowed: /` header
that allows it. Nothing on the host serves `/api/` itself.

MSW's service worker unregisters itself when the last page using it
closes. A page that loads in that moment, such as the landing page's
frame right after the visitor leaves `/demo/`, is not under the service
worker, and its API calls would reach the host. `src/worker.ts` loads
such a page once more, which puts it under the service worker; its NOTE
has the details.

A page that closes without telling the service worker, e.g. a phone's
tab ended in the background, leaves it registered over every page of the
host. Taking the demo down does not remove it: a browser that finds no
service worker file at its address keeps the one it has. To retire the
service worker for good, serve at the same address,
`/demo/mockServiceWorker.js`, a service worker that unregisters itself:
a browser fetches it on its next visit to the host and drops the
registration.

The fake follows the contract, `api/generated/openapi.json`, at the pinned
commit: what each operation returns, and the server's own problem types
and wording when it refuses something. It keeps each message's Gmail
flags and works a conversation's row and places out from them, a smaller
copy of what amplop's server does. Where amplop would wait for Gmail, the
fake decides: a sent message takes a few seconds, and the app shows it in
a list at its next refresh, as it would after a sync.

In a frame, `src/framed.ts` holds the app's own focus and scroll calls
until the visitor reaches into the demo, so the page around it never
jumps, and `src/history.ts` keeps the app's history in memory, so the
browser's Back leaves the page instead of stepping through the demo;
their DESIGN notes say why and how.

`src/downloads.ts` works around one browser behaviour: Chromium sends a
download link's request past the service worker, to a host that has no
`/api/`. The demo fetches the file through the fake and saves it instead.

## Build and try it

```sh
site/demo/build.sh      # needs git, Node, and the npm registry
```

What `build.sh` does, from refusing a commit that is not on `dev` to the
layout of `dist/`, is in its numbered steps. `.build/` holds the patched
app and its install from the last run, for moving to a newer commit;
each run starts it again. `tsconfig.json` points an editor at that copy,
so `src/` finds the app's types and MSW once `build.sh` has run.

To try it with the landing page, as it deploys, see "Run it locally" in
[site/README.md](../README.md#run-it-locally).

## Move the demo to a newer commit

1. Put the new commit's full hash, a commit on `dev`, in
   `PINNED_COMMIT`.
2. Run `build.sh`. `.build` is then a git repository holding the new
   commit's app as it is. When `app.patch` no longer applies, make the
   same changes by hand in `.build/web`; for the lockfile, add the
   dependencies again with the app's pinned pnpm, from `.build`, e.g.
   `npx --yes pnpm@<version> -C web add -D --save-exact msw@<version>
   minisearch@<version>`. Then save the patch from `.build` with
   `git add -A && git diff --cached > ../app.patch`.
3. When the type check fails, the contract changed: update the fake's
   answers in `src/` to match. When a test fails, the description
   of Search Conversations at the new commit says which is wrong, the
   fake or the test; where it is silent, amplop's own search does.
4. Click through the demo in [the trial](../README.md#run-it-locally),
   with the browser console open. A `[demo] no fake answer for` warning
   names an operation the app now calls that the fake does not answer
   yet.

To update MSW or MiniSearch, add the new version in `.build/web` the
same way and save the patch again; the build writes the matching
`mockServiceWorker.js` with the installed MSW's `msw init`.

## Deploy

The `amplop-demo` Worker builds from this folder with Cloudflare Workers
Builds: build command `./build.sh`, deploy command
`npx wrangler deploy` with wrangler at the one exact version that
[site/README.md](../README.md#deploy) names, as nothing here installs
wrangler. That section has the rest.
