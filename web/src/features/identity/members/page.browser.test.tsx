import { describe, expect, it } from "vite-plus/test";
import { page, userEvent, type Locator } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { RouterProvider } from "@tanstack/react-router";
import { getGetMaintenanceSettingsQueryKey } from "@/api/generated/amplop";
import type { ListedMembers, Member } from "@/api/generated/model";
import {
  accountPassword,
  answerPasswordDialog,
  wrongPassword,
  wrongPasswordText,
} from "@/features/identity/test/helpers";
import { dayDate } from "@/lib/datetime";
import { appRouter } from "@/test/app-router";
import { boxesOf, boxOf } from "@/test/layout";
import {
  adminSession,
  data,
  fakeServer,
  held,
  holdReads,
  lose,
  problem,
  registrationClosed,
  restoredMaintenance,
  type Asked,
  type Server,
} from "@/test/server";
import { doubleTextSize } from "@/test/text-size";
import { fullSize, narrowestWidth, phoneSize } from "@/test/viewport";
import { twoFrames } from "@/test/wait";

const notFound = 404;
const fault = 500;
const membersPath = "/api/v0/members";

/**
 * When the fake server deactivates a member.
 */
const changedAt = "2026-11-15T10:00:00Z";

/**
 * member returns an active member the server lets an administrator change.
 */
function member(id: number, email: string, changes: Partial<Member> = {}): Member {
  return {
    id,
    email,
    role: "member",
    joinedAt: "2026-03-01T09:00:00Z",
    emailVerified: true,
    totpEnabled: false,
    deactivatedAt: null,
    allowedActions: ["deactivate", "reactivate"],
    ...changes,
  };
}

const admin = member(1, adminSession.email, {
  role: "admin",
  totpEnabled: true,
  allowedActions: [],
});

/**
 * Api is the fake server and the members it holds.
 */
type Api = { server: Server; members: Member[] };

/**
 * api returns a fake server for an administrator, which holds members and
 * deactivates or reactivates one when asked.
 */
function api(members: Member[]): Api {
  const server = fakeServer(adminSession);
  const state: Api = { server, members };
  server.on("GET", "/api/v0/members", () => {
    const listed: ListedMembers = { members: state.members };
    return data(listed);
  });
  const change = (id: string, deactivatedAt: string | null) => {
    const target = state.members.find((m) => m.id === Number(id));
    if (!target)
      return problem(notFound, "/api/v0/problems/member-not-found", {
        detail: "This account doesn't exist.",
      });
    const saved = { ...target, deactivatedAt };
    state.members = state.members.map((m) => (m.id === saved.id ? saved : m));
    return data({ member: saved });
  };
  server.on("POST", "/api/v0/members/{id}/deactivate", ({ params }) =>
    change(params.id, changedAt),
  );
  server.on("POST", "/api/v0/members/{id}/reactivate", ({ params }) => change(params.id, null));
  return state;
}

/**
 * serverFault is a server fault, as the API words one, with its request's code.
 */
function serverFault(): Response {
  const answer = problem(fault, "/api/v0/problems/internal-error", {
    detail: "Something went wrong on our side.",
  });
  answer.headers.set("X-Request-ID", "req-7");
  return answer;
}

/**
 * refused refuses a change of a member who is gone, as the API words it.
 */
const refused = () =>
  problem(notFound, "/api/v0/problems/member-not-found", {
    detail: "This account doesn't exist.",
  });

/**
 * sent lists requests as e.g. "GET /api/v0/members".
 */
const sent = (requests: Asked[]) =>
  requests.map((request) => `${request.method} ${request.url.pathname}`);

/**
 * The router of the page open now, whose reads reread marks.
 */
let opened: Awaited<ReturnType<typeof appRouter>> | undefined;

/**
 * open renders the app at Members in a window of size, a phone's when
 * left out, its requests answered by server, and returns its router.
 */
async function open(server: Server, size = phoneSize) {
  await page.viewport(size.width, size.height);
  const router = await appRouter("/settings/members", server);
  opened = router;
  await render(<RouterProvider router={router} />);
  return router;
}

/**
 * reread marks every read out of date, so the page reads its own again,
 * as it does e.g. on returning to the window.
 */
async function reread(): Promise<void> {
  await opened?.options.context.queryClient.invalidateQueries();
}

const button = (name: string) => page.getByRole("button", { name, exact: true });
const dialog = () => page.getByRole("dialog");

/**
 * changes returns the body of each change of a member server was sent.
 */
const changes = (server: Server) =>
  server.requests.filter(({ method }) => method === "POST").map(({ body }) => body);

/**
 * rowOf returns the row of the member with email.
 */
const rowOf = (email: string) =>
  page.getByRole("listitem").filter({ has: page.getByText(email, { exact: true }) });

/**
 * inRow returns the button named exactly name in the row of the member
 * with email.
 */
const inRow = (email: string, name: string) =>
  rowOf(email).getByRole("button", { name, exact: true });

/**
 * addressOf returns the line of the address of the member with email, in
 * their row.
 */
function addressOf(email: string): Element {
  const line = rowOf(email).element().querySelector("p");
  if (!line) throw new Error("the row has no address");
  return line;
}

const memberList = () => page.getByRole("region", { name: "Member list" }).getByRole("list");
const listHeading = () => page.getByRole("heading", { name: "Member list" });

/**
 * frame returns the box that scrolls the page.
 */
const frame = () => page.getByRole("region", { name: "Settings page" });

/**
 * scrollersOf returns what scrolls element up and down: each box around it
 * that has more inside than it shows.
 */
function scrollersOf(element: Element): Element[] {
  const found: Element[] = [];
  for (let box = element.parentElement; box; box = box.parentElement)
    if (box.scrollHeight > box.clientHeight) found.push(box);
  return found;
}

/**
 * contentOf returns the box around all that row holds, words and button.
 */
function contentOf(row: Element): DOMRect {
  const content = document.createRange();
  content.selectNodeContents(row);
  return content.getBoundingClientRect();
}

/**
 * expectWhole expects all of the row of the member with email to be in it,
 * and nothing of their address cut.
 */
function expectWhole(email: string): void {
  const row = rowOf(email).element();
  expect(contentOf(row)).toBeInside(row);
  expect(addressOf(email)).not.toBeCutOff();
}

/**
 * colorOf returns the colour of element's words.
 */
const colorOf = (element: Element) => getComputedStyle(element).color;

/**
 * fillOf returns the colour element is filled with.
 */
const fillOf = (element: Element) => getComputedStyle(element).backgroundColor;

/**
 * day returns the day of iso as amplop writes one.
 */
const day = (iso: string) => dayDate.format(new Date(iso));

/**
 * spaceText gives the text of the list the widest spacing a reader may set
 * and lose nothing (WCAG 2.2, 1.4.12, Text Spacing).
 */
function spaceText(): void {
  for (const element of memberList().element().querySelectorAll<HTMLElement>("*")) {
    element.style.letterSpacing = "0.12em";
    element.style.wordSpacing = "0.16em";
    element.style.lineHeight = "1.5";
  }
}

describe("Members", () => {
  const jo = member(2, "jo@example.com");
  const sam = member(3, "sam@example.com", {
    deactivatedAt: "2026-11-02T09:30:00Z",
    emailVerified: false,
  });
  // The widest a date gets, in both places.
  const september = "2026-09-28T10:00:00Z";
  const away = member(7, "away@example.com", {
    joinedAt: september,
    deactivatedAt: september,
    totpEnabled: true,
  });
  // The server, not the page, decides whom an administrator can change.
  const kept = member(4, "kept@example.com", { allowedActions: [] });
  // Each change: whom it is asked of here, and what its dialog says.
  const deactivation = {
    action: "Deactivate",
    of: jo,
    path: "/api/v0/members/{id}/deactivate",
    confirm: "Deactivate member",
    opens: /^They will be signed out of every browser/,
    lead: "Enter the password you sign in with, since this takes away their access.",
  } as const;
  const reactivation = {
    action: "Reactivate",
    of: sam,
    path: "/api/v0/members/{id}/reactivate",
    confirm: "Reactivate member",
    opens: /^They will be able to use amplop again/,
    lead: "Enter the password you sign in with, since this lets them back in.",
  } as const;

  it("marks only what differs and offers what the server allows", async () => {
    const { server } = api([admin, jo, sam, kept]);
    await open(server);

    await expect.element(page.getByText("You", { exact: true })).toBeVisible();
    await expect.element(page.getByText("Admin", { exact: true })).toBeVisible();
    await expect.element(page.getByText("Not verified", { exact: true })).toBeVisible();
    await expect.element(rowOf(sam.email).getByText("Deactivated", { exact: true })).toBeVisible();
    await expect.element(inRow("jo@example.com", "Deactivate")).toBeVisible();
    await expect.element(inRow("sam@example.com", "Reactivate")).toBeVisible();
    expect(rowOf(jo.email).getByText("Active", { exact: true }).elements()).toHaveLength(0);
    // The page uses what its loader just read rather than reading it again.
    await twoFrames();
    expect(
      sent(server.requests).filter((request) => request === `GET ${membersPath}`),
    ).toHaveLength(1);
    // Neither the administrator nor a member the server keeps has a button.
    await expect.element(rowOf(admin.email)).toBeVisible();
    expect(rowOf(admin.email).getByRole("button").elements()).toHaveLength(0);
    await expect.element(rowOf(kept.email)).toBeVisible();
    expect(rowOf(kept.email).getByRole("button").elements()).toHaveLength(0);
  });

  it("holds a change in its dialog, then returns focus to the row", async () => {
    const save = held();
    const { server } = api([admin, jo]);
    server.on("POST", "/api/v0/members/{id}/deactivate", async (_, earlier) => {
      await save.promise;
      return earlier();
    });
    await open(server);
    await expect.element(inRow("jo@example.com", "Deactivate")).toBeVisible();

    await userEvent.click(inRow("jo@example.com", "Deactivate"));
    await expect
      .element(dialog().getByRole("heading"))
      .toHaveTextContent("Deactivate jo@example.com?");
    await answerPasswordDialog("Deactivate member");
    await expect.element(button("Deactivating...")).toBeVisible();
    await expect.element(button("Cancel")).toBeDisabled();

    save.resolve();
    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.element(inRow("jo@example.com", "Reactivate")).toHaveFocus();
    await expect.element(rowOf(jo.email).getByText("Deactivated", { exact: true })).toBeVisible();
  });

  it.each([
    {
      action: "Deactivate",
      of: jo,
      facts: [
        /signed out of every browser/,
        /won't be able to sign in/,
        /connected accounts will stop syncing/,
        /messages still waiting to be sent will fail/,
        /member account, .*will be kept/,
        /their connected accounts, .*will be kept/,
        /the mail already here will be kept/,
        /you can reactivate them later/,
      ],
    },
    {
      action: "Reactivate",
      of: sam,
      facts: [
        /able to use amplop again/,
        /connected accounts will sync again/,
        /Messages that failed .* stay unsent until they send them again/,
      ],
    },
  ])("$action says what it changes and what it leaves, before it asks", async (row) => {
    // Given
    await open(api([admin, jo, sam]).server);

    // When
    await userEvent.click(inRow(row.of.email, row.action));

    // Then
    await expect.element(dialog()).toBeVisible();
    for (const fact of row.facts) expect(dialog().getByText(fact).elements()).toHaveLength(1);
  });

  it("says before it reactivates that the member waits for the end of maintenance", async () => {
    // Given
    const { server } = api([admin, sam]);
    server.session = { ...adminSession, underMaintenance: true };
    await open(server);

    // When
    await userEvent.click(inRow(sam.email, "Reactivate"));

    // Then
    await expect
      .element(dialog().getByLabelText("Your amplop password", { exact: true }))
      .toHaveAccessibleDescription(
        "Their connected accounts will sync again now, and they will be able to use amplop again once maintenance ends. Messages that failed while they were deactivated stay unsent until they send them again. Enter the password you sign in with, since this lets them back in once maintenance ends.",
      );
  });

  it("says over the list what a deactivation stops, and for whom there is none", async () => {
    // When
    await open(api([admin, jo]).server);

    // Then
    const section = page.getByRole("region", { name: "Member list" });
    await expect.element(section.getByText(/can't sign in/)).toBeVisible();
    await expect.element(section.getByText(/mail stops syncing and sending/)).toBeVisible();
    await expect.element(section.getByText(/Administrators can't be deactivated/)).toBeVisible();
  });

  it.each([
    { ...deactivation, offers: "Reactivate", deactivatedAt: changedAt },
    { ...reactivation, offers: "Deactivate", deactivatedAt: null },
  ])("does $action once the password is given", async (row) => {
    // Given
    const state = api([admin, row.of]);
    await open(state.server);
    await userEvent.click(inRow(row.of.email, row.action));

    // When
    await answerPasswordDialog(row.confirm);

    // Then
    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.element(inRow(row.of.email, row.offers)).toHaveFocus();
    expect(changes(state.server)).toEqual([{ currentPassword: accountPassword }]);
    expect(state.members.find((m) => m.id === row.of.id)?.deactivatedAt).toBe(row.deactivatedAt);
  });

  it.each([deactivation, reactivation])(
    "names the member $action asks the password for, and says why it asks",
    async ({ action, of, lead }) => {
      // Given
      await open(api([admin, of]).server);

      // When
      await userEvent.click(inRow(of.email, action));

      // Then
      const title = `${action} ${of.email}?`;
      await expect.element(dialog().getByRole("heading")).toHaveTextContent(title);
      await expect.element(dialog().getByRole("form", { name: title })).toBeVisible();
      await expect.element(dialog().getByText(lead, { exact: true })).toBeVisible();
      // Hidden, so nothing visible says whose password a password manager offers.
      const username = dialog().element().querySelector("input[autocomplete=username]");
      expect(username).toHaveValue(admin.email);
    },
  );

  it.each([deactivation, reactivation])(
    "changes nothing when $action gets a wrong password",
    async ({ action, of, path, confirm }) => {
      // Given
      const state = api([admin, of]);
      state.server.once("POST", path, wrongPassword);
      await open(state.server);
      await userEvent.click(inRow(of.email, action));

      // When
      await answerPasswordDialog(confirm);

      // Then
      await expect.element(dialog().getByText(wrongPasswordText)).toBeVisible();
      await userEvent.click(button("Cancel"));
      await expect.element(dialog()).not.toBeInTheDocument();
      await expect.element(inRow(of.email, action)).toHaveFocus();
    },
  );

  describe.each([deactivation, reactivation])("after $action", ({ action, of, path, confirm }) => {
    it.each([
      { way: "Cancel", leave: () => userEvent.click(button("Cancel")) },
      {
        way: "the page leaves",
        leave: () => opened?.navigate({ to: "/settings/system-email" }),
      },
    ])("keeps no password in memory once closed by $way", async ({ leave }) => {
      // Given a wrong password, which stays in the dialog.
      const { server } = api([admin, of]);
      server.on("GET", "/api/v0/system-email", () => data({ settings: null }));
      server.on("POST", path, wrongPassword);
      const router = await open(server);
      await userEvent.click(inRow(of.email, action));
      await answerPasswordDialog(confirm);
      await expect.element(dialog().getByText(wrongPasswordText)).toBeVisible();

      // When
      await leave();

      // Then: nothing visible says that the sent password is gone.
      await expect.element(dialog()).not.toBeInTheDocument();
      const sentWrites = router.options.context.queryClient.getMutationCache();
      await expect.poll(() => sentWrites.getAll()).toEqual([]);
    });
  });

  // WCAG 2.2, 1.4.4, and 1.4.10: nothing to scroll sideways for.
  it.each([deactivation, reactivation])(
    "keeps the question of $action inside the narrowest window with large text, also for a long address",
    async ({ action, of, path, confirm, opens }) => {
      // Given: as long a name before the "@" as RFC 5321 allows (section
      // 4.5.3.1.1).
      const long = { ...of, email: `${"a".repeat(64)}@example.com` };
      const { server } = api([admin, long]);
      server.on("POST", path, wrongPassword);
      doubleTextSize();
      await open(server, { width: narrowestWidth, height: phoneSize.height });
      await userEvent.click(inRow(long.email, action));

      // When
      await answerPasswordDialog(confirm);

      // Then
      const said = dialog().getByText(wrongPasswordText);
      await expect.element(said).toBeVisible();
      for (const part of [
        said,
        dialog().getByRole("heading"),
        dialog().getByText(opens),
        dialog().getByLabelText("Your amplop password", { exact: true }),
        dialog().getByRole("button", { name: confirm }),
        dialog().getByRole("button", { name: "Cancel" }),
      ])
        expect(part).toBeInside(dialog());
      expect(dialog()).not.toScrollSideways();
    },
  );

  it.each([
    {
      what: "a refused Deactivate",
      of: jo,
      action: "Deactivate",
      button: "Deactivate member",
      answer: refused,
      said: "Couldn't deactivate jo@example.com. This account doesn't exist.",
    },
    {
      what: "a refused Reactivate",
      of: sam,
      action: "Reactivate",
      button: "Reactivate member",
      answer: refused,
      said: "Couldn't reactivate sam@example.com. This account doesn't exist.",
    },
    {
      what: "a Reactivate whose answer was lost",
      of: sam,
      action: "Reactivate",
      button: "Reactivate member",
      answer: lose,
      said: "Can't reach amplop. sam@example.com might not have been reactivated. Try again.",
    },
  ])(
    "names the member and the change after $what",
    async ({ of, action, button: confirm, answer, said }) => {
      // Given
      const { server } = api([admin, jo, sam]);
      server.on("POST", "/api/v0/members/{id}/deactivate", answer);
      server.on("POST", "/api/v0/members/{id}/reactivate", answer);
      await open(server);
      await userEvent.click(inRow(of.email, action));

      // When
      await answerPasswordDialog(confirm);

      // Then
      await expect.element(dialog().getByRole("alert")).toHaveTextContent(said);
    },
  );

  it("shows a failure in the dialog, where pressing again retries", async () => {
    const state = api([admin, jo]);
    state.server.once("POST", "/api/v0/members/{id}/deactivate", serverFault);
    await open(state.server);

    await userEvent.click(inRow("jo@example.com", "Deactivate"));
    await answerPasswordDialog("Deactivate member");
    await expect
      .element(dialog().getByRole("alert"))
      .toHaveTextContent(
        "Something went wrong on our side. jo@example.com might not have been deactivated. Try again.",
      );
    await expect
      .element(dialog().getByText("Code for reporting this problem: req-7"))
      .toBeVisible();

    await userEvent.keyboard("{Enter}");
    await expect.element(dialog()).not.toBeInTheDocument();
    expect(state.members.find((m) => m.id === jo.id)?.deactivatedAt).not.toBeNull();
  });

  it("shows a change at once, before the list is read again", async () => {
    // Given
    const { server } = api([admin, jo]);
    await open(server);
    await userEvent.click(inRow(jo.email, "Deactivate"));
    holdReads(server, membersPath);

    // When
    await answerPasswordDialog("Deactivate member");

    // Then
    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.element(inRow(jo.email, "Reactivate")).toBeVisible();
  });

  // Nothing visible says it. web/AGENTS.md, "Reading and writing data": a write
  // marks the reads it changes out of date.
  it("marks how maintenance can end out of date after a change", async () => {
    // Given
    const { queryClient } = (await open(api([admin, jo]).server)).options.context;
    queryClient.setQueryData(getGetMaintenanceSettingsQueryKey(), { data: restoredMaintenance });
    await userEvent.click(inRow(jo.email, "Deactivate"));

    // When
    await answerPasswordDialog("Deactivate member");

    // Then
    await expect.element(dialog()).not.toBeInTheDocument();
    expect(queryClient.getQueryState(getGetMaintenanceSettingsQueryKey())?.isInvalidated).toBe(
      true,
    );
  });

  it("shows a change whose answer was lost", async () => {
    // Given: a server that makes the change, then fails.
    const { server } = api([admin, jo]);
    server.on("POST", "/api/v0/members/{id}/deactivate", async (_, earlier) => {
      await earlier();
      return serverFault();
    });
    await open(server);
    await userEvent.click(inRow(jo.email, "Deactivate"));
    await answerPasswordDialog("Deactivate member");
    await expect.element(dialog().getByRole("alert")).toBeVisible();

    // When
    await userEvent.click(button("Cancel"));

    // Then
    await expect.element(inRow(jo.email, "Reactivate")).toBeVisible();
  });

  it("says nothing of an earlier failure when asked about another member", async () => {
    // Given
    const ana = member(5, "ana@example.com");
    const { server } = api([admin, jo, ana]);
    server.once("POST", "/api/v0/members/{id}/deactivate", serverFault);
    await open(server);
    await userEvent.click(inRow(jo.email, "Deactivate"));
    await answerPasswordDialog("Deactivate member");
    await expect.element(dialog().getByText(/might not have been deactivated/)).toBeVisible();
    await userEvent.click(button("Cancel"));
    await expect.element(dialog()).not.toBeInTheDocument();

    // When
    await userEvent.click(inRow(ana.email, "Deactivate"));

    // Then
    await expect.element(dialog()).toBeVisible();
    expect(
      dialog()
        .getByText(/might not have been deactivated/)
        .elements(),
    ).toHaveLength(0);
  });

  it("keeps the list and says so when a refresh fails", async () => {
    const { server } = api([admin, jo]);
    await open(server);

    await expect.element(inRow("jo@example.com", "Deactivate")).toBeVisible();
    // The page's own reread, e.g. on returning to the window, fails.
    server.on("GET", "/api/v0/members", serverFault);
    await reread();
    await expect.element(page.getByText(/Couldn't refresh the member list/)).toBeVisible();
    await expect.element(inRow("jo@example.com", "Deactivate")).toBeVisible();
  });

  it.each([fullSize.width, phoneSize.width, narrowestWidth])(
    "shows all about a member beside their button in a window of %i px",
    async (width) => {
      // When
      await open(api([admin, away, jo]).server, { width, height: phoneSize.height });

      // Then
      const about = rowOf(away.email);
      await expect.element(about.getByText("Deactivated", { exact: true })).toBeVisible();
      await expect.element(about.getByText("Two-factor on", { exact: true })).toBeVisible();
      await expect.element(about.getByText(/^Joined/)).toBeVisible();
      await expect
        .element(rowOf(jo.email).getByText("Two-factor off", { exact: true }))
        .toBeVisible();
      const joined = rowOf(away.email).getByText(/^Joined/);
      expect(inRow(away.email, "Reactivate")).not.toBeBelow(joined);
      for (const { email } of [admin, away, jo]) expectWhole(email);
    },
  );

  it("says when a member joined and when they were deactivated", async () => {
    // Given
    const joinedAt = "2026-03-01T12:00:00Z";
    const deactivatedAt = "2026-09-28T12:00:00Z";
    const gone = member(8, "gone@example.com", { joinedAt, deactivatedAt });

    // When
    await open(api([admin, gone]).server);

    // Then
    const row = rowOf(gone.email);
    await expect.element(row.getByText(`Joined ${day(joinedAt)}`, { exact: true })).toBeVisible();
    await expect.element(row.getByText(day(deactivatedAt), { exact: true })).toBeVisible();
  });

  it.each([phoneSize.width, narrowestWidth])(
    "cuts no word of a member, nor their button, at twice the text size in a window of %i px",
    async (width) => {
      // Given: every badge a member can have, and each of the two buttons.
      const unverified = { ...away, emailVerified: false };
      doubleTextSize();

      // When
      await open(api([admin, unverified, jo]).server, { width, height: phoneSize.height });

      // Then
      await expect.element(rowOf(jo.email)).toBeVisible();
      for (const { email } of [admin, unverified, jo]) expectWhole(email);
      for (const shown of [inRow(unverified.email, "Reactivate"), inRow(jo.email, "Deactivate")]) {
        shown.element().scrollIntoView({ block: "nearest" });
        expect(shown).toBeInside(frame());
        expect(shown).not.toBeCovered();
      }
    },
  );

  it("tells Deactivate from Reactivate by more than the word", async () => {
    // When
    await open(api([admin, jo, sam]).server);

    // Then
    await expect.element(inRow(jo.email, "Deactivate")).toBeVisible();
    expect(fillOf(inRow(jo.email, "Deactivate").element())).not.toBe(
      fillOf(inRow(sam.email, "Reactivate").element()),
    );
  });

  it("tells two-factor on from off by more than the word", async () => {
    // When
    await open(api([admin, jo]).server);

    // Then
    const on = rowOf(admin.email).getByText("Two-factor on", { exact: true });
    const off = rowOf(jo.email).getByText("Two-factor off", { exact: true });
    await expect.element(on).toBeVisible();
    expect(on.element().querySelector("svg")).toBeVisible();
    expect(off.element().querySelector("svg")).toBeNull();
    expect(colorOf(on.element())).not.toBe(colorOf(off.element()));
  });

  it("says whose button each is, for a screen reader", async () => {
    // When
    await open(api([admin, jo, sam]).server);

    // Then: with the space that Address puts before the "@".
    await expect
      .element(inRow(jo.email, "Deactivate"))
      .toHaveAccessibleDescription(/^jo ?@example\.com$/);
    await expect
      .element(inRow(sam.email, "Reactivate"))
      .toHaveAccessibleDescription(/^sam ?@example\.com$/);
  });

  it("asks about a deactivation with a button of the same colour as the row's", async () => {
    // Given
    await open(api([admin, jo]).server);
    await expect.element(inRow(jo.email, "Deactivate")).toBeVisible();
    const pressed = inRow(jo.email, "Deactivate").element();

    // When
    await userEvent.click(pressed);

    // Then: once the row's button has faded back, no longer under the pointer.
    const confirm = dialog().getByRole("button", { name: "Deactivate member" });
    await expect.element(confirm).toBeVisible();
    await expect.poll(() => fillOf(pressed)).toBe(fillOf(confirm.element()));
  });

  it("asks about a reactivation with a button that is not red", async () => {
    // Given
    await open(api([admin, jo, sam]).server);

    // When
    await userEvent.click(inRow(sam.email, "Reactivate"));

    // Then
    const confirm = dialog().getByRole("button", { name: "Reactivate member" });
    await expect.element(confirm).toBeVisible();
    expect(fillOf(confirm.element())).not.toBe(fillOf(inRow(jo.email, "Deactivate").element()));
  });

  // A row's button goes under its words where the list is narrower than 17.5rem
  // (SettingsRow), which on this page is just after the heading moves beside it.
  it.each([
    {
      place: "under its words",
      width: 551,
      expectPlace: (pressed: Locator, words: Locator) => expect(pressed).toBeBelow(words),
    },
    {
      place: "beside its words, with the least room",
      width: 552,
      expectPlace: (pressed: Locator, words: Locator) => expect(pressed).not.toBeBelow(words),
    },
  ])(
    "keeps all of a row in it with the widest text spacing, its button $place",
    async ({ width, expectPlace }) => {
      // Given: each of the two buttons.
      await open(api([admin, away, jo]).server, { width, height: phoneSize.height });
      const pressed = inRow(away.email, "Reactivate");
      await expect.element(pressed).toBeVisible();
      expectPlace(pressed, rowOf(away.email).getByText(/^Joined/));

      // When
      spaceText();

      // Then
      for (const { email } of [away, jo]) expectWhole(email);
    },
  );

  describe.each([fullSize, phoneSize, { ...phoneSize, width: narrowestWidth }])(
    "in a window of $width px",
    (size) => {
      const many = Array.from({ length: 20 }, (_, i) => member(10 + i, `member${i}@example.com`));
      const last = rowOf("member19@example.com");

      it("scrolls a long list with the page, not in a box of its own", async () => {
        // When
        await open(api([admin, ...many]).server, size);

        // Then
        await expect.element(last).toBeInTheDocument();
        expect(scrollersOf(last.element())).toEqual([frame().element()]);
      });

      it("keeps the list's heading in sight while the list scrolls", async () => {
        // Given
        await open(api([admin, ...many]).server, size);
        await expect.element(last).toBeInTheDocument();

        // When
        last.element().scrollIntoView({ block: "end" });

        // Then
        await expect.element(last).toBeInside(frame());
        expect(rowOf(admin.email)).not.toBeInside(frame());
        expect(listHeading()).toBeInside(frame());
        expect(listHeading()).not.toBeCovered();
      });

      it.each([
        {
          step: "asks its question",
          before: async () => {},
          act: () => userEvent.click(inRow(jo.email, "Deactivate")),
          after: () => expect.element(dialog()).toBeVisible(),
        },
        {
          step: "is cancelled",
          before: () => userEvent.click(inRow(jo.email, "Deactivate")),
          act: () => userEvent.click(button("Cancel")),
          after: () => expect.element(dialog()).not.toBeInTheDocument(),
        },
        {
          step: "waits for the server",
          before: () => userEvent.click(inRow(jo.email, "Deactivate")),
          act: () => answerPasswordDialog("Deactivate member"),
          after: () => expect.element(button("Deactivating...")).toBeVisible(),
        },
      ])("moves no row as a row's button $step", async ({ before, act, after }) => {
        // Given
        const { server } = api([admin, jo, sam, kept]);
        const answer = held();
        server.on("POST", "/api/v0/members/{id}/deactivate", async (_, earlier) => {
          await answer.promise;
          return earlier();
        });
        await open(server, size);
        await expect.element(inRow(jo.email, "Deactivate")).toBeVisible();
        const rows = memberList().getByRole("listitem").elements();
        const places = () => rows.map((row) => boxOf(row).top);
        const atRest = places();
        await before();

        // When
        await act();

        // Then
        await after();
        expect(places()).toEqual(atRest);
      });
    },
  );

  it("leads a lone administrator from the list to Registration", async () => {
    // Given
    const { server } = api([admin]);
    server.on("GET", "/api/v0/registration/settings", () => data(registrationClosed));
    await open(server);
    const line = page.getByText(/^Nobody else has joined yet\./);
    await expect.element(line).toBeVisible();
    await expect.element(line).toBeBelow(memberList());

    // When
    await userEvent.click(line.getByRole("link", { name: "Registration" }));

    // Then
    await expect
      .element(page.getByRole("heading", { name: "Registration", level: 1 }))
      .toBeVisible();
  });

  it("says nothing of joining once there is another member", async () => {
    // When
    await open(api([admin, jo]).server);

    // Then
    await expect.element(rowOf(jo.email)).toBeVisible();
    expect(page.getByText(/^Nobody else has joined yet/).elements()).toHaveLength(0);
  });

  it("keeps an address with no break point inside its row", async () => {
    // Given
    const long = member(5, `${"w".repeat(64)}@${"x".repeat(63)}.com`);

    // When
    await open(api([admin, long]).server);

    // Then
    await expect.element(rowOf(long.email)).toBeVisible();
    expectWhole(long.email);
  });

  // An address of 21 Korean consonants, which every browser draws as one
  // character: 63 octets before the "@", the most that fit in the 64 RFC
  // 5321 allows (section 4.5.3.1.1).
  const unbreakable = member(5, `${"\u1100".repeat(21)}@example.com`);

  it("cuts an address that cannot break before the button", async () => {
    // When
    await open(api([admin, unbreakable, jo]).server, {
      width: narrowestWidth,
      height: phoneSize.height,
    });

    // Then
    await expect.element(rowOf(unbreakable.email)).toBeVisible();
    const address = addressOf(unbreakable.email);
    expect(address).toBeCutOff();
    expect(address).toBeLeftOf(inRow(unbreakable.email, "Deactivate"));
    expect(frame()).not.toScrollSideways();
  });

  it("breaks a long address in a failure, which stays inside the dialog", async () => {
    // Given: as long a name before the "@" as RFC 5321 allows (section
    // 4.5.3.1.1).
    const long = member(6, `${"a".repeat(64)}@example.com`);
    const { server } = api([admin, long]);
    server.once("POST", "/api/v0/members/{id}/deactivate", serverFault);
    await open(server);
    await userEvent.click(inRow(long.email, "Deactivate"));

    // When
    await answerPasswordDialog("Deactivate member");

    // Then
    const failure = dialog().getByText(/might not have been deactivated/);
    await expect.element(failure).toBeVisible();
    await expect.element(failure).toBeInside(dialog());
  });

  it.each([1280, phoneSize.width, narrowestWidth])(
    "keeps the question mark on a long address's last line in a window of %i px",
    async (width) => {
      // Given: a domain longer than a line of the dialog.
      const long = member(6, `ana@${"studio.".repeat(12)}example.com`);
      await open(api([admin, long]).server, { width, height: phoneSize.height });

      // When
      await userEvent.click(inRow(long.email, "Deactivate"));

      // Then
      const title = dialog().getByRole("heading");
      await expect.element(title).toBeVisible();
      const [last, mark] = boxesOf(title.element()).slice(-2);
      expect(mark).not.toBeBelow(last);
    },
  );
});
