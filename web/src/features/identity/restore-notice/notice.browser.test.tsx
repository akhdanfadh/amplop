import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { getGetCurrentSessionQueryKey } from "@/api/generated/amplop";
import type { CurrentSession } from "@/api/generated/model";
import { dayAndTime, dayDate } from "@/lib/datetime";
import { appRouter } from "@/test/app-router";
import {
  adminSession,
  data,
  fakeServer,
  held,
  holdReads,
  keptOutSession,
  memberSession,
  problem,
  restoredMaintenance,
  restoreNotice,
  testedSystemEmail,
  type Server,
} from "@/test/server";
import { twoFrames } from "@/test/wait";

// The notice of a restore through the app's own routes: the banner on every
// page, its page for whoever has one, the dismissal, and Security's way back.
// page.browser.test.tsx has the end of the maintenance a restore starts.

const noContent = 204;
const fault = 500;

const address = "/settings/restore-notice";
const dismissPath = "/api/v0/restore-notice/dismiss";
const password = "a long password";

const member: CurrentSession = { ...memberSession, restoreNotice };
const admin: CurrentSession = { ...adminSession, restoreNotice };
const dismissed = { ...restoreNotice, dismissedAt: "2026-11-02T09:00:00Z" };
/**
 * During the maintenance a restore starts.
 */
const restored = { underMaintenance: true, maintenanceReason: "restore" } as const;
/**
 * During one an administrator started by hand.
 */
const byHand = { underMaintenance: true, maintenanceReason: "by-hand" } as const;

/**
 * No maintenance.
 */
const none = {
  underMaintenance: false,
  maintenanceReason: null,
  keptOut: false,
} as const;

const dataFrom = `around ${dayAndTime.format(new Date(restoreNotice.dataAsOf ?? ""))}`;
const restoredOn = dayDate.format(new Date(restoreNotice.restoredAt));

/**
 * open renders the app at at for session, whose server saves a dismissal and
 * the end of maintenance. It returns the server and reread, which marks every
 * read out of date, so the page reads its own again, as on returning to the
 * window.
 */
async function open(session: CurrentSession, at = address) {
  const server = fakeServer(session);
  server.on("GET", "/api/v0/totp", () =>
    data({ status: "off", backupCodesLeft: 0, backupCodesWaiting: false, offered: false }),
  );
  server.on("GET", "/api/v0/sessions", () =>
    data({ maxSessions: 100, lastActiveDelaySeconds: 3600, sessions: [] }),
  );
  server.on("GET", "/api/v0/maintenance/settings", () => data(restoredMaintenance));
  server.on("GET", "/api/v0/restore-notice/emails", () =>
    data({ waiting: [], unsent: [], allowedActions: ["send"] }),
  );
  server.on("PUT", "/api/v0/maintenance", () => {
    change(server, none);
    return new Response(null, { status: noContent });
  });
  server.on("POST", dismissPath, () => {
    change(server, { restoreNotice: dismissed });
    return new Response(null, { status: noContent });
  });
  const router = await appRouter(at, server);
  await render(<RouterProvider router={router} />);
  await expect.element(page.getByRole("heading", { level: 1 })).toBeVisible();
  return { server, reread: () => router.options.context.queryClient.invalidateQueries(), router };
}

/**
 * change has server's session differ by by from now on.
 */
function change(server: Server, by: Partial<CurrentSession>): void {
  if (server.session) server.session = { ...server.session, ...by };
}

/**
 * heading returns the page's heading name: the sidebar has some of the same
 * words.
 */
const heading = (name: string) =>
  page.getByRole("main").getByRole("heading", { name, exact: true });
/**
 * banner returns the banner in its status, whose changes a screen reader
 * announces.
 */
const banner = () =>
  page.getByRole("status").getByRole("region", { name: "Restored from a backup" });
const maintenanceBanner = () => page.getByRole("region", { name: "Maintenance", exact: true });
const lead = () => page.getByRole("main").getByText(/went back to how it was/);
/**
 * row returns the check that starts with name: another's text can hold the same
 * words.
 */
const row = (name: string) =>
  page.getByRole("listitem").filter({ hasText: new RegExp(`^${name}`) });
const dismiss = () => page.getByRole("button", { name: "Dismiss notice" });
const end = () => page.getByRole("button", { name: "End maintenance", exact: true });

/**
 * endMaintenance ends the restore's maintenance from the page.
 */
async function endMaintenance(): Promise<void> {
  await userEvent.click(end());
  const dialog = page.getByRole("dialog");
  await userEvent.fill(dialog.getByLabelText("Your amplop password", { exact: true }), password);
  await userEvent.click(dialog.getByRole("button", { name: "End maintenance", exact: true }));
  await expect.element(heading("Maintenance has ended")).toHaveFocus();
}

describe("the banner about a restore", () => {
  it("says on any page how far back amplop went, and leads to what to check", async () => {
    // When
    await open(member, "/settings/security");

    // Then
    await expect
      .element(banner())
      .toHaveTextContent(
        `amplop was restored from a backup and went back to how it was ${dataFrom}. See what to check.`,
      );
    await expect
      .element(banner().getByRole("link", { name: "See what to check" }))
      .toHaveAttribute("href", address);
  });

  it("has no link on the page it leads to", async () => {
    // When
    await open(member);

    // Then
    await expect.element(banner()).toMatchTextContent(/^amplop was restored from a backup/);
    expect(banner().getByRole("link").query()).toBeNull();
  });

  it("names the backup where the time of its data is not known", async () => {
    // When
    await open({ ...member, restoreNotice: { ...restoreNotice, dataAsOf: null } });

    // Then
    await expect
      .element(banner())
      .toHaveTextContent(
        "amplop was restored from a backup and went back to how it was when the backup was made.",
      );
  });

  it.each([
    { who: "a member with no notice", session: memberSession },
    { who: "a member who dismissed it", session: { ...member, restoreNotice: dismissed } },
    {
      who: "an administrator until the restore's maintenance ends",
      session: { ...admin, ...restored },
    },
  ])("shows nothing to $who", async ({ session }) => {
    // When
    await open(session, "/settings/security");

    // Then
    await twoFrames();
    expect(banner().query()).toBeNull();
  });

  it.each([
    { who: "an administrator", session: { ...admin, ...byHand } },
    { who: "a member it keeps out", session: { ...keptOutSession, restoreNotice } },
  ])("stands below maintenance started by hand for $who", async ({ session }) => {
    // Given a page that is open as maintenance starts: one that opens then shows
    // a kept-out member no page.
    const { server, reread, router } = await open({ ...session, ...none }, "/settings/security");
    await expect.element(banner()).toBeVisible();

    // When
    server.session = session;
    void reread();

    // Then
    await expect.element(maintenanceBanner()).toBeVisible();
    // Nothing visible says that the page has read the session of now: a refused
    // read can bring the maintenance banner first.
    await expect
      .poll(() => router.options.context.queryClient.getQueryData(getGetCurrentSessionQueryKey()))
      .toEqual({ data: session });
    await twoFrames();
    expect(banner().element()).toBeBelow(maintenanceBanner());
  });

  it("stands above a change of system email", async () => {
    // Given
    const { server, reread } = await open(admin, "/settings/security");
    server.on("GET", "/api/v0/system-email", () =>
      data({ settings: { ...testedSystemEmail, changeShownUntil: "2026-11-19T09:38:00Z" } }),
    );

    // When
    await reread();

    // Then
    const changed = page.getByRole("region", { name: "System email changed" });
    await expect.element(changed).toBeVisible();
    await expect.element(changed).toBeBelow(banner());
  });
});

describe("what to check after a restore", () => {
  it("shows a member their own account alone", async () => {
    // When
    await open(member);

    // Then
    await expect
      .element(lead())
      .toHaveTextContent(
        `amplop went back to how it was ${dataFrom}. Your mail in Gmail isn't affected.`,
      );
    await expect.element(heading("Your account")).toBeVisible();
    for (const [name, link, href] of [
      ["Two-factor authentication", "Open Security", "/settings/security"],
      ["Connected accounts", "Open Connected accounts", "/settings/connected-accounts"],
      ["Messages", "Open Outbox", "/mail/outbox"],
    ] as const)
      // oxlint-disable-next-line no-await-in-loop -- one row at a time.
      await expect
        .element(row(name).getByRole("link", { name: link }))
        .toHaveAttribute("href", href);
    await expect
      .element(row("Two-factor authentication").getByText(/^If you had it on/))
      .toHaveTextContent(
        "If you had it on, check that it still is. If you've set it up again since the backup was made, amplop went back to the earlier setup: turn it off, then set it up again. If you've saved new backup codes since the backup was made, they might not work: make new ones. Open Security",
      );
    // What keeps them from sending a message twice.
    await expect
      .element(row("Messages").getByText(/^A message that was waiting/))
      .toMatchTextContent(/check Sent in Gmail before you send it again\. Open Outbox$/);
    expect(heading("This amplop").query()).toBeNull();
    expect(heading("Maintenance has ended").query()).toBeNull();
    expect(row("Your password").query()).toBeNull();
  });

  it("shows an administrator this amplop first, then their account with their password", async () => {
    // When
    await open(admin);

    // Then
    await expect.element(heading("Your account")).toBeBelow(heading("This amplop"));
    await expect.element(row("Your password")).toBeVisible();
    await expect
      .element(row("Two-factor authentication").getByText(/^If you had it on/))
      .toHaveTextContent(
        "If you had it on, check that it still is. If you've set it up again since the backup was made, amplop went back to the earlier setup: reset your password, then turn it off and set it up again. If you've saved new backup codes since the backup was made, they might not work: make new ones. Open Security",
      );
  });

  // What the row reads of what a reset needs: amplop not under maintenance, and a
  // verified address (backend/internal/identity/passwordreset, errUnverified).
  it.each([
    {
      when: "a reset works",
      by: none,
      emailVerified: true,
      says: "If so, reset your password.",
      links: ["/forgot-password"],
    },
    {
      when: "the address isn't verified",
      by: none,
      emailVerified: false,
      says: "You can reset it once your email address is verified. Open Security",
      links: ["/settings/security"],
    },
    {
      when: "maintenance runs",
      by: restored,
      emailVerified: true,
      says: "You can reset it once maintenance has ended.",
      links: [],
    },
    {
      when: "maintenance started by hand runs",
      by: byHand,
      emailVerified: true,
      says: "You can reset it once maintenance has ended.",
      links: [],
    },
    {
      when: "maintenance runs and the address isn't verified",
      by: restored,
      emailVerified: false,
      says: "You can reset it once maintenance has ended and your email address is verified. Open Security",
      links: ["/settings/security"],
    },
  ])(
    "says how an administrator resets their password while $when",
    async ({ by, emailVerified, says, links }) => {
      // When
      await open({ ...admin, ...by, emailVerified });

      // Then
      await expect
        .element(row("Your password").getByText(/^Did an older password/))
        .toHaveTextContent(`Did an older password let you in? ${says}`);
      expect(
        row("Your password")
          .getByRole("link")
          .elements()
          .map((link) => link.getAttribute("href")),
      ).toEqual(links);
    },
  );

  it("names the day of the restore where the time of its data is not known", async () => {
    // When
    await open({ ...member, restoreNotice: { ...restoreNotice, dataAsOf: null } });

    // Then
    await expect
      .element(lead())
      .toHaveTextContent(
        `amplop was restored on ${restoredOn} and went back to how it was when the backup was made. Your mail in Gmail isn't affected.`,
      );
  });

  it("opens the settings instead for a member with no notice", async () => {
    // When
    const { router } = await open(memberSession);

    // Then
    await expect.element(heading("Security")).toBeVisible();
    expect(router.state.location.pathname).toBe("/settings/security");
  });

  it("offers no Dismiss until the restore's maintenance ends, then says what is left", async () => {
    // Given
    await open({ ...admin, ...restored });
    await expect.element(end()).toBeVisible();
    await expect.element(heading("Your account")).toBeVisible();
    const next = page.getByText("Before you leave, check your own account, further down.");
    expect(next.query()).toBeNull();
    expect(dismiss().query()).toBeNull();

    // When
    await endMaintenance();

    // Then
    await expect.element(next).toBeVisible();
    await expect.element(dismiss()).toBeVisible();
    await expect.element(banner()).toBeVisible();
  });

  // Setup made them after the restore, so the backup held no account.
  it("shows an administrator with no notice nothing of an account, also after the end", async () => {
    // Given
    await open({ ...adminSession, ...restored });
    await expect
      .element(lead())
      .toMatchTextContent(/^amplop went back to how it was when the backup was made\.$/);
    expect(heading("Your account").query()).toBeNull();

    // When
    await endMaintenance();

    // Then
    expect(heading("Your account").query()).toBeNull();
    expect(page.getByText(/^Before you leave/).query()).toBeNull();
    expect(dismiss().query()).toBeNull();
    expect(banner().query()).toBeNull();
  });

  it.each([
    { when: "after the end", session: admin },
    { when: "during one started by hand", session: { ...admin, ...byHand } },
  ])("says nothing of the restore's maintenance to who opens it $when", async ({ session }) => {
    // When
    await open(session);

    // Then
    await expect.element(dismiss()).toBeVisible();
    expect(heading("End maintenance").query()).toBeNull();
    expect(heading("Maintenance has ended").query()).toBeNull();
  });

  it("starts over when amplop is restored again under the open page", async () => {
    // Given a page opened after the end, whose notice was dismissed on it.
    const { server, reread } = await open(admin);
    await userEvent.click(dismiss());
    await expect.element(heading("Notice dismissed")).toBeVisible();

    // When
    const again = { ...restoreNotice, dataAsOf: "2026-11-05T07:30:00Z" };
    change(server, { ...restored, restoreNotice: again });
    await reread();

    // Then its maintenance can be ended, and the page names the new time.
    await expect.element(end()).toBeVisible();
    await expect
      .element(lead())
      .toMatchTextContent(new RegExp(dayAndTime.format(new Date(again.dataAsOf))));
    expect(heading("Notice dismissed").query()).toBeNull();
  });

  it("says that the maintenance of a second restore has ended, on a page opened before it", async () => {
    // Given a page opened after the first one's end, which saw no maintenance.
    const { server, reread } = await open(admin);
    await expect.element(dismiss()).toBeVisible();
    change(server, restored);
    await reread();
    await expect.element(end()).toBeVisible();

    // When
    await endMaintenance();

    // Then
    await expect.element(heading("Maintenance has ended")).toBeVisible();
    await expect.element(dismiss()).toBeVisible();
  });
});

describe("dismissing the notice of a restore", () => {
  it.each([
    { who: "a member", session: member, whom: "" },
    // Their page also ends maintenance, which is for everyone.
    { who: "an administrator", session: admin, whom: ", for you only" },
  ])("hides the banner for $who, and says so with focus on it", async ({ session, whom }) => {
    // Given
    const { server } = await open(session);
    await expect
      .element(page.getByText(`This hides the banner at the top of every page${whom}.`))
      .toBeVisible();

    // When
    await userEvent.click(dismiss());

    // Then
    await expect.element(heading("Notice dismissed")).toHaveFocus();
    await expect
      .element(page.getByText("You can open this page again from Security."))
      .toBeVisible();
    expect(dismiss().query()).toBeNull();
    expect(banner().query()).toBeNull();
    expect(server.session?.restoreNotice).toEqual(dismissed);
  });

  it("shows that it is working until the answer comes", async () => {
    // Given
    const { server } = await open(member);
    const answer = held();
    server.once("POST", dismissPath, async (_, earlier) => {
      await answer.promise;
      return earlier();
    });

    // When
    await userEvent.click(dismiss());

    // Then
    await expect.element(page.getByRole("button", { name: "Dismissing..." })).toBeVisible();
    answer.resolve();
    await expect.element(heading("Notice dismissed")).toBeVisible();
  });

  it("hides the banner and says so before the session is read again", async () => {
    // Given
    const { server } = await open(member);
    const read = holdReads(server, "/api/v0/sessions/current");

    // When
    await userEvent.click(dismiss());

    // Then
    await expect.element(heading("Notice dismissed")).toBeVisible();
    expect(banner().query()).toBeNull();
    read.resolve();
  });

  it("keeps the banner hidden when a read from before the press answers late", async () => {
    // Given
    const { server, reread, router } = await open(member);
    const asked = held();
    const late = held();
    server.once("GET", "/api/v0/sessions/current", async () => {
      asked.resolve();
      await late.promise;
      return data(member);
    });
    void reread();
    await asked.promise;
    await userEvent.click(dismiss());
    await expect.element(heading("Notice dismissed")).toBeVisible();

    // When
    late.resolve();
    await twoFrames();

    // Then
    await expect.poll(() => router.options.context.queryClient.isFetching()).toBe(0);
    expect(banner().query()).toBeNull();
    await expect.element(heading("Notice dismissed")).toBeVisible();
  });

  it("says that it might have failed, and works at the next press", async () => {
    // Given
    const { server } = await open(member);
    server.once("POST", dismissPath, () => problem(fault));
    await userEvent.click(dismiss());
    await expect
      .element(page.getByRole("alert"))
      .toHaveTextContent("It failed. The notice might not have been dismissed. Try again.");
    await expect.element(banner()).toBeVisible();

    // When
    await userEvent.click(dismiss());

    // Then
    await expect.element(heading("Notice dismissed")).toBeVisible();
    expect(page.getByRole("alert").query()).toBeNull();
  });

  it("says that it is dismissed when only the answer failed", async () => {
    // Given
    const { server } = await open(member);
    server.once("POST", dismissPath, async (_, earlier) => {
      await earlier();
      return problem(fault);
    });

    // When
    await userEvent.click(dismiss());

    // Then
    await expect.element(heading("Notice dismissed")).toHaveFocus();
    expect(page.getByRole("alert").query()).toBeNull();
  });

  it("offers to dismiss a later restore on the page that dismissed the last one", async () => {
    // Given
    const { server, reread } = await open(member);
    await userEvent.click(dismiss());
    await expect.element(heading("Notice dismissed")).toBeVisible();

    // When amplop was restored again, and its maintenance ended, meanwhile.
    change(server, { restoreNotice });
    await reread();

    // Then
    await expect.element(dismiss()).toBeVisible();
    await expect.element(banner()).toBeVisible();
  });

  it("leaves the page, with nothing on dismissing, to who comes back", async () => {
    // When
    await open({ ...member, restoreNotice: dismissed });

    // Then
    await expect.element(heading("Your account")).toBeVisible();
    expect(dismiss().query()).toBeNull();
    expect(heading("Notice dismissed").query()).toBeNull();
  });

  it.each([
    { when: "is known", dataAsOf: restoreNotice.dataAsOf, from: dataFrom },
    { when: "is not known", dataAsOf: null, from: "when the backup was made" },
  ])("leaves a way back on Security, where the time $when", async ({ dataAsOf, from }) => {
    // Given Security without it, before the notice is dismissed.
    const notice = { ...restoreNotice, dataAsOf };
    const { server, reread } = await open(
      { ...member, restoreNotice: notice },
      "/settings/security",
    );
    await expect.element(heading("Two-factor authentication")).toBeVisible();
    expect(heading("Restored from a backup").query()).toBeNull();

    // When it is dismissed in another tab.
    change(server, { restoreNotice: { ...notice, dismissedAt: dismissed.dismissedAt } });
    await reread();

    // Then
    await expect.element(heading("Restored from a backup")).toBeVisible();
    await expect
      .element(page.getByText(/^amplop went back to/))
      .toHaveTextContent(`amplop went back to how it was ${from}. See what to check`);
    await expect
      .element(page.getByRole("link", { name: "See what to check" }))
      .toHaveAttribute("href", address);
  });
});
