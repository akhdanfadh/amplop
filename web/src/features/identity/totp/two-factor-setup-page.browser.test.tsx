import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it, onTestFinished } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { onBeforeSignOut } from "@/api/account-data";
import { getGetCurrentSessionQueryKey, getGetTOTPStatusQueryKey } from "@/api/generated/amplop";
import type { CurrentSession, TotpStatus } from "@/api/generated/model";
import { unreadMs } from "@/components/ui/alert-dialog";
import { asksAfterMs } from "@/features/identity/auth/use-sign-out";
import { appRouter } from "@/test/app-router";
import { fakeClock, seconds } from "@/test/clock";
import { boxOf, boxOfWords } from "@/test/layout";
import { rewindMoment } from "@/test/moment";
import { themeColor } from "@/test/theme-color";
import { data, held, holdReads, memberSession, problem } from "@/test/server";
import { withFinger } from "@/test/touch";
import { fullSize, phoneSize } from "@/test/viewport";
import { twoFrames } from "@/test/wait";
import {
  cancelSetup,
  codeField,
  comeBack,
  off,
  offStatus,
  on,
  onNotice,
  password,
  passwordField,
  sent,
  statusReads,
  toCodes,
  toQr,
  type TotpApi,
} from "./test/helpers";
import { checkingStatus } from "./text";

// The tests of the setup card, /two-factor-setup, where an administrator
// whose session may only set up two-factor authentication does so, through
// the app's own routes.

const unauthorized = 401;
const forbidden = 403;
const conflict = 409;
const fault = 500;

/**
 * A session read earlier, which still says two-factor must be set up.
 */
const setupSession: CurrentSession = { ...memberSession, role: "admin", totpRequired: true };

const signIn = () => page.getByRole("heading", { name: "Sign in to amplop" });
const canceledNotice = () => page.getByText(/^Setup cancelled\./);
const stillSignedIn = () => page.getByText(/^You're still signed in/);

/**
 * refusedSignOut is amplop's refusal of a Sign out.
 */
const refusedSignOut = () => problem(forbidden);

/**
 * The status once a tab has set two-factor up to its backup codes.
 */
const codesWaiting: TotpStatus = {
  status: "pending",
  backupCodesLeft: 0,
  backupCodesWaiting: true,
};

/**
 * openCard renders the app at the setup card for api's member, an
 * administrator, and returns the router. stale puts a session read
 * earlier in the cache, one that still says two-factor must be set up.
 */
async function openCard(api: TotpApi, stale: "stale-session" | "no-cache" = "no-cache") {
  const router = await appRouter("/two-factor-setup", api.server, (queryClient) => {
    if (stale === "stale-session")
      queryClient.setQueryData(getGetCurrentSessionQueryKey(), { data: setupSession });
  });
  await render(<RouterProvider router={router} />);
  return router;
}

/**
 * underlineOf returns the line element draws under its text, how thick, and
 * how far below.
 */
function underlineOf(element: Element) {
  const { textDecorationLine, textDecorationThickness, textUnderlineOffset } =
    getComputedStyle(element);
  return {
    line: textDecorationLine,
    thickness: textDecorationThickness,
    offset: textUnderlineOffset,
  };
}

/**
 * showWaitingCodes enters the password to see the codes of a setup that
 * another tab started.
 */
async function showWaitingCodes(): Promise<void> {
  await userEvent.fill(passwordField(), password);
  await userEvent.click(page.getByRole("button", { name: "Continue" }));
  await expect.element(page.getByRole("list", { name: "Backup codes" })).toBeVisible();
}

/**
 * statusComes are the ways a card's first step comes after the card has opened:
 * open opens one, which waits for its status until the test calls resolve.
 */
const statusComes = [
  {
    when: "the status is read",
    open: async () => {
      const api = off("admin");
      const status = holdReads(api.server, "/api/v0/totp");
      await openCard(api);
      await expect.element(page.getByRole("heading", { level: 1 })).toHaveFocus();
      return status;
    },
  },
  {
    when: "the status is read again after it failed",
    open: async () => {
      const api = off("admin");
      api.server.once("GET", "/api/v0/totp", () =>
        problem(fault, "/api/v0/problems/internal-error"),
      );
      await openCard(api);
      const again = page.getByRole("button", { name: "Try again" });
      await expect.element(again).toBeVisible();
      const status = holdReads(api.server, "/api/v0/totp");
      await userEvent.click(again);
      await expect.element(page.getByRole("button", { name: "Trying again..." })).toHaveFocus();
      return status;
    },
  },
];

/**
 * askOnCard opens the card and presses its Sign out, which waits without end,
 * e.g. for mail's changes, and returns once it asks. stay answers "Stay signed
 * in". The clock is fake.
 */
async function askOnCard() {
  const clock = fakeClock();
  const server = off("admin");
  onTestFinished(onBeforeSignOut(() => new Promise(() => {})));
  const router = await openCard(server);
  await userEvent.click(page.getByRole("button", { name: "Not now? Sign out" }));
  await seconds(clock, asksAfterMs / 1_000);
  const asked = page.getByRole("alertdialog");
  await expect.element(asked).toBeVisible();
  await clock.advance(0);
  await clock.advance(unreadMs);
  const stay = async () => {
    await userEvent.click(asked.getByRole("button", { name: "Stay signed in" }));
    await expect.element(asked).not.toBeInTheDocument();
  };
  return { server, router, stay };
}

describe("two-factor setup card", () => {
  it("sets up two-factor authentication on the card, then opens Security", async () => {
    const server = off("admin");
    const router = await openCard(server);
    await expect
      .element(page.getByRole("heading", { level: 1, name: /Set up two.factor authentication/ }))
      .toBeVisible();
    await toQr();
    await toCodes();

    await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));
    await expect.element(page.getByText(onNotice)).toBeVisible();
    expect(router.state.location.pathname).toBe("/settings/security");
  });

  it("names the account and links the QR code's address on a narrow page only", async () => {
    await page.viewport(phoneSize.width, phoneSize.height);
    await openCard(off("admin"));
    await expect.element(page.getByText("ana@example.com")).toBeVisible();
    await toQr();
    // Hidden links leave the accessibility tree, so the locator includes them.
    const addToApp = page.getByRole("link", {
      name: "Add to authenticator app",
      includeHidden: true,
    });
    await expect.element(addToApp).toBeVisible();

    await page.viewport(fullSize.width, fullSize.height);
    await expect.element(addToApp).not.toBeVisible();
  });

  it("stays on the card after Cancel setup and says to remove the app's entry", async () => {
    // Given
    const server = off("admin");
    const router = await openCard(server);
    await toQr();

    // When
    await cancelSetup();

    // Then
    await expect
      .element(
        page.getByText(
          "Setup cancelled. Remove the amplop entry from your authenticator app if you added it.",
        ),
      )
      .toBeVisible();
    await expect.element(page.getByRole("alertdialog")).not.toBeInTheDocument();
    await expect.element(passwordField()).toHaveFocus();
    expect(router.state.location.pathname).toBe("/two-factor-setup");
    // A line with an icon (DESIGN.md "Feedback").
    expect(canceledNotice().element().closest("output")?.querySelector("svg")).not.toBeNull();
    // Neutral: two-factor was off before the setup, and still is.
    expect(getComputedStyle(canceledNotice().element()).color).toBe(themeColor("foreground"));
  });

  it("says a setup started after a cancel ended elsewhere, not that it was canceled", async () => {
    const server = off("admin");
    await openCard(server);
    await toQr();
    await cancelSetup();
    await expect.element(page.getByText(/^Setup cancelled\./)).toBeVisible();
    expect(page.getByText(/^This two-factor setup ended because/).query()).toBeNull();
    await toQr();
    server.server.once("POST", "/api/v0/totp/enrollment/code", () => {
      server.totp = offStatus;
      return problem(conflict, "/api/v0/problems/totp-not-pending");
    });

    await userEvent.click(codeField());
    await userEvent.keyboard("123456");
    await userEvent.click(page.getByRole("button", { name: "Continue" }));

    await expect.element(page.getByText(/^This two-factor setup ended because/)).toBeVisible();
    expect(page.getByText(/^Setup cancelled\./).query()).toBeNull();
  });

  it.each([
    { name: "started here", again: () => toQr().then(toCodes) },
    {
      name: "started in another tab",
      again: async (server: TotpApi, router: Awaited<ReturnType<typeof openCard>>) => {
        server.totp = codesWaiting;
        await comeBack(server, router);
        await expect
          .element(
            page.getByText("Enter your password to see the backup codes you haven't saved yet."),
          )
          .toBeVisible();
        await showWaitingCodes();
      },
    },
  ])("asks before leaving the codes of a setup $name after a Cancel", async ({ again }) => {
    // Given a setup canceled here, and another one's codes on the card.
    const server = off("admin");
    const router = await openCard(server);
    await toQr();
    await cancelSetup();
    await expect.element(canceledNotice()).toBeVisible();
    await again(server, router);

    // When the member leaves: nothing on the card leads away, so this stands
    // in for the browser's Back.
    void router.navigate({ to: "/settings/security" });

    // Then the card asks, since two-factor is not on yet.
    await expect
      .element(
        page.getByRole("alertdialog", { name: "Leave before two-factor authentication is on?" }),
      )
      .toBeVisible();
  });

  // Not comeBack, which asks again until a read is due anyway.
  it("says the setup ended at the first return to its tab, also right after the status was read", async () => {
    // Given
    const api = off("admin");
    const router = await openCard(api);
    await toQr();
    await expect.poll(() => router.options.context.queryClient.isFetching()).toBe(0);
    api.totp = offStatus;

    // When
    window.dispatchEvent(new Event("visibilitychange"));

    // Then
    await expect.element(page.getByText(/^This two-factor setup ended/)).toBeVisible();
  });

  it("does not say to remove the app's entry while a setup from another tab waits", async () => {
    // Given a setup canceled here, which the card says.
    const server = off("admin");
    const router = await openCard(server);
    await toQr();
    await cancelSetup();
    await expect.element(canceledNotice()).toBeVisible();

    // When another tab has started one, up to its codes.
    server.totp = codesWaiting;
    await comeBack(server, router);

    // Then the card asks for the password to see them, and nothing else.
    await expect
      .element(page.getByText("Enter your password to see the backup codes you haven't saved yet."))
      .toBeVisible();
    expect(canceledNotice().query()).toBeNull();
  });

  it("says another tab's setup ended there, not that it was canceled here", async () => {
    // Given a setup canceled here, then one from another tab, its codes on
    // the card.
    const server = off("admin");
    const router = await openCard(server);
    await toQr();
    await cancelSetup();
    await expect.element(canceledNotice()).toBeVisible();
    server.totp = codesWaiting;
    await comeBack(server, router);
    await showWaitingCodes();

    // When the other tab cancels it.
    server.totp = offStatus;
    await comeBack(server, router);

    // Then the card says only that.
    await expect.element(page.getByText(/^This two-factor setup ended because/)).toBeVisible();
    expect(canceledNotice().query()).toBeNull();
  });

  // DESIGN.md "Buttons": the card's main button is as wide as the card.
  it.each([
    { step: "the password step", buttons: ["Continue"], given: async () => {} },
    { step: "the QR step", buttons: ["Continue", "Cancel setup"], given: toQr },
    {
      step: "the codes step",
      buttons: ["I've saved these codes", "Cancel setup"],
      given: () => toQr().then(toCodes),
    },
  ])("has buttons as wide as the card on $step", async ({ buttons, given }) => {
    // When
    await openCard(off("admin"));
    await expect.element(passwordField()).toBeVisible();
    await given();

    // Then
    const content = document.querySelector("[data-slot=card-content]");
    if (!content) throw new Error("no card");
    const { paddingLeft, paddingRight } = getComputedStyle(content);
    const room = boxOf(content).width - parseFloat(paddingLeft) - parseFloat(paddingRight);
    for (const name of buttons)
      expect(boxOf(page.getByRole("button", { name, exact: true })).width).toBeCloseTo(room);
  });

  // DESIGN.md "States": a quick load shows nothing.
  it("says that it checks two-factor authentication only after a moment, in room it holds from the start", async () => {
    // Given
    const api = off("admin");
    api.server.on("GET", "/api/v0/totp", () => new Promise<Response>(() => {}));

    // When
    await openCard(api);

    // Then
    const checking = page.getByRole("status").filter({ hasText: checkingStatus });
    await expect.element(checking).toBeInTheDocument();
    const moment = rewindMoment(checking.element());
    await expect.element(checking).toHaveStyle("opacity: 0");
    const { height } = boxOf(checking);
    moment.pass();
    await expect.element(checking).toHaveStyle("opacity: 1");
    expect(boxOf(checking).height).toBe(height);
  });

  it("signs out from the card", async () => {
    const server = off("admin");
    const router = await openCard(server);
    await expect.element(passwordField()).toHaveFocus();

    await userEvent.click(page.getByRole("button", { name: "Not now? Sign out" }));

    await expect.element(signIn()).toBeVisible();
    expect(router.state.location.pathname).toBe("/sign-in");
    expect(sent(server)).toContain("DELETE /api/v0/sessions/current");
  });

  it("asks before it signs out over the backup codes, then opens sign-in", async () => {
    // Given
    await openCard(off("admin"));
    await toQr();
    await toCodes();
    await userEvent.click(page.getByRole("button", { name: "Not now? Sign out" }));
    const question = page.getByRole("alertdialog", {
      name: "Sign out before two-factor authentication is on?",
    });

    // When
    await userEvent.click(question.getByRole("button", { name: "Sign out" }));

    // Then
    await expect.element(signIn()).toBeVisible();
  });

  it("goes on to the password after a Sign out that failed while it was loading, and leaves focus on Sign out", async () => {
    // Given
    const api = off("admin");
    api.server.once("DELETE", "/api/v0/sessions/current", refusedSignOut);
    const status = holdReads(api.server, "/api/v0/totp");
    await openCard(api);
    const signOut = page.getByRole("button", { name: "Not now? Sign out" });
    await userEvent.click(signOut);
    await expect.element(stillSignedIn()).toBeVisible();

    // When
    status.resolve();

    // Then
    await expect.element(passwordField()).toBeVisible();
    await twoFrames();
    await expect.element(signOut).toHaveFocus();
  });

  it.each(statusComes)(
    "leaves a member on its Sign out as the first step comes, once $when",
    async ({ open }) => {
      // Given
      const status = await open();
      const signOut = page.getByRole("button", { name: "Not now? Sign out" });
      await userEvent.tab();
      await expect.element(signOut).toHaveFocus();

      // When
      status.resolve();

      // Then
      await expect.element(passwordField()).toBeVisible();
      await twoFrames();
      await expect.element(signOut).toHaveFocus();
    },
  );

  it.each(statusComes)("starts in the password once $when", async ({ open }) => {
    // Given
    const status = await open();

    // When
    status.resolve();

    // Then
    await expect.element(passwordField()).toHaveFocus();
  });

  it("asks for the password anew once a setup started in another tab, with nothing typed for the last one", async () => {
    // Given
    const api = off("admin");
    const router = await openCard(api);
    await userEvent.fill(passwordField(), password);
    api.totp = { status: "pending", backupCodesLeft: 0, backupCodesWaiting: false };

    // When
    await comeBack(api, router);

    // Then
    await expect.element(passwordField()).toHaveValue("");
  });

  it("offers its Sign out after the status could not be read", async () => {
    // Given
    const api = off("admin");
    api.server.on("GET", "/api/v0/totp", () => problem(fault, "/api/v0/problems/internal-error"));

    // When
    void openCard(api);

    // Then
    await expect.element(page.getByRole("button", { name: "Try again" })).toBeVisible();
    await expect.element(page.getByRole("button", { name: "Not now? Sign out" })).toBeVisible();
  });

  it("leaves a member on its Sign out when the backup codes come", async () => {
    // Given a card whose status the tab had read, so that its first step is
    // the password, which a setup passes again on its way to the codes.
    const api = off("admin");
    const router = await appRouter("/two-factor-setup", api.server, (client) =>
      client.setQueryData(getGetTOTPStatusQueryKey(), { data: offStatus }),
    );
    await render(<RouterProvider router={router} />);
    await toQr();
    const answer = held();
    api.server.once("POST", "/api/v0/totp/enrollment/code", async (_, earlier) => {
      await answer.promise;
      return earlier();
    });
    await userEvent.click(codeField());
    await userEvent.keyboard("123456{Enter}");
    await expect.element(page.getByRole("button", { name: "Checking..." })).toBeVisible();
    const signOut = page.getByRole("button", { name: "Not now? Sign out" });
    signOut.element().focus();

    // When
    answer.resolve();

    // Then
    await expect
      .element(page.getByRole("heading", { name: "Save your backup codes" }))
      .toBeVisible();
    await twoFrames();
    await expect.element(signOut).toHaveFocus();
  });

  it("opens no Security for a member who left by Back while it read the account afresh", async () => {
    // Given a card that found two-factor turned on elsewhere, and reads the
    // account afresh before it goes on, which gets no answer.
    const api = off("admin");
    const router = await appRouter("/verify-email", api.server);
    await render(<RouterProvider router={router} />);
    await router.navigate({ to: "/two-factor-setup" });
    await expect.element(passwordField()).toHaveFocus();
    const before = statusReads(api);
    api.server.on("GET", "/api/v0/totp", async (_, earlier) => {
      if (statusReads(api) > before + 1) await held().promise;
      return earlier();
    });
    api.totp = on("admin").totp;
    window.dispatchEvent(new Event("visibilitychange"));
    await expect.poll(() => statusReads(api)).toBe(before + 2);
    const opened: string[] = [];
    router.subscribe("onBeforeNavigate", ({ toLocation }) => opened.push(toLocation.pathname));

    // When
    router.history.back();

    // Then
    await expect.poll(() => router.state.resolvedLocation?.pathname).toBe("/verify-email");
    await expect.poll(() => router.options.context.queryClient.isFetching()).toBe(0);
    await twoFrames();
    expect(opened).toEqual(["/verify-email"]);
  });

  it("draws its Sign out as a line of text with one link in it", async () => {
    // Given
    await openCard(off("admin"));
    const line = page.getByRole("button", { name: "Not now? Sign out" });
    await expect.element(line).toBeVisible();
    // At rest: the pointer off the line, wherever an earlier test left it.
    await userEvent.hover(page.getByRole("heading", { level: 1 }));
    await expect.poll(() => line.element().matches(":hover")).toBe(false);
    const link = line.getByText("Sign out", { exact: true }).element();
    const atRest = underlineOf(link);

    // When
    await userEvent.hover(line);
    await expect.poll(() => line.element().matches(":hover")).toBe(true);
    // A colour that changes there fades.
    await expect.poll(() => line.element().getAnimations({ subtree: true })).toEqual([]);

    // Then
    // As textLinkClass draws a link's: another line under the pointer. At rest
    // the line is the font's own, "auto", which has no number.
    expect(atRest.line).toBe("underline");
    const under = underlineOf(link);
    expect(under).toMatchObject({ line: "underline", offset: atRest.offset });
    expect(under.thickness).not.toBe(atRest.thickness);
    expect(underlineOf(line.element()).line).toBe("none");
    expect(underlineOf(line.getByText("Not now?").element()).line).toBe("none");
    // The question looks like the text around the line.
    const around = line.element().parentElement;
    if (!around) throw new Error("nothing around the line");
    const [question, text] = [line.getByText("Not now?").element(), around].map((element) => {
      const { color, fontWeight } = getComputedStyle(element);
      return { color, fontWeight };
    });
    expect(question).toEqual(text);
    // A space between the two, as in any sentence.
    const space = document.createRange();
    space.setStartAfter(line.getByText("Not now?").element());
    space.setEndBefore(link);
    const { width } = space.getBoundingClientRect();
    expect(width).toBeGreaterThan(0);
    expect(boxOfWords("Sign out").left - boxOfWords("Not now?").right).toBeCloseTo(width, 1);
    // With a mouse, no taller than its text, but for the 24 px a target has
    // at least (WCAG 2.2, 2.5.8).
    const { height } = line.element().getBoundingClientRect();
    expect(height).toBeGreaterThanOrEqual(24);
    expect(height).toBeLessThanOrEqual(
      Math.max(24, Number.parseFloat(getComputedStyle(line.element()).lineHeight)),
    );
  });

  it("gives a finger room for its Sign out", async () => {
    // Given
    await openCard(off("admin"));
    const line = page.getByRole("button", { name: "Not now? Sign out" });
    await expect.element(line).toBeVisible();
    const { height } = boxOf(line);

    // When
    await withFinger();

    // Then: more than a mouse gets.
    await expect.poll(() => boxOf(line).height).toBeGreaterThan(height);
  });

  it("says the member is still signed in when Sign out fails, and keeps focus, so Enter tries again", async () => {
    const server = off("admin");
    server.server.once("DELETE", "/api/v0/sessions/current", () =>
      problem(fault, "/api/v0/problems/internal-error"),
    );
    await openCard(server);
    const signOut = page.getByRole("button", { name: "Not now? Sign out" });
    await expect.element(passwordField()).toHaveFocus();

    await userEvent.click(signOut);
    await expect
      .element(
        page
          .getByRole("alert")
          .filter({ hasText: "You're still signed in. amplop couldn't sign you out." }),
      )
      .toBeVisible();
    await expect.element(signOut).toHaveFocus();

    await userEvent.keyboard("{Enter}");
    await expect.element(signIn()).toBeVisible();
    expect(sent(server).filter((s) => s === "DELETE /api/v0/sessions/current")).toHaveLength(2);
  });

  it("starts each line of why Sign out failed at the same edge, beside its icon", async () => {
    // Given
    await page.viewport(phoneSize.width, phoneSize.height);
    const server = off("admin");
    server.server.once("DELETE", "/api/v0/sessions/current", () =>
      problem(fault, "/api/v0/problems/internal-error"),
    );
    await openCard(server);

    // When
    await userEvent.click(page.getByRole("button", { name: "Not now? Sign out" }));

    // Then
    const failure = page.getByText(/^You're still signed in\. amplop couldn't sign you out\./);
    await expect.element(failure).toBeVisible();
    const words = document.createRange();
    words.selectNodeContents(failure.element());
    const [first, second] = words.getClientRects();
    if (!first || !second) throw new Error("The failure is on one line.");
    expect(second).toLineUpWith(first, "left");
  });

  it("opens Security once a Sign out fails over a card whose two-factor was turned on meanwhile, and says so once", async () => {
    // Given a Sign out on its way as another tab finishes the setup, and the
    // next reads of the session and the status, which the card waits for
    // before it leaves, held.
    const server = off("admin");
    const router = await openCard(server);
    const answered = held();
    server.server.once("DELETE", "/api/v0/sessions/current", async () => {
      await answered.promise;
      return refusedSignOut();
    });
    await userEvent.click(page.getByRole("button", { name: "Not now? Sign out" }));
    server.totp = on("admin").totp;
    await comeBack(server, router);
    const read = holdReads(server.server, "/api/v0/sessions/current", "/api/v0/totp");
    const before = statusReads(server);

    // When
    answered.resolve();

    // Then the toast says why, and the card, still there, does not say it too.
    await expect.element(page.getByRole("button", { name: "Try again" })).toBeVisible();
    await expect.poll(() => statusReads(server)).toBeGreaterThan(before);
    await twoFrames();
    expect(router.state.resolvedLocation?.pathname).toBe("/two-factor-setup");
    expect(stillSignedIn().elements()).toHaveLength(1);
    read.resolve();
    await expect.element(page.getByText(onNotice)).toBeVisible();
    expect(router.state.location.pathname).toBe("/settings/security");
    expect(stillSignedIn().elements()).toHaveLength(1);
  });

  it("still opens Security when two-factor is turned on in another tab after a Sign out failed", async () => {
    // Given
    const server = off("admin");
    server.server.once("DELETE", "/api/v0/sessions/current", refusedSignOut);
    const router = await openCard(server);
    await userEvent.click(page.getByRole("button", { name: "Not now? Sign out" }));
    await expect.element(stillSignedIn()).toBeVisible();

    // When
    server.totp = on("admin").totp;
    await comeBack(server, router);

    // Then
    await expect.element(page.getByText(onNotice)).toBeVisible();
    expect(router.state.location.pathname).toBe("/settings/security");
  });

  it("still opens Security when two-factor is turned on in another tab after the member stayed", async () => {
    // Given
    const { server, router, stay } = await askOnCard();
    await stay();

    // When
    server.totp = on("admin").totp;
    await comeBack(server, router);

    // Then
    await expect.element(page.getByText(onNotice)).toBeVisible();
    expect(router.state.location.pathname).toBe("/settings/security");
  });

  it("opens Security as the member stays when two-factor was turned on in another tab while it asked", async () => {
    // Given
    const { server, router, stay } = await askOnCard();
    server.totp = on("admin").totp;
    await comeBack(server, router);

    // When
    await stay();

    // Then
    await expect.element(page.getByText(onNotice)).toBeVisible();
    expect(router.state.location.pathname).toBe("/settings/security");
  });

  it("says in a toast that Sign out failed once the member left the card by Back", async () => {
    // Given
    const server = off("admin");
    const router = await appRouter("/verify-email", server.server);
    await render(<RouterProvider router={router} />);
    await router.navigate({ to: "/two-factor-setup" });
    const answered = held();
    server.server.once("DELETE", "/api/v0/sessions/current", async () => {
      await answered.promise;
      return refusedSignOut();
    });
    await userEvent.click(page.getByRole("button", { name: "Not now? Sign out" }));
    router.history.back();
    await expect.poll(() => router.state.resolvedLocation?.pathname).toBe("/verify-email");

    // When
    answered.resolve();

    // Then
    await expect.element(stillSignedIn()).toBeVisible();
  });

  it("opens sign-in, with no failure, for a Sign out that finds the session already ended", async () => {
    // Given
    const server = off("admin");
    server.server.on("DELETE", "/api/v0/sessions/current", () =>
      problem(unauthorized, "/api/v0/problems/unauthenticated"),
    );
    await openCard(server);
    await expect.element(passwordField()).toHaveFocus();

    // When
    await userEvent.click(page.getByRole("button", { name: "Not now? Sign out" }));

    // Then
    await expect.element(page.getByRole("heading", { name: "Sign in to amplop" })).toBeVisible();
    expect(page.getByRole("alert").query()).toBeNull();
  });

  it("opens sign-in when the card's session ended, e.g. after its 15 minutes", async () => {
    const server = off("admin");
    const router = await openCard(server);
    await expect.element(passwordField()).toHaveFocus();

    await userEvent.fill(passwordField(), password);
    // The session ends: the server answers the next request a 401.
    server.server.session = undefined;
    await userEvent.click(page.getByRole("button", { name: "Continue" }));

    await expect.element(signIn()).toBeVisible();
    expect(router.state.location.pathname).toBe("/sign-in");
  });

  it("opens sign-in when the card's status read finds the session ended", async () => {
    const server = off("admin");
    // The session ends after the guard read it, before the card's read.
    server.server.once("GET", "/api/v0/totp", () => {
      server.server.session = undefined;
      return problem(unauthorized, "/api/v0/problems/unauthenticated");
    });
    const router = await openCard(server);

    await expect.element(signIn()).toBeVisible();
    expect(router.state.location.pathname).toBe("/sign-in");
  });

  it("returns here after sign-in when the session ends as the card sees two-factor on", async () => {
    // Given a status read that another tab's finish turned to on, and a
    // password sent after it, both answers still on their way.
    const server = off("admin");
    const router = await openCard(server);
    await userEvent.fill(passwordField(), password);
    const finished = held();
    const afresh = held();
    const start = held();
    const opened = statusReads(server);
    server.server.on("GET", "/api/v0/totp", async () => {
      await (statusReads(server) === opened + 1 ? finished : afresh).promise;
      return data(on("admin").totp);
    });
    server.server.on("POST", "/api/v0/totp", async () => {
      await start.promise;
      return problem(unauthorized, "/api/v0/problems/unauthenticated");
    });
    void router.options.context.queryClient.refetchQueries({
      queryKey: getGetTOTPStatusQueryKey(),
    });
    await expect.poll(() => statusReads(server)).toBe(opened + 1);
    await userEvent.click(page.getByRole("button", { name: "Continue" }));
    await expect.poll(() => sent(server)).toContain("POST /api/v0/totp");

    // When the card, told it is on, reads the account afresh, and the
    // password's answer says the session ended before that read's comes.
    finished.resolve();
    await expect.poll(() => statusReads(server)).toBe(opened + 2);
    server.server.session = undefined;
    start.resolve();

    // Then the card does not go on to Security, which sign-in would return
    // to instead.
    await expect
      .element(page.getByText("You've been signed out. Sign in to continue."))
      .toBeVisible();
    expect(router.state.location.search).toEqual({ redirect: "/two-factor-setup" });
  });

  it("opens Security when two-factor was turned on in another tab", async () => {
    // Another tab finished: the cookie is now a full session's, but this
    // tab's cached session still says it may only set it up.
    const server = on("admin");
    const router = await openCard(server, "stale-session");

    await expect.element(page.getByText(onNotice)).toBeVisible();
    expect(router.state.location.pathname).toBe("/settings/security");
  });

  it("lets Sign out win over two-factor turned on in another tab", async () => {
    // The card sees it on and starts reading the account afresh, slowly;
    // Sign out pressed meanwhile must still end at sign-in, not Security.
    const server = on("admin");
    // Every status read after the first, and the sign-out, wait.
    const status = held();
    const signOut = held();
    server.server.on("GET", "/api/v0/totp", async (_, earlier) => {
      if (statusReads(server) > 1) await status.promise;
      return earlier();
    });
    server.server.on("DELETE", "/api/v0/sessions/current", async (_, earlier) => {
      await signOut.promise;
      return earlier();
    });
    const router = await openCard(server, "stale-session");
    await expect.poll(() => statusReads(server)).toBe(2);
    const visited: string[] = [];
    router.subscribe("onResolved", ({ toLocation }) => visited.push(toLocation.pathname));

    await userEvent.click(page.getByRole("button", { name: "Not now? Sign out" }));
    await expect.poll(() => sent(server)).toContain("DELETE /api/v0/sessions/current");
    // The account is read before the Sign out is answered.
    status.resolve();
    await expect.poll(() => router.options.context.queryClient.isFetching()).toBe(0);
    await twoFrames();
    expect(router.latestLocation.pathname).toBe("/two-factor-setup");
    signOut.resolve();

    await expect.element(signIn()).toBeVisible();
    expect(router.state.location.pathname).toBe("/sign-in");
    expect(visited).not.toContain("/settings/security");
  });

  it("lets Sign out win over two-factor turned on in another tab also while it waits to be sent", async () => {
    // Given: the account read afresh, slowly, and a Sign out that waits, e.g. for
    // mail's changes.
    const server = on("admin");
    const status = held();
    server.server.on("GET", "/api/v0/totp", async (_, earlier) => {
      if (statusReads(server) > 1) await status.promise;
      return earlier();
    });
    const changes = held();
    onTestFinished(onBeforeSignOut(() => changes.promise));
    const router = await openCard(server, "stale-session");
    await expect.poll(() => statusReads(server)).toBe(2);
    await userEvent.click(page.getByRole("button", { name: "Not now? Sign out" }));

    // When
    status.resolve();
    await expect.poll(() => router.options.context.queryClient.isFetching()).toBe(0);
    await twoFrames();

    // Then
    expect(sent(server)).not.toContain("DELETE /api/v0/sessions/current");
    expect(router.latestLocation.pathname).toBe("/two-factor-setup");
    changes.resolve();
    await expect.element(signIn()).toBeVisible();
  });
});
