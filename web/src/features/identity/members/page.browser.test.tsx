import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { RouterProvider } from "@tanstack/react-router";
import type { ListedMembers, Member } from "@/api/generated/model";
import { appRouter } from "@/test/app-router";
import { boxOf } from "@/test/layout";
import {
  adminSession,
  data,
  fakeServer,
  held,
  problem,
  type Asked,
  type Server,
} from "@/test/server";
import { textSize } from "@/test/text-size";
import { fullSize, narrowestWidth, phoneSize } from "@/test/viewport";
import { waitFor } from "@/test/wait";

const notFound = 404;
const fault = 500;
const membersPath = "/api/v0/members";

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
    change(params.id, "2026-11-15T10:00:00Z"),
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
const dialog = () => page.getByRole("alertdialog");

/**
 * rowOf returns the row of the member with email.
 */
const rowOf = (email: string) =>
  page.getByRole("row").filter({ has: page.getByText(email, { exact: true }) });

/**
 * inRow returns the button named exactly name in the row of the member
 * with email.
 */
const inRow = (email: string, name: string) =>
  rowOf(email).getByRole("button", { name, exact: true });

/**
 * fade returns the member list's fade on side, "right" or "below", if shown.
 */
function fade(side: "right" | "below"): HTMLElement | null {
  return document.querySelector<HTMLElement>(`[data-slot=more-${side}]`);
}

/**
 * scrollsTo scrolls box until it stands at left and top: a scroll set while
 * the page still settles can stop short.
 */
function scrollsTo(box: Element, left: number, top: number): Promise<void> {
  return waitFor(() => {
    box.scrollTo(left, top);
    expect(box.scrollLeft).toBeCloseTo(left, 0);
    expect(box.scrollTop).toBeCloseTo(top, 0);
  });
}

/**
 * frames waits for the browser to draw twice, e.g. after a scroll.
 */
function frames(): Promise<void> {
  return new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(() => done())));
}

describe("Members", () => {
  const jo = member(2, "jo@example.com");
  const sam = member(3, "sam@example.com", {
    deactivatedAt: "2026-11-02T09:30:00Z",
    emailVerified: false,
  });
  // The server, not the page, decides whom an administrator can change.
  const kept = member(4, "kept@example.com", { allowedActions: [] });

  it("marks only what differs and offers what the server allows", async () => {
    const { server } = api([admin, jo, sam, kept]);
    await open(server);

    await expect.element(page.getByText("You", { exact: true })).toBeVisible();
    await expect.element(page.getByText("Admin", { exact: true })).toBeVisible();
    await expect.element(page.getByText("Not verified", { exact: true })).toBeVisible();
    await expect.element(page.getByText("Deactivated", { exact: true })).toBeVisible();
    await expect.element(inRow("jo@example.com", "Deactivate")).toBeVisible();
    await expect.element(inRow("sam@example.com", "Reactivate")).toBeVisible();
    // The page uses what its loader just read rather than reading it again.
    await frames();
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
    await userEvent.click(dialog().getByRole("button", { name: "Deactivate" }));
    await expect.element(button("Deactivating...")).toBeVisible();
    await expect.element(button("Cancel")).toBeDisabled();

    save.resolve();
    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.element(inRow("jo@example.com", "Reactivate")).toHaveFocus();
    await expect.element(page.getByText("Deactivated", { exact: true })).toBeVisible();
  });

  it("shows a failure in the dialog, where pressing again retries", async () => {
    const state = api([admin, jo]);
    state.server.once("POST", "/api/v0/members/{id}/deactivate", serverFault);
    await open(state.server);

    await userEvent.click(inRow("jo@example.com", "Deactivate"));
    await userEvent.click(dialog().getByRole("button", { name: "Deactivate" }));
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

  it("scrolls the list in its own box, header and member column held", async () => {
    const many = Array.from({ length: 20 }, (_, i) => member(10 + i, `member${i}@example.com`));
    const { server } = api([admin, ...many]);
    await open(server, { width: narrowestWidth, height: 640 });
    await expect.element(inRow("member19@example.com", "Deactivate")).toBeInTheDocument();
    // With the refresh banner above it, the list keeps the height left.
    server.on("GET", "/api/v0/members", serverFault);
    await reread();
    await expect.element(page.getByText(/Couldn't refresh the member list/)).toBeVisible();
    const region = page.getByRole("region", { name: "Member list" });
    await expect.element(region).toHaveAttribute("tabindex", "0");
    const box = region.element();
    const memberHead = page.getByRole("columnheader", { name: "Member" }).element();
    const statusHead = page.getByRole("columnheader", { name: "Status" }).element();
    const firstRow = page.getByRole("rowheader").first().element();
    const statusBefore = statusHead.getBoundingClientRect().left;
    // The page fits the frame: the list overflows its box, not the page.
    expect(box.scrollHeight).toBeGreaterThan(box.clientHeight);
    // The test's own scrolls would also move a box that hides its overflow.
    expect(box).toHaveStyle("overflow-y: auto");
    await expect.element(box).toScrollSideways();

    await scrollsTo(box, 120, 200);
    // The header row stays at the box's top and the member column at its
    // left, while the other columns move.
    await expect.element(memberHead).toLineUpWith(box, "top");
    await expect.element(statusHead).toLineUpWith(box, "top");
    await expect.element(memberHead).toLineUpWith(box, "left");
    await expect.element(firstRow).toLineUpWith(box, "left");
    expect(boxOf(statusHead).left).toBeCloseTo(statusBefore - 120, 0);
    // The pinned column's edge shows only while the columns are scrolled.
    await expect.element(region).toHaveAttribute("data-scrolled");
    // Fades mark the columns to the right and the rows below until the
    // last of each is in view.
    await expect.poll(() => fade("right")).not.toBeNull();
    await expect.poll(() => fade("below")).not.toBeNull();
    // Scrolling down to a button stops above the bottom fade.
    await scrollsTo(box, 120, 0);
    const later = inRow("member15@example.com", "Deactivate");
    later.element().scrollIntoView({ block: "nearest" });
    await expect.element(fade("below")).toBeBelow(later);
    await scrollsTo(box, box.scrollWidth - box.clientWidth, box.scrollHeight - box.clientHeight);
    await expect.poll(() => fade("right")).toBeNull();
    await expect.poll(() => fade("below")).toBeNull();
    // Scrolling back up to a button stops below the header, not under it.
    const earlier = inRow("member3@example.com", "Deactivate");
    earlier.element().scrollIntoView({ block: "nearest" });
    await expect.element(earlier).toBeBelow(memberHead);
    // A row's action still answers a press.
    await userEvent.click(inRow("member19@example.com", "Deactivate"));
    await expect.element(dialog()).toBeVisible();
  });

  // The list scrolls in its own box, so nothing goes under the heading.
  it("draws no line under its heading as the page scrolls in a short window with large text", async () => {
    // Given: as low as the heading still stays at the top (SettingsSection).
    textSize(125);
    const many = Array.from({ length: 20 }, (_, i) => member(10 + i, `member${i}@example.com`));
    await open(api([admin, ...many]).server, { width: phoneSize.width, height: 400 });
    const heading = page.getByRole("heading", { name: "Accounts" });
    await expect.element(heading).toBeInTheDocument();
    const bar = heading.element().closest("[data-slot=section-title]");
    const frame = document.querySelector("[data-slot=page]");
    if (!bar || !frame) throw new Error("no page");

    // When
    frame.scrollTop = frame.scrollHeight;

    // Then
    await expect.poll(() => bar.hasAttribute("data-stuck")).toBe(true);
    expect(getComputedStyle(bar, "::after").display).toBe("none");
  });

  it("takes a Tab stop only while the list scrolls", async () => {
    await open(api([admin, jo]).server, fullSize);
    await expect.element(inRow("jo@example.com", "Deactivate")).toBeVisible();
    const box = document.querySelector("[data-slot=table-container]");

    // Wide and short enough to fit: nothing to scroll, so no Tab stop, no
    // region of its own, and no fade.
    expect(box?.hasAttribute("tabindex")).toBe(false);
    expect(box?.getAttribute("role")).toBeNull();
    expect(fade("right")).toBeNull();
    expect(fade("below")).toBeNull();
  });

  it("keeps an address with no break point inside its column", async () => {
    const long = member(5, `${"w".repeat(64)}@${"x".repeat(63)}.com`);
    await open(api([admin, long]).server);
    const cell = page.getByRole("rowheader").last();
    await expect.element(cell).toBeVisible();

    const element = cell.element();
    await expect.element(element).not.toBeCutOff();
  });

  // An address of 21 Korean consonants, which every browser draws as one
  // character: 63 octets before the "@", the most that fit in the 64 RFC
  // 5321 allows (section 4.5.3.1.1), and enough to reach the middle of the
  // row's button.
  const unbreakable = member(5, `${"\u1100".repeat(21)}@example.com`);

  it("breaks a long address in a failure, which stays inside the dialog", async () => {
    // Given: as long a name before the "@" as RFC 5321 allows (section
    // 4.5.3.1.1).
    const long = member(6, `${"a".repeat(64)}@example.com`);
    const { server } = api([admin, long]);
    server.once("POST", "/api/v0/members/{id}/deactivate", serverFault);
    await open(server);
    await userEvent.click(inRow(long.email, "Deactivate"));

    // When
    await userEvent.click(dialog().getByRole("button", { name: "Deactivate" }));

    // Then
    const failure = dialog().getByText(/might not have been deactivated/);
    await expect.element(failure).toBeVisible();
    await expect.element(failure).toBeInside(dialog());
  });

  it.each([
    { row: "its own row", email: unbreakable.email },
    { row: "another row", email: jo.email },
  ])("leaves the button of $row free beside an address that cannot break", async ({ email }) => {
    // Given
    await open(api([admin, unbreakable, jo]).server, { width: narrowestWidth, height: 640 });

    // When: a click lands on the button's middle.
    await userEvent.click(inRow(email, "Deactivate"));

    // Then
    await expect.element(dialog().getByRole("heading")).toHaveTextContent(`Deactivate ${email}?`);
  });
});
