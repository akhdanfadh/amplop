import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { getListSessionsQueryKey } from "@/api/generated/amplop";
import type { ListedSession, TotpStatus } from "@/api/generated/model";
import { appRouter } from "@/test/app-router";
import { boxOf } from "@/test/layout";
import { data, fakeServer, memberSession } from "@/test/server";
import { textSize } from "@/test/text-size";
import { fullSize, narrowestWidth, phoneSize } from "@/test/viewport";
import { twoFrames } from "@/test/wait";

// What stays in sight as a settings page scrolls in the frame, and the edge
// it then gets (DESIGN.md "Layout"), on Security with many signed-in
// browsers, its longest section.

const twoFactorOff: TotpStatus = {
  status: "off",
  backupCodesLeft: 0,
  backupCodesWaiting: false,
  offered: true,
};
const twoFactorOn: TotpStatus = {
  status: "on",
  backupCodesLeft: 10,
  backupCodesWaiting: false,
  offered: false,
};

const thisBrowser: ListedSession = {
  id: "0193c8a0-0000-7000-8000-000000000001",
  browser: "Firefox",
  os: "Linux",
  signedInAt: "2026-11-01T10:00:00Z",
  signedInFrom: "203.0.113.7",
  lastActiveAt: "2026-11-01T10:00:00Z",
  current: true,
};
const others: ListedSession[] = Array.from({ length: 14 }, (_, n) => ({
  ...thisBrowser,
  id: `0193c8a0-0000-7000-8000-0000000001${String(n).padStart(2, "0")}`,
  browser: "Chrome",
  current: false,
}));

/**
 * open renders the app at Security in a window of width by height, with
 * two-factor authentication as totp says, off when left out, and returns
 * signOutOthers, which leaves this browser alone in the list, as when the
 * member signs out all others.
 */
async function open(width: number, height: number, totp = twoFactorOff) {
  await page.viewport(width, height);
  let sessions = [thisBrowser, ...others];
  const server = fakeServer(memberSession);
  server.on("GET", "/api/v0/totp", () => data(totp));
  server.on("GET", "/api/v0/sessions", () =>
    data({ sessions, maxSessions: 100, lastActiveDelaySeconds: 3600 }),
  );
  const router = await appRouter("/settings/security", server);
  await render(<RouterProvider router={router} />);
  await expect.element(signOuts().last()).toBeInTheDocument();
  await expect.element(page.getByRole("link", { name: /two-factor/ })).toBeInTheDocument();
  await twoFrames();
  return {
    signOutOthers: async () => {
      sessions = [thisBrowser];
      const { queryClient } = router.options.context;
      await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });
      await expect.poll(() => signOuts().elements()).toHaveLength(1);
    },
  };
}

/**
 * The height of a window 1024 px high at 400% zoom (WCAG 2.2, 1.4.10).
 */
const lowHeight = 256;

const signOuts = () => page.getByRole("button", { name: "Sign out", exact: true });
const pageTitle = () => page.getByRole("heading", { level: 1 });
const browsersTitle = () => page.getByRole("heading", { name: "Signed-in browsers" });
const browsersSentence = () => page.getByText("The browsers signed in to your account.");

/**
 * frameBox returns the frame's box, which scrolls the page.
 */
function frameBox(): Element {
  const box = document.querySelector("[data-slot=page]");
  if (!box) throw new Error("no page");
  return box;
}

/**
 * scrollTo scrolls the page to top in one jump, and waits until the browser
 * has told what went out of sight. The page may draw that a moment later, so a
 * change of an edge is waited for.
 */
async function scrollTo(top: number): Promise<void> {
  frameBox().scrollTop = top;
  await twoFrames();
}

/**
 * barOf returns the bar a section's title and sentence stand in.
 */
function barOf(title: Element): Element {
  const bar = title.closest("[data-slot=section-title]");
  if (!bar) throw new Error("no bar");
  return bar;
}

/**
 * surface returns the page's own colour, as the browser writes it.
 */
const surface = () => getComputedStyle(document.body).backgroundColor;

/**
 * edgeOf returns the edge drawn under bar: its box, whether it has a line, and
 * whether what goes under it fades into the page's colour. It returns undefined
 * while bar has none. It is drawn by CSS alone, so its style tells.
 */
function edgeOf(bar: Element): { box: DOMRect; line: boolean; fades: boolean } | undefined {
  const { display, height, borderTopWidth, backgroundImage } = getComputedStyle(bar, "::after");
  if (display === "none") return undefined;
  const { left, bottom, width } = boxOf(bar);
  return {
    box: new DOMRect(left, bottom, width, Number.parseFloat(height)),
    line: Number.parseFloat(borderTopWidth) > 0,
    fades: backgroundImage.includes(surface()),
  };
}

/**
 * layerOf returns the layer bar is drawn in: of two, the higher is on top.
 */
const layerOf = (bar: Element) => Number(getComputedStyle(bar).zIndex);

/**
 * expectLine waits until bar has an edge with a line.
 */
async function expectLine(bar: Element): Promise<void> {
  await expect.poll(() => edgeOf(bar)?.line).toBe(true);
}

/**
 * pageBar returns the page's own top edge, a bar of no height.
 */
function pageBar(): Element {
  const bar = document.querySelector("[data-slot=page-edge]");
  if (!bar) throw new Error("no bar");
  return bar;
}

describe("a section's title and sentence on a phone", () => {
  it("stay at the top over their section, with a line and a fade while something is under them", async () => {
    // Given
    await open(phoneSize.width, phoneSize.height);
    const title = browsersTitle();
    const bar = barOf(title.element());

    // When
    await scrollTo(boxOf(bar).top + 300);

    // Then
    expect(bar).toLineUpWith(frameBox(), "top");
    expect(title).not.toBeCovered();
    expect(browsersSentence()).not.toBeCovered();
    await expectLine(bar);
    expect(edgeOf(bar)?.fades).toBe(true);
    expect(edgeOf(bar)?.box ?? bar).toBeBelow(browsersSentence());
  });

  it("lose their line once nothing is under them any more", async () => {
    // Given
    await open(phoneSize.width, phoneSize.height);
    const bar = barOf(browsersTitle().element());
    await scrollTo(boxOf(bar).top + 300);
    await expectLine(bar);

    // When
    await scrollTo(0);

    // Then
    await expect.poll(() => edgeOf(bar)).toBeUndefined();
  });

  it("hide what goes under them and the page's own fade, from side to side", async () => {
    // Given
    await open(phoneSize.width, phoneSize.height);
    const bar = barOf(browsersTitle().element());

    // When
    await scrollTo(boxOf(bar).top + 300);

    // Then: what is under them takes no press, but would show through.
    expect(getComputedStyle(bar).backgroundColor).toBe(surface());
    expect(bar).toLineUpWith(page.getByRole("main"), "left");
    expect(bar).toLineUpWith(page.getByRole("main"), "right");
    expect(layerOf(bar)).toBeGreaterThan(layerOf(pageBar()));
  });

  it("leave a press on what their edge lies over to that", async () => {
    // Given
    await open(phoneSize.width, phoneSize.height);
    const bar = barOf(browsersTitle().element());

    // When
    await scrollTo(boxOf(bar).top + 300);

    // Then
    await expectLine(bar);
    const { left, width, top, height } = edgeOf(bar)?.box ?? boxOf(bar);
    const pressed = document.elementFromPoint(left + width / 2, top + height / 2);
    expect(bar.contains(pressed)).toBe(false);
  });

  it("have their line after one jump from the page's top, where they were below the window", async () => {
    // Given
    await open(phoneSize.width, 420);
    const bar = barOf(browsersTitle().element());
    expect(bar).toBeBelow(frameBox());
    // Below the window is not under the bar: it has no edge yet.
    expect(edgeOf(bar)).toBeUndefined();

    // When
    await scrollTo(frameBox().scrollHeight);

    // Then
    await expectLine(bar);
  });

  it("lose their line once the page fits the window again", async () => {
    // Given
    const { signOutOthers } = await open(phoneSize.width, 1000);
    const bar = barOf(browsersTitle().element());
    await scrollTo(frameBox().scrollHeight);
    await expectLine(bar);

    // When
    await signOutOthers();

    // Then
    expect(frameBox().scrollHeight).toBe(frameBox().clientHeight);
    await expect.poll(() => edgeOf(bar)).toBeUndefined();
    await expect.poll(() => edgeOf(pageBar())).toBeUndefined();
  });

  it.each([phoneSize.width, narrowestWidth])(
    "never cover what Shift+Tab reaches at %i px",
    async (width) => {
      // Given
      await open(width, phoneSize.height);
      const bar = barOf(browsersTitle().element());
      const buttons = signOuts().elements();
      const last = buttons.at(-1);
      if (!(last instanceof HTMLElement)) throw new Error("no button");
      await scrollTo(frameBox().scrollHeight);
      await expectLine(bar);
      last.focus();

      for (let n = buttons.length - 2; n >= 0; n--) {
        // When
        // oxlint-disable-next-line no-await-in-loop -- one button after another.
        await userEvent.keyboard("{Shift>}{Tab}{/Shift}");

        // Then
        expect(document.activeElement).toBe(buttons[n]);
        expect(buttons[n]).toBeBelow(bar);
      }
    },
  );

  // Two-factor's, which take a line more than the browsers'.
  it.each([
    { percent: 100, width: narrowestWidth },
    { percent: 125, width: phoneSize.width },
  ])(
    "leave room for what takes focus under two-factor's at $width px with text at $percent%",
    async ({ percent, width }) => {
      // Given a link that the top edge cuts, and focus on the one after it.
      textSize(percent);
      await open(width, phoneSize.height, twoFactorOn);
      const link = page.getByRole("link", { name: /two-factor/ });
      const next = page.getByRole("link", { name: "reset your password" }).element();
      if (!(next instanceof HTMLElement)) throw new Error("no link");
      await scrollTo(boxOf(link).top - boxOf(frameBox()).top + 5);
      next.focus();

      // When
      await userEvent.keyboard("{Shift>}{Tab}{/Shift}");

      // Then
      await expect.element(link).toHaveFocus();
      const bar = barOf(page.getByRole("heading", { name: "Two-factor authentication" }).element());
      expect(bar).toLineUpWith(frameBox(), "top");
      expect(link).toBeBelow(bar);
    },
  );

  it.each([
    { percent: 200, width: narrowestWidth, height: phoneSize.height },
    { percent: 150, width: phoneSize.width, height: phoneSize.height },
    { percent: 100, width: narrowestWidth, height: lowHeight },
  ])("scroll away at $width by $height px with text at $percent%", async (window) => {
    // Given: too little room for them and their section.
    textSize(window.percent);
    await open(window.width, window.height);
    const title = browsersTitle();
    const bar = barOf(title.element());

    // When
    await scrollTo(boxOf(title).bottom + 300);

    // Then
    expect(boxOf(frameBox()).top).toBeGreaterThan(boxOf(title).bottom);
    // Nor does their line stay behind, once they are known to be gone.
    await expect.poll(() => bar.hasAttribute("data-stuck")).toBe(true);
    expect(edgeOf(bar)).toBeUndefined();
  });
});

it.each([fullSize.height, lowHeight])(
  "keeps a section's title in sight beside its controls on a computer, with no line, %i px high",
  async (height) => {
    // Given
    await open(fullSize.width, height);
    const title = browsersTitle();
    const { top } = boxOf(title);

    // When
    await scrollTo(top + 200);

    // Then
    expect(title).toBeInside(frameBox());
    expect(title).toBeLeftOf(signOuts().last());
    expect(edgeOf(barOf(title.element()))).toBeUndefined();
  },
);

it.each([
  {
    where: "level with the title on a computer",
    size: fullSize,
    percent: 100,
    place: browsersTitle,
  },
  {
    where: "at the top with text at 200%",
    size: { width: narrowestWidth, height: phoneSize.height },
    percent: 200,
    place: frameBox,
  },
  { where: "at the top with text at 150%", size: phoneSize, percent: 150, place: frameBox },
  {
    where: "at the top of a low window",
    size: { width: narrowestWidth, height: lowHeight },
    percent: 100,
    place: frameBox,
  },
])("scrolls what takes focus into sight $where", async ({ size, percent, place }) => {
  // Given a button that the top edge cuts, and focus on the one after it.
  textSize(percent);
  await open(size.width, size.height);
  const [, , cut, next] = signOuts().elements();
  if (!cut || !(next instanceof HTMLElement)) throw new Error("no buttons");
  await scrollTo(boxOf(cut).top - boxOf(frameBox()).top + 5);
  next.focus();
  expect(cut).not.toBeInside(frameBox());

  // When
  await userEvent.keyboard("{Shift>}{Tab}{/Shift}");

  // Then
  expect(cut).toHaveFocus();
  expect(cut).toLineUpWith(place(), "top");
});

it.each([
  { where: "a phone", ...phoneSize },
  { where: "a computer", ...fullSize },
])(
  "fades what goes out at the page's top on $where, from side to side, never over its title",
  async ({ width, height }) => {
    // Given
    await open(width, height);
    expect(edgeOf(pageBar())).toBeUndefined();

    // When: the first pixels, which leave the title in sight.
    await scrollTo(5);

    // Then
    await expect.poll(() => edgeOf(pageBar())).toBeDefined();
    const edge = edgeOf(pageBar());
    if (!edge) throw new Error("no fade");
    expect(edge.line).toBe(false);
    expect(edge.fades).toBe(true);
    expect(edge.box).toLineUpWith(frameBox(), "top");
    expect(edge.box).toLineUpWith(page.getByRole("main"), "left");
    expect(edge.box).toLineUpWith(page.getByRole("main"), "right");
    expect(pageTitle()).toBeBelow(edge.box);
  },
);
