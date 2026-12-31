import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { getGetCurrentSessionQueryKey } from "@/api/generated/amplop";
import type { SignInResult } from "@/api/generated/model";
import { appRouter } from "@/test/app-router";
import { data, held, holdReads, lose, memberSession, problem } from "@/test/server";
import { boxOfWords, stripOf } from "@/test/layout";
import { ownSignOut } from "@/test/own-sign-out";
import { doubleTextSize } from "@/test/text-size";
import { themeColor } from "@/test/theme-color";
import { narrowestWidth, phoneSize, railSize } from "@/test/viewport";
import { twoFrames } from "@/test/wait";
import {
  codeField,
  expectNoSidewaysScroll,
  expectWholeCodes,
  drawnUntilSecurity,
  offStatus,
  on,
  sent,
  statusRead,
  statusReads,
  totpApi,
  type TotpApi,
} from "./test/helpers";

// The tests of the two-factor page under Security while two-factor
// authentication is on: replacing the backup codes and turning it off,
// through the app's own routes.

const forbidden = 403;
const requestTimeout = 408;
const conflict = 409;
const created = 201;
const notWaitingType = "/api/v0/problems/backup-codes-not-waiting";

const backLink = () => page.getByRole("link", { name: "Back to Security" });

/**
 * open renders the app at the two-factor page for api's member, and
 * returns the router.
 */
async function open(api: TotpApi) {
  const router = await appRouter("/settings/security/two-factor", api.server);
  await render(<RouterProvider router={router} />);
  return router;
}

/**
 * replaceCodes enters a fresh code under Replace backup codes, until the
 * new codes show.
 */
async function replaceCodes(): Promise<void> {
  await userEvent.click(page.getByRole("button", { name: "Replace backup codes" }));
  await expect.element(codeField()).toHaveFocus();
  await userEvent.keyboard("123456");
  await userEvent.click(page.getByRole("button", { name: "Continue" }));
  await expect.element(page.getByRole("list", { name: "Backup codes" })).toBeVisible();
}

/**
 * codesReplaced is what the backup codes' section says once new ones are saved.
 */
const codesReplaced = () =>
  page
    .getByRole("region", { name: "Backup codes" })
    .getByRole("status")
    .filter({ hasText: "New backup codes are active." });

/**
 * leaveWhileSaving presses "I've saved these codes" and leaves for Security
 * before the answer, which the test's server must still hold.
 */
async function leaveWhileSaving(): Promise<void> {
  await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));
  await expect.element(page.getByRole("button", { name: "Replacing..." })).toBeVisible();
  await userEvent.click(backLink());
  await userEvent.click(
    page.getByRole("alertdialog").getByRole("button", { name: "Leave anyway" }),
  );
  await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();
}

/**
 * answerSavingLate has api's server save new codes at once, and hold its
 * answer until the returned function is called.
 */
function answerSavingLate(api: TotpApi): () => void {
  const answer = held();
  api.server.once("POST", "/api/v0/totp/backup-codes/finish", async (_, earlier) => {
    const saved = await earlier();
    await answer.promise;
    return saved;
  });
  return answer.resolve;
}

/**
 * holdOldStatus has the page send a status read, as a return to the tab does,
 * whose answer, the status api has now, stays on its way until the returned
 * function is called.
 */
async function holdOldStatus(api: TotpApi): Promise<() => void> {
  const answer = held();
  const old = api.totp;
  api.server.once("GET", "/api/v0/totp", async () => {
    await answer.promise;
    return data(old);
  });
  const before = statusReads(api);
  window.dispatchEvent(new Event("visibilitychange"));
  await expect.poll(() => statusReads(api)).toBeGreaterThan(before);
  return answer.resolve;
}

/**
 * isOff returns what Security says while two-factor authentication is off.
 */
const isOff = () => page.getByText("Anyone who knows your password can sign in.");

describe("two-factor management", () => {
  // Halves on two lines could be paired wrong by someone who writes them down.
  it.each([
    { size: "in the narrowest window", width: narrowestWidth, large: false, columns: 2 },
    { size: "on a phone with large text", width: phoneSize.width, large: true, columns: 1 },
  ])(
    "shows new backup codes whole, columns: $columns, $size",
    async ({ width, large, columns }) => {
      // Given
      await page.viewport(width, phoneSize.height);
      if (large) doubleTextSize();
      await open(on());

      // When
      await replaceCodes();

      // Then
      expectWholeCodes(columns);
      expectNoSidewaysScroll();
    },
  );

  // WCAG 2.2, 1.4.4: text at 200% loses nothing.
  it("keeps its buttons' words inside the page in the narrowest window with large text", async () => {
    // Given
    await page.viewport(narrowestWidth, railSize.height);
    doubleTextSize();

    // When
    await open(on());

    // Then
    for (const name of ["Replace backup codes", "Turn off two-factor authentication"]) {
      const button = page.getByRole("button", { name });
      // oxlint-disable-next-line no-await-in-loop -- one button at a time.
      await expect.element(button).toBeVisible();
      expect(button).toBeInside(page.getByRole("main"));
      expect(boxOfWords(name)).toBeInside(button);
    }
  });

  it("turns off with a code on the page, after the red button opens the field", async () => {
    await open(on());
    const turnOff = page.getByRole("button", { name: "Turn off two-factor authentication" });

    await userEvent.click(turnOff);
    await expect.element(codeField()).toHaveFocus();
    await userEvent.click(page.getByRole("button", { name: "Keep two-factor authentication" }));
    await expect.element(codeField()).not.toBeInTheDocument();
    await expect.element(turnOff).toHaveFocus();

    await userEvent.click(turnOff);
    await userEvent.keyboard("123456");
    await userEvent.click(page.getByRole("button", { name: "Turn off two-factor authentication" }));

    const notice = page.getByText(
      "Two-factor authentication is off. Remove the amplop entry from your authenticator app.",
    );
    await expect.element(notice).toBeVisible();
    expect(getComputedStyle(notice.element()).color).toBe(themeColor("success"));
    await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toHaveFocus();
  });

  it("turns off with a backup code in place of the app's", async () => {
    // Given
    const api = on();
    await open(api);
    await userEvent.click(page.getByRole("button", { name: "Turn off two-factor authentication" }));
    await expect.element(codeField()).toHaveFocus();
    await userEvent.keyboard("123");
    await userEvent.click(page.getByRole("button", { name: "Use a backup code" }));
    await expect.element(page.getByRole("textbox", { name: "Backup code" })).toHaveFocus();
    await userEvent.keyboard("abcdefghjk");

    // When
    await userEvent.click(page.getByRole("button", { name: "Turn off two-factor authentication" }));

    // Then
    await expect.element(isOff()).toBeVisible();
    const turnedOff = api.server.requests.filter(({ path }) => path === "/api/v0/totp/disable");
    expect(turnedOff.map(({ body }) => body)).toEqual([{ code: "abcdefghjk" }]);
  });

  it("goes back to Security as it is turned off, before the status is read again", async () => {
    // Given a server that no longer answers a status read.
    const api = on();
    await open(api);
    api.server.on("GET", "/api/v0/totp", () => new Promise<Response>(() => {}));
    const turnOff = page.getByRole("button", { name: "Turn off two-factor authentication" });
    await userEvent.click(turnOff);
    await userEvent.keyboard("123456");

    // When
    await userEvent.click(turnOff);

    // Then
    await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();
    await expect.element(isOff()).toBeVisible();
  });

  it("says that it is still on when the answer to a turn-off that did nothing is lost", async () => {
    // Given
    const api = on();
    api.server.once("POST", "/api/v0/totp/disable", () => lose());
    await open(api);
    const turnOff = page.getByRole("button", { name: "Turn off two-factor authentication" });
    await userEvent.click(turnOff);
    await userEvent.keyboard("123456");

    // When
    await userEvent.click(turnOff);

    // Then
    await expect
      .element(page.getByRole("alert"))
      .toHaveTextContent("Two-factor authentication is still on. Try again with a new code.");
  });

  it("draws no step of the setup on the way to Security once it is turned off", async () => {
    // Given
    await open(on());
    const turnOff = page.getByRole("button", { name: "Turn off two-factor authentication" });
    await userEvent.click(turnOff);
    await userEvent.keyboard("123456");

    // When
    const drawn = await drawnUntilSecurity(() => userEvent.click(turnOff));

    // Then
    expect(drawn).toEqual(["Two-factor authentication", "Security"]);
  });

  it("offers the setup after a turn-off and Back while Security is still on its way", async () => {
    // Given a session to be read again, which Security then waits for.
    const api = on();
    const router = await open(api);
    const turnOff = page.getByRole("button", { name: "Turn off two-factor authentication" });
    await userEvent.click(turnOff);
    await userEvent.keyboard("123456");
    const read = holdReads(api.server, "/api/v0/sessions/current");
    void router.options.context.queryClient.invalidateQueries({
      queryKey: getGetCurrentSessionQueryKey(),
    });
    await userEvent.click(turnOff);
    await expect.poll(() => router.latestLocation.pathname).toBe("/settings/security");

    // When
    router.history.back();
    read.resolve();

    // Then
    await expect
      .element(page.getByRole("heading", { level: 1, name: "Set up two-factor authentication" }))
      .toBeVisible();
  });

  it("goes back to Security when a turn-off is refused since another tab turned it off", async () => {
    // Given
    const api = on();
    await open(api);
    api.server.once("POST", "/api/v0/totp/disable", () => {
      api.totp = offStatus;
      return problem(conflict, "/api/v0/problems/totp-not-on");
    });
    const turnOff = page.getByRole("button", { name: "Turn off two-factor authentication" });
    await userEvent.click(turnOff);
    await userEvent.keyboard("123456");

    // When
    await userEvent.click(turnOff);

    // Then
    await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();
    await expect.element(isOff()).toBeVisible();
  });

  it("reports a turn-off whose answer was lost once a status read finds it off", async () => {
    const server = on();
    // The server turns it off; its answer never arrives.
    server.server.on("POST", "/api/v0/totp/disable", async (_, earlier) => {
      await earlier();
      return lose();
    });
    await open(server);

    await userEvent.click(page.getByRole("button", { name: "Turn off two-factor authentication" }));
    await userEvent.keyboard("123456");
    await userEvent.click(page.getByRole("button", { name: "Turn off two-factor authentication" }));

    await expect
      .element(
        page.getByText(
          "Two-factor authentication is off. Remove the amplop entry from your authenticator app.",
        ),
      )
      .toBeVisible();
    await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();
  });

  it("says on Security that it is off, when its turning off lands after leaving", async () => {
    // Given a turn-off the member left while it ran, and Security, which read
    // that it is still on.
    const api = on();
    const router = await open(api);
    const client = router.options.context.queryClient;
    const answer = held();
    api.server.once("POST", "/api/v0/totp/disable", async (_, earlier) => {
      await answer.promise;
      return earlier();
    });
    const turnOff = page.getByRole("button", { name: "Turn off two-factor authentication" });
    await userEvent.click(turnOff);
    await userEvent.keyboard("123456");
    await userEvent.click(turnOff);
    await expect.element(page.getByRole("button", { name: "Turning off..." })).toBeVisible();
    await userEvent.click(backLink());
    await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();
    await expect.element(page.getByText("On", { exact: true })).toBeVisible();
    await expect.poll(() => client.isFetching()).toBe(0);

    // When
    answer.resolve();

    // Then
    await expect.element(isOff()).toBeVisible();
  });

  it("says what turning it off removes and leaves", async () => {
    // When
    await open(on());

    // Then
    await expect
      .element(
        page.getByText(
          "Removes your authenticator and every backup code; your browsers stay signed in.",
          { exact: true },
        ),
      )
      .toBeVisible();
  });

  it("tells an administrator they must keep it on, with no way to turn it off", async () => {
    await open(on("admin"));

    await expect
      .element(page.getByText("Administrators must keep two-factor authentication on."))
      .toBeVisible();
    expect(
      page.getByRole("button", { name: "Turn off two-factor authentication" }).query(),
    ).toBeNull();
  });

  it("replaces the backup codes with a fresh code, asking before leaving the new ones", async () => {
    await open(on());

    await userEvent.click(page.getByRole("button", { name: "Replace backup codes" }));
    await expect.element(codeField()).toHaveFocus();
    await userEvent.keyboard("123456");
    await userEvent.click(page.getByRole("button", { name: "Continue" }));
    await expect
      .element(page.getByRole("heading", { level: 3, name: "Save your new backup codes" }))
      .toHaveFocus();
    await expect
      .element(
        page.getByText(
          "Any old codes you have left keep working until you confirm you've saved these.",
          { exact: true },
        ),
      )
      .toBeVisible();

    await userEvent.click(backLink());
    const dialog = page.getByRole("alertdialog", {
      name: "Leave without activating the new codes?",
    });
    await expect.element(dialog).toBeVisible();
    await userEvent.click(dialog.getByRole("button", { name: "Stay" }));

    await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));
    await expect
      .element(page.getByText("New backup codes are active. The old ones no longer work."))
      .toBeVisible();
    await expect.element(page.getByText(/10 of 10 backup codes left\./)).toBeVisible();
  });

  it("says On beside the page's title", async () => {
    // When
    await open(on());

    // Then
    const title = page.getByRole("heading", { level: 1, name: "Two-factor authentication" });
    await expect.element(page.getByText("On", { exact: true })).toBeInside(() => stripOf(title));
  });

  // DESIGN.md "Feedback": under what was pressed, as a line with an icon.
  it("says in the backup codes' section that the new ones are active", async () => {
    // Given
    await open(on());
    await replaceCodes();

    // When
    await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));

    // Then
    await expect
      .element(codesReplaced())
      .toBeBelow(page.getByRole("button", { name: "Replace backup codes" }));
    expect(codesReplaced().element().querySelector("svg")).not.toBeNull();
    const words = codesReplaced().getByText(/^New backup codes are active\./);
    expect(getComputedStyle(words.element()).color).toBe(themeColor("success"));
  });

  it("says no more that the new codes are active once a section opens", async () => {
    // Given
    await open(on());
    await replaceCodes();
    await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));
    await expect.element(codesReplaced()).toBeVisible();

    // When
    await userEvent.click(page.getByRole("button", { name: "Turn off two-factor authentication" }));

    // Then
    await expect.element(codesReplaced()).not.toBeInTheDocument();
  });

  it("gives focus back to the button that replaces the codes once the new ones are saved", async () => {
    // Given
    await open(on());
    const replace = page.getByRole("button", { name: "Replace backup codes" });
    await userEvent.click(replace);
    await expect.element(codeField()).toHaveFocus();
    await userEvent.keyboard("123456");
    await userEvent.click(page.getByRole("button", { name: "Continue" }));
    const saved = page.getByRole("button", { name: "I've saved these codes" });
    await expect.element(saved).toBeVisible();

    // When
    saved.element().focus();
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(replace).toHaveFocus();
  });

  it("says codes left unsaved earlier were not saved, with no way to show them again", async () => {
    await open(
      totpApi({ status: "on", backupCodesLeft: 10, backupCodesWaiting: true, offered: false }),
    );

    await expect
      .element(
        page.getByText(
          "10 of 10 backup codes left. New codes were made but not saved yet; your old codes still work.",
        ),
      )
      .toBeVisible();
    await expect.element(page.getByRole("button", { name: "Replace backup codes" })).toBeVisible();
    expect(page.getByRole("button", { name: "Show the new codes" }).query()).toBeNull();
  });

  it("drops the new codes when another tab made newer ones, and says codes wait unsaved", async () => {
    const server = on();
    await open(server);
    await userEvent.click(page.getByRole("button", { name: "Replace backup codes" }));
    await userEvent.keyboard("123456");
    await userEvent.click(page.getByRole("button", { name: "Continue" }));
    await expect.element(page.getByRole("list", { name: "Backup codes" })).toBeVisible();
    server.server.once("POST", "/api/v0/totp/backup-codes/finish", () =>
      problem(conflict, notWaitingType),
    );

    await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));

    await expect.element(page.getByRole("list", { name: "Backup codes" })).not.toBeInTheDocument();
    await expect
      .element(page.getByText(/New codes were made but not saved yet; your old codes still work\./))
      .toBeVisible();
  });

  it.each([
    {
      name: "their saving is still under way",
      answer: () => held().promise.then(lose),
      shows: () => page.getByRole("button", { name: "Replacing..." }),
    },
    {
      name: "the answer to saving them was lost",
      answer: lose,
      shows: () => page.getByText(/Try again, and keep your old codes too\./),
    },
  ])("asks before leaving new codes that might work already: $name", async ({ answer, shows }) => {
    // Given new codes the member said they saved, with no answer so far.
    const server = on();
    server.server.on("POST", "/api/v0/totp/backup-codes/finish", answer);
    await open(server);
    await replaceCodes();
    await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));
    await expect.element(shows()).toBeVisible();
    await expect.element(page.getByRole("list", { name: "Backup codes" })).toBeVisible();

    // When they leave the page.
    await userEvent.click(backLink());

    // Then the question does not say the new codes are inactive.
    await expect
      .element(
        page.getByRole("alertdialog", { name: "Leave without knowing if your new codes work?" }),
      )
      .toBeVisible();
  });

  it("asks before leaving new codes that might work already, also after a second try was refused", async () => {
    // Given new codes the server saved, whose answer was lost, and a second
    // try it refused, which leaves them on the page.
    const server = on();
    const saved = page.getByRole("button", { name: "I've saved these codes" });
    server.server.once("POST", "/api/v0/totp/backup-codes/finish", async (_, earlier) => {
      await earlier();
      return lose();
    });
    await open(server);
    await replaceCodes();
    await userEvent.click(saved);
    await expect.element(page.getByText(/Try again, and keep your old codes too\./)).toBeVisible();
    server.server.once("POST", "/api/v0/totp/backup-codes/finish", () =>
      problem(requestTimeout, "/api/v0/problems/request-timeout", { detail: "Too slow." }),
    );
    await userEvent.click(saved);
    await expect.element(page.getByText("Too slow.")).toBeVisible();

    // When the member leaves the page.
    await userEvent.click(backLink());

    // Then the question does not say the new codes are inactive.
    await expect
      .element(
        page.getByRole("alertdialog", { name: "Leave without knowing if your new codes work?" }),
      )
      .toBeVisible();
  });

  it("shows no failure under new codes made after the last ones were refused", async () => {
    // Given codes whose saving was refused, since another tab made newer ones.
    const server = on();
    server.server.once("POST", "/api/v0/totp/backup-codes/finish", () =>
      problem(conflict, notWaitingType),
    );
    await open(server);
    await replaceCodes();
    await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));
    await expect.element(page.getByRole("list", { name: "Backup codes" })).not.toBeInTheDocument();

    // When the member makes new codes again.
    await replaceCodes();

    // Then nothing says these failed: they were not saved yet.
    expect(page.getByRole("alert").query()).toBeNull();
  });

  it("says on Security that the new codes count, when their saving lands after leaving and its answer is lost", async () => {
    // Given new codes, whose saving is still under way as the member leaves.
    const server = totpApi({
      status: "on",
      backupCodesLeft: 3,
      backupCodesWaiting: false,
      offered: false,
    });
    const saving = held();
    server.server.on("POST", "/api/v0/totp/backup-codes/finish", async (_, earlier) => {
      await saving.promise;
      await earlier();
      return lose();
    });
    await open(server);
    await replaceCodes();
    await leaveWhileSaving();
    await expect.element(page.getByText(/New codes were made but not saved yet/)).toBeVisible();

    // When the server saves them, and its answer never arrives.
    saving.resolve();

    // Then Security counts the new codes, with none waiting.
    await expect.element(page.getByText("10 of 10 backup codes left.")).toBeVisible();
  });

  it("says on Security that the new codes count, though a status read from before their saving answers after it", async () => {
    // Given new codes, whose saving is still under way as the member leaves,
    // and Security's status read, answered from before it but still on its way.
    const server = totpApi({
      status: "on",
      backupCodesLeft: 3,
      backupCodesWaiting: false,
      offered: false,
    });
    const saving = held();
    server.server.on("POST", "/api/v0/totp/backup-codes/finish", async (_, earlier) => {
      await saving.promise;
      return earlier();
    });
    const router = await open(server);
    await replaceCodes();
    const before = server.totp;
    const late = held();
    server.server.once("GET", "/api/v0/totp", async () => {
      await late.promise;
      return data(before);
    });
    const opened = sent(server).length;
    await leaveWhileSaving();
    await expect.poll(() => sent(server).slice(opened)).toContain("GET /api/v0/totp");

    // When the server saves them, and that read's answer comes only then.
    saving.resolve();
    await expect.element(page.getByText("10 of 10 backup codes left.")).toBeVisible();
    late.resolve();
    await expect.poll(() => router.options.context.queryClient.isFetching()).toBe(0);

    // Then Security still counts the new codes, with none waiting.
    await expect.element(page.getByText("10 of 10 backup codes left.")).toBeVisible();
  });

  it("still says that new codes wait when a status read from before them answers after them", async () => {
    // Given a status read under way as the new codes are made.
    const api = on();
    const router = await open(api);
    await userEvent.click(page.getByRole("button", { name: "Replace backup codes" }));
    await expect.element(codeField()).toHaveFocus();
    await userEvent.keyboard("123456");
    const late = await holdOldStatus(api);
    await userEvent.click(page.getByRole("button", { name: "Continue" }));
    await expect.element(page.getByRole("list", { name: "Backup codes" })).toBeVisible();

    // When its answer comes, and the member leaves for Security, whose own
    // read has no answer yet.
    late();
    await expect.poll(() => router.options.context.queryClient.isFetching()).toBe(0);
    api.server.on("GET", "/api/v0/totp", async (_, earlier) => {
      await held().promise;
      return earlier();
    });
    await userEvent.click(backLink());
    await userEvent.click(
      page.getByRole("alertdialog").getByRole("button", { name: "Leave anyway" }),
    );

    // Then
    await expect.element(page.getByText(/New codes were made but not saved yet/)).toBeVisible();
  });

  it("stays off when a status read from before the turn-off answers while Security still opens", async () => {
    // Given a status read under way as two-factor is turned off, and
    // Security's guard, which must read the session again, waiting for it.
    const api = on();
    const router = await open(api);
    const client = router.options.context.queryClient;
    await userEvent.click(page.getByRole("button", { name: "Turn off two-factor authentication" }));
    await userEvent.keyboard("123456");
    const late = await holdOldStatus(api);
    const guard = held();
    api.server.on("GET", "/api/v0/sessions/current", async (_, earlier) => {
      await guard.promise;
      return earlier();
    });
    await client.invalidateQueries({
      queryKey: getGetCurrentSessionQueryKey(),
      refetchType: "none",
    });
    await userEvent.click(page.getByRole("button", { name: "Turn off two-factor authentication" }));
    const codesLeft = page.getByText(/backup codes left/);
    await expect.element(codesLeft).not.toBeInTheDocument();

    // When
    late();

    // Then the page does not say again that it is on.
    await twoFrames();
    expect(codesLeft.query()).toBeNull();
    guard.resolve();
    await expect.element(isOff()).toBeVisible();
  });

  it("shows the status read after the new codes were saved, not the answer to saving them", async () => {
    // Given new codes, and a server that has used one of them by the next read.
    const api = totpApi({
      status: "on",
      backupCodesLeft: 3,
      backupCodesWaiting: false,
      offered: false,
    });
    await open(api);
    await replaceCodes();
    api.server.on("GET", "/api/v0/totp", () =>
      data({ status: "on", backupCodesLeft: 9, backupCodesWaiting: false, offered: false }),
    );

    // When
    await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));

    // Then
    await expect.element(page.getByText("9 of 10 backup codes left.")).toBeVisible();
  });

  it("counts the new codes at once, before the status is read again", async () => {
    // Given new codes, and a server that no longer answers a status read.
    const server = totpApi({
      status: "on",
      backupCodesLeft: 3,
      backupCodesWaiting: false,
      offered: false,
    });
    await open(server);
    await replaceCodes();
    server.server.on("GET", "/api/v0/totp", async (_, earlier) => {
      await held().promise;
      return earlier();
    });

    // When the member says they saved them.
    await userEvent.click(page.getByRole("button", { name: "I've saved these codes" }));

    // Then the page counts them, with none waiting.
    await expect.element(page.getByText("10 of 10 backup codes left.")).toBeVisible();
  });

  it("keeps two-factor off on Security when the answer to saving new codes comes after it was turned off", async () => {
    // Given new codes the server saved, whose answer is still on its way as
    // the member leaves, then turns two-factor off.
    const server = on();
    const answer = answerSavingLate(server);
    const router = await open(server);
    await replaceCodes();
    await leaveWhileSaving();
    await userEvent.click(page.getByRole("link", { name: "Manage two-factor authentication" }));
    await userEvent.click(page.getByRole("button", { name: "Turn off two-factor authentication" }));
    await expect.element(codeField()).toHaveFocus();
    await userEvent.keyboard("123456");
    await userEvent.click(page.getByRole("button", { name: "Turn off two-factor authentication" }));
    await expect.element(isOff()).toBeVisible();
    const reads = statusReads(server);

    // When the answer comes: Security reads the status again.
    answer();
    await statusRead(server, router, reads);

    // Then it still says what the server has.
    await expect.element(isOff()).toBeVisible();
    expect(page.getByText("On", { exact: true }).query()).toBeNull();
  });

  it("shows another member their own status when the answer to saving the last member's codes comes late", async () => {
    // Given new codes the server saved, whose answer is still on its way as
    // the member leaves and signs out, and another one, without two-factor,
    // signs in to Security.
    const server = on();
    const answer = answerSavingLate(server);
    const router = await open(server);
    await replaceCodes();
    await leaveWhileSaving();
    const ben = { ...memberSession, email: "ben@example.com" };
    server.server.on("POST", "/api/v0/sessions", () => {
      server.server.session = ben;
      server.server.on("GET", "/api/v0/sessions/current", () => data(ben));
      server.totp = offStatus;
      const result: SignInResult = { step: "complete" };
      return data(result, created);
    });
    await userEvent.click(ownSignOut());
    await expect.element(page.getByRole("heading", { name: "Sign in to amplop" })).toBeVisible();
    await router.navigate({ to: "/sign-in", search: { redirect: "/settings/security" } });
    await userEvent.type(page.getByRole("textbox", { name: "Email address" }), ben.email);
    await userEvent.type(page.getByLabelText("Password", { exact: true }), "a long password");
    await userEvent.click(page.getByRole("button", { name: "Sign in" }));
    await expect.element(isOff()).toBeVisible();
    const reads = statusReads(server);

    // When the answer comes: Security reads the status again.
    answer();
    await statusRead(server, router, reads);

    // Then it still speaks of the member who signed in.
    await expect.element(isOff()).toBeVisible();
    expect(page.getByText("On", { exact: true }).query()).toBeNull();
  });

  it("opens sign-in when a write finds the session ended", async () => {
    const server = on();
    const router = await open(server);

    await userEvent.click(page.getByRole("button", { name: "Replace backup codes" }));
    await userEvent.keyboard("123456");
    // The session ends, e.g. signed out from another browser: the server
    // answers the write a 401.
    server.server.session = undefined;
    await userEvent.click(page.getByRole("button", { name: "Continue" }));

    await expect
      .element(page.getByText("You've been signed out. Sign in to continue."))
      .toBeVisible();
    expect(router.state.location.pathname).toBe("/sign-in");
    expect(router.state.location.search).toEqual({ redirect: "/settings/security/two-factor" });
  });

  it("shows the administrator line after a refused turn-off rereads the role", async () => {
    const server = on();
    // The member was made an administrator since the page opened. The server
    // refuses no turn-off by role any more: the page's branch for it, and this
    // test, go with #293's second part.
    server.server.once("POST", "/api/v0/totp/disable", () => {
      server.role = "admin";
      return problem(forbidden, "/api/v0/problems/forbidden");
    });
    await open(server);

    await userEvent.click(page.getByRole("button", { name: "Turn off two-factor authentication" }));
    await userEvent.keyboard("123456");
    await userEvent.click(page.getByRole("button", { name: "Turn off two-factor authentication" }));

    await expect
      .element(page.getByText("Administrators must keep two-factor authentication on."))
      .toBeVisible();
    expect(
      page.getByRole("button", { name: "Turn off two-factor authentication" }).query(),
    ).toBeNull();
    // The form is gone with its way back: focus and the other section move on.
    await expect.element(page.getByRole("heading", { name: "Turn off" })).toHaveFocus();
    const replace = page.getByRole("button", { name: "Replace backup codes" });
    await expect.element(replace).toBeEnabled();
    await userEvent.click(replace);
    await expect.element(codeField()).toHaveFocus();
  });
});
