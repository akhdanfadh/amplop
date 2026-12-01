# amplop's site

The public page at `amplop.akhdan.dev`: a landing page that says what
amplop is, with amplop's own web app running in a frame on it as a demo.
Nothing here is part of an amplop installation; the app, its API, and
its docs live in the rest of the repository.

## Layout

```
site/
  landing/          the landing page: an Astro project, in TypeScript
    src/            the page, its sections, styles, scripts, and images
    public/         files served as they are: _headers, _redirects, the
                    favicons, and the link preview's image
    wrangler.jsonc  the amplop-landing Worker, serving the build in dist/
  demo/             the in-browser demo, served at /demo/
    wrangler.jsonc  the amplop-demo Worker
  trial/            a router Worker to try both locally, never deployed
```

## Run it locally

```sh
site/demo/build.sh   # once, and after the demo changes
cd site/landing
pnpm install         # once, and after package.json changes
pnpm build           # writes dist/, after every change to the page
cd ../trial         # then serve both at http://127.0.0.1:47650/
WRANGLER_SEND_METRICS=false CLOUDFLARE_CF_FETCH_ENABLED=false \
  npx --yes wrangler@4.162.0 dev -c wrangler.jsonc \
  -c ../landing/wrangler.jsonc -c ../demo/wrangler.jsonc \
  --ip 127.0.0.1 --port 47650 --persist-to .wrangler/47650
```

The trial runs both Workers in Cloudflare's own local runtime, so each
serves its files, fallback, `_redirects`, and `_headers` as it does when
deployed. `wrangler dev` ignores routes, so a third Worker, `trial/`,
which is never deployed, stands in for the host's: it sends `/demo/` and
everything under it to the demo and the rest to the landing page. It
needs both builds. The two variables keep wrangler from sending usage
data and from fetching, from Cloudflare, the `request.cf` values it gives
each request, which none of the Workers reads. `--persist-to` gives the
run local state of its own: runs from this folder otherwise share
`.wrangler/state`, and one can stop another with a locked database
(`SQLITE_BUSY`), so a second run at the same time takes another port and
folder. `build.sh` replaces the demo's `dist/`, which a running trial
then answers with 404s, so start the trial again after it.

Run pnpm from `site/landing/`: its `package.json` pins pnpm and Node
(`devEngines`), and its `pnpm-workspace.yaml` keeps the web app's
supply-chain rules. `pnpm check` checks the page's types (`astro
check`). Every script turns Astro's telemetry off
(`ASTRO_TELEMETRY_DISABLED`); `pnpm exec astro` does not, so run Astro
through the scripts. `pnpm dev` serves the page alone, without the demo
or `_headers`, for quick edits.

## The landing page

Astro builds the page to plain files: `src/pages/index.astro` puts the
sections in `src/components/` together, and each section's `<script>`
brings in its behaviour from `src/scripts/`, one module per concern,
which Astro bundles into files under `/_astro/`. Nothing is inlined into
the HTML (`astro.config.ts`), so the Content-Security-Policy needs no
hashes. The docs will join this same project later, under `/docs/`.

The page borrows the web app's design system so the page and the demo
look like one product. `src/styles/global.css` copies the colour tokens
from `web/src/styles.css` and the button, badge, and card looks from
`web/src/components/ui/`, each block naming its source; when those
change, copy the change. Every fact on the page comes from the
repository's README and the docs it links to, and the page links to them
rather than repeating a number or limit.

The page loads nothing from another host: its typeface, icons, and
images are packages or files that the build serves from this origin.
IBM Plex Sans, the app's typeface, comes from the package the app uses,
`@fontsource-variable/ibm-plex-sans`, under the SIL Open Font License,
whose text ships in the package. The icons are
[Lucide](https://lucide.dev)'s, from `@lucide/astro`, inlined as in the
app (`src/components/ui/Icon.astro`), and GitHub's mark is from
`@primer/octicons`. A browser without the Popover API, which the phone
menu uses, loads `@oddbird/popover-polyfill` from here too
(`src/scripts/menu.ts`). `src/images/menu-photo.jpg` is a copy of the
demo's made-up photo, so this Worker serves it itself. The logo
(`src/images/logo.svg`, drawn by `src/components/Logo.astro`), the
favicons, and the link preview's image in `public/` are copies of
[brand/](../brand/README.md#copies); `Base.astro` links the favicons and
names the image in the page's Open Graph tags. `_headers` sets a
Content-Security-Policy that allows only this origin, the demo's frame
included.

The demo's frame is the app itself, which the page loads only as the
visitor scrolls toward it (`src/scripts/demo.ts`). Framed, the app
neither moves the page nor takes the keyboard until the visitor reaches
into it, and keeps its history to itself ([demo/README.md](demo/README.md#how-it-is-put-together)).
The page's theme toggle sets the demo's theme as well, for the
visit, and if the frame doesn't show the app, the page says so and links
to `/demo/`. Where the frame is wide enough for the app's list and
reading pane, it opens on a seeded conversation by the fixed id its entry
in `demo/src/seed.ts` carries for this link (`src/scripts/demo.ts`);
on a touch screen a cover over the frame lets a swipe scroll the page
until the visitor taps it.

## Deploy

Two Workers, each connected to this GitHub repository through
[Cloudflare Workers Builds](https://developers.cloudflare.com/workers/ci-cd/builds/):

| Worker | Root directory | Build command | Serves |
| --- | --- | --- | --- |
| `amplop-landing` | `site/landing` | `pnpm build` | the custom domain `amplop.akhdan.dev` |
| `amplop-demo` | `site/demo` | `./build.sh` | the route `amplop.akhdan.dev/demo/*` |

Workers Builds installs the landing page's packages from its lockfile
before the build, whose output, `dist/`, is what `wrangler.jsonc`
serves. Neither folder installs wrangler, so both deploy with one exact
version of it, never with whichever is newest: the landing page with
`pnpm dlx wrangler@4.162.0 deploy`, as npm refuses to run in a folder
whose `devEngines` names pnpm, and the demo with
`npx --yes wrangler@4.162.0 deploy`. Change the version in both deploy
commands and the trial's command at once. Both deploy from the
production branch `dev`, with builds for other branches off. Each
watches only its own folder (build watch paths `site/landing/*` and
`site/demo/*`), so a change elsewhere in the repository deploys
neither. No account ID is in any file: Workers Builds runs in the
account it is connected to.

The landing Worker's custom domain creates the host's DNS record, so it
deploys first. The demo's route then takes `/demo/` and everything under
it; `landing/public/_redirects` sends `/demo` itself, which reaches the
landing Worker, to `/demo/`. Neither Worker has a `workers.dev` or
preview address: the demo's service worker and the landing page's frame
expect the one host.

Some settings live in Cloudflare, not in this repository:

- Each Worker's build settings: preview builds off, and the build
  variable `WRANGLER_SEND_METRICS=false`. The landing page's form also
  requires a preview command, `pnpm dlx wrangler@4.162.0 preview`, which
  never runs while preview builds are off.
- Web Analytics' automatic setup covers every host of the `akhdan.dev`
  zone. A Configuration Rule for the hostname `amplop.akhdan.dev` turns
  on "Disable Real User Monitoring (RUM)", so Cloudflare adds no
  analytics script to these pages, as the footer says.
- No HSTS header: browsers already reach every `.dev` host over HTTPS
  only, as the whole `.dev` domain is on their HSTS preload list.

One lives in GitHub: the Cloudflare Workers and Pages app, among the
account's installed GitHub Apps, needs access to this repository.
Without it no push reaches Cloudflare, and nothing builds. A build that
ran shows as a check on its commit, e.g. "Workers Builds:
amplop-landing".

Two paths on the host are reserved, and neither Worker serves anything
there today: `/api/`, which the demo's fake answers inside the browser
and nothing answers on the network, and `/docs/`, kept for a docs site
later. The landing Worker answers both, as it answers any address it
has no file for, with its 404 page (`landing/src/pages/404.astro`).

The demo's service worker has the whole host as its scope
([demo/README.md](demo/README.md#how-it-is-put-together) says why), so
every page of the host, the docs and any page added later too, loads
under it once a visitor has opened the demo. So does an address with
no file, which is why the landing Worker answers one with a page and not
Workers' empty 404 (`landing/wrangler.jsonc`). While a demo page is
open, an address under `/api/` gets the fake's answer, so a page added
to the host must not need `/api/` from a server.

## Demo

[demo/README.md](demo/README.md) says what the demo does, how it is
built from a pinned commit of the app, and how to move it to a newer one.
