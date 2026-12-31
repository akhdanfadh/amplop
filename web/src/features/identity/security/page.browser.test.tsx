import { describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import { page, userEvent, type Locator } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { RouterProvider } from "@tanstack/react-router";
import {
  getGetCurrentSessionQueryKey,
  getGetTOTPStatusQueryKey,
  getListSessionsQueryKey,
} from "@/api/generated/amplop";
import type {
  ListedSession,
  ListedSessions,
  SentEmailVerification,
  TotpStatus,
} from "@/api/generated/model";
import { retryOptions } from "@/api/retry";
import { resetSession } from "@/api/session";
import { unseenMs } from "@/components/hold-until-seen";
import { watchPage } from "@/features/identity/test/helpers";
import { checkingStatus, withoutTwoFactor } from "@/features/identity/totp/text";
import { clockTime, dayDate } from "@/lib/datetime";
import { appRouter } from "@/test/app-router";
import { fakeClock, seconds, type Clock } from "@/test/clock";
import { focusRingCut } from "@/test/focus-ring";
import { boxOf } from "@/test/layout";
import { rewindMoment } from "@/test/moment";
import { ownSignOut } from "@/test/own-sign-out";
import { data, fakeServer, held, lose, memberSession, problem, type Server } from "@/test/server";
import { doubleTextSize, textSize } from "@/test/text-size";
import { themeColor } from "@/test/theme-color";
import { fullSize, narrowestWidth, phoneSize, railSize } from "@/test/viewport";
import { twoFrames } from "@/test/wait";

const forbidden = 403;
const notFound = 404;
const conflict = 409;
const tooManyRequests = 429;
const fault = 500;
const badGateway = 502;

const twoFactorOff: TotpStatus = {
  status: "off",
  backupCodesLeft: 0,
  backupCodesWaiting: false,
  offered: true,
};

const browsers: ListedSessions = {
  maxSessions: 100,
  lastActiveDelaySeconds: 3600,
  sessions: [
    {
      id: "0193c8a0-0000-7000-8000-000000000001",
      browser: "Firefox",
      os: "Linux",
      signedInAt: "2026-11-01T10:00:00Z",
      signedInFrom: "203.0.113.7",
      lastActiveAt: "2026-11-01T10:00:00Z",
      current: true,
    },
  ],
};

/**
 * The member's other browser.
 */
const chrome: ListedSession = {
  id: "0193c8a0-0000-7000-8000-000000000002",
  browser: "Chrome",
  os: "macOS",
  signedInAt: "2026-11-01T10:00:00Z",
  signedInFrom: "203.0.113.7",
  lastActiveAt: "2026-11-01T10:00:00Z",
  current: false,
};

const sentTo: SentEmailVerification = { address: "ana@example.com" };

/**
 * serverFault is a server fault, as the API words one.
 */
const serverFault = () => problem(fault, "/api/v0/problems/internal-error");

/**
 * aSecondLater answers with what reply returns a second of clock after the
 * request, so the list read after it is later than the press: one of the same
 * time would count as not read since.
 */
const aSecondLater = (clock: Clock, reply: () => Response) => async () => {
  await clock.advance(1000);
  return reply();
};

/**
 * openSecurity renders the app at Security for a member whose address is
 * verified or, when left out, not, with two-factor authentication off and
 * listed's signed-in browsers, this one alone when left out, and returns the
 * server and the query client, to refresh a read as a background check would.
 */
async function openSecurity(
  listed = browsers,
  address: "verified" | "not verified" = "not verified",
) {
  const server: Server = fakeServer({ ...memberSession, emailVerified: address === "verified" });
  server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
  server.on("GET", "/api/v0/sessions", () => data(listed));
  const router = await appRouter("/settings/security", server);
  await render(<RouterProvider router={router} />);
  await expect.element(page.getByText(/Firefox on Linux/)).toBeVisible();
  return { server, queryClient: router.options.context.queryClient };
}

/**
 * openBrowserRow opens Security in a window of width, with another browser
 * of name beside this one, and returns the boxes of that browser's row, all its
 * words, the first and the last line of its details, and its button.
 */
async function openBrowserRow(width: number, name = chrome.browser) {
  await page.viewport(width, railSize.height);
  await openSecurity({
    ...browsers,
    sessions: [...browsers.sessions, { ...chrome, browser: name }],
  });
  const row = page.getByRole("listitem").filter({ hasText: `${name} on macOS` });
  const button = row.getByRole("button", { name: "Sign out" });
  await expect.element(button).toBeVisible();
  const [title, details, lastLine] = [`${name} on macOS`, /^Signed in/, /^Last active/].map(
    (line) => boxOf(row.getByText(line)),
  );
  return {
    row: boxOf(row),
    words: new DOMRect(title.left, title.top, details.width, lastLine.bottom - title.top),
    details,
    lastLine,
    button: boxOf(button),
  };
}

/**
 * openThree opens Security in a window of width, with text at percent of its
 * usual size, and two browsers beside this one. press signs out the first of
 * them, whose button is then running, until end answers how that went. places
 * returns where each row and its details stand in the list, and their heights,
 * and wordsDown where the words of each row down to the pressed one do. names
 * returns the rows' browsers from the top.
 */
async function openThree(width: number, percent: number) {
  textSize(percent);
  await page.viewport(width, railSize.height);
  // A minute after Chrome's, as other's do: the server lists the newest first.
  const safari = { ...other(1), browser: "Safari" };
  const { server } = await openSecurity({
    ...browsers,
    sessions: [...browsers.sessions, chrome, safari],
  });
  const answered = held();
  let reply: () => Response = serverFault;
  server.on("DELETE", "/api/v0/sessions/{id}", () => answered.promise.then(() => reply()));
  const list = page.getByRole("list").filter({ hasText: "Chrome on macOS" });
  const placesIn = (parts: Locator[]) =>
    parts
      .flatMap((part) => part.elements())
      .map((part) => [boxOf(part).top - boxOf(list).top, boxOf(part).height]);
  const row = list.getByRole("listitem").filter({ hasText: "Chrome on macOS" });
  return {
    press: () => userEvent.click(row.getByRole("button", { name: "Sign out" })),
    running: row.getByRole("button", { name: "Signing out..." }),
    end: (how: "signed out" | "failed") => {
      if (how === "signed out") {
        reply = () => data({ ended: 1 });
        server.on("GET", "/api/v0/sessions", () =>
          data({ ...browsers, sessions: [...browsers.sessions, safari] }),
        );
      }
      answered.resolve();
    },
    places: () => placesIn([list.getByRole("listitem"), list.getByText(/^Signed in/)]),
    wordsDown: () => placesIn([list.getByText(/^(Signed in|Active|Last active)/)]).slice(0, 4),
    names: () =>
      list
        .getByText(/ on (Linux|macOS)$/)
        .elements()
        .map((name) => name.textContent),
  };
}

/**
 * other returns the member's nth other browser, called "Chrome n on macOS". Each
 * signed in a minute before the last: the server lists the newest first.
 */
function other(n: number): ListedSession {
  const id = `0193c8a0-0000-7000-8000-0000000001${String(n).padStart(2, "0")}`;
  const signedInAt = new Date(Date.parse(chrome.signedInAt) - n * 60_000).toISOString();
  return { ...chrome, id, browser: `Chrome ${n}`, signedInAt };
}

/**
 * openManyBrowsers opens Security with this browser and count others, from
 * Chrome 1 on, on a server that signs one out, or all of them. end takes one out
 * of the server's list, as another browser would, and signIn adds one.
 */
async function openManyBrowsers(count: number) {
  let sessions = [...browsers.sessions, ...Array.from({ length: count }, (_, n) => other(n + 1))];
  const opened = await openSecurity({ ...browsers, sessions });
  const { server } = opened;
  server.on("GET", "/api/v0/sessions", () => data({ ...browsers, sessions }));
  const end = (id: string) => {
    sessions = sessions.filter((session) => session.id !== id);
  };
  const signIn = (session: ListedSession) => {
    sessions = [...sessions, session];
  };
  server.on("DELETE", "/api/v0/sessions/{id}", ({ params }) => {
    end(params.id);
    return data({ ended: 1 });
  });
  server.on("DELETE", "/api/v0/sessions/others", () => {
    const ended = sessions.length - 1;
    sessions = browsers.sessions;
    return data({ ended });
  });
  return { ...opened, end, signIn };
}

/**
 * rowOf returns the row of the browser called name, and signOutOf its button.
 */
const rowOf = (name: string) => page.getByRole("listitem").filter({ hasText: `${name} on` });
const signOutOf = (name: string) =>
  rowOf(name).getByRole("button", { name: "Sign out", exact: true });

/**
 * markOf returns what the row of the browser called name says in place of its
 * Sign out once that browser is signed out.
 */
const markOf = (name: string) => rowOf(name).getByText("Signed out", { exact: true });

/**
 * placesOf returns how far down the window the rows of the browsers called names
 * start.
 */
const placesOf = (names: readonly string[]) => names.map((name) => boxOf(rowOf(name)).top);

/**
 * momentText writes at as a row does. Not with dayAndTime, which says "at"
 * between the two in Safari, where a row has a comma (When).
 */
const momentText = (at: Date) => `${dayDate.format(at)}, ${clockTime.format(at)}`;

/**
 * linesOf returns over how many lines words, a part of place's text, are drawn.
 */
function linesOf(place: Locator, words: string): number {
  const texts = document.createTreeWalker(place.element(), NodeFilter.SHOW_TEXT);
  while (texts.nextNode()) {
    const start = texts.currentNode.textContent?.indexOf(words) ?? -1;
    if (start < 0) continue;
    const range = document.createRange();
    range.setStart(texts.currentNode, start);
    range.setEnd(texts.currentNode, start + words.length);
    return new Set([...range.getClientRects()].map((box) => box.top)).size;
  }
  throw new Error(`no ${words} in one piece`);
}

/**
 * pageBox is the element that scrolls the page.
 */
function pageBox(): HTMLElement {
  const box = document.querySelector<HTMLElement>("[data-slot=page]");
  if (!box) throw new Error("the frame has no page");
  return box;
}

/**
 * drawAsSafari has Chromium lay the page out as Safari on an iPhone does: also in
 * the middle of React's change, each time an element is taken out. A page at its
 * end that is shorter for that moment is scrolled up, and Chromium would scroll
 * it back (CSS Scroll Anchoring), so that is off.
 */
function drawAsSafari(): void {
  pageBox().style.overflowAnchor = "none";
  // oxlint-disable-next-line typescript/unbound-method -- called on its node below.
  const { removeChild } = Node.prototype;
  vi.spyOn(Node.prototype, "removeChild").mockImplementation(function (this: Node, child) {
    const removed = removeChild.call(this, child);
    // Reading a size lays the page out.
    document.body.getBoundingClientRect();
    return removed;
  });
}

/**
 * wholePageHeight is a window's height that shows Security with a few browsers
 * whole, so nothing scrolls: neither a press, nor Chromium, which scrolls to hide
 * a jump of what is in sight (CSS Scroll Anchoring).
 */
const wholePageHeight = 2000;

/**
 * allOthers is the button that signs out all other browsers, noOthers what stands
 * in its place while the page knows that there are none, and question what the
 * button asks.
 */
const allOthers = () => page.getByRole("button", { name: "Sign out of all other browsers" });
const noOthers = () => page.getByText("No other browsers are signed in.");
const question = () => page.getByRole("alertdialog", { name: "Sign out of all other browsers?" });

/**
 * askAllOthers opens the question of Sign out of all other browsers.
 */
async function askAllOthers(): Promise<void> {
  await userEvent.click(allOthers());
  await expect.element(question()).toBeVisible();
}

/**
 * openUnread opens Security with count other browsers, on a fake clock, whose
 * list then can't be read again, a second after the read that worked: equal
 * times would count as one that worked.
 */
async function openUnread(count: number) {
  const clock = fakeClock();
  const opened = await openManyBrowsers(count);
  await clock.advance(1000);
  opened.server.on("GET", "/api/v0/sessions", serverFault);
  await opened.queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });
  await expect.element(page.getByText(/Couldn't load signed-in browsers\./)).toBeVisible();
  return { ...opened, clock };
}

/**
 * endAllOthers signs out all other browsers on clock, by which the question
 * takes no press at first (unseenMs).
 */
async function endAllOthers(clock: Clock): Promise<void> {
  await askAllOthers();
  await clock.advance(0);
  await clock.advance(unseenMs);
  await userEvent.click(question().getByRole("button", { name: "Sign out of other browsers" }));
}

/**
 * signOutInRow signs out the browser called name in its row, and waits until the
 * next one can be.
 */
async function signOutInRow(name: string): Promise<void> {
  await userEvent.click(signOutOf(name));
  await expect.element(markOf(name)).toBeInTheDocument();
  await expect.element(ownSignOut()).toBeEnabled();
}

/**
 * writeButtons returns the buttons that write, on a page openManyBrowsers
 * opened.
 */
const writeButtons = () => [
  page.getByRole("button", { name: "Send verification link" }),
  allOthers(),
  ownSignOut(),
  signOutOf("Chrome 1"),
];

/**
 * pressInMiddle presses Enter on the Sign out of the browser called name, with
 * its row in the middle of the window.
 */
async function pressInMiddle(name: string): Promise<void> {
  const button = signOutOf(name).element();
  button.scrollIntoView({ block: "center" });
  button.focus({ preventScroll: true });
  await userEvent.keyboard("{Enter}");
}

/**
 * Security's three sign-outs, with another browser signed in: the request each
 * sends, what presses it, and whom it names once its answer is lost.
 */
const signOuts = {
  other: {
    method: "DELETE",
    path: "/api/v0/sessions/{id}",
    press: () =>
      userEvent.click(page.getByRole("button", { name: "Sign out", exact: true }).last()),
    message: "Chrome on macOS is still signed in. Try again.",
  },
  allOthers: {
    method: "DELETE",
    path: "/api/v0/sessions/others",
    press: async () => {
      await userEvent.click(allOthers());
      await userEvent.click(
        page.getByRole("alertdialog").getByRole("button", { name: "Sign out of other browsers" }),
      );
    },
    message: "Other browsers are still signed in. Try again.",
  },
  thisBrowser: {
    method: "DELETE",
    path: "/api/v0/sessions/current",
    press: () => userEvent.click(ownSignOut()),
    message: "You're still signed in.",
  },
} as const;

/**
 * lostSignOuts are the sign-outs whose lost answer the list settles, on a page
 * openManyBrowsers opened: the request each sends, what presses it, where it
 * says how it went, and whom that names while nobody knows.
 */
const lostSignOuts = [
  {
    which: "one other browser",
    path: "/api/v0/sessions/{id}",
    press: () => userEvent.click(signOutOf("Chrome 2")),
    place: () => rowOf("Chrome 2"),
    unknown: "Chrome 2 on macOS might still be signed in. Try again.",
  },
  {
    which: "all other browsers",
    path: "/api/v0/sessions/others",
    press: signOuts.allOthers.press,
    place: question,
    unknown: "Other browsers might still be signed in. Try again.",
  },
] as const;

/**
 * listSizes are the windows and text sizes in which the browsers' list holds
 * still.
 */
const listSizes = [
  { width: fullSize.width, percent: 100 },
  { width: phoneSize.width, percent: 100 },
  { width: phoneSize.width, percent: 200 },
  { width: narrowestWidth, percent: 100 },
];

describe("Security", () => {
  it("keeps its buttons while it checks the session again", async () => {
    // Given
    const { server, queryClient } = await openManyBrowsers(2);
    server.on("GET", "/api/v0/sessions/current", async () => {
      await held().promise;
      return serverFault();
    });

    // When
    void queryClient.refetchQueries({ queryKey: getGetCurrentSessionQueryKey() });

    // Then
    await expect.poll(() => queryClient.isFetching()).toBe(1);
    // Nothing on the page says that the check runs.
    await twoFrames();
    await Promise.all(writeButtons().map((button) => expect.element(button).toBeEnabled()));
  });

  it("keeps its buttons after a check of the session failed", async () => {
    // Given
    const { server, queryClient } = await openManyBrowsers(2);
    server.on("GET", "/api/v0/sessions/current", serverFault);

    // When
    await queryClient.refetchQueries({ queryKey: getGetCurrentSessionQueryKey() });

    // Then
    await expect.element(page.getByText(/Couldn't check if you're signed in\./)).toBeVisible();
    await Promise.all(writeButtons().map((button) => expect.element(button).toBeEnabled()));
  });

  it("says a failed session refresh failed, keeps the sections, and recovers on Try again", async () => {
    // Given
    const { server, queryClient } = await openSecurity();
    server.on("GET", "/api/v0/sessions/current", serverFault);
    await queryClient.refetchQueries({ queryKey: getGetCurrentSessionQueryKey() });
    const failure = page.getByText(/Couldn't check if you're signed in\./);
    await expect.element(failure).toBeVisible();
    await expect.element(page.getByRole("heading", { name: "Email address" })).toBeVisible();
    server.on("GET", "/api/v0/sessions/current", () => data(server.session));

    // When
    await userEvent.click(page.getByRole("button", { name: "Try again" }));

    // Then
    await expect.element(failure).not.toBeInTheDocument();
  });

  it.each([
    { status: "on", badge: "On", says: "10 of 10 backup codes left." },
    { status: "off", badge: "Off", says: withoutTwoFactor("member") },
  ] as const)(
    "says $badge above what it means that two-factor authentication is $status",
    async ({ status, badge, says }) => {
      // Given
      const { server, queryClient } = await openSecurity();
      server.on("GET", "/api/v0/totp", () =>
        data({ ...twoFactorOff, status, backupCodesLeft: 10, offered: status !== "on" }),
      );

      // When
      await queryClient.refetchQueries({ queryKey: getGetTOTPStatusQueryKey() });

      // Then
      const section = page.getByRole("region", { name: "Two-factor authentication" });
      await expect
        .element(section.getByText(says))
        .toBeBelow(section.getByText(badge, { exact: true }));
      // The risk of being without it.
      const risks = section.getByText(/^Without it,/).elements();
      expect(risks).toHaveLength(status === "off" ? 1 : 0);
    },
  );

  it("says a failed two-factor refresh failed and keeps the row's last state", async () => {
    const { server, queryClient } = await openSecurity();
    await expect.element(page.getByText(withoutTwoFactor("member"))).toBeVisible();

    server.on("GET", "/api/v0/totp", serverFault);
    await queryClient.refetchQueries({ queryKey: getGetTOTPStatusQueryKey() });

    await expect
      .element(page.getByText(/Couldn't check two-factor authentication\./))
      .toBeVisible();
    await expect.element(page.getByText(withoutTwoFactor("member"))).toBeVisible();

    server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
    await userEvent.click(page.getByRole("button", { name: "Try again" }));

    await expect
      .element(page.getByText(/Couldn't check two-factor authentication\./))
      .not.toBeInTheDocument();
  });

  it("says a failed signed-in browsers refresh failed, keeps the list, and reads again on Try again", async () => {
    const { server, queryClient } = await openSecurity();

    server.on("GET", "/api/v0/sessions", serverFault);
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });

    const failure = page
      .getByRole("alert")
      .filter({ hasText: "Couldn't load signed-in browsers." });
    await expect.element(failure).toBeVisible();
    await expect.element(page.getByText(/Firefox on Linux/)).toBeVisible();

    // A second browser signed in meanwhile, so the list shows it was read again.
    server.on("GET", "/api/v0/sessions", () =>
      data({ ...browsers, sessions: [...browsers.sessions, chrome] }),
    );
    await userEvent.click(failure.getByRole("button", { name: "Try again" }));

    await expect
      .element(
        page
          .getByRole("listitem")
          .filter({ hasText: "Chrome on macOS" })
          .getByRole("button", { name: "Sign out", exact: true }),
      )
      .toBeVisible();
    await expect.element(page.getByText(/Firefox on Linux/)).toBeVisible();
    await expect.element(failure).not.toBeInTheDocument();
  });

  // DESIGN.md "States": background re-reads show nothing.
  it.each([
    {
      section: "two-factor authentication",
      path: "/api/v0/totp",
      queryKey: getGetTOTPStatusQueryKey(),
      answer: { status: "on", backupCodesLeft: 7, backupCodesWaiting: false, offered: false },
      shown: "7 of 10 backup codes left.",
      words: checkingStatus,
    },
    {
      section: "the signed-in browsers",
      path: "/api/v0/sessions",
      queryKey: getListSessionsQueryKey(),
      answer: { ...browsers, sessions: [...browsers.sessions, chrome] },
      shown: "Chrome on macOS",
      words: "Loading signed-in browsers...",
    },
  ] as const)(
    "does not say that it reads $section again",
    async ({ path, queryKey, answer, shown, words }) => {
      // Given both sections, and another answer from now on.
      const { server, queryClient } = await openSecurity();
      await expect.element(page.getByText(withoutTwoFactor("member"))).toBeVisible();
      server.on("GET", path, () => data(answer));
      // Every text put in the page, also one gone again before it is painted.
      const drawn: string[] = [];
      const recorder = new MutationObserver((changes) => {
        for (const { addedNodes } of changes)
          for (const node of addedNodes) drawn.push(node.textContent ?? "");
      });
      recorder.observe(document.body, { childList: true, subtree: true });
      onTestFinished(() => recorder.disconnect());

      // When
      await queryClient.refetchQueries({ queryKey });

      // Then
      await expect.poll(() => drawn.join("\n")).toContain(shown);
      expect(drawn.join("\n")).not.toContain(words);
    },
  );

  // DESIGN.md "States": a failure stays until Try again is answered.
  it("keeps the failure of its first check of the session in place while Try again runs", async () => {
    // Given a page whose session could not be read again as its cookie was
    // replaced.
    const { server, queryClient } = await openSecurity();
    server.on("GET", "/api/v0/sessions/current", serverFault);
    await resetSession(queryClient);
    const again = page.getByRole("button", { name: "Try again" });
    await expect.element(again).toBeVisible();
    const { top } = boxOf(again);
    server.on("GET", "/api/v0/sessions/current", () => new Promise<Response>(() => {}));

    // When
    await userEvent.click(again);

    // Then
    const trying = page.getByRole("button", { name: "Trying again..." });
    await expect.element(trying).toBeVisible();
    expect(boxOf(trying).top).toBe(top);
  });

  // DESIGN.md "States": a quick load shows nothing, and what loads keeps its room.
  it("says that it checks the session for the first time only after a moment", async () => {
    // Given a page open as its session's cookie is replaced.
    const { server, queryClient } = await openSecurity();
    server.on("GET", "/api/v0/sessions/current", () => new Promise<Response>(() => {}));

    // When
    void resetSession(queryClient);

    // Then
    const checking = page.getByRole("status").filter({ hasText: "Checking if you're signed in" });
    await expect.element(checking).toBeInTheDocument();
    const moment = rewindMoment(checking.element());
    await expect.element(checking).toHaveStyle("opacity: 0");
    const { height } = boxOf(checking);
    moment.pass();
    await expect.element(checking).toHaveStyle("opacity: 1");
    expect(boxOf(checking).height).toBe(height);
  });

  it.each([
    { section: "two-factor authentication", path: "/api/v0/totp", words: checkingStatus },
    {
      section: "the signed-in browsers",
      path: "/api/v0/sessions",
      words: "Loading signed-in browsers...",
    },
  ] as const)(
    "shows shapes for $section after a moment, in room it holds from the start",
    async ({ path, words }) => {
      // Given a page open as its session's cookie is replaced: Security opens
      // only once it has read the two-factor status.
      const { server, queryClient } = await openSecurity();
      server.on("GET", path, () => new Promise<Response>(() => {}));

      // When
      void resetSession(queryClient);

      // Then
      await expect.element(page.getByText(words)).toBeInTheDocument();
      const shapes = page.getByText(words).element().nextElementSibling;
      if (!(shapes instanceof HTMLElement)) throw new Error("no shapes");
      const moment = rewindMoment(shapes);
      await expect.element(shapes).toHaveStyle("opacity: 0");
      const { height } = boxOf(shapes);
      moment.pass();
      await expect.element(shapes).toHaveStyle("opacity: 1");
      expect(boxOf(shapes).height).toBe(height);
    },
  );

  // web/AGENTS.md "Reading and writing data": a page does not send its
  // loader's read again as it opens.
  it.each(
    (["admin", "member"] as const).flatMap((role) =>
      (["on", "off"] as const).flatMap((status) =>
        [fullSize.width, phoneSize.width].map((width) => ({ role, status, width })),
      ),
    ),
  )(
    "moves no section as it opens, and reads two-factor once: $status, for a role of $role, at $width px",
    async ({ role, status, width }) => {
      // Given a status on its way, and where the section below stands from the
      // first moment it is drawn.
      await page.viewport(width, wholePageHeight);
      const server = fakeServer({ ...memberSession, role });
      const asked = held();
      const read = held();
      let reads = 0;
      server.on("GET", "/api/v0/sessions", () => data(browsers));
      server.on("GET", "/api/v0/totp", async () => {
        reads += 1;
        asked.resolve();
        await read.promise;
        return data({
          ...twoFactorOff,
          status,
          backupCodesLeft: status === "on" ? 10 : 0,
          offered: status !== "on",
        });
      });
      server.on("GET", "/api/v0/system-email", serverFault);
      const router = await appRouter("/forgot-password", server);
      await render(<RouterProvider router={router} />);
      const tops = new Set<number>();
      watchPage(() => {
        const next = page.getByRole("heading", { name: "Signed-in browsers" }).query();
        if (next) tops.add(boxOf(next).top);
      });

      // When
      void router.navigate({ to: "/settings/security" });
      await asked.promise;
      await twoFrames();
      read.resolve();

      // Then
      await expect.element(page.getByRole("link", { name: /two-factor/ })).toBeVisible();
      await expect.poll(() => router.options.context.queryClient.isFetching()).toBe(0);
      await twoFrames();
      expect([...tops]).toHaveLength(1);
      expect(reads).toBe(1);
    },
  );

  it.each([
    ["answers a fault", serverFault],
    ["finds no connection", lose],
  ] as const)(
    "opens without a second try when the two-factor read %s, and the row says so",
    async (_, answer) => {
      // Given the app's own rules for trying a read again, whose waits never end
      // while the clock stands still.
      const clock = fakeClock();
      const server = fakeServer(memberSession);
      server.on("GET", "/api/v0/sessions", () => data(browsers));
      server.on("GET", "/api/v0/totp", answer);
      const router = await appRouter("/forgot-password", server, (client) =>
        client.setDefaultOptions(retryOptions),
      );
      await render(<RouterProvider router={router} />);

      // When
      void router.navigate({ to: "/settings/security" });

      // Then
      await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();
      // The row's own tries, by the app's rules.
      await seconds(clock, 4);
      await expect
        .element(page.getByText(/Couldn't check two-factor authentication\./))
        .toBeVisible();
    },
  );

  it("keeps focus on the browsers' Try again while it reads, and says so", async () => {
    // Given
    const { server, queryClient } = await openSecurity();
    server.on("GET", "/api/v0/sessions", serverFault);
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });
    const retry = page.getByRole("button", { name: "Try again" });
    await expect.element(retry).toBeVisible();
    const read = held();
    server.on("GET", "/api/v0/sessions", async () => {
      await read.promise;
      return data(browsers);
    });

    // When
    retry.element().focus();
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(page.getByRole("button", { name: "Trying again..." })).toHaveFocus();
    read.resolve();
    await expect.element(page.getByRole("heading", { name: "Signed-in browsers" })).toHaveFocus();
  });

  it("holds the other rows' Sign out, and that of all others, while a browser is signed out", async () => {
    // Given
    const { server } = await openManyBrowsers(2);
    await expect.element(allOthers()).toBeEnabled();
    server.on("DELETE", "/api/v0/sessions/{id}", () => new Promise<Response>(() => {}));

    // When
    await userEvent.click(signOutOf("Chrome 1"));

    // Then
    await expect.element(allOthers()).toBeDisabled();
    await expect.element(signOutOf("Chrome 2")).toBeDisabled();
    await expect.element(ownSignOut()).toBeDisabled();
  });

  it("holds every other button that writes while this browser is signed out", async () => {
    // Given
    const { server } = await openManyBrowsers(2);
    server.on("DELETE", "/api/v0/sessions/current", () => new Promise<Response>(() => {}));

    // When
    await userEvent.click(ownSignOut());

    // Then
    await expect.element(allOthers()).toBeDisabled();
    await expect.element(signOutOf("Chrome 1")).toBeDisabled();
    await expect
      .element(page.getByRole("button", { name: "Send verification link" }))
      .toBeDisabled();
  });

  it("holds Sign out of this browser under a list that doesn't name it while a browser is signed out", async () => {
    // Given
    const { server, queryClient } = await openSecurity();
    server.on("GET", "/api/v0/sessions", () => data({ ...browsers, sessions: [chrome] }));
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });
    await expect.element(ownSignOut()).toBeBelow(rowOf("Chrome"));
    server.on("DELETE", "/api/v0/sessions/{id}", () => new Promise<Response>(() => {}));

    // When
    await userEvent.click(signOutOf("Chrome"));

    // Then
    await expect.element(ownSignOut()).toBeDisabled();
  });

  // A read sent beside a Sign out could get a 401 of a session it ends.
  it.each([
    { which: "another browser", press: () => userEvent.click(signOutOf("Chrome 1")) },
    { which: "this browser", press: () => userEvent.click(ownSignOut()) },
  ])("holds the browsers' Try again while $which is signed out", async ({ press }) => {
    // Given
    const { server, queryClient } = await openManyBrowsers(2);
    server.on("GET", "/api/v0/sessions", serverFault);
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });
    const retry = page.getByRole("button", { name: "Try again" });
    await expect.element(retry).toBeEnabled();
    server.on("DELETE", "/api/v0/sessions/{id}", () => new Promise<Response>(() => {}));
    server.on("DELETE", "/api/v0/sessions/current", () => new Promise<Response>(() => {}));

    // When
    await press();

    // Then
    await expect.element(retry).toBeDisabled();
  });

  // A failed Sign out's toast stands above the question, and stays in use.
  it("signs out no other browser from an open question while the toast's Try again signs out this one", async () => {
    // Given
    const { server } = await openManyBrowsers(2);
    server.once("DELETE", "/api/v0/sessions/current", () => problem(forbidden));
    await userEvent.click(page.getByRole("button", { name: "ana@example.com" }));
    await userEvent.click(
      page.getByRole("dialog", { name: "Member menu" }).getByRole("button", { name: "Sign out" }),
    );
    const again = page.getByRole("button", { name: "Try again" });
    await expect.element(again).toBeVisible();
    await askAllOthers();
    server.on("DELETE", "/api/v0/sessions/current", () => new Promise<Response>(() => {}));
    await userEvent.click(again);
    await expect.element(page.getByRole("button", { name: "Trying again..." })).toBeVisible();

    // When
    await userEvent.click(question().getByRole("button", { name: "Sign out of other browsers" }));

    // Then
    await twoFrames();
    expect(server.requests.some(({ path }) => path === "/api/v0/sessions/others")).toBe(false);
  });

  it("focuses the page's title once Try again has checked the session", async () => {
    // Given
    const { server, queryClient } = await openSecurity();
    server.on("GET", "/api/v0/sessions/current", serverFault);
    await queryClient.refetchQueries({ queryKey: getGetCurrentSessionQueryKey() });
    const retry = page.getByRole("button", { name: "Try again" });
    await expect.element(retry).toBeVisible();
    server.on("GET", "/api/v0/sessions/current", () => data(server.session));

    // When
    retry.element().focus();
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(retry).not.toBeInTheDocument();
    const title = page.getByRole("heading", { level: 1, name: "Security" });
    await expect.element(title).toHaveFocus();
    expect(focusRingCut(title.element())).toBeUndefined();
  });

  it.each([
    { name: "Chrome", width: phoneSize.width },
    { name: "Chrome", width: narrowestWidth },
    { name: "A browser with a wordthatistoolongforanyline", width: narrowestWidth },
  ])("keeps Sign out beside $name in a $width px window", async ({ name, width }) => {
    // When
    const { row, words, details, button } = await openBrowserRow(width, name);

    // Then
    expect(details).toBeLeftOf(button);
    expect(button).toLineUpWith(row, "right");
    // Not of the row: the last one has no room under its words.
    expect(button).toLineUpWith(words, "middle");
  });

  it.each(listSizes)(
    "moves nothing in its list as a Sign out starts at $width px with text at $percent%",
    async ({ width, percent }) => {
      // Given
      const { press, running, places } = await openThree(width, percent);
      const atRest = places();

      // When
      await press();

      // Then
      await expect.element(running).toBeVisible();
      expect(places()).toEqual(atRest);
    },
  );

  it.each(listSizes)(
    "moves nothing in its list as a Sign out ends at $width px with text at $percent%",
    async ({ width, percent }) => {
      // Given
      const { press, running, places, names, end } = await openThree(width, percent);
      await press();
      await expect.element(running).toBeVisible();
      const whileRunning = places();
      const order = names();

      // When
      end("signed out");

      // Then
      await expect.element(markOf("Chrome")).toBeVisible();
      expect(names()).toEqual(order);
      expect(places()).toEqual(whileRunning);
    },
  );

  // Why it failed stands under the row, whose words and those above it hold still.
  it.each(listSizes)(
    "moves no words above it as a Sign out ends, failed, at $width px with text at $percent%",
    async ({ width, percent }) => {
      // Given
      const { press, running, wordsDown, end } = await openThree(width, percent);
      await press();
      await expect.element(running).toBeVisible();
      const whileRunning = wordsDown();

      // When
      end("failed");

      // Then
      await expect.element(page.getByRole("alert")).toBeVisible();
      expect(wordsDown()).toEqual(whileRunning);
    },
  );

  it("gives another browser's details the whole row in a phone's window with large text", async () => {
    // Given
    doubleTextSize();

    // When
    const { row, details, lastLine, button } = await openBrowserRow(phoneSize.width);

    // Then
    expect(details.width).toBe(row.width);
    // Under them, with space between, from where they start.
    expect(button.top).toBeGreaterThan(lastLine.bottom);
    expect(button).toLineUpWith(details, "left");
  });

  it("puts Sign out of all other browsers first, then this browser", async () => {
    // Given a server that names this browser last, as its oldest sign-in.
    const { server, queryClient } = await openSecurity();
    server.on("GET", "/api/v0/sessions", () =>
      data({ ...browsers, sessions: [chrome, ...browsers.sessions] }),
    );

    // When
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });

    // Then
    await expect.element(rowOf("Chrome")).toBeBelow(rowOf("Firefox"));
    await expect.element(rowOf("Firefox")).toBeBelow(allOthers());
    await expect.element(ownSignOut()).toBeInside(rowOf("Firefox"));
  });

  it("keeps the time a browser was last active on one line in a phone's window", async () => {
    // Given the longest day and time, as the reader's own clock writes them.
    const at = new Date(2026, 9, 28, 22, 58);
    await page.viewport(phoneSize.width, phoneSize.height);

    // When
    await openSecurity({
      ...browsers,
      sessions: [...browsers.sessions, { ...chrome, lastActiveAt: at.toISOString() }],
    });

    // Then
    const line = rowOf("Chrome").getByText(`Last active ${momentText(at)}`, { exact: true });
    await expect.element(line).toBeVisible();
    expect(linesOf(line, clockTime.format(at))).toBe(1);
  });

  // Every row's button is called "Sign out" (DESIGN.md "Known limits").
  it.each([
    { which: "this browser", name: "Firefox", says: "Firefox on Linux This browser" },
    { which: "another browser", name: "Chrome", says: "Chrome on macOS" },
  ])("describes the Sign out of $which by its name and sign-in", async ({ name, says }) => {
    // When
    await openSecurity({ ...browsers, sessions: [...browsers.sessions, chrome] });

    // Then
    const signedIn = `Signed in ${momentText(new Date(chrome.signedInAt))} from 203.0.113.7`;
    await expect.element(signOutOf(name)).toHaveAccessibleDescription(`${says} ${signedIn}`);
  });

  it.each([
    {
      address: "verified",
      says: "If you don't recognise a browser, sign it out and reset your password: someone else might know it.",
      links: 1,
    },
    // No reset link reaches such an address.
    {
      address: "not verified",
      says: "If you don't recognise a browser, sign it out. Someone else might know your password, which you can reset once your email address is verified.",
      links: 0,
    },
  ] as const)(
    "says what to do about an unknown browser to a member whose address is $address",
    async ({ address, says, links }) => {
      // When
      await openSecurity(browsers, address);

      // Then
      const advice = page.getByText(/^If you don't recognise a browser/);
      await expect.element(advice).toMatchTextContent(says);
      const reset = advice.getByRole("link", { name: "reset your password" });
      expect(reset.elements().map((link) => link.getAttribute("href"))).toEqual(
        Array.from({ length: links }, () => "/forgot-password"),
      );
    },
  );

  it("says that a browser was active within the time the server can be behind", async () => {
    // Given a server that can be two hours behind.
    const { server, queryClient } = await openSecurity();
    const lastActiveAt = new Date(Date.now() - 90 * 60_000).toISOString();
    server.on("GET", "/api/v0/sessions", () =>
      data({
        ...browsers,
        lastActiveDelaySeconds: 7200,
        sessions: [...browsers.sessions, { ...chrome, lastActiveAt }],
      }),
    );

    // When
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });

    // Then
    await expect.element(rowOf("Chrome").getByText("Active in the last 2 hours")).toBeVisible();
  });

  it("says that no other browsers are signed in on a page opened with this one alone", async () => {
    // When
    await openSecurity();

    // Then
    await expect.element(noOthers()).toBeVisible();
    expect(allOthers().query()).toBeNull();
  });

  it.each([
    {
      which: "one in the middle",
      others: 30,
      ended: "Chrome 20",
      kept: ["Chrome 19", "Chrome 21"],
    },
    // Both leave the page at its end.
    { which: "the last one", others: 30, ended: "Chrome 30", kept: ["Chrome 28", "Chrome 29"] },
    { which: "the only other", others: 1, ended: "Chrome 1", kept: ["Firefox"] },
  ])("moves no row in a narrow window as $which is signed out", async ({ others, ended, kept }) => {
    // Given
    await page.viewport(narrowestWidth, phoneSize.height);
    await openManyBrowsers(others);
    drawAsSafari();
    signOutOf(ended).element().scrollIntoView({ block: "center" });
    const before = placesOf([...kept, ended]);

    // When
    await pressInMiddle(ended);

    // Then
    await expect.element(markOf(ended)).toBeVisible();
    await expect.element(rowOf(ended)).toHaveFocus();
    expect(placesOf([...kept, ended])).toEqual(before);
  });

  it.each(["top", "bottom"] as const)(
    "moves no row as one that the window cuts at its %s is signed out",
    async (edge) => {
      // Given
      await openManyBrowsers(30);
      const row = rowOf("Chrome 15").element();
      row.scrollIntoView({ block: edge === "top" ? "start" : "end" });
      // In whole pixels: WebKit rounds a scroll by part of one only frames later.
      const cut = Math.round(boxOf(row).height / 4);
      pageBox().scrollBy(0, edge === "top" ? cut : -cut);
      await expect.element(row).not.toBeInside(pageBox());
      await twoFrames();
      const all = ["Chrome 14", "Chrome 15", "Chrome 16"];
      const before = placesOf(all);

      // When
      signOutOf("Chrome 15").element().focus({ preventScroll: true });
      await userEvent.keyboard("{Enter}");

      // Then
      await expect.element(rowOf("Chrome 15")).toHaveFocus();
      expect(placesOf(all)).toEqual(before);
    },
  );

  it.each([
    { answer: "the browser is signed out", reply: () => data({ ended: 1 }) },
    {
      answer: "it was signed out already",
      reply: () => problem(notFound, "/api/v0/problems/session-not-found"),
    },
    { answer: "the answer is lost but it worked", reply: () => lose() },
  ])("says Signed out in the row, which takes focus, when $answer", async ({ reply }) => {
    // Given
    const { server, end } = await openManyBrowsers(30);
    server.on("DELETE", "/api/v0/sessions/{id}", ({ params }) => {
      end(params.id);
      return reply();
    });

    // When
    await pressInMiddle("Chrome 20");

    // Then
    await expect.element(markOf("Chrome 20")).toBeVisible();
    await expect.element(rowOf("Chrome 20")).toHaveFocus();
    expect(signOutOf("Chrome 20").query()).toBeNull();
    expect(page.getByRole("alert").query()).toBeNull();
  });

  it.each([
    {
      answer: "it was signed out already",
      reply: () => problem(notFound, "/api/v0/problems/session-not-found"),
    },
    { answer: "the answer is lost but it worked", reply: () => lose() },
  ])(
    "leaves a member who went on to the sidebar there, and the page where it is, when $answer",
    async ({ reply }) => {
      // Given
      const { server, end } = await openManyBrowsers(30);
      const answer = held();
      server.on("DELETE", "/api/v0/sessions/{id}", async ({ params }) => {
        await answer.promise;
        end(params.id);
        return reply();
      });
      await pressInMiddle("Chrome 20");
      const link = page.getByRole("link", { name: "Connected accounts" }).first();
      link.element().focus({ preventScroll: true });
      const before = placesOf(["Chrome 19", "Chrome 21"]);

      // When
      answer.resolve();

      // Then
      await expect.element(markOf("Chrome 20")).toBeVisible();
      expect(placesOf(["Chrome 19", "Chrome 21"])).toEqual(before);
      expect(page.getByRole("alert").query()).toBeNull();
      await expect.element(link).toHaveFocus();
    },
  );

  // A screen reader announces only what comes into a region it knew before
  // (WCAG 2.2, 4.1.3).
  it("says Signed out in a status that the row had before", async () => {
    // Given
    await openManyBrowsers(2);
    const status = rowOf("Chrome 1").getByRole("status").element();

    // When
    await userEvent.click(signOutOf("Chrome 1"));

    // Then
    await expect.element(status).toHaveTextContent("Signed out");
  });

  it("signs out no other browser when Enter is pressed once more", async () => {
    // Given
    const { server } = await openManyBrowsers(3);
    await pressInMiddle("Chrome 2");
    await expect.element(markOf("Chrome 2")).toBeVisible();
    await expect.element(signOutOf("Chrome 3")).toBeEnabled();

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await twoFrames();
    expect(server.requests.filter(({ method }) => method === "DELETE")).toHaveLength(1);
  });

  it("goes on to the next browser's Sign out with Tab", async () => {
    // Given
    await openManyBrowsers(3);
    await pressInMiddle("Chrome 2");
    await expect.element(rowOf("Chrome 2")).toHaveFocus();
    await expect.element(signOutOf("Chrome 3")).toBeEnabled();

    // When
    await userEvent.keyboard("{Tab}");

    // Then
    await expect.element(signOutOf("Chrome 3")).toHaveFocus();
  });

  it("keeps each browser signed out marked in its place as the next one is", async () => {
    // Given
    await page.viewport(railSize.width, wholePageHeight);
    const all = [1, 2, 3, 4, 5].map((n) => `Chrome ${n}`);
    await openManyBrowsers(all.length);
    const before = placesOf(all);
    await signOutInRow("Chrome 3");
    await signOutInRow("Chrome 1");

    // When
    await signOutInRow("Chrome 4");

    // Then
    for (const name of ["Chrome 1", "Chrome 3", "Chrome 4"])
      expect(markOf(name).query()).not.toBeNull();
    for (const name of ["Chrome 2", "Chrome 5"]) expect(markOf(name).query()).toBeNull();
    expect(placesOf(all)).toEqual(before);
  });

  it("shows no browser signed out before once the member comes back to Security", async () => {
    // Given
    const { server } = await openManyBrowsers(2);
    server.on("GET", "/api/v0/connected-accounts/providers", () => data({ offered: [] }));
    await signOutInRow("Chrome 1");
    await userEvent.click(page.getByRole("link", { name: "Connected accounts" }).first());
    // Not until Security is out of sight: on a slow machine the loading view
    // covers it first, and going back then is to the page that was never left.
    await expect
      .element(page.getByRole("heading", { level: 1, name: "Connected accounts" }))
      .toBeVisible();

    // When
    await userEvent.click(page.getByRole("link", { name: "Security" }).first());

    // Then
    await expect.element(rowOf("Chrome 2")).toBeVisible();
    expect(rowOf("Chrome 1").query()).toBeNull();
  });

  it("lists no browser signed out as the member came back, though a read from before that still names it", async () => {
    // Given a Sign out left while it ran, and a read of the list sent as the
    // member came back, whose answer, with that browser, is on its way.
    const { server, queryClient } = await openManyBrowsers(2);
    server.on("GET", "/api/v0/connected-accounts/providers", () => data({ offered: [] }));
    const answer = held();
    server.once("DELETE", "/api/v0/sessions/{id}", async (_, earlier) => {
      await answer.promise;
      return earlier();
    });
    await userEvent.click(signOutOf("Chrome 1"));
    await userEvent.click(page.getByRole("link", { name: "Connected accounts" }).first());
    await expect
      .element(page.getByRole("heading", { level: 1, name: "Connected accounts" }))
      .toBeVisible();
    const read = held();
    let reading = false;
    server.once("GET", "/api/v0/sessions", async (_, earlier) => {
      const old = await earlier();
      reading = true;
      await read.promise;
      return old;
    });
    await userEvent.click(page.getByRole("link", { name: "Security" }).first());
    await expect.element(signOutOf("Chrome 1")).toBeVisible();
    await expect.poll(() => reading).toBe(true);

    // When
    answer.resolve();

    // Then
    await expect.element(rowOf("Chrome 1")).not.toBeInTheDocument();
    read.resolve();
    await expect.poll(() => queryClient.isFetching()).toBe(0);
    await twoFrames();
    expect(rowOf("Chrome 1").query()).toBeNull();
  });

  it("says why a browser wasn't signed out in that browser's row", async () => {
    // Given
    const clock = fakeClock();
    const { server } = await openManyBrowsers(30);
    server.on("DELETE", "/api/v0/sessions/{id}", aSecondLater(clock, serverFault));

    // When
    await pressInMiddle("Chrome 20");

    // Then
    await expect
      .element(page.getByRole("alert"))
      .toMatchTextContent("Chrome 20 on macOS is still signed in. Try again.");
    await expect.element(page.getByRole("alert")).toBeInside(rowOf("Chrome 20"));
  });

  it.each([
    { refusal: "a 404 that is not amplop's", answer: () => problem(notFound) },
    {
      refusal: "a 409 that says the browser is gone",
      answer: () => problem(conflict, "/api/v0/problems/session-not-found"),
    },
  ])("keeps a browser's Sign out after $refusal", async ({ answer }) => {
    // Given
    const { server } = await openManyBrowsers(3);
    server.on("DELETE", "/api/v0/sessions/{id}", answer);

    // When
    await pressInMiddle("Chrome 2");

    // Then
    await expect.element(rowOf("Chrome 2").getByRole("alert")).toMatchTextContent("It failed.");
    await expect.element(signOutOf("Chrome 2")).toBeVisible();
  });

  it("keeps focus on a browser's Sign out while it runs", async () => {
    // Given
    const { server } = await openManyBrowsers(2);
    server.on("DELETE", "/api/v0/sessions/{id}", () => new Promise<Response>(() => {}));

    // When
    await pressInMiddle("Chrome 1");

    // Then
    await expect
      .element(rowOf("Chrome 1").getByRole("button", { name: "Signing out..." }))
      .toHaveFocus();
  });

  it("keeps focus on Sign out, and its row in place, when the sign-out fails", async () => {
    // Given
    await page.viewport(railSize.width, wholePageHeight);
    const { server } = await openManyBrowsers(3);
    server.on("DELETE", "/api/v0/sessions/{id}", serverFault);
    const before = placesOf(["Chrome 1", "Chrome 2"]);

    // When
    await pressInMiddle("Chrome 2");

    // Then
    await expect.element(page.getByRole("alert")).toBeVisible();
    await expect.element(signOutOf("Chrome 2")).toHaveFocus();
    expect(placesOf(["Chrome 1", "Chrome 2"])).toEqual(before);
  });

  it("keeps a failure in its row, and every row in place, as another browser is signed out", async () => {
    // Given
    await page.viewport(railSize.width, wholePageHeight);
    const { server } = await openManyBrowsers(3);
    server.once("DELETE", "/api/v0/sessions/{id}", serverFault);
    await userEvent.click(signOutOf("Chrome 1"));
    await expect.element(rowOf("Chrome 1").getByRole("alert")).toBeVisible();
    await expect.element(signOutOf("Chrome 2")).toBeEnabled();
    const all = ["Chrome 1", "Chrome 2", "Chrome 3"];
    const before = placesOf(all);

    // When
    await signOutInRow("Chrome 2");

    // Then
    await expect.element(rowOf("Chrome 1").getByRole("alert")).toBeVisible();
    expect(placesOf(all)).toEqual(before);
  });

  it("keeps each row's own reason as the next browser isn't signed out either", async () => {
    // Given
    const { server } = await openManyBrowsers(2);
    server.once("DELETE", "/api/v0/sessions/{id}", () => problem(tooManyRequests));
    await userEvent.click(signOutOf("Chrome 1"));
    const first = rowOf("Chrome 1").getByText("It failed. Try again later.");
    await expect.element(first).toBeVisible();
    server.once("DELETE", "/api/v0/sessions/{id}", serverFault);

    // When
    await userEvent.click(signOutOf("Chrome 2"));

    // Then
    await expect.element(rowOf("Chrome 2").getByRole("alert")).toBeVisible();
    await expect.element(first).toBeVisible();
  });

  it("lists a browser once that is signed out at the second try", async () => {
    // Given
    const { server } = await openManyBrowsers(2);
    server.once("DELETE", "/api/v0/sessions/{id}", serverFault);
    await userEvent.click(signOutOf("Chrome 1"));
    await expect.element(rowOf("Chrome 1").getByRole("alert")).toBeVisible();

    // When
    await userEvent.click(signOutOf("Chrome 1"));

    // Then
    await expect.element(markOf("Chrome 1").first()).toBeVisible();
    expect(rowOf("Chrome 1").elements()).toHaveLength(1);
  });

  it("takes a failure away as its browser is tried again", async () => {
    // Given
    const { server } = await openManyBrowsers(2);
    server.once("DELETE", "/api/v0/sessions/{id}", serverFault);
    await userEvent.click(signOutOf("Chrome 1"));
    await expect.element(rowOf("Chrome 1").getByRole("alert")).toBeVisible();
    await expect.element(signOutOf("Chrome 1")).toBeEnabled();
    server.on("DELETE", "/api/v0/sessions/{id}", async () => {
      await held().promise;
      return serverFault();
    });

    // When
    await userEvent.click(signOutOf("Chrome 1"));

    // Then
    await expect.element(rowOf("Chrome 1").getByRole("alert")).not.toBeInTheDocument();
  });

  it("leaves only this browser once all others are signed out, one marked before included", async () => {
    // Given
    await openManyBrowsers(4);
    await signOutInRow("Chrome 2");

    // When
    await signOuts.allOthers.press();

    // Then
    await expect.element(noOthers()).toBeVisible();
    await expect.element(rowOf("Firefox")).toBeBelow(noOthers());
    for (const n of [1, 2, 3, 4]) expect(rowOf(`Chrome ${n}`).query()).toBeNull();
    await expect.element(page.getByRole("heading", { name: "Signed-in browsers" })).toHaveFocus();
  });

  it.each([
    { given: "", marked: [], ready: async () => {} },
    {
      given: ", and keeps one marked before",
      marked: ["Chrome 2"],
      ready: () => signOutInRow("Chrome 2"),
    },
  ])(
    "says that no other browsers are signed in when that answer is lost but it worked$given",
    async ({ marked, ready }) => {
      // Given
      const { server } = await openManyBrowsers(3);
      await ready();
      server.on("DELETE", "/api/v0/sessions/others", async (_, earlier) => {
        await earlier();
        return lose();
      });

      // When
      await signOuts.allOthers.press();

      // Then
      await expect.element(noOthers()).toBeVisible();
      await expect.element(question()).not.toBeInTheDocument();
      await expect.element(page.getByRole("heading", { name: "Signed-in browsers" })).toHaveFocus();
      expect(page.getByRole("alert").query()).toBeNull();
      for (const name of marked) expect(markOf(name).query()).not.toBeNull();
    },
  );

  it("says that no other browsers are signed in once the only other is signed out", async () => {
    // Given
    await openManyBrowsers(1);

    // When
    await userEvent.click(signOutOf("Chrome 1"));

    // Then
    await expect.element(noOthers()).toBeVisible();
    expect(allOthers().query()).toBeNull();
  });

  it.each([
    { asked: "", ask: async () => {} },
    {
      asked: ", with the question open",
      ask: askAllOthers,
    },
  ])(
    "says so as the last other browser goes by itself$asked, and stays in place",
    async ({ ask }) => {
      // Given
      const { end, queryClient } = await openManyBrowsers(1);
      const before = placesOf(["Firefox"]);
      await ask();
      end(other(1).id);

      // When
      await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });

      // Then
      await expect.element(question()).not.toBeInTheDocument();
      await expect.element(noOthers()).toBeVisible();
      expect(placesOf(["Firefox"])).toEqual(before);
    },
  );

  it("asks nothing by itself as a browser signs in after the question went with the last one", async () => {
    // Given
    const { end, signIn, queryClient } = await openManyBrowsers(1);
    await askAllOthers();
    end(other(1).id);
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });
    await expect.element(question()).not.toBeInTheDocument();
    signIn(other(2));

    // When
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });

    // Then
    await expect.element(allOthers()).toBeEnabled();
    await twoFrames();
    expect(question().query()).toBeNull();
  });

  it("offers Sign out of all other browsers again once a browser signs in after it", async () => {
    // Given
    const { signIn, queryClient } = await openManyBrowsers(2);
    await signOuts.allOthers.press();
    await expect.element(noOthers()).toBeVisible();
    signIn(other(3));

    // When
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });

    // Then
    await expect.element(allOthers()).toBeEnabled();
    expect(noOthers().query()).toBeNull();
  });

  it("keeps the question of all others open until they are signed out", async () => {
    // Given
    const { server } = await openManyBrowsers(2);
    const answer = held();
    server.on("DELETE", "/api/v0/sessions/others", async (_, earlier) => {
      await answer.promise;
      return earlier();
    });

    // When
    await signOuts.allOthers.press();

    // Then
    await expect.element(question().getByRole("button", { name: "Signing out..." })).toBeVisible();
    await twoFrames();
    // One that closes still shows while it fades.
    expect(question().element().closest("[data-exiting]")).toBeNull();
    answer.resolve();
    await expect.element(question()).not.toBeInTheDocument();
    await expect.element(noOthers()).toBeVisible();
  });

  it("says in the question why all others weren't signed out, and tries again at one press", async () => {
    // Given
    const clock = fakeClock();
    const { server } = await openManyBrowsers(2);
    server.once("DELETE", "/api/v0/sessions/others", aSecondLater(clock, serverFault));
    await endAllOthers(clock);
    await expect
      .element(question().getByRole("alert"))
      .toMatchTextContent("Other browsers are still signed in. Try again.");

    // When
    await userEvent.click(
      question().getByRole("button", { name: "Sign out of other browsers", exact: true }),
    );

    // Then
    await expect.element(question()).not.toBeInTheDocument();
    await expect.element(noOthers()).toBeVisible();
  });

  it("asks about all others again without why it failed before", async () => {
    // Given
    const { server } = await openManyBrowsers(2);
    server.on("DELETE", "/api/v0/sessions/others", serverFault);
    await signOuts.allOthers.press();
    await expect.element(question().getByRole("alert")).toBeVisible();
    await userEvent.click(question().getByRole("button", { name: "Cancel" }));
    await expect.element(question()).not.toBeInTheDocument();

    // When
    await askAllOthers();

    // Then
    expect(page.getByRole("alert").query()).toBeNull();
  });

  it.each([
    { which: "one in the middle", gone: 20, next: "Chrome 21", unmoved: ["Chrome 19"] },
    // The page gets shorter at its end, so it may move.
    { which: "the last one", gone: 30, next: "Chrome 29", unmoved: [] },
  ])(
    "focuses the browser that took the place of $which signed out elsewhere",
    async ({ gone, next, unmoved }) => {
      // Given
      const { end, queryClient } = await openManyBrowsers(30);
      const button = signOutOf(`Chrome ${gone}`).element();
      button.scrollIntoView({ block: "center" });
      button.focus({ preventScroll: true });
      const before = placesOf(unmoved);
      end(other(gone).id);

      // When
      await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });

      // Then
      await expect.element(rowOf(next)).toHaveFocus();
      await expect.element(rowOf(next)).toBeInViewport();
      expect(placesOf(unmoved)).toEqual(before);
      expect(rowOf(`Chrome ${gone}`).query()).toBeNull();
    },
  );

  it.each([
    { which: "a browser is signed out", reply: () => data({ ended: 1 }) },
    {
      which: "one was signed out already",
      reply: () => problem(notFound, "/api/v0/problems/session-not-found"),
    },
  ])("says Signed out when $which, also when the list can't be read again", async ({ reply }) => {
    // Given
    const { server } = await openManyBrowsers(2);
    server.on("DELETE", "/api/v0/sessions/{id}", () => {
      server.on("GET", "/api/v0/sessions", serverFault);
      return reply();
    });

    // When
    await userEvent.click(signOutOf("Chrome 1"));

    // Then
    await expect.element(page.getByText(/Couldn't load signed-in browsers\./)).toBeVisible();
    expect(markOf("Chrome 1").query()).not.toBeNull();
    expect(signOutOf("Chrome 1").query()).toBeNull();
  });

  it("drops all other browsers from the list, also when it can't be read again", async () => {
    // Given
    const { server } = await openManyBrowsers(2);
    server.on("DELETE", "/api/v0/sessions/others", () => {
      server.on("GET", "/api/v0/sessions", serverFault);
      return data({ ended: 2 });
    });

    // When
    await signOuts.allOthers.press();

    // Then
    await expect.element(page.getByText(/Couldn't load signed-in browsers\./)).toBeVisible();
    for (const name of ["Chrome 1", "Chrome 2"]) expect(rowOf(name).query()).toBeNull();
    await expect.element(rowOf("Firefox")).toBeVisible();
    expect(noOthers().query()).not.toBeNull();
  });

  // Someone may have signed in since the last read that worked.
  it("offers Sign out of all other browsers again once the list that named none can't be read", async () => {
    // When
    await openUnread(0);

    // Then
    await expect.element(allOthers()).toBeEnabled();
    expect(noOthers().query()).toBeNull();
  });

  it("says that no other browsers are signed in again once the list is read after a failure", async () => {
    // Given
    const { server } = await openUnread(0);
    server.on("GET", "/api/v0/sessions", () => data(browsers));

    // When
    await userEvent.click(page.getByRole("button", { name: "Try again" }));

    // Then
    await expect.element(noOthers()).toBeVisible();
    expect(allOthers().query()).toBeNull();
  });

  it("says that no other browsers are signed in once all are signed out, though the list still can't be read", async () => {
    // Given
    const { clock } = await openUnread(0);

    // When
    await endAllOthers(clock);

    // Then
    await expect.element(question()).not.toBeInTheDocument();
    // The answer takes the failure away until the list is read again.
    await expect.element(page.getByText(/Couldn't load signed-in browsers\./)).toBeVisible();
    expect(noOthers().query()).not.toBeNull();
  });

  it("says in the question that other browsers might still be signed in when the list that named none can't be read", async () => {
    // Given
    const { server, clock } = await openUnread(0);
    server.on("DELETE", "/api/v0/sessions/others", () => lose());

    // When
    await endAllOthers(clock);

    // Then
    await expect
      .element(question().getByRole("alert"))
      .toMatchTextContent("Other browsers might still be signed in. Try again.");
  });

  it("offers Sign out of all other browsers again when the list, read since they were signed out, can't be read any more", async () => {
    // Given
    const clock = fakeClock();
    const { server, queryClient } = await openManyBrowsers(2);
    await endAllOthers(clock);
    await expect.element(noOthers()).toBeVisible();
    await clock.advance(1000);
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });
    await clock.advance(1000);
    server.on("GET", "/api/v0/sessions", serverFault);

    // When
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });

    // Then
    await expect.element(allOthers()).toBeEnabled();
    expect(noOthers().query()).toBeNull();
  });

  it("signs out all other browsers where the list could not be read even once", async () => {
    // Given
    const clock = fakeClock();
    const server = fakeServer(memberSession);
    server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
    server.on("GET", "/api/v0/sessions", serverFault);
    server.on("DELETE", "/api/v0/sessions/others", () => data({ ended: 2 }));
    const router = await appRouter("/settings/security", server);
    await render(<RouterProvider router={router} />);
    await expect.element(allOthers()).toBeEnabled();

    // When
    await endAllOthers(clock);

    // Then
    await expect.element(question()).not.toBeInTheDocument();
    await expect.element(noOthers()).toBeVisible();
  });

  it("doesn't say that no other browsers are signed in as the only one named is signed out", async () => {
    // Given
    const { server } = await openUnread(1);
    server.on("GET", "/api/v0/sessions", () => new Promise<Response>(() => {}));

    // When
    await userEvent.click(signOutOf("Chrome 1"));

    // Then
    await expect.element(markOf("Chrome 1")).toBeVisible();
    await expect.element(allOthers()).toBeEnabled();
    expect(noOthers().query()).toBeNull();
  });

  // The others may have been active since that read.
  it("words when the others were active from the last read that worked, after one is signed out", async () => {
    // Given browsers active half an hour before the list was read.
    fakeClock();
    const halfHour = 30 * 60_000;
    const lastActiveAt = new Date(Date.now() - halfHour).toISOString();
    const { server } = await openSecurity({
      ...browsers,
      sessions: [
        ...browsers.sessions,
        { ...other(1), lastActiveAt },
        { ...other(2), lastActiveAt },
      ],
    });
    server.on("DELETE", "/api/v0/sessions/{id}", () => {
      server.on("GET", "/api/v0/sessions", serverFault);
      return data({ ended: 1 });
    });
    vi.setSystemTime(Date.now() + 2 * halfHour);

    // When
    await userEvent.click(signOutOf("Chrome 1"));

    // Then
    await expect.element(page.getByText(/Couldn't load signed-in browsers\./)).toBeVisible();
    await expect.element(rowOf("Chrome 2").getByText("Active in the last hour")).toBeVisible();
  });

  it("offers Sign out of this browser under a list that can't be read, but not while it loads", async () => {
    // Given
    const server = fakeServer(memberSession);
    server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
    const read = held();
    server.on("GET", "/api/v0/sessions", async () => {
      await read.promise;
      return serverFault();
    });
    const router = await appRouter("/settings/security", server);
    await render(<RouterProvider router={router} />);
    await expect.element(page.getByText("Loading signed-in browsers...")).toBeVisible();
    const signOut = ownSignOut();
    expect(signOut.query()).toBeNull();

    // When
    read.resolve();

    // Then
    await expect.element(signOut).toBeVisible();
  });

  it("offers Sign out of this browser under a list that doesn't name this browser", async () => {
    // Given
    const { server, queryClient } = await openSecurity();
    server.on("GET", "/api/v0/sessions", () => data({ ...browsers, sessions: [chrome] }));

    // When
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });

    // Then
    await expect.element(ownSignOut()).toBeBelow(rowOf("Chrome"));
  });

  it("breaks an address too long for a phone's line before its @", async () => {
    // Given
    await page.viewport(narrowestWidth, phoneSize.height);
    const email = "anastasia.of.the.long.name@mail.example.com";
    const server = fakeServer({ ...memberSession, email });
    server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
    server.on("GET", "/api/v0/sessions", () => data(browsers));

    // When
    const router = await appRouter("/settings/security", server);
    await render(<RouterProvider router={router} />);

    // Then
    const address = page.getByRole("region", { name: "Email address" });
    await expect
      .element(address.getByText("@mail.example.com", { exact: true }))
      .toBeBelow(address.getByText("anastasia.of.the.long.name", { exact: true }));
  });

  it("focuses the section's heading when the address turns out verified", async () => {
    // Given
    const { server } = await openSecurity();
    server.on("POST", "/api/v0/account/email-verification", () => {
      // Verified meanwhile, e.g. from the link in another tab.
      server.session = { ...memberSession, emailVerified: true };
      return problem(conflict, "/api/v0/problems/email-already-verified");
    });
    const send = page.getByRole("button", { name: "Send verification link" });

    // When
    send.element().focus();
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(page.getByText("Your email address is already verified.")).toBeVisible();
    await expect.element(page.getByRole("heading", { name: "Email address" })).toHaveFocus();
  });

  it("says what a verification link is for before one is sent", async () => {
    // When
    await openSecurity();

    // Then
    await expect
      .element(
        page.getByText(
          "You'll get an email with a link. Open it to confirm this address is yours. Until you do, a forgotten password can't be reset by email.",
          { exact: true },
        ),
      )
      .toBeVisible();
  });

  it.each([
    {
      refusal: "for another reason",
      answer: () => problem(conflict, "/api/v0/problems/system-email-not-configured"),
    },
    {
      refusal: "as already verified under another status",
      answer: () => problem(forbidden, "/api/v0/problems/email-already-verified"),
    },
  ])(
    "doesn't say the address was already verified when the link was refused $refusal",
    async ({ answer }) => {
      // Given
      const { server, queryClient } = await openSecurity();
      server.on("POST", "/api/v0/account/email-verification", answer);
      await userEvent.click(page.getByRole("button", { name: "Send verification link" }));
      await expect.element(page.getByRole("alert")).toBeVisible();

      // When the address turns out verified on a later read.
      server.session = { ...memberSession, emailVerified: true };
      await queryClient.refetchQueries({ queryKey: getGetCurrentSessionQueryKey() });

      // Then
      await expect.element(page.getByText("Verified", { exact: true })).toBeVisible();
      expect(page.getByText("Your email address is already verified.").query()).toBeNull();
    },
  );

  it.each([
    { which: "one other browser", ...signOuts.other },
    { which: "all other browsers", ...signOuts.allOthers, press: endAllOthers },
    { which: "this browser", ...signOuts.thisBrowser },
  ] as const)(
    "says after a lost sign-out of $which who is still signed in",
    async ({ path, press, message }) => {
      // Given
      const clock = fakeClock();
      const { server } = await openSecurity({
        ...browsers,
        sessions: [...browsers.sessions, chrome],
      });
      server.on("DELETE", path, aSecondLater(clock, lose));

      // When
      await press(clock);

      // Then
      await expect.element(page.getByRole("alert").filter({ hasText: message })).toBeVisible();
    },
  );

  it.each(lostSignOuts)(
    "goes on signing out $which after a lost answer, and moves no row, until the list is read",
    async ({ path, press, place }) => {
      // Given
      await page.viewport(railSize.width, wholePageHeight);
      const { server } = await openManyBrowsers(3);
      const all = ["Firefox", "Chrome 1", "Chrome 2", "Chrome 3"];
      const before = placesOf(all);
      const answer = held();
      const read = held();
      let reading = false;
      server.on("DELETE", path, async () => {
        await answer.promise;
        server.once("GET", "/api/v0/sessions", async (_, earlier) => {
          reading = true;
          await read.promise;
          return earlier();
        });
        return lose();
      });
      await press();
      // Before the page shows this, an invalidation would still read the list.
      await expect.element(place().getByRole("button", { name: "Signing out..." })).toBeVisible();

      // When
      answer.resolve();

      // Then
      await expect.poll(() => reading).toBe(true);
      await twoFrames();
      await expect.element(place().getByRole("button", { name: "Signing out..." })).toBeVisible();
      expect(place().getByRole("alert").query()).toBeNull();
      expect(placesOf(all)).toEqual(before);
      read.resolve();
      await expect.element(place().getByRole("alert")).toBeVisible();
    },
  );

  it.each(lostSignOuts)(
    "says after a lost sign-out of $which who might still be signed in, when the list can't be read",
    async ({ path, press, place, unknown }) => {
      // Given
      const { server } = await openManyBrowsers(3);
      server.on("DELETE", path, () => {
        server.on("GET", "/api/v0/sessions", serverFault);
        return lose();
      });

      // When
      await press();

      // Then
      await expect.element(place().getByRole("alert")).toMatchTextContent(unknown);
    },
  );

  // Only a read sent after the press tells what it did.
  it("says that a browser might still be signed in after a return to the tab while it was signed out, when the list can't be read since", async () => {
    // Given a Sign out whose answer is on its way as the member comes back to
    // the tab, which reads what can have changed.
    const clock = fakeClock();
    const { server, queryClient } = await openManyBrowsers(2);
    const answer = held();
    server.on("DELETE", "/api/v0/sessions/{id}", async () => {
      await answer.promise;
      server.on("GET", "/api/v0/sessions", serverFault);
      return lose();
    });
    await userEvent.click(signOutOf("Chrome 1"));
    await expect
      .element(rowOf("Chrome 1").getByRole("button", { name: "Signing out..." }))
      .toBeVisible();
    await clock.advance(1000);
    window.dispatchEvent(new Event("visibilitychange"));
    await expect.poll(() => queryClient.isFetching()).toBe(0);

    // When
    answer.resolve();

    // Then
    await expect
      .element(rowOf("Chrome 1").getByRole("alert"))
      .toMatchTextContent("Chrome 1 on macOS might still be signed in. Try again.");
  });

  it("says that a browser might still be signed in when only a read from before the press named it", async () => {
    // Given a read under way as the Sign out is pressed, and none that works
    // after its answer is lost.
    const { server, queryClient } = await openManyBrowsers(3);
    const old = held();
    let reading = false;
    server.once("GET", "/api/v0/sessions", async (_, earlier) => {
      const before = await earlier();
      reading = true;
      await old.promise;
      return before;
    });
    void queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });
    await expect.poll(() => reading).toBe(true);
    const answer = held();
    server.on("DELETE", "/api/v0/sessions/{id}", async () => {
      await answer.promise;
      server.on("GET", "/api/v0/sessions", serverFault);
      return lose();
    });
    await userEvent.click(signOutOf("Chrome 2"));
    await expect
      .element(rowOf("Chrome 2").getByRole("button", { name: "Signing out..." }))
      .toBeVisible();

    // When
    old.resolve();
    await twoFrames();
    answer.resolve();

    // Then
    await expect
      .element(rowOf("Chrome 2").getByRole("alert"))
      .toMatchTextContent("Chrome 2 on macOS might still be signed in. Try again.");
  });

  it.each(lostSignOuts)(
    "says at no moment that signing out $which failed when the answer is lost but it worked",
    async ({ which, path, press }) => {
      // Given
      const { server } = await openManyBrowsers(3);
      server.on("DELETE", path, async (_, earlier) => {
        await earlier();
        return lose();
      });
      const said = new Set<string>();
      const watch = new MutationObserver(() => {
        for (const alert of document.querySelectorAll("[role=alert]"))
          if (alert.textContent) said.add(alert.textContent);
      });
      watch.observe(document.body, { childList: true, subtree: true, characterData: true });
      onTestFinished(() => watch.disconnect());

      // When
      await press();

      // Then
      await expect
        .element(which === "one other browser" ? markOf("Chrome 2") : noOthers())
        .toBeVisible();
      await expect.element(question()).not.toBeInTheDocument();
      expect([...said]).toEqual([]);
    },
  );

  it.each([
    { what: "a failed sign-out of this browser", ...signOuts.thisBrowser },
    { what: "a failed sign-out of another browser", ...signOuts.other },
    { what: "a failed sign-out of all other browsers", ...signOuts.allOthers },
    {
      what: "a failed load of the signed-in browsers",
      method: "GET",
      path: "/api/v0/sessions",
      press: undefined,
    },
  ] as const)("shows the code to report $what with", async ({ method, path, press }) => {
    // Given
    const { server, queryClient } = await openSecurity({
      ...browsers,
      sessions: [...browsers.sessions, chrome],
    });
    server.on(method, path, () => {
      const answer = serverFault();
      answer.headers.set("X-Request-ID", "req-7");
      return answer;
    });

    // When
    if (press) await press();
    else await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });

    // Then
    await expect.element(page.getByText("Code for reporting this problem: req-7")).toBeVisible();
  });

  it.each([
    {
      why: "system email is not set up",
      code: "no code",
      status: conflict,
      type: "/api/v0/problems/system-email-not-configured",
      detail: "Email can't be sent until an administrator sets up system email.",
      retryAfter: undefined,
      said: () => "Email can't be sent until an administrator sets up system email.",
    },
    {
      why: "the mail server did not take it",
      code: "a code",
      status: badGateway,
      type: "/api/v0/problems/email-not-sent",
      detail: "The email could not be sent. Try again later.",
      retryAfter: undefined,
      said: () =>
        "The email could not be sent. Try again later. If an email still arrives, its link works.",
    },
    {
      why: "too many were sent",
      code: "no code",
      status: tooManyRequests,
      type: "/api/v0/problems/email-verification-throttled",
      detail: "Too many verification links were sent recently.",
      retryAfter: 600,
      // The clock stands on a whole minute.
      said: () =>
        `Too many verification links were sent recently. Try again after ${clockTime.format(Date.now() + 600_000)}`,
    },
  ] as const)(
    "says why no verification link was sent, with $code to report, when $why",
    async ({ code, status, type, detail, retryAfter, said }) => {
      // Given
      fakeClock();
      vi.setSystemTime(new Date(2026, 10, 2, 10, 0));
      const { server } = await openSecurity();
      server.on("POST", "/api/v0/account/email-verification", () => {
        const answer = problem(status, type, { detail, ...(retryAfter && { retryAfter }) });
        answer.headers.set("X-Request-ID", "req-7");
        return answer;
      });

      // When
      await userEvent.click(page.getByRole("button", { name: "Send verification link" }));

      // Then
      await expect.element(page.getByRole("alert")).toMatchTextContent(said());
      // Only a fault has one: a refusal says itself what to do (faultReference).
      expect(page.getByText("Code for reporting this problem: req-7").elements()).toHaveLength(
        code === "a code" ? 1 : 0,
      );
    },
  );

  it("keeps focus on Send verification link while it sends", async () => {
    const { server } = await openSecurity();
    const link = held();
    server.on("POST", "/api/v0/account/email-verification", async () => {
      await link.promise;
      return data(sentTo);
    });
    const send = page.getByRole("button", { name: "Send verification link" });
    await userEvent.click(send);

    const sending = page.getByRole("button", { name: "Sending..." });
    await expect.element(sending).toHaveFocus();
    // Pressing again while it sends sends nothing more.
    await userEvent.keyboard("{Enter}");
    const sends = server.requests.filter(
      (request) => request.path === "/api/v0/account/email-verification",
    );
    expect(sends).toHaveLength(1);

    link.resolve();
    const said = page.getByText(
      "Check your inbox at ana@example.com. The link expires in 24 hours.",
    );
    await expect.element(said).toBeVisible();
    // No success: the address is still not verified (DESIGN.md "Feedback").
    expect(getComputedStyle(said.element()).color).toBe(themeColor("foreground"));
    await expect.element(send).toHaveFocus();
  });

  it.each([
    { where: "in its row", list: () => data(browsers) },
    { where: "under a list that can't be read", list: serverFault },
  ])(
    "holds Sign out of this browser $where while a verification link is sent",
    async ({ list }) => {
      // Given
      const server = fakeServer({ ...memberSession, emailVerified: false });
      server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
      server.on("GET", "/api/v0/sessions", list);
      server.on(
        "POST",
        "/api/v0/account/email-verification",
        () => new Promise<Response>(() => {}),
      );
      const router = await appRouter("/settings/security", server);
      await render(<RouterProvider router={router} />);
      await expect.element(ownSignOut()).toBeEnabled();

      // When
      await userEvent.click(page.getByRole("button", { name: "Send verification link" }));

      // Then
      await expect.element(ownSignOut()).toBeDisabled();
    },
  );

  it("shows the reference of a verification link that could not be sent", async () => {
    // Given
    const { server } = await openSecurity();
    server.on("POST", "/api/v0/account/email-verification", () => {
      const answer = serverFault();
      answer.headers.set("X-Request-ID", "req-7");
      return answer;
    });

    // When
    await userEvent.click(page.getByRole("button", { name: "Send verification link" }));

    // Then
    await expect.element(page.getByText("Code for reporting this problem: req-7")).toBeVisible();
  });

  it("says that the member has all the browsers they can have, until one is signed out", async () => {
    // Given a member with as many signed-in browsers as the server lets them have.
    const { server, queryClient } = await openSecurity();
    let sessions = [...browsers.sessions, chrome];
    server.on("GET", "/api/v0/sessions", () => data({ ...browsers, sessions, maxSessions: 2 }));
    server.on("DELETE", "/api/v0/sessions/{id}", () => {
      sessions = browsers.sessions;
      return data({ ended: 1 });
    });
    const full = page.getByText(
      "You have 2 signed-in browsers, the most a member can have. Each new sign-in signs out the one used longest ago.",
    );
    await expect.element(full).not.toBeInTheDocument();
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });
    await expect.element(full).toBeVisible();

    // When the member signs one out.
    await userEvent.click(page.getByRole("button", { name: "Sign out", exact: true }).last());

    // Then the list no longer says so.
    await expect.element(markOf("Chrome")).toBeVisible();
    await expect.element(full).not.toBeInTheDocument();
  });

  it("says the most a member can have to one that has more, as from before there was a most", async () => {
    // Given
    const { server, queryClient } = await openSecurity();
    const sessions = Array.from({ length: 3 }, (_, n) => ({
      ...browsers.sessions[0],
      id: `0193c8a0-0000-7000-8000-00000000001${n}`,
      current: n === 0,
    }));

    // When
    server.on("GET", "/api/v0/sessions", () => data({ ...browsers, sessions, maxSessions: 2 }));
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });

    // Then
    await expect.element(page.getByText(/2 signed-in browsers, the most a member/)).toBeVisible();
  });

  it("still says that the member has all the browsers they can have when the list can't be read again", async () => {
    // Given
    const { server, queryClient } = await openSecurity();
    server.on("GET", "/api/v0/sessions", () => data({ ...browsers, maxSessions: 1 }));
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });
    const full = page.getByText(/the most a member can have/);
    await expect.element(full).toBeVisible();

    // When
    server.on("GET", "/api/v0/sessions", serverFault);
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });

    // Then
    await expect.element(page.getByText(/Couldn't load signed-in browsers\./)).toBeVisible();
    await expect.element(full).toBeVisible();
  });
});
