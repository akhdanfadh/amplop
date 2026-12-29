import { describe, expect, it, onTestFinished } from "vite-plus/test";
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
import { resetSession } from "@/api/session";
import { checkingStatus } from "@/features/identity/totp/text";
import { clockTime, dayDate } from "@/lib/datetime";
import { appRouter } from "@/test/app-router";
import { focusRingCut } from "@/test/focus-ring";
import { data, fakeServer, held, lose, memberSession, problem, type Server } from "@/test/server";
import { doubleTextSize } from "@/test/text-size";
import { themeColor } from "@/test/theme-color";
import { boxOf } from "@/test/layout";
import { fullSize, narrowestWidth, phoneSize, railSize } from "@/test/viewport";

const conflict = 409;
const tooManyRequests = 429;
const fault = 500;

const twoFactorOff: TotpStatus = { status: "off", backupCodesLeft: 0, backupCodesWaiting: false };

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
 * openSecurity renders the app at Security for a member whose address is
 * not verified, with two-factor authentication off and listed's signed-in
 * browsers, this one alone when left out, and returns the server and the
 * query client, to refresh a read as a background check would.
 */
async function openSecurity(listed = browsers) {
  const server: Server = fakeServer({ ...memberSession, emailVerified: false });
  server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
  server.on("GET", "/api/v0/sessions", () => data(listed));
  const router = await appRouter("/settings/security", server);
  await render(<RouterProvider router={router} />);
  await expect.element(page.getByText(/Firefox on Linux/)).toBeVisible();
  return { server, queryClient: router.options.context.queryClient };
}

/**
 * openBrowserRow opens Security in a window of width, with another browser
 * of name beside this one, and returns the boxes of that browser's row, the
 * first and the last line of its details, and its button.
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
  return {
    row: row.element().getBoundingClientRect(),
    details: row
      .getByText(/^Signed in/)
      .element()
      .getBoundingClientRect(),
    lastLine: row
      .getByText(/^Last active/)
      .element()
      .getBoundingClientRect(),
    button: button.element().getBoundingClientRect(),
  };
}

/**
 * openThree opens Security in a window of width, with two browsers beside this
 * one. press signs out the first of them, whose button is then running, until
 * fail ends that as a server fault. places returns where each row and its
 * details stand in the list, and their heights.
 */
async function openThree(width: number) {
  await page.viewport(width, railSize.height);
  const safari = { ...chrome, id: "0193c8a0-0000-7000-8000-000000000003", browser: "Safari" };
  const { server } = await openSecurity({
    ...browsers,
    sessions: [...browsers.sessions, chrome, safari],
  });
  const answered = held();
  server.on("DELETE", "/api/v0/sessions/{id}", () => answered.promise.then(serverFault));
  const list = page.getByRole("list").filter({ hasText: "Chrome on macOS" });
  const row = list.getByRole("listitem").filter({ hasText: "Chrome on macOS" });
  return {
    press: () => userEvent.click(row.getByRole("button", { name: "Sign out" })),
    running: row.getByRole("button", { name: "Signing out..." }),
    fail: answered.resolve,
    places: () => {
      const parts = [list.getByRole("listitem"), list.getByText(/^Signed in/)];
      return parts
        .flatMap((part) => part.elements())
        .map((part) => [boxOf(part).top - boxOf(list).top, boxOf(part).height]);
    },
  };
}

/**
 * rowOf returns the row of the browser called name.
 */
const rowOf = (name: string) => page.getByRole("listitem").filter({ hasText: `${name} on` });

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
 * Security's three sign-outs, with another browser signed in: the request each
 * sends, what presses it, and whom it names once its answer is lost.
 */
const signOuts = {
  other: {
    method: "DELETE",
    path: "/api/v0/sessions/{id}",
    press: () => userEvent.click(page.getByRole("button", { name: "Sign out", exact: true })),
    message: "Chrome on macOS might still be signed in.",
  },
  allOthers: {
    method: "DELETE",
    path: "/api/v0/sessions/others",
    press: async () => {
      await userEvent.click(page.getByRole("button", { name: "Sign out of all other browsers" }));
      await userEvent.click(
        page.getByRole("alertdialog").getByRole("button", { name: "Sign out of other browsers" }),
      );
    },
    message: "Other browsers might still be signed in.",
  },
  thisBrowser: {
    method: "DELETE",
    path: "/api/v0/sessions/current",
    press: () => userEvent.click(page.getByRole("button", { name: "Sign out of this browser" })),
    message: "You're still signed in.",
  },
} as const;

describe("Security", () => {
  it("says a failed session refresh failed, keeps the sections, and recovers on Try again", async () => {
    const { server, queryClient } = await openSecurity();
    const signOut = page.getByRole("button", { name: "Sign out of this browser" });
    await expect.element(signOut).toBeEnabled();

    server.on("GET", "/api/v0/sessions/current", serverFault);
    await queryClient.refetchQueries({ queryKey: getGetCurrentSessionQueryKey() });

    await expect.element(page.getByText(/Couldn't check if you're signed in\./)).toBeVisible();
    await expect.element(page.getByRole("heading", { name: "Email address" })).toBeVisible();
    await expect.element(signOut).toBeDisabled();

    server.on("GET", "/api/v0/sessions/current", () => data(server.session));
    await userEvent.click(page.getByRole("button", { name: "Try again" }));

    await expect
      .element(page.getByText(/Couldn't check if you're signed in\./))
      .not.toBeInTheDocument();
    await expect.element(signOut).toBeEnabled();
  });

  it("says a failed two-factor refresh failed and keeps the row's last state", async () => {
    const { server, queryClient } = await openSecurity();
    await expect.element(page.getByText("Off. Signing in needs only your password.")).toBeVisible();

    server.on("GET", "/api/v0/totp", serverFault);
    await queryClient.refetchQueries({ queryKey: getGetTOTPStatusQueryKey() });

    await expect
      .element(page.getByText(/Could not check two-factor authentication\./))
      .toBeVisible();
    await expect.element(page.getByText("Off. Signing in needs only your password.")).toBeVisible();

    server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
    await userEvent.click(page.getByRole("button", { name: "Try again" }));

    await expect
      .element(page.getByText(/Could not check two-factor authentication\./))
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
      answer: { status: "on", backupCodesLeft: 7, backupCodesWaiting: false },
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
      await expect
        .element(page.getByText("Off. Signing in needs only your password."))
        .toBeVisible();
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

  it("gives focus back to the button that opened a dialog, disabled as it closed, and stays in place", async () => {
    // Given
    const { server, queryClient } = await openSecurity();
    const [firefox] = browsers.sessions;
    const others = Array.from({ length: 8 }, (_, n) => ({
      ...firefox,
      id: `0193c8a0-0000-7000-8000-00000000001${n}`,
      browser: "Chrome",
      current: false,
    }));
    server.on("GET", "/api/v0/sessions", () =>
      data({ ...browsers, sessions: [firefox, ...others] }),
    );
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });
    const signOut = page.getByRole("button", { name: "Sign out of all other browsers" });
    await expect.element(signOut).toBeVisible();
    signOut.element().focus();
    const top = () => signOut.element().getBoundingClientRect().top;
    const before = top();
    await userEvent.keyboard("{Enter}");
    const cancel = page.getByRole("alertdialog").getByRole("button", { name: "Cancel" });
    await expect.element(cancel).toBeVisible();
    // The page checks the session again, as when the tab is opened again.
    const check = held();
    server.on("GET", "/api/v0/sessions/current", async () => {
      await check.promise;
      return data(server.session);
    });
    void queryClient.refetchQueries({ queryKey: getGetCurrentSessionQueryKey() });
    cancel.element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.element(page.getByRole("alertdialog")).not.toBeInTheDocument();
    await expect.element(signOut).toBeDisabled();

    // When
    check.resolve();

    // Then
    await expect.element(signOut).toHaveFocus();
    expect(top()).toBe(before);
  });

  it.each([
    { name: "Chrome", width: phoneSize.width },
    { name: "Chrome", width: narrowestWidth },
    { name: "A browser with a wordthatistoolongforanyline", width: narrowestWidth },
  ])("keeps Sign out beside $name in a $width px window", async ({ name, width }) => {
    // When
    const { row, details, button } = await openBrowserRow(width, name);

    // Then
    expect(details).toBeLeftOf(button);
    expect(button).toLineUpWith(row, "right");
    // Level with the middle of the row, whose padding is even.
    expect(button).toLineUpWith(row, "middle");
  });

  it.each([fullSize.width, narrowestWidth])(
    "moves nothing in its list as a Sign out starts at %i px",
    async (width) => {
      // Given
      const { press, running, places } = await openThree(width);
      const atRest = places();

      // When
      await press();

      // Then
      await expect.element(running).toBeVisible();
      expect(places()).toEqual(atRest);
    },
  );

  // What it says of the end stands above the list, so the list alone holds still.
  it.each([fullSize.width, narrowestWidth])(
    "moves nothing in its list as a Sign out ends, failed, at %i px",
    async (width) => {
      // Given
      const { press, running, places, fail } = await openThree(width);
      await press();
      await expect.element(running).toBeVisible();
      const whileRunning = places();

      // When
      fail();

      // Then
      await expect.element(page.getByRole("alert")).toBeVisible();
      expect(places()).toEqual(whileRunning);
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

  it("focuses the section's heading once another browser is signed out", async () => {
    // Given
    const { server, queryClient } = await openSecurity();
    const [firefox] = browsers.sessions;
    let sessions = [firefox, chrome];
    server.on("GET", "/api/v0/sessions", () => data({ ...browsers, sessions }));
    server.on("DELETE", "/api/v0/sessions/{id}", () => {
      sessions = [firefox];
      return data({ ended: 1 });
    });
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });
    const signOut = page
      .getByRole("listitem")
      .filter({ hasText: "Chrome on macOS" })
      .getByRole("button", { name: "Sign out", exact: true });
    await expect.element(signOut).toBeVisible();

    // When
    signOut.element().focus();
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(signOut).not.toBeInTheDocument();
    await expect.element(page.getByRole("heading", { name: "Signed-in browsers" })).toHaveFocus();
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

  it.each([
    { which: "one other browser", ...signOuts.other },
    { which: "all other browsers", ...signOuts.allOthers },
    { which: "this browser", ...signOuts.thisBrowser },
  ] as const)(
    "says after a lost sign-out of $which who is, or might be, still signed in",
    async ({ path, press, message }) => {
      // Given
      const { server } = await openSecurity({
        ...browsers,
        sessions: [...browsers.sessions, chrome],
      });
      server.on("DELETE", path, () => lose());

      // When
      await press();

      // Then
      await expect.element(page.getByRole("alert").filter({ hasText: message })).toBeVisible();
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

  it("shows no code when amplop refuses a verification link, which says itself what to do", async () => {
    // Given
    const { server } = await openSecurity();
    server.on("POST", "/api/v0/account/email-verification", () => {
      const answer = problem(tooManyRequests, "about:blank", { retryAfter: 600 });
      answer.headers.set("X-Request-ID", "req-7");
      return answer;
    });

    // When
    await userEvent.click(page.getByRole("button", { name: "Send verification link" }));

    // Then
    await expect.element(page.getByRole("alert")).toMatchTextContent("Try again after");
    expect(page.getByText(/^Code for reporting this problem/).query()).toBeNull();
  });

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

  it("says that the account has all the browsers it can have, until one is signed out", async () => {
    // Given an account with as many signed-in browsers as the server lets it have.
    const { server, queryClient } = await openSecurity();
    let sessions = [...browsers.sessions, chrome];
    server.on("GET", "/api/v0/sessions", () => data({ ...browsers, sessions, maxSessions: 2 }));
    server.on("DELETE", "/api/v0/sessions/{id}", () => {
      sessions = browsers.sessions;
      return data({ ended: 1 });
    });
    const full = page.getByText(
      "You have 2 signed-in browsers, the most an account can have. Each new sign-in signs out the one used longest ago.",
    );
    await expect.element(full).not.toBeInTheDocument();
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });
    await expect.element(full).toBeVisible();

    // When the member signs one out.
    await userEvent.click(page.getByRole("button", { name: "Sign out", exact: true }));

    // Then the list no longer says so.
    await expect.element(page.getByText("Chrome on macOS was signed out.")).toBeVisible();
    await expect.element(full).not.toBeInTheDocument();
  });

  it("says the most an account can have to one that has more, as from before there was a most", async () => {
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
    await expect.element(page.getByText(/2 signed-in browsers, the most an account/)).toBeVisible();
  });

  it("still says that the account has all the browsers it can have when the list can't be read again", async () => {
    // Given
    const { server, queryClient } = await openSecurity();
    server.on("GET", "/api/v0/sessions", () => data({ ...browsers, maxSessions: 1 }));
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });
    const full = page.getByText(/the most an account can have/);
    await expect.element(full).toBeVisible();

    // When
    server.on("GET", "/api/v0/sessions", serverFault);
    await queryClient.refetchQueries({ queryKey: getListSessionsQueryKey() });

    // Then
    await expect.element(page.getByText(/Couldn't load signed-in browsers\./)).toBeVisible();
    await expect.element(full).toBeVisible();
  });
});
