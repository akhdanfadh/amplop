import { QueryObserver } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { afterEach, describe, expect, it, onTestFinished } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { appRouter } from "@/test/app-router";
import { focusRingCut } from "@/test/focus-ring";
import type { TotpStatus } from "@/api/generated/model";
import { clockTime } from "@/lib/datetime";
import { data, held, lose, problem } from "@/test/server";
import { themeColor } from "@/test/theme-color";
import { fullSize, phoneSize } from "@/test/viewport";
import {
  cancelSetup,
  codeField,
  codes,
  codesExpireAt,
  comeBack,
  off,
  offStatus,
  onNotice,
  password,
  passwordField,
  sent,
  statusRead,
  statusReads,
  toCodes,
  toQr,
  totpApi,
  type TotpApi,
} from "./test/helpers";
import { twoFrames, waitFor } from "@/test/wait";

// The tests of setting up two-factor authentication on its page under
// Security, through the app's own routes.

const requestTimeout = 408;
const conflict = 409;
const tooManyRequests = 429;
const fault = 500;
const notWaitingType = "/api/v0/problems/backup-codes-not-waiting";
const notPendingType = "/api/v0/problems/totp-not-pending";

/**
 * What the page says above the password field when its setup is gone.
 */
const endedText =
  "This two-factor setup ended because you signed in again, or because one was started or cancelled in another browser or tab. If that wasn't you, sign out and reset your password.";
const endedNotice = () => page.getByText(endedText, { exact: true });

/**
 * Why the page asks for the password while backup codes wait.
 */
const waitingText = "Enter your password to see the backup codes you haven't saved yet.";

const backLink = () => page.getByRole("link", { name: "Back to Security" });
const sidebarLink = () => page.getByRole("link", { name: "Connected accounts" });

/**
 * Lets a held answer go. The transport holds every later request behind
 * a held finish, in this test and the next, until it settles.
 */
let release: (() => void) | undefined;

afterEach(() => {
  release?.();
  release = undefined;
});

/**
 * open renders the app at start, the two-factor page when left out, for
 * api's member, and returns the router.
 */
async function open(api: TotpApi, start = "/settings/security/two-factor") {
  const router = await appRouter(start, api.server);
  await render(<RouterProvider router={router} />);
  return router;
}

/**
 * holdStatusRead has the page send a status read whose answer, read, stays
 * on its way until the returned function is called.
 */
async function holdStatusRead(api: TotpApi, read: TotpStatus): Promise<() => void> {
  const answer = held();
  release = answer.resolve;
  api.server.once("GET", "/api/v0/totp", async () => {
    await answer.promise;
    return data(read);
  });
  const before = statusReads(api);
  window.dispatchEvent(new Event("visibilitychange"));
  await expect.poll(() => statusReads(api)).toBeGreaterThan(before);
  return answer.resolve;
}

/**
 * endElsewhere ends api's setup as another browser would, and has the page
 * learn it from a refused code.
 */
async function endElsewhere(api: TotpApi): Promise<void> {
  api.server.once("POST", "/api/v0/totp/enrollment/code", () => {
    api.totp = offStatus;
    return problem(conflict, notPendingType);
  });
  await userEvent.click(codeField());
  await userEvent.keyboard("123456");
  await userEvent.click(page.getByRole("button", { name: "Continue" }));
  await expect.element(passwordField()).toHaveFocus();
}

describe("two-factor setup", () => {
  it("links the QR code's address on a narrow page, not on a wide one with a mouse", async () => {
    await page.viewport(phoneSize.width, phoneSize.height);
    await open(off());
    await toQr();
    // Hidden links leave the accessibility tree, so the locator includes them.
    const addToApp = page.getByRole("link", {
      name: "Add to authenticator app",
      includeHidden: true,
    });
    await expect.element(addToApp).toBeVisible();
    await expect.element(addToApp).toHaveAttribute("href", expect.stringMatching(/^otpauth:\/\//));

    await page.viewport(fullSize.width, fullSize.height);
    await expect.element(addToApp).not.toBeVisible();
  });

  // Scanners need dark squares on a light ground, whatever the theme.
  it("keeps the QR code's frame white in the light and the dark theme", async () => {
    const html = document.documentElement;
    onTestFinished(() => html.classList.remove("dark"));
    await open(off());
    await toQr();
    const qr = page.getByRole("img", { name: "QR code that adds amplop to an authenticator app" });
    const frame = () => qr.element().parentElement ?? html;
    // The code draws a light ground of its own, and the frame is one with it.
    const ground = qr.element().querySelector("path");
    if (!ground) throw new Error("the code has no ground");
    const { fill } = getComputedStyle(ground);
    expect(getComputedStyle(frame()).backgroundColor).toBe(fill);

    html.classList.add("dark");
    expect(getComputedStyle(frame()).backgroundColor).toBe(fill);
  });

  // web/AGENTS.md "Reading and writing data": a page does not send its
  // loader's read again as it opens.
  it("reads the status once as it opens", async () => {
    // Given
    const api = off();

    // When
    const router = await open(api);

    // Then
    await expect.element(passwordField()).toHaveFocus();
    await expect.poll(() => router.options.context.queryClient.isFetching()).toBe(0);
    expect(statusReads(api)).toBe(1);
  });

  // Only a later step leaves alone a member who is elsewhere.
  it("starts in the password when it opens while the sidebar has focus", async () => {
    // Given
    const router = await open(off(), "/settings/security");
    await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();
    sidebarLink().element().focus();

    // When
    await router.navigate({ to: "/settings/security/two-factor" });

    // Then
    await expect.element(passwordField()).toHaveFocus();
  });

  it("asks for the password, shows the QR code and the codes, and turns on at I've saved", async () => {
    const server = off();
    await open(server);
    await expect
      .element(page.getByRole("heading", { level: 1, name: "Set up two-factor authentication" }))
      .toBeVisible();
    await expect.element(passwordField()).toHaveFocus();

    await userEvent.fill(passwordField(), "wrong password");
    await userEvent.click(page.getByRole("button", { name: "Continue" }));
    await expect.element(page.getByText("Enter your current password.")).toBeVisible();
    await expect.element(passwordField()).toHaveAttribute("aria-invalid", "true");

    await toQr();
    await expect.element(page.getByText("JBSW Y3DP EHPK 3PXP")).toBeVisible();
    await toCodes();
    await expect
      .element(page.getByRole("list", { name: "Backup codes" }))
      .toHaveTextContent(codes.join(""));

    await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));
    const notice = page.getByText(
      "Two-factor authentication is on. Your other browsers are signed out.",
    );
    await expect.element(notice).toBeVisible();
    expect(getComputedStyle(notice.element()).color).toBe(themeColor("success"));
    await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();
  });

  it("focuses the QR code's heading, with a ring, when Enter sends the password", async () => {
    // Given
    await open(off());
    await userEvent.fill(passwordField(), password);

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    const heading = page.getByRole("heading", { name: /Scan this QR code/ });
    await expect.element(heading).toHaveFocus();
    // The step slides in, and the ring with it.
    await expect.poll(() => focusRingCut(heading.element())).toBeUndefined();
  });

  it("focuses the backup codes' heading, with a ring, when Enter sends the code", async () => {
    // Given
    await open(off());
    await toQr();
    await userEvent.click(codeField());
    await userEvent.keyboard("123456");

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    const heading = page.getByRole("heading", { level: 2, name: "Save your backup codes" });
    await expect.element(heading).toHaveFocus();
    // The step slides in, and the ring with it.
    await expect.poll(() => focusRingCut(heading.element())).toBeUndefined();
  });

  // Each step comes once its answer does, by when the member may have gone on.
  it.each([
    {
      step: "the QR code",
      given: async () => {},
      path: "/api/v0/totp",
      method: "POST",
      press: async () => {
        await userEvent.fill(passwordField(), password);
        await userEvent.keyboard("{Enter}");
      },
      shown: () => page.getByRole("heading", { name: /Scan this QR code/ }),
    },
    {
      step: "the backup codes",
      given: toQr,
      path: "/api/v0/totp/enrollment/code",
      method: "POST",
      press: async () => {
        await userEvent.click(codeField());
        await userEvent.keyboard("123456{Enter}");
      },
      shown: () => page.getByRole("heading", { name: "Save your backup codes" }),
    },
  ] as const)(
    "leaves a member who went on to the sidebar there when $step comes",
    async ({ given, method, path, press, shown }) => {
      // Given a step whose answer is still on its way.
      const api = off();
      const router = await open(api);
      await given();
      const answer = held();
      release = answer.resolve;
      api.server.once(method, path, async (_, earlier) => {
        await answer.promise;
        return earlier();
      });
      await press();
      await expect.poll(() => sent(api)).toContain(`${method} ${path}`);
      sidebarLink().element().focus();

      // When
      answer.resolve();

      // Then
      await expect.element(shown()).toBeVisible();
      await expect.poll(() => router.options.context.queryClient.isFetching()).toBe(0);
      await twoFrames();
      await expect.element(sidebarLink()).toHaveFocus();
    },
  );

  it.each([
    { change: "the setup ended elsewhere", read: offStatus, shown: endedNotice },
    {
      change: "another tab got the backup codes",
      read: { status: "pending", backupCodesLeft: 0, backupCodesWaiting: true },
      shown: () => page.getByText(waitingText),
    },
  ] as const)(
    "leaves a member who went on to the sidebar there when $change",
    async ({ read, shown }) => {
      // Given
      const api = off();
      await open(api);
      await toQr();
      const answer = await holdStatusRead(api, read);
      sidebarLink().element().focus();

      // When
      answer();

      // Then
      await expect.element(shown()).toBeVisible();
      await twoFrames();
      await expect.element(sidebarLink()).toHaveFocus();
    },
  );

  it("says until when the member can come back to the backup codes, as the server gave it", async () => {
    // Given
    await open(off());
    await toQr();
    await toCodes();

    // When
    await userEvent.click(backLink());

    // Then
    const until = clockTime.format(new Date(codesExpireAt));
    await expect
      .element(page.getByRole("alertdialog"))
      .toMatchTextContent(`You can come back in this browser until ${until}.`);
  });

  it("asks before leaving the codes step, and Stay keeps the codes", async () => {
    await open(off());
    await toQr();
    await toCodes();

    await userEvent.click(backLink());
    const dialog = page.getByRole("alertdialog", {
      name: "Leave before two-factor authentication is on?",
    });
    await expect.element(dialog).toBeVisible();
    await userEvent.click(dialog.getByRole("button", { name: "Stay" }));

    await expect.element(dialog).not.toBeInTheDocument();
    await expect.element(page.getByRole("list", { name: "Backup codes" })).toBeVisible();
  });

  it("leaves the QR step without asking", async () => {
    const server = off();
    const router = await open(server);
    await toQr();

    await userEvent.click(backLink());

    await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();
    expect(page.getByRole("alertdialog").query()).toBeNull();
    expect(router.state.location.pathname).toBe("/settings/security");
  });

  it("says an expired setup expired and starts again from the password", async () => {
    await open(totpApi({ status: "expired", backupCodesLeft: 0, backupCodesWaiting: false }));

    await expect.element(page.getByText(/This setup expired\./)).toBeVisible();
    await expect.element(passwordField()).toHaveFocus();
  });

  it("shows the codes again after the password when another tab showed them", async () => {
    const server = off();
    await open(server);
    await toQr();
    await toCodes();
    server.server.once("POST", "/api/v0/totp/enrollment/finish", () =>
      problem(conflict, notWaitingType),
    );

    await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));

    await expect.element(passwordField()).toHaveFocus();
    await expect.element(page.getByText(waitingText)).toBeVisible();
    await userEvent.fill(passwordField(), password);
    await userEvent.click(page.getByRole("button", { name: "Continue" }));
    await expect
      .element(page.getByRole("heading", { level: 2, name: "Save your backup codes" }))
      .toHaveFocus();
    await expect
      .element(page.getByRole("list", { name: "Backup codes" }))
      .toHaveTextContent(codes.join(""));
  });

  it("shows no failure under codes shown again after a refused I've saved", async () => {
    // Given codes that another tab showed again, so saving them here was
    // refused and the password asked for.
    const server = off();
    await open(server);
    await toQr();
    await toCodes();
    server.server.once("POST", "/api/v0/totp/enrollment/finish", () =>
      problem(conflict, notWaitingType),
    );
    await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));
    await expect.element(passwordField()).toHaveFocus();

    // When the member has them shown again.
    await userEvent.fill(passwordField(), password);
    await userEvent.click(page.getByRole("button", { name: "Continue" }));
    await expect.element(page.getByRole("list", { name: "Backup codes" })).toBeVisible();

    // Then nothing says these failed: they were not saved yet.
    expect(page.getByRole("alert").query()).toBeNull();
  });

  it("shows no failure under a new setup's codes after the last setup's saving was lost", async () => {
    // Given a setup that expired just before its codes were saved, and that
    // answer lost.
    const server = off();
    server.server.once("POST", "/api/v0/totp/enrollment/finish", () => {
      server.totp = { ...offStatus, status: "expired" };
      return lose();
    });
    await open(server);
    await toQr();
    await toCodes();
    await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));
    await expect.element(page.getByText(/This setup expired\./)).toBeVisible();

    // When the member sets it up again, up to the codes.
    await toQr();
    await toCodes();

    // Then nothing says these failed: they were not saved yet.
    expect(page.getByRole("alert").query()).toBeNull();
  });

  it("says the setup ended when the code is refused after a start in another browser", async () => {
    const server = off();
    await open(server);
    await expect.element(passwordField()).toHaveFocus();
    expect(endedNotice().query()).toBeNull();
    await toQr();
    server.server.once("POST", "/api/v0/totp/enrollment/code", () => {
      server.totp = offStatus;
      return problem(conflict, notPendingType);
    });

    await userEvent.click(codeField());
    await userEvent.keyboard("123456");
    await userEvent.click(page.getByRole("button", { name: "Continue" }));

    await expect.element(endedNotice()).toBeVisible();
    await expect.element(passwordField()).toHaveFocus();
    // A screen reader reads it with the field, before what to do.
    await expect
      .element(passwordField())
      .toHaveAccessibleDescription(`${endedText} Enter your password to start again here.`);
  });

  it("drops the notice once a new setup starts here", async () => {
    const server = off();
    await open(server);
    await toQr();
    server.totp = offStatus;
    window.dispatchEvent(new Event("visibilitychange"));
    await expect.element(endedNotice()).toBeVisible();

    await toQr();

    await expect.element(endedNotice()).not.toBeInTheDocument();
  });

  it("keeps the notice with the password field when the password is refused", async () => {
    const server = off();
    await open(server);
    await toQr();
    server.totp = offStatus;
    window.dispatchEvent(new Event("visibilitychange"));
    await expect.element(endedNotice()).toBeVisible();

    await userEvent.fill(passwordField(), "wrong password");
    await userEvent.click(page.getByRole("button", { name: "Continue" }));

    await expect
      .element(passwordField())
      .toHaveAccessibleDescription(
        `${endedText} Enter your password to start again here. Enter your current password.`,
      );
  });

  it("says the setup ended when I've saved is refused after a start in another browser", async () => {
    const server = off();
    await open(server);
    await toQr();
    await toCodes();
    server.server.once("POST", "/api/v0/totp/enrollment/finish", () => {
      server.totp = offStatus;
      return problem(conflict, notWaitingType);
    });

    await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));

    await expect.element(endedNotice()).toBeVisible();
    await expect.element(passwordField()).toHaveFocus();
  });

  it("says the setup ended when the member comes back to it after canceling it in another tab", async () => {
    const server = off();
    await open(server);
    await toQr();
    server.totp = offStatus;

    window.dispatchEvent(new Event("visibilitychange"));

    await expect.element(endedNotice()).toBeVisible();
    await expect.element(passwordField()).toHaveFocus();
  });

  it("says a setup that ran out of time while open expired, not that it ended elsewhere", async () => {
    const server = off();
    await open(server);
    await toQr();
    server.server.once("POST", "/api/v0/totp/enrollment/code", () => {
      server.totp = { ...offStatus, status: "expired" };
      return problem(conflict, "/api/v0/problems/totp-enrollment-expired");
    });

    await userEvent.click(codeField());
    await userEvent.keyboard("123456");
    await userEvent.click(page.getByRole("button", { name: "Continue" }));

    await expect.element(page.getByText(/This setup expired\./)).toBeVisible();
    expect(endedNotice().query()).toBeNull();
  });

  it("does not say the setup ended elsewhere when the answer to Cancel setup is lost", async () => {
    const server = off();
    await open(server);
    await toQr();
    // The server cancels; its answer never arrives.
    server.server.once("DELETE", "/api/v0/totp/enrollment", async (_, earlier) => {
      await earlier();
      return lose();
    });

    await userEvent.click(page.getByRole("button", { name: "Cancel setup" }));
    await userEvent.click(
      page.getByRole("alertdialog").getByRole("button", { name: "Cancel setup" }),
    );

    await expect.element(passwordField()).toHaveFocus();
    expect(endedNotice().query()).toBeNull();
  });

  it("says the setup ended elsewhere after a Cancel that never reached the server", async () => {
    const server = off();
    const router = await open(server);
    await toQr();
    server.server.once("DELETE", "/api/v0/totp/enrollment", () => lose());
    const reads = statusReads(server);
    await userEvent.click(page.getByRole("button", { name: "Cancel setup" }));
    await userEvent.click(
      page.getByRole("alertdialog").getByRole("button", { name: "Cancel setup" }),
    );
    await statusRead(server, router, reads);

    await endElsewhere(server);

    await expect.element(endedNotice()).toBeVisible();
  });

  it("says the setup ended elsewhere after a Cancel that was refused", async () => {
    const server = off();
    await open(server);
    await toQr();
    server.server.once("DELETE", "/api/v0/totp/enrollment", () => problem(tooManyRequests));
    await userEvent.click(page.getByRole("button", { name: "Cancel setup" }));
    await userEvent.click(
      page.getByRole("alertdialog").getByRole("button", { name: "Cancel setup" }),
    );
    await expect.element(page.getByText("It failed. Try again later.")).toBeVisible();
    await expect.element(page.getByRole("alertdialog")).not.toBeInTheDocument();

    await endElsewhere(server);

    await expect.element(endedNotice()).toBeVisible();
  });

  it("says a setup started after a lost Cancel ended elsewhere", async () => {
    const server = off();
    await open(server);
    await toQr();
    server.server.once("DELETE", "/api/v0/totp/enrollment", async (_, earlier) => {
      await earlier();
      return lose();
    });
    await userEvent.click(page.getByRole("button", { name: "Cancel setup" }));
    await userEvent.click(
      page.getByRole("alertdialog").getByRole("button", { name: "Cancel setup" }),
    );
    await toQr();

    await endElsewhere(server);

    await expect.element(endedNotice()).toBeVisible();
  });

  it("shows no failure under a setup started after a lost Cancel", async () => {
    // Given a setup the server canceled, with its answer lost.
    const server = off();
    server.server.once("DELETE", "/api/v0/totp/enrollment", async (_, earlier) => {
      await earlier();
      return lose();
    });
    await open(server);
    await toQr();
    await cancelSetup();

    // When the member starts another.
    await toQr();

    // Then nothing says canceling this one failed.
    await expect.element(page.getByRole("button", { name: "Cancel setup" })).toBeVisible();
    expect(page.getByRole("alert").query()).toBeNull();
  });

  it("shows no failure under the codes of another tab's setup after a lost Cancel", async () => {
    // Given a setup the server canceled, with its answer lost, and then one
    // that another tab brought up to its codes.
    const server = off();
    server.server.once("DELETE", "/api/v0/totp/enrollment", async (_, earlier) => {
      await earlier();
      return lose();
    });
    const router = await open(server);
    await toQr();
    await cancelSetup();
    await expect.element(passwordField()).toBeVisible();
    server.totp = { status: "pending", backupCodesLeft: 0, backupCodesWaiting: true };
    await comeBack(server, router);

    // When the member has its codes shown here.
    await userEvent.fill(passwordField(), password);
    await userEvent.click(page.getByRole("button", { name: "Continue" }));
    await expect.element(page.getByRole("list", { name: "Backup codes" })).toBeVisible();

    // Then nothing says canceling this setup failed.
    expect(page.getByRole("alert").query()).toBeNull();
  });

  it("keeps a new setup's QR code when the last setup's Cancel answers late", async () => {
    // Given a setup the server canceled, whose answer is still on its way
    // when the member starts another.
    const server = off();
    const answer = held();
    release = answer.resolve;
    server.server.once("DELETE", "/api/v0/totp/enrollment", async (_, earlier) => {
      const canceled = await earlier();
      await answer.promise;
      return canceled;
    });
    const router = await open(server);
    await toQr();
    await cancelSetup();
    await expect.element(page.getByRole("button", { name: "Cancelling..." })).toBeVisible();
    await comeBack(server, router);
    await toQr();

    // When the answer comes.
    answer.resolve();
    await comeBack(server, router);

    // Then the new setup goes on.
    await expect.element(page.getByRole("heading", { name: /Scan this QR code/ })).toBeVisible();
    expect(router.state.location.pathname).toBe("/settings/security/two-factor");
  });

  it("says the setup ended elsewhere after a Cancel offline, once the page is back online", async () => {
    const server = off();
    const router = await open(server);
    await toQr();
    let online = false;
    server.server.once("DELETE", "/api/v0/totp/enrollment", () => lose());
    server.server.on("GET", "/api/v0/totp", (_, earlier) => (online ? earlier() : lose()));
    let reads = statusReads(server);
    await userEvent.click(page.getByRole("button", { name: "Cancel setup" }));
    await userEvent.click(
      page.getByRole("alertdialog").getByRole("button", { name: "Cancel setup" }),
    );
    await statusRead(server, router, reads);
    online = true;
    reads = statusReads(server);
    window.dispatchEvent(new Event("visibilitychange"));
    await statusRead(server, router, reads);

    await endElsewhere(server);

    await expect.element(endedNotice()).toBeVisible();
  });

  it("keeps the QR code when a status read sent before the start answers after it", async () => {
    const server = off();
    const router = await open(server);
    await expect.element(passwordField()).toHaveFocus();
    const late = await holdStatusRead(server, offStatus);
    await toQr();

    late();
    await comeBack(server, router);

    await expect.element(page.getByRole("heading", { name: /Scan this QR code/ })).toBeVisible();
    expect(endedNotice().query()).toBeNull();
  });

  it("keeps the backup codes when a status read sent before the code check answers after it", async () => {
    const server = off();
    const router = await open(server);
    await toQr();
    const late = await holdStatusRead(server, { ...offStatus, status: "pending" });
    await toCodes();

    late();
    await comeBack(server, router);

    await expect.element(page.getByRole("list", { name: "Backup codes" })).toBeVisible();
  });

  it("asks before canceling the setup, and Cancel setup returns to Security", async () => {
    const server = off();
    await open(server);
    await toQr();
    const dialog = page.getByRole("alertdialog", { name: "Cancel setup?" });

    await userEvent.click(page.getByRole("button", { name: "Cancel setup" }));
    await expect.element(dialog.getByRole("button", { name: "Keep setting up" })).toHaveFocus();
    await userEvent.click(dialog.getByRole("button", { name: "Keep setting up" }));
    await expect.element(dialog).not.toBeInTheDocument();
    await expect.element(page.getByRole("heading", { name: /Scan this QR code/ })).toBeVisible();
    expect(sent(server)).not.toContain("DELETE /api/v0/totp/enrollment");

    await userEvent.click(page.getByRole("button", { name: "Cancel setup" }));
    await userEvent.click(dialog.getByRole("button", { name: "Cancel setup" }));

    const notice = page.getByText(
      "Setup cancelled. Remove the amplop entry from your authenticator app if you added it.",
    );
    await expect.element(notice).toBeVisible();
    const title = page.getByRole("heading", { level: 1, name: "Security" });
    await expect.element(title).toBeVisible();
    // In the page's own text colour, not the green of a change in effect:
    // two-factor is off, as before.
    expect(getComputedStyle(notice.element()).color).toBe(getComputedStyle(title.element()).color);
  });

  it.each([
    {
      what: "Cancel setup",
      method: "DELETE",
      path: "/api/v0/totp/enrollment",
      before: toQr,
      press: cancelSetup,
    },
    {
      what: "I've saved these codes",
      method: "POST",
      path: "/api/v0/totp/enrollment/finish",
      before: () => toQr().then(toCodes),
      press: () => userEvent.click(page.getByRole("button", { name: "I've saved these codes" })),
    },
  ] as const)(
    "shows the code to report a failed $what with",
    async ({ method, path, before, press }) => {
      // Given
      const server = off();
      server.server.on(method, path, () => {
        const answer = problem(fault, "/api/v0/problems/internal-error");
        answer.headers.set("X-Request-ID", "req-7");
        return answer;
      });
      await open(server);
      await before();

      // When
      await press();

      // Then
      await expect.element(page.getByText("Code for reporting this problem: req-7")).toBeVisible();
    },
  );

  it("speaks of no old codes when saving a setup's codes got no answer", async () => {
    // Given a setup's codes, whose saving never reaches the server.
    const server = off();
    server.server.on("POST", "/api/v0/totp/enrollment/finish", () => lose());
    await open(server);
    await toQr();
    await toCodes();

    // When the member says they saved them.
    await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));

    // Then the page asks for another try, and no more.
    await expect
      .element(page.getByText("Can't reach amplop. This might not have worked. Try again."))
      .toBeVisible();
  });

  it("asks before leaving a setup that might be on already, when saving the codes got no answer and the status can't be read", async () => {
    // Given a setup the server turned on, with the answer and every status
    // read after it lost.
    const server = off();
    server.server.on("POST", "/api/v0/totp/enrollment/finish", async (_, earlier) => {
      await earlier();
      server.server.on("GET", "/api/v0/totp", () => lose());
      return lose();
    });
    await open(server);
    await toQr();
    await toCodes();
    await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));
    await expect.element(page.getByText(/This might not have worked\./)).toBeVisible();

    // When the member leaves the page.
    await userEvent.click(backLink());

    // Then the question does not say two-factor is still off.
    await expect
      .element(
        page.getByRole("alertdialog", {
          name: "Leave without knowing if two-factor authentication is on?",
        }),
      )
      .toBeVisible();
  });

  it("asks before leaving a setup that might be on already, also after a second try was refused", async () => {
    // Given a setup the server turned on, with the answer and every status
    // read after it lost, and a second try it refused.
    const server = off();
    const saved = page.getByRole("button", { name: "I've saved these codes" });
    server.server.once("POST", "/api/v0/totp/enrollment/finish", async (_, earlier) => {
      await earlier();
      server.server.on("GET", "/api/v0/totp", () => lose());
      return lose();
    });
    await open(server);
    await toQr();
    await toCodes();
    await userEvent.click(saved);
    await expect.element(page.getByText(/This might not have worked\./)).toBeVisible();
    server.server.once("POST", "/api/v0/totp/enrollment/finish", () =>
      problem(requestTimeout, "/api/v0/problems/request-timeout", { detail: "Too slow." }),
    );
    await userEvent.click(saved);
    await expect.element(page.getByText("Too slow.")).toBeVisible();

    // When the member leaves the page.
    await userEvent.click(backLink());

    // Then the question does not say two-factor is still off.
    await expect
      .element(
        page.getByRole("alertdialog", {
          name: "Leave without knowing if two-factor authentication is on?",
        }),
      )
      .toBeVisible();
  });

  it("asks before leaving a setup that is not on, once a status read since the lost saving says so", async () => {
    // Given codes whose saving never reached the server, and the status read
    // again since.
    const server = off();
    server.server.on("POST", "/api/v0/totp/enrollment/finish", () => lose());
    const router = await open(server);
    await toQr();
    await toCodes();
    const reads = statusReads(server);
    await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));
    await expect.element(page.getByText(/This might not have worked\./)).toBeVisible();
    await statusRead(server, router, reads);

    // When the member leaves the page.
    await userEvent.click(backLink());

    // Then the question says two-factor is not on yet.
    await expect
      .element(
        page.getByRole("alertdialog", { name: "Leave before two-factor authentication is on?" }),
      )
      .toBeVisible();
  });

  it("reports the change on Security once, not again after Back and Forward", async () => {
    const router = await open(off());
    await toQr();
    await toCodes();
    await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));
    await expect.element(page.getByText(onNotice)).toBeVisible();
    await waitFor(() => expect(router.state.location.state.twoFactorChange).toBeUndefined());

    router.history.back();
    await expect.element(page.getByRole("heading", { level: 2, name: "Turn off" })).toBeVisible();
    router.history.forward();

    await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();
    await expect.element(page.getByText(/Firefox on Linux/)).toBeVisible();
    expect(page.getByText(onNotice).query()).toBeNull();
  });

  it("rereads the status when the start finds the codes already checked elsewhere", async () => {
    const server = off();
    server.server.once("POST", "/api/v0/totp", () => {
      server.totp = { status: "pending", backupCodesLeft: 0, backupCodesWaiting: true };
      return problem(conflict, "/api/v0/problems/totp-code-checked");
    });
    await open(server);

    await userEvent.fill(passwordField(), password);
    await userEvent.click(page.getByRole("button", { name: "Continue" }));

    await expect.element(page.getByText(waitingText)).toBeVisible();
  });

  it("rereads the status after a lost code check and shows the codes after the password", async () => {
    const server = off();
    // The server checks the code; its answer never arrives.
    server.server.once("POST", "/api/v0/totp/enrollment/code", async (_, earlier) => {
      await earlier();
      return lose();
    });
    await open(server);
    await toQr();

    await userEvent.click(codeField());
    await userEvent.keyboard("123456");
    await userEvent.click(page.getByRole("button", { name: "Continue" }));

    await expect.element(passwordField()).toHaveFocus();
    await expect.element(page.getByText(waitingText)).toBeVisible();
    await userEvent.fill(passwordField(), password);
    await userEvent.click(page.getByRole("button", { name: "Continue" }));
    await expect
      .element(page.getByRole("heading", { level: 2, name: "Save your backup codes" }))
      .toHaveFocus();
  });

  it("drops what the old session read once I've saved, so Security reads afresh", async () => {
    const server = off();
    await open(server, "/settings/security");
    const signOut = page
      .getByRole("listitem")
      .filter({ hasText: "Safari on iOS" })
      .getByRole("button", { name: "Sign out", exact: true });
    await expect.element(signOut).toBeVisible();
    await userEvent.click(page.getByRole("link", { name: "Set up two-factor authentication" }));
    await toQr();
    await toCodes();
    // Security's read after the finish stays unanswered, so what shows is
    // the cache, not a fresh read.
    const sessions = held();
    release = sessions.resolve;
    server.server.on("GET", "/api/v0/sessions", async (_, earlier) => {
      await sessions.promise;
      return earlier();
    });

    await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));

    await expect.element(page.getByText(onNotice)).toBeVisible();
    await expect.element(page.getByText("Loading signed-in browsers...")).toBeVisible();
    expect(signOut.query()).toBeNull();
  });

  it("keeps the member's other reads once I've saved, e.g. mail's", async () => {
    const server = off();
    const { queryClient } = (await open(server)).options.context;
    // A read outside the session that something watches, as mail's
    // collections watch theirs.
    let reads = 0;
    const mail = new QueryObserver(queryClient, {
      queryKey: ["/api/v0/conversations"],
      queryFn: () => {
        reads += 1;
        return reads;
      },
      staleTime: Infinity,
    });
    const stop = mail.subscribe(() => undefined);
    try {
      await expect.poll(() => reads).toBe(1);
      await toQr();
      await toCodes();

      await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));

      await expect.element(page.getByText(onNotice)).toBeVisible();
      await expect
        .poll(() => sent(server).filter((s) => s === "GET /api/v0/sessions").length)
        .toBeGreaterThan(0);
      expect(reads).toBe(1);
      // The account data's rule, which this page does not show: the
      // answer is still held.
      expect(queryClient.getQueryData(["/api/v0/conversations"])).toBe(1);
    } finally {
      stop();
    }
  });

  it("sends no other request while I've saved replaces the cookie, even after leaving", async () => {
    const server = off();
    const finish = held();
    release = finish.resolve;
    server.server.on("POST", "/api/v0/totp/enrollment/finish", async (_, earlier) => {
      await finish.promise;
      return earlier();
    });
    const router = await open(server);
    await toQr();
    await toCodes();

    await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));
    await expect.element(page.getByRole("button", { name: /Turning on/ })).toBeVisible();
    // The finish still runs, so leaving asks, without saying two-factor is
    // still off; the member leaves anyway.
    await userEvent.click(backLink());
    const dialog = page.getByRole("alertdialog", {
      name: "Leave without knowing if two-factor authentication is on?",
    });
    await expect.element(dialog).toBeVisible();
    await userEvent.click(dialog.getByRole("button", { name: "Leave anyway" }));
    await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();
    const finishAt = sent(server).indexOf("POST /api/v0/totp/enrollment/finish");
    expect(sent(server).slice(finishAt)).toEqual(["POST /api/v0/totp/enrollment/finish"]);

    release?.();

    await expect.element(page.getByText(/Firefox on Linux/)).toBeVisible();
    expect(sent(server).slice(finishAt + 1)).toContain("GET /api/v0/sessions/current");
    await expect
      .element(page.getByRole("heading", { name: "Two-factor authentication" }))
      .toBeVisible();
    // Still in the app, not at sign-in.
    expect(router.state.location.pathname).toBe("/settings/security");
    expect(page.getByRole("heading", { name: "Sign in to amplop" }).query()).toBeNull();
  });
});
