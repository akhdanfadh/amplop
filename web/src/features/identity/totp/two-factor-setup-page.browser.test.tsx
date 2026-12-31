import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it, onTestFinished } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import type { CurrentSession, RestoreNotice, TotpStatus } from "@/api/generated/model";
import { retryOptions } from "@/api/retry";
import { watchPage } from "@/features/identity/test/helpers";
import { appRouter } from "@/test/app-router";
import { fakeClock, seconds, type Clock } from "@/test/clock";
import { boxOf } from "@/test/layout";
import { conversation, listedAccount, mailApi } from "@/test/mail-api";
import { ownSignOut } from "@/test/own-sign-out";
import { themeColor } from "@/test/theme-color";
import { data, held, holdReads, lose, memberSession, problem, restoreNotice } from "@/test/server";
import { tell } from "@/test/tell";
import { doubleTextSize } from "@/test/text-size";
import { withFinger } from "@/test/touch";
import { fullSize, narrowestWidth, phoneSize } from "@/test/viewport";
import { twoFrames } from "@/test/wait";
import {
  cancelSetup,
  codeField,
  comeBack,
  expectNoSidewaysScroll,
  expectWholeCodes,
  off,
  offStatus,
  on,
  onNotice,
  password,
  passwordField,
  sent,
  toCodes,
  toQr,
  type TotpApi,
} from "./test/helpers";

// The tests of the two-factor offer, /two-factor-setup, which comes after a
// sign-in that the password alone completed, through the app's own routes.

const unauthorized = 401;
const conflict = 409;
const fault = 500;
const unavailable = 503;

const signIn = () => page.getByRole("heading", { name: "Sign in to amplop" });
const offer = () => page.getByRole("heading", { level: 1, name: /^Turn on two.factor/ });
const security = () => page.getByRole("heading", { level: 1, name: "Security" });
const notNow = () => page.getByRole("button", { name: "Not now" });
const dontAskAgain = () => page.getByRole("button", { name: "Don't ask again" });
const risk = () => page.getByText(/^Without it, anyone who knows your password/);
const securityLine = () => page.getByText("You can still turn it on in Security at any time.");
const canceledNotice = () => page.getByText(/^Setup cancelled\./);
const leaveQuestion = () =>
  page.getByRole("alertdialog", { name: "Leave before two-factor authentication is on?" });

/**
 * card returns the card of the page, which has no role or name.
 */
function card(): Element {
  const found = document.querySelector("[data-slot=card]");
  if (!found) throw new Error("no card");
  return found;
}

/**
 * boxAround returns the smallest box that holds both.
 */
const boxAround = (one: DOMRect, other: DOMRect) => {
  const left = Math.min(one.left, other.left);
  const top = Math.min(one.top, other.top);
  const right = Math.max(one.right, other.right);
  return new DOMRect(left, top, right - left, Math.max(one.bottom, other.bottom) - top);
};

/**
 * The offer on the way to Security.
 */
const offerForSecurity = "/two-factor-setup?redirect=%2Fsettings%2Fsecurity";

/**
 * The status once a tab has set two-factor up to its backup codes.
 */
const codesWaiting: TotpStatus = {
  status: "pending",
  backupCodesLeft: 0,
  backupCodesWaiting: true,
  offered: true,
};

/**
 * openCard renders the app at address, the offer when left out, for api's
 * member, and returns the router.
 */
async function openCard(api: TotpApi, address = "/two-factor-setup") {
  const router = await appRouter(address, api.server);
  await render(<RouterProvider router={router} />);
  return router;
}

/**
 * signedOut has api's member signed out until a password signs them in, which
 * is all their sign-in takes. It returns api.
 */
function signedOut(api: TotpApi): TotpApi {
  const { session } = api.server;
  api.server.session = undefined;
  api.server.on("POST", "/api/v0/sessions", () => {
    api.server.session = session;
    return data({ step: "complete" });
  });
  return api;
}

/**
 * signInWithPassword fills in the sign-in form and sends it.
 */
async function signInWithPassword(): Promise<void> {
  await expect.element(signIn()).toBeVisible();
  await userEvent.fill(page.getByLabelText("Email address"), "ana@example.com");
  await userEvent.fill(passwordField(), password);
  await userEvent.click(page.getByRole("button", { name: "Sign in" }));
}

/**
 * endSession ends the session of api's member, and has router's page find out.
 */
async function endSession(api: TotpApi, router: Awaited<ReturnType<typeof openCard>>) {
  api.server.session = undefined;
  await router.options.context.queryClient.refetchQueries();
}

/**
 * stopsOffer has api's server stop the offer, as amplop does.
 */
function stopsOffer(api: TotpApi): void {
  api.server.on("POST", "/api/v0/totp/offer/stop", () => {
    api.totp = { ...api.totp, offered: false };
    return data(api.totp);
  });
}

/**
 * holdStop has api's server stop the offer at the press, but its answer, with
 * the status of that moment, comes only once the test resolves what this
 * returns.
 */
function holdStop(api: TotpApi) {
  stopsOffer(api);
  const saved = held();
  api.server.once("POST", "/api/v0/totp/offer/stop", async (_, earlier) => {
    const answer = await earlier();
    await saved.promise;
    return answer;
  });
  return saved;
}

const qrHeading = () => page.getByRole("heading", { name: /Scan this QR code/ });

/**
 * When Don't ask again, pressed before a setup, may be saved during it.
 */
const setupMoments = [
  { when: "shows its QR code", starting: false },
  { when: "is still starting", starting: true },
];

/**
 * setupAfterStop presses Don't ask again on the offer, whose save it holds, and
 * then begins a setup, up to its QR code or, when starting, to its request. It
 * returns the router, and save, which has the press saved then and returns once
 * the QR code shows.
 */
async function setupAfterStop(starting: boolean) {
  const api = off();
  const saved = holdStop(api);
  const router = await openCard(api, offerForSecurity);
  const { queryClient } = router.options.context;
  await userEvent.click(dontAskAgain());
  const started = held();
  if (!starting) started.resolve();
  api.server.once("POST", "/api/v0/totp", async (_, earlier) => {
    await started.promise;
    return earlier();
  });
  await userEvent.fill(passwordField(), password);
  await userEvent.click(page.getByRole("button", { name: "Continue" }));
  await expect.poll(() => sent(api)).toContain("POST /api/v0/totp");
  await expect.poll(() => qrHeading().query() !== null).toBe(!starting);
  const save = async () => {
    saved.resolve();
    await expect.poll(() => queryClient.isMutating()).toBe(starting ? 1 : 0);
    await twoFrames();
    started.resolve();
    await expect.element(qrHeading()).toBeVisible();
  };
  return { router, save };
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
 * saveCodes presses "I've saved these codes".
 */
async function saveCodes(): Promise<void> {
  await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));
}

describe("the two-factor offer's setup", () => {
  it("sets up two-factor authentication on the card, then opens Security", async () => {
    const server = off("admin");
    const router = await openCard(server);
    await expect
      .element(page.getByRole("heading", { level: 1, name: /Turn on two.factor authentication/ }))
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
    await expect.element(offer()).toHaveFocus();
    await expect
      .element(offer())
      .toHaveAccessibleDescription(/^Setup cancelled\. .* if you added it\.$/);
    expect(router.state.location.pathname).toBe("/two-factor-setup");
    // The risk stays right under the lead, which its "it" means.
    expect(canceledNotice()).toBeBelow(risk());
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
            page.getByText("Your setup isn't finished: you haven't saved its backup codes yet."),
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

    // When
    await userEvent.click(notNow());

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
      .element(page.getByText("Your setup isn't finished: you haven't saved its backup codes yet."))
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

  it("asks for the password anew once a setup started in another tab, with nothing typed for the last one", async () => {
    // Given
    const api = off("admin");
    const router = await openCard(api);
    await userEvent.fill(passwordField(), password);
    api.totp = { status: "pending", backupCodesLeft: 0, backupCodesWaiting: false, offered: true };

    // When
    await comeBack(api, router);

    // Then
    await expect.element(passwordField()).toHaveValue("");
  });

  it.each([
    {
      what: "its QR code's setup ended elsewhere",
      given: toQr,
      now: offStatus,
      reads: /^This two-factor setup ended because .* reset your password\s*\.$/,
    },
    {
      what: "its codes' setup ended elsewhere",
      given: () => toQr().then(toCodes),
      now: offStatus,
      reads: /^This two-factor setup ended because .* reset your password\s*\.$/,
    },
    {
      what: "its setup expired",
      given: toQr,
      now: { ...offStatus, status: "expired" },
      reads: /^This setup expired\. .* then start again\.$/,
    },
    {
      what: "another tab's codes replace its form",
      given: () => userEvent.fill(passwordField(), password),
      now: codesWaiting,
      reads: /^Your setup isn't finished: you haven't saved its backup codes yet\.$/,
    },
  ] satisfies { what: string; given: () => Promise<void>; now: TotpStatus; reads: RegExp }[])(
    "starts at its title, read with that alone, once $what",
    async ({ given, now, reads }) => {
      // Given
      const api = off("admin");
      const router = await openCard(api);
      await given();
      api.totp = now;

      // When
      await comeBack(api, router);

      // Then
      await expect.element(offer()).toHaveAccessibleDescription(reads);
      await expect.element(passwordField()).toHaveValue("");
      await expect.element(offer()).toHaveFocus();
    },
  );

  it("is one Tab from its password after Cancel setup by keyboard", async () => {
    // Given
    await openCard(off("admin"));
    await toQr();
    page.getByRole("button", { name: "Cancel setup" }).element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.element(page.getByRole("button", { name: "Keep setting up" })).toHaveFocus();
    await userEvent.keyboard("{Tab}{Enter}");
    await expect.element(offer()).toHaveFocus();

    // When
    await userEvent.keyboard("{Tab}");

    // Then
    await expect.element(passwordField()).toHaveFocus();
  });

  it("opens sign-in when the card's session ended", async () => {
    const server = off("admin");
    const router = await openCard(server);
    await userEvent.fill(passwordField(), password);
    // The session ends: the server answers the next request a 401.
    server.server.session = undefined;
    await userEvent.click(page.getByRole("button", { name: "Continue" }));

    await expect.element(signIn()).toBeVisible();
    expect(router.state.location.pathname).toBe("/sign-in");
  });

  it("opens sign-in when the offer's guard finds the session ended", async () => {
    // Given a session that ends after the guard read it, before its read of the
    // status.
    const api = off("admin");
    api.server.once("GET", "/api/v0/totp", () => {
      api.server.session = undefined;
      return problem(unauthorized, "/api/v0/problems/unauthenticated");
    });

    // When
    const router = await openCard(api);

    // Then
    await expect.element(signIn()).toBeVisible();
    expect(router.state.location.pathname).toBe("/sign-in");
  });

  it("offers no password reset to an address that isn't verified once a setup ended elsewhere", async () => {
    // Given
    const api = off();
    api.server.on("GET", "/api/v0/sessions/current", () =>
      data({ ...memberSession, emailVerified: false } satisfies CurrentSession),
    );
    const router = await openCard(api);
    await toQr();
    api.totp = offStatus;

    // When
    await comeBack(api, router);

    // Then
    await expect
      .element(page.getByText(/which you can reset once your email address is verified\.$/))
      .toBeVisible();
    expect(page.getByRole("link", { name: "reset your password" }).query()).toBeNull();
  });
});

describe("the two-factor offer after a sign-in", () => {
  it.each(["admin", "member"] as const)(
    "comes before the page the sign-in was for, which Not now opens, for a role of %s",
    async (role) => {
      // Given
      const router = await openCard(signedOut(off(role)), "/settings/security");
      await signInWithPassword();
      await expect.element(offer()).toBeVisible();

      // When
      await userEvent.click(notNow());

      // Then
      await expect.element(security()).toBeVisible();
      expect(router.state.location.pathname).toBe("/settings/security");
    },
  );

  it("still leads to that page when the session ended on the offer", async () => {
    // Given an offer that came again, after a second sign-in.
    const api = signedOut(off());
    const router = await openCard(api, "/settings/security");
    await signInWithPassword();
    await expect.element(offer()).toBeVisible();
    await endSession(api, router);
    await signInWithPassword();
    await expect.element(offer()).toBeVisible();

    // When
    await userEvent.click(notNow());

    // Then
    await expect.element(security()).toBeVisible();
  });

  it("comes again at the next sign-in after Not now", async () => {
    // Given
    const api = signedOut(off());
    stopsOffer(api);
    const router = await openCard(api, "/settings/security");
    await signInWithPassword();
    await userEvent.click(notNow());
    await expect.element(security()).toBeVisible();
    await endSession(api, router);

    // When
    await signInWithPassword();

    // Then
    await expect.element(offer()).toBeVisible();
  });

  it("opens the mail on Not now when the sign-in was for no page", async () => {
    // Given
    const { server } = mailApi([conversation(1)], [listedAccount(1, "ana@example.com")]);
    server.on("GET", "/api/v0/totp", () => data(offStatus));
    await render(<RouterProvider router={await appRouter("/two-factor-setup", server)} />);

    // When
    await userEvent.click(notNow());

    // Then
    await expect.element(page.getByText("Subject 1")).toBeVisible();
  });

  it("sends a lost Don't ask again no more once the next member signed in", async () => {
    // Given Ana's press without an answer yet, and then Ben's sign-in. The clock
    // stands still, so nothing gives up on the press meanwhile.
    const clock = fakeClock();
    const api = off();
    const { server } = api;
    const lost = held();
    const askedAs: (string | undefined)[] = [];
    server.on("POST", "/api/v0/totp/offer/stop", async () => {
      askedAs.push(server.session?.email);
      await lost.promise;
      return lose();
    });
    server.on("GET", "/api/v0/sessions/current", () => data(server.session));
    server.on("POST", "/api/v0/sessions", () => {
      server.session = { ...memberSession, email: "ben@example.com" };
      return data({ step: "complete" });
    });
    await openCard(api, offerForSecurity);
    await userEvent.click(dontAskAgain());
    await userEvent.click(notNow());
    await userEvent.click(ownSignOut());
    await signInWithPassword();
    await expect.element(offer()).toBeVisible();
    await expect.element(page.getByText("ben@example.com")).toBeVisible();

    // When: past the waits before each retry (retry.ts).
    lost.resolve();
    await clock.advance(0);
    await seconds(clock, 4);

    // Then
    expect(askedAs).toEqual(["ana@example.com"]);
  });

  it("sends a lost Don't ask again no more while amplop is asked who signed in in another tab", async () => {
    // Given Ana's press without an answer yet, and then Ben's sign-in in another
    // tab, whose news has this one ask whose session it is.
    const clock = fakeClock();
    const api = off();
    const { server } = api;
    const lost = held();
    const askedAs: (string | undefined)[] = [];
    server.on("POST", "/api/v0/totp/offer/stop", async () => {
      askedAs.push(server.session?.email);
      await lost.promise;
      return lose();
    });
    await openCard(api, offerForSecurity);
    await userEvent.click(dontAskAgain());
    await expect.poll(() => askedAs.length).toBe(1);
    const session = holdReads(server, "/api/v0/sessions/current");
    server.session = { ...memberSession, email: "ben@example.com" };
    await tell("changed");
    onTestFinished(session.resolve);

    // When: past the waits before each retry (retry.ts).
    lost.resolve();
    await clock.advance(0);
    await seconds(clock, 4);

    // Then
    expect(askedAs).toEqual(["ana@example.com"]);
  });

  it("comes no more once Don't ask again was pressed", async () => {
    // Given
    const api = signedOut(off());
    stopsOffer(api);
    const router = await openCard(api, "/settings/security");
    await signInWithPassword();
    await userEvent.click(dontAskAgain());
    await expect.element(security()).toBeVisible();
    await endSession(api, router);
    let offered = false;
    watchPage(() => {
      offered ||= offer().query() !== null;
    });

    // When
    await signInWithPassword();

    // Then
    await expect.element(security()).toBeVisible();
    expect(offered).toBe(false);
  });

  it("gives way at once to the page asked for when the status can't be read", async () => {
    // Given a failure the app's rules try again after a wait, on a clock that
    // stands still.
    fakeClock();
    const api = signedOut(off());
    const { queryClient } = (await openCard(api, "/settings/security")).options.context;
    const defaults = queryClient.getDefaultOptions();
    queryClient.setDefaultOptions({
      ...defaults,
      queries: { ...defaults.queries, ...retryOptions.queries },
    });
    api.server.once("GET", "/api/v0/totp", () =>
      problem(unavailable, "/api/v0/problems/service-busy"),
    );

    // When
    await signInWithPassword();

    // Then
    await expect.element(security()).toBeVisible();
  });

  it.each([
    { account: "whose two-factor is on", api: () => on("admin") },
    {
      account: "that said not to ask again",
      api: () => {
        const api = off();
        api.totp = { ...offStatus, offered: false };
        return api;
      },
    },
  ])("goes on by itself for an account $account", async ({ api }) => {
    // When: to another page than Security, which a finished setup opens.
    const router = await openCard(
      api(),
      "/two-factor-setup?redirect=%2Fsettings%2Fsecurity%2Ftwo-factor",
    );

    // Then
    await expect.element(page.getByRole("link", { name: "Back to Security" })).toBeVisible();
    expect(router.state.location.pathname).toBe("/settings/security/two-factor");
  });
});

describe("the two-factor offer", () => {
  it("starts at its title, read with the risk, not in the password", async () => {
    // When
    await openCard(off());

    // Then
    await expect.element(offer()).toHaveFocus();
    await expect.element(offer()).toHaveAccessibleDescription(risk().element().textContent ?? "-");
  });

  // The risk of each role: text.ts, withoutTwoFactor.
  it.each([
    { role: "admin", what: "what more their password opens", more: 1 },
    { role: "member", what: "only of their own mail", more: 0 },
  ] as const)("tells a role of $role $what", async ({ role, more }) => {
    // When
    await openCard(off(role));

    // Then
    await expect.element(risk()).toBeVisible();
    expect(page.getByText(/As you're an administrator, they could/).elements()).toHaveLength(more);
  });

  it.each(["admin", "member"] as const)(
    "says first to a role of %s that a restore might have turned it off, until they dismiss that notice",
    async (role) => {
      // Given
      const api = off(role);
      const answers = (notice: RestoreNotice) =>
        api.server.on("GET", "/api/v0/sessions/current", () =>
          data({ ...memberSession, role, restoreNotice: notice }),
        );
      answers(restoreNotice);
      const router = await openCard(api);
      const reason =
        "amplop was restored from a backup. If you had two-factor authentication on, the restore might have turned it off.";
      await expect.element(risk()).toBeBelow(page.getByText(reason));
      await expect
        .element(offer())
        .toHaveAccessibleDescription(`${reason} ${risk().element().textContent}`);

      // When
      answers({ ...restoreNotice, dismissedAt: "2026-11-02T09:00:00Z" });
      await router.options.context.queryClient.invalidateQueries();
      await router.invalidate();

      // Then
      await expect.element(page.getByText(reason)).not.toBeInTheDocument();
      await expect.element(risk()).toBeVisible();
    },
  );

  it("keeps Not now, and nothing else of the offer, once a setup runs", async () => {
    // Given
    await openCard(off());
    await expect.element(securityLine()).toBeVisible();

    // When
    await toQr();

    // Then
    await expect.element(notNow()).toBeEnabled();
    expect(risk().query()).toBeNull();
    expect(dontAskAgain().query()).toBeNull();
    expect(securityLine().query()).toBeNull();
  });

  it("goes on from Not now while a setup runs", async () => {
    // Given
    await openCard(off(), offerForSecurity);
    await toQr();

    // When
    await userEvent.click(notNow());

    // Then
    await expect.element(security()).toBeVisible();
  });

  it.each([
    { size: "in the narrowest window", width: narrowestWidth, large: false, columns: 2 },
    { size: "on a phone with large text", width: phoneSize.width, large: true, columns: 1 },
    { size: "in a wide window", width: fullSize.width, large: false, columns: 2 },
  ])(
    "keeps each backup code whole, in $columns columns $size",
    async ({ width, large, columns }) => {
      // Given
      await page.viewport(width, phoneSize.height);
      if (large) doubleTextSize();
      await openCard(off());

      // When
      await toQr();
      await toCodes();

      // Then
      expectWholeCodes(columns);
      expectNoSidewaysScroll();
    },
  );

  it("cuts no backup code off in the narrowest window with large text", async () => {
    // Given
    await page.viewport(narrowestWidth, phoneSize.height);
    doubleTextSize();
    await openCard(off());

    // When
    await toQr();
    await toCodes();

    // Then inside the card, which is wider than its list.
    expectWholeCodes(1, page.getByRole("main"));
  });

  it("draws Not now and Don't ask again as one centred pair in the narrowest window", async () => {
    // Given
    await page.viewport(narrowestWidth, phoneSize.height);

    // When
    await openCard(off());

    // Then
    await expect.element(dontAskAgain()).toBeVisible();
    expect(dontAskAgain()).toLineUpWith(notNow(), "top");
    expect(notNow()).toBeLeftOf(dontAskAgain());
    expect(boxAround(boxOf(notNow()), boxOf(dontAskAgain()))).toLineUpWith(card(), "centre");
  });

  it("centres Not now alone in the narrowest window once a setup runs", async () => {
    // Given
    await page.viewport(narrowestWidth, phoneSize.height);
    await openCard(off());

    // When
    await toQr();

    // Then
    expect(dontAskAgain().query()).toBeNull();
    expect(notNow()).toLineUpWith(card(), "centre");
  });

  it("centres each of the two on a line of its own with large text on a phone", async () => {
    // Given
    await page.viewport(phoneSize.width, phoneSize.height);
    doubleTextSize();

    // When
    await openCard(off());

    // Then
    await expect.element(dontAskAgain()).toBeVisible();
    expect(dontAskAgain()).toBeBelow(notNow());
    for (const answer of [notNow(), dontAskAgain()]) expect(answer).toLineUpWith(card(), "centre");
  });

  it.each([
    { name: "Not now", answer: notNow },
    { name: "Don't ask again", answer: dontAskAgain },
  ])("gives a finger room for $name", async ({ answer }) => {
    // Given
    await openCard(off());
    await expect.element(answer()).toBeVisible();
    const { height } = boxOf(answer());

    // When
    await withFinger();

    // Then: more than a mouse gets, which is WCAG 2.2's least (2.5.8).
    expect(height).toBeGreaterThanOrEqual(24);
    await expect.poll(() => boxOf(answer()).height).toBeGreaterThan(height);
  });

  it("stays on the offer after Don't ask again until amplop saved it", async () => {
    // Given
    const api = off();
    holdStop(api);
    const router = await openCard(api, offerForSecurity);

    // When
    await userEvent.click(dontAskAgain());

    // Then
    await expect.element(page.getByRole("button", { name: "Saving..." })).toBeVisible();
    await twoFrames();
    expect(router.latestLocation.pathname).toBe("/two-factor-setup");
  });

  it("is gone at once after Don't ask again, also at its own address", async () => {
    // Given
    const api = off();
    stopsOffer(api);
    const router = await openCard(api, offerForSecurity);
    await userEvent.click(dontAskAgain());
    await expect.element(security()).toBeVisible();

    // When
    await router.navigate({
      href: "/two-factor-setup?redirect=%2Fsettings%2Fsecurity%2Ftwo-factor",
    });

    // Then
    expect(router.state.location.pathname).toBe("/settings/security/two-factor");
  });

  it("says why Don't ask again wasn't saved, each line at the same edge", async () => {
    // Given
    await page.viewport(phoneSize.width, phoneSize.height);
    const api = off();
    api.server.on("POST", "/api/v0/totp/offer/stop", () =>
      problem(fault, "/api/v0/problems/internal-error", {
        detail: "amplop could not save that you do not want to be asked again. Try again later.",
      }),
    );
    await openCard(api, offerForSecurity);

    // When
    await userEvent.click(dontAskAgain());

    // Then
    const failure = page.getByRole("alert").getByText(/./).last();
    await expect.element(failure).toBeVisible();
    const words = document.createRange();
    words.selectNodeContents(failure.element());
    const [first, second] = words.getClientRects();
    if (!first || !second) throw new Error("The failure is on one line.");
    expect(second).toLineUpWith(first, "left");
  });

  it("goes on from Not now after Don't ask again wasn't saved", async () => {
    // Given
    const api = off();
    api.server.on("POST", "/api/v0/totp/offer/stop", () =>
      problem(fault, "/api/v0/problems/internal-error"),
    );
    await openCard(api, offerForSecurity);
    await userEvent.click(dontAskAgain());
    await expect.element(page.getByRole("alert")).toBeVisible();

    // When
    await userEvent.click(notNow());

    // Then
    await expect.element(security()).toBeVisible();
  });

  it("centres a short reason why Don't ask again wasn't saved, as the links above it", async () => {
    // Given
    const api = off();
    api.server.on("POST", "/api/v0/totp/offer/stop", () =>
      problem(fault, "/api/v0/problems/internal-error", { detail: "Not saved." }),
    );
    await openCard(api);

    // When
    await userEvent.click(dontAskAgain());

    // Then
    const failure = page.getByRole("alert");
    await expect.element(failure).toBeVisible();
    // As wide as the card, its words would start at the card's edge.
    expect(boxOf(failure).width).toBeLessThan(boxOf(card()).width - 1);
    expect(failure).toLineUpWith(card(), "centre");
  });

  it("moves nobody who pressed Not now while Don't ask again was saved", async () => {
    // Given a member who went on, and then to another page.
    const api = off();
    const saved = holdStop(api);
    const router = await openCard(api, offerForSecurity);
    await userEvent.click(dontAskAgain());
    await userEvent.click(notNow());
    await expect.element(security()).toBeVisible();
    await userEvent.click(page.getByRole("link", { name: /two-factor/ }));
    await expect.element(passwordField()).toBeVisible();

    // When
    saved.resolve();

    // Then
    await expect.poll(() => router.options.context.queryClient.isMutating()).toBe(0);
    await twoFrames();
    expect(router.latestLocation.pathname).toBe("/settings/security/two-factor");
  });

  it.each(setupMoments)(
    "keeps a setup that began after Don't ask again as that is saved while it $when",
    async ({ starting }) => {
      // Given
      const { router, save } = await setupAfterStop(starting);

      // When
      await save();

      // Then
      await twoFrames();
      await expect.element(qrHeading()).toBeVisible();
      expect(router.latestLocation.pathname).toBe("/two-factor-setup");
    },
  );

  it.each(setupMoments)(
    "is gone at its own address once Don't ask again was saved while a setup $when",
    async ({ starting }) => {
      // Given
      const { router, save } = await setupAfterStop(starting);
      await save();

      // When
      await router.navigate({
        href: "/two-factor-setup?redirect=%2Fsettings%2Fsecurity%2Ftwo-factor",
      });

      // Then
      expect(router.state.location.pathname).toBe("/settings/security/two-factor");
    },
  );

  it("keeps the codes of another tab's setup shown after Don't ask again as that is saved", async () => {
    // Given
    const api = off();
    api.totp = codesWaiting;
    const saved = holdStop(api);
    const router = await openCard(api, offerForSecurity);
    await userEvent.click(dontAskAgain());
    await showWaitingCodes();

    // When
    saved.resolve();

    // Then
    await expect.poll(() => router.options.context.queryClient.isMutating()).toBe(0);
    await twoFrames();
    await expect.element(page.getByRole("list", { name: "Backup codes" })).toBeVisible();
    expect(leaveQuestion().query()).toBeNull();
  });

  it("asks nothing about leaving as Don't ask again is saved, once a code was checked after it", async () => {
    // Given Don't ask again pressed while the setup starts.
    const api = off();
    const saved = holdStop(api);
    const router = await openCard(api, offerForSecurity);
    const started = held();
    api.server.once("POST", "/api/v0/totp", async (_, earlier) => {
      await started.promise;
      return earlier();
    });
    await userEvent.fill(passwordField(), password);
    await userEvent.click(page.getByRole("button", { name: "Continue" }));
    await userEvent.click(dontAskAgain());
    started.resolve();
    await toCodes();

    // When
    saved.resolve();

    // Then
    await expect.poll(() => router.options.context.queryClient.isMutating()).toBe(0);
    await twoFrames();
    await expect.element(page.getByRole("list", { name: "Backup codes" })).toBeVisible();
    expect(leaveQuestion().query()).toBeNull();
  });

  it("goes on from a setup that was starting when Don't ask again was pressed", async () => {
    // Given
    const api = off();
    const saved = holdStop(api);
    await openCard(api, offerForSecurity);
    const started = held();
    api.server.once("POST", "/api/v0/totp", async (_, earlier) => {
      await started.promise;
      return earlier();
    });
    await userEvent.fill(passwordField(), password);
    await userEvent.click(page.getByRole("button", { name: "Continue" }));
    await userEvent.click(dontAskAgain());
    started.resolve();
    await expect.element(qrHeading()).toBeVisible();

    // When
    saved.resolve();

    // Then
    await expect.element(security()).toBeVisible();
  });

  it("still takes a lost Cancel setup for the end of a setup when Don't ask again is saved meanwhile", async () => {
    // Given a cancel that worked, whose answer was lost, and the read of what it
    // did on its way.
    const api = off();
    const saved = holdStop(api);
    const router = await openCard(api, offerForSecurity);
    const { queryClient } = router.options.context;
    await userEvent.click(dontAskAgain());
    await toQr();
    const read = holdReads(api.server, "/api/v0/totp");
    api.server.once("DELETE", "/api/v0/totp/enrollment", async (_, earlier) => {
      await earlier();
      return lose();
    });
    await cancelSetup();
    await expect.poll(() => queryClient.isFetching()).toBe(1);

    // When
    saved.resolve();
    await expect.poll(() => queryClient.isMutating()).toBe(0);
    await twoFrames();
    read.resolve();

    // Then
    await expect.element(passwordField()).toBeVisible();
    await expect.element(page.getByText("Enter your password to start.")).toBeVisible();
    expect(page.getByText(/^This two-factor setup ended/).query()).toBeNull();
  });

  it("is on no way back: neither it nor sign-in comes again on Back after Not now", async () => {
    // Given
    const api = signedOut(off());
    const router = await openCard(api, "/forgot-password");
    await router.navigate({ to: "/sign-in", search: { redirect: "/settings/security" } });
    await signInWithPassword();
    await expect.element(offer()).toBeVisible();
    await userEvent.click(notNow());
    await expect.element(security()).toBeVisible();

    // When
    router.history.back();

    // Then
    await expect
      .element(page.getByRole("heading", { level: 1, name: "Reset your password" }))
      .toBeVisible();
    expect(router.history.location.pathname).toBe("/forgot-password");
  });

  it("leaves a member on Not now when the backup codes come", async () => {
    // Given
    const api = off();
    await openCard(api);
    await toQr();
    const answer = held();
    api.server.once("POST", "/api/v0/totp/enrollment/code", async (_, earlier) => {
      await answer.promise;
      return earlier();
    });
    await userEvent.click(codeField());
    await userEvent.keyboard("123456{Enter}");
    await expect.element(page.getByRole("button", { name: "Checking..." })).toBeVisible();
    notNow().element().focus();

    // When
    answer.resolve();

    // Then
    await expect
      .element(page.getByRole("heading", { name: "Save your backup codes" }))
      .toBeVisible();
    await twoFrames();
    await expect.element(notNow()).toHaveFocus();
  });
});

/**
 * toHeldSecurity opens the offer from "Reset your password", takes api's setup
 * to its codes, and returns the router, read, which holds what the app reads on
 * the way to Security, and the clock. That stands still, so no "Loading..."
 * takes the card's place until a test moves it.
 */
async function toHeldSecurity(api: TotpApi) {
  const clock = fakeClock();
  const router = await openCard(api, "/forgot-password");
  await router.navigate({ to: "/two-factor-setup" });
  await toQr();
  await toCodes();
  const read = holdReads(api.server, "/api/v0/sessions/current");
  return { router, read, clock };
}

/**
 * partsDrawn returns what the page shows on the way to Security: the parts of
 * the card's steps, the app's "Loading...", or Security; undefined for a page
 * with none of the three.
 */
function partsDrawn(): string | undefined {
  if (security().query()) return "Security";
  if (loadingPage().query()) return "Loading...";
  if (!offer().query()) return undefined;
  const parts = {
    "the password": passwordField(),
    "the QR code": qrHeading(),
    "the codes": page.getByRole("list", { name: "Backup codes" }),
  };
  const drawn = Object.entries(parts).filter(([, part]) => part.query());
  return drawn.map(([name]) => name).join(" and ") || "another step";
}

const loadingPage = () => page.getByRole("status").filter({ hasText: /^Loading\.\.\.$/ });

describe("the two-factor offer on the way to Security", () => {
  it("keeps the codes, saying Turning on..., with nothing left to press, while Security is on its way", async () => {
    // Given
    const { router } = await toHeldSecurity(off("admin"));
    const codes = page.getByRole("list", { name: "Backup codes" });

    // When
    await saveCodes();

    // Then
    await expect.poll(() => router.latestLocation.pathname).toBe("/settings/security");
    await twoFrames();
    await expect.element(page.getByRole("button", { name: "Turning on..." })).toBeVisible();
    expect(codes.element().closest("[aria-busy=true]")).not.toBeNull();
    await expect.element(notNow()).toBeDisabled();
    await expect.element(page.getByRole("button", { name: "Cancel setup" })).toBeDisabled();
  });

  // Only the codes: any other step in between would flash by.
  it.each([
    { load: "soon", wait: async () => {}, drawn: ["the codes", "Security"] },
    {
      load: "only after its Loading...",
      wait: async (clock: Clock, pendingAfterMs: number) => {
        await clock.advance(pendingAfterMs);
        await expect.element(loadingPage()).toBeVisible();
      },
      drawn: ["the codes", "Loading...", "Security"],
    },
  ])("draws no other step until Security has focus, which comes $load", async ({ wait, drawn }) => {
    // Given
    const { router, read, clock } = await toHeldSecurity(off("admin"));
    const { defaultPendingMs = 0, defaultPendingMinMs = 0 } = router.options;
    const seen: string[] = [];
    watchPage(() => {
      const now = partsDrawn();
      if (now && seen.at(-1) !== now) seen.push(now);
    });

    // When
    await saveCodes();
    await expect.poll(() => router.latestLocation.pathname).toBe("/settings/security");
    await wait(clock, defaultPendingMs);
    read.resolve();
    await clock.advance(defaultPendingMinMs);

    // Then
    await expect.element(security()).toHaveFocus();
    expect(seen).toEqual(drawn);
  });

  it("closes a question about leaving that is open as the setup finishes, and opens Security", async () => {
    // Given
    const api = off("admin");
    const { router, read } = await toHeldSecurity(api);
    const answer = held();
    api.server.once("POST", "/api/v0/totp/enrollment/finish", async (_, earlier) => {
      await answer.promise;
      return earlier();
    });
    await saveCodes();
    await userEvent.click(notNow());
    await expect.element(page.getByRole("alertdialog")).toBeVisible();
    // What the press in doubt asks is another question than this one.
    let saidNotOn = false;
    watchPage(() => {
      saidNotOn ||= leaveQuestion().query() !== null;
    });

    // When
    answer.resolve();

    // Then
    await expect.poll(() => router.latestLocation.pathname).toBe("/settings/security");
    await expect.element(page.getByRole("alertdialog")).not.toBeInTheDocument();
    read.resolve();
    await expect.element(page.getByText(onNotice)).toBeVisible();
    expect(saidNotOn).toBe(false);
  });

  it("moves nobody who left while the setup was finishing", async () => {
    // Given
    const api = off("admin");
    const router = await openCard(api, "/two-factor-setup?redirect=%2Fforgot-password");
    await toQr();
    await toCodes();
    const answer = held();
    api.server.once("POST", "/api/v0/totp/enrollment/finish", async (_, earlier) => {
      await answer.promise;
      return earlier();
    });
    await saveCodes();
    await userEvent.click(notNow());
    await userEvent.click(page.getByRole("alertdialog").getByRole("button", { name: /^Leave/ }));
    const left = page.getByRole("heading", { level: 1, name: "Reset your password" });
    await expect.element(left).toBeVisible();

    // When
    answer.resolve();

    // Then
    await expect.poll(() => router.options.context.queryClient.isMutating()).toBe(0);
    await twoFrames();
    expect(router.latestLocation.pathname).toBe("/forgot-password");
  });

  it("opens the page before the offer on Back while Security is still on its way", async () => {
    // Given
    const { router, read } = await toHeldSecurity(off("admin"));
    await saveCodes();
    await expect.poll(() => router.latestLocation.pathname).toBe("/settings/security");

    // When
    router.history.back();

    // Then
    read.resolve();
    await expect
      .element(page.getByRole("heading", { level: 1, name: "Reset your password" }))
      .toBeVisible();
    expect(router.state.location.pathname).toBe("/forgot-password");
  });

  it("says that two-factor is on once it was turned on in another tab", async () => {
    // Given, and what the app reads for an administrator before Security, held.
    fakeClock();
    const api = off("admin");
    await openCard(api);
    await expect.element(offer()).toBeVisible();
    const read = holdReads(api.server, "/api/v0/system-email");
    onTestFinished(read.resolve);
    api.totp = on("admin").totp;

    // When
    window.dispatchEvent(new Event("visibilitychange"));

    // Then at once, with no moment in which the card is empty.
    const line = page
      .getByRole("status")
      .filter({ hasText: "Two-factor authentication is on. Opening Security..." });
    await expect.element(line).toBeInTheDocument();
    expect(line.element().getAnimations()).toEqual([]);
    expect(line).toHaveStyle("opacity: 1");
    expect(notNow().query()).toBeNull();
    expect(risk().query()).toBeNull();
  });

  it("opens Security once two-factor was turned on in another tab", async () => {
    // Given
    const api = off("admin");
    const router = await openCard(api);
    await expect.element(offer()).toBeVisible();
    api.totp = on("admin").totp;

    // When
    window.dispatchEvent(new Event("visibilitychange"));

    // Then
    await expect.element(page.getByText(onNotice)).toBeVisible();
    expect(router.state.location.pathname).toBe("/settings/security");
  });

  it("opens Security after a finish whose answer was lost", async () => {
    // Given
    const api = off("admin");
    const router = await openCard(api);
    await toQr();
    await toCodes();
    api.server.once("POST", "/api/v0/totp/enrollment/finish", async (_, earlier) => {
      await earlier();
      return lose();
    });

    // When
    await saveCodes();

    // Then
    await expect.element(page.getByText(onNotice)).toBeVisible();
    expect(router.state.location.pathname).toBe("/settings/security");
  });
});
