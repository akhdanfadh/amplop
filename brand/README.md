# Icon and logo

amplop's icon is a lowercase "a" shaped like a puddle, with a falling
drop as its hole. The logo uses the icon as its first letter, followed
by "mplop" ([how to write the name](../CONTRIBUTING.md#the-name)).

These files are the masters. The SVG files hold plain paths, with no
fonts or editor data, so any vector editor opens them.

| File | What it is | For |
| --- | --- | --- |
| `icon.svg` | The icon in `currentColor`, on a square | The drawing the favicons are coloured from, and other sizes later |
| `favicon.svg` | The icon in the light theme's `primary`, the dark theme's when the browser is dark | The favicon of the web app and the landing page |
| `favicon.ico` | The icon in the light theme's `primary`, rendered small | Browsers without SVG favicons |
| `logo.svg` | The logo in `currentColor`; its paths' ids are `logo-icon` and `logo-letters`, so a page can draw each with `<use>` in its own colour | The web app and the landing page |
| `logo-light.svg`, `logo-dark.svg` | The logo in the light and the dark theme's colours | The README's header |
| `social-preview.png` | The light logo on the light `background`, at the size GitHub recommends for a social preview | The repository's social preview and the landing page's link preview |
| `social-preview.svg` | The drawing `social-preview.png` is rendered from | Rebuilding `social-preview.png` |

`favicon.ico` (16 and 32 pixels) and `social-preview.png` are rendered
from `favicon.svg` and `social-preview.svg`, e.g. with Inkscape.

## Colours

The icon is `primary`; the other letters are `logo-ink`, a colour only
the logo uses ([web/DESIGN.md](../web/DESIGN.md#colour)).
`logo-dark.svg`'s hole is 3% larger than the others': light shapes on a
dark background look larger than they are, which would make the hole
look smaller.

## Copies

The web app's container image is built from `backend/` and `web/` alone,
and the landing page deploys only when `site/landing/` changes
([site/README.md](../site/README.md#deploy)). So each place serves its
own copy, and a change here is copied by hand to:

- `web/public/favicon.svg`, `web/public/favicon.ico`
- `web/src/components/logo.svg`
- `site/landing/public/favicon.svg`, `site/landing/public/favicon.ico`,
  `site/landing/public/social-preview.png`
- `site/landing/src/images/logo.svg`
- `backend/internal/infra/httpapi/updating.html`, the logo's two paths,
  drawn in the page a copy that is not ready sends
- the repository's social preview, uploaded in GitHub's settings

## Lettering

"mplop" is set in
[Fredoka](https://fonts.google.com/specimen/Fredoka) by Milena Brandão
and Hafontia, at weight 600, and turned into outlines. Fredoka is under
the [SIL Open Font License 1.1](https://openfontlicense.org/), which
allows making logos from it ([OFL FAQ 1.1](https://openfontlicense.org/ofl-faq/));
artwork made with an OFL font is not itself under the OFL (FAQ 1.13).

## The name and the logo

The files here are under the [AGPL-3.0](../LICENSE.txt) like the rest of
the repository: anyone may copy and change them. The license grants no
right to use amplop's name or logo as the name or logo of another
product (its section 7(e)): a modified version, or a service built on
the code, takes a name and a logo of its own. Saying that something is
based on amplop or works with it is fine, and so is the logo when it
points to this project.
