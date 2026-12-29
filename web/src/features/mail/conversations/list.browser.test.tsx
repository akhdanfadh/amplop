import { onlineManager } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent, type Locator } from "vite-plus/test/browser/context";
import { cleanup, render } from "vitest-browser-react";
import { showError, Toaster } from "@/components/ui/toast";
import { clearAccountData } from "@/api/account-data";
import { appRouter } from "@/test/app-router";
import { fakeClock, type Clock } from "@/test/clock";
import { middleOf } from "@/test/double-click";
import { focusRingCut } from "@/test/focus-ring";
import { boxOf } from "@/test/layout";
import { conversation, listedAccount, mailApi, type MailApi } from "@/test/mail-api";
import { pointTo } from "@/test/pointer";
import { held, noCopy, problem } from "@/test/server";
import { doubleTextSize } from "@/test/text-size";
import { themeColor } from "@/test/theme-color";
import { narrowestWidth, phoneSize, railSize } from "@/test/viewport";
import { checkingEveryMs, currentMail, refreshNewest } from "./mail-data";
import { repeatUntil, waitFor } from "@/test/wait";

const serverError = 500;

/**
 * open renders the app at address, the Inbox when left out,
 * over api, and returns its router and its query client.
 */
async function open(api: MailApi, address = "/mail/inbox") {
  const router = await appRouter(address, api.server);
  const client = router.options.context.queryClient;
  await render(<RouterProvider router={router} />);
  return { client, router };
}

/**
 * grid returns the conversation list.
 */
function grid() {
  return page.getByRole("grid", { name: "Conversations" });
}

/**
 * rowOf returns the row of the conversation whose subject is "Subject n".
 */
function rowOf(n: number) {
  return page.getByRole("row", { name: new RegExp(`Subject ${n},`) });
}

/**
 * toLastRow moves keyboard focus to the list's last loaded row, which
 * React Aria scrolls into view, as a member's End does; reaching it loads
 * the next page.
 */
async function toLastRow(): Promise<void> {
  if (!grid().element().contains(document.activeElement)) {
    const first = grid().getByRole("row").first().element();
    if (first instanceof HTMLElement) first.focus();
  }
  await userEvent.keyboard("{End}");
}

/**
 * askedNewCount reports whether api has received the list's first request
 * for how many conversations are newer, which the list sends once it has
 * an anchor.
 */
function askedNewCount(api: MailApi): boolean {
  return api.requests.some((r) => r.startsWith("/api/v0/conversations/new-count"));
}

/**
 * anchored waits until the list has asked how many conversations are
 * newer (askedNewCount).
 *
 * DESIGN: focus can reach the last row before the list's scroll handler
 * sets the anchor; mail refreshed in between would count as already shown.
 */
async function anchored(api: MailApi): Promise<void> {
  await waitFor(() => expect(askedNewCount(api)).toBe(true));
}

/**
 * toLastRowUntil moves to the last row, as toLastRow does, again until
 * reached passes.
 */
function toLastRowUntil(reached: () => void): Promise<void> {
  return repeatUntil(toLastRow, reached);
}

/**
 * everyPageShown waits until the list shows its last page. The list has its
 * end line in the page only then, in sight or not.
 */
async function everyPageShown(): Promise<void> {
  await expect
    .element(page.getByText("That's everything amplop has copied.", { exact: false }))
    .toBeInTheDocument();
}

/**
 * rounds moves clock on by 100 ms, times over, the page drawing after
 * each. A check that nothing more happens uses it: what follows a read's
 * answer takes the page's turn (the answer) and then the clock's
 * (TanStack Query's setTimeout(0)), so each move lets one more round of
 * it run, where one long move would let one.
 */
async function rounds(clock: Clock, times: number): Promise<void> {
  if (times === 0) return;
  await clock.advance(100);
  await rounds(clock, times - 1);
}

const one = [listedAccount(1, "ana@example.com")];

/**
 * inboxOf returns the API of an Inbox of count conversations, the newest
 * "Subject <count - 1>" and the oldest "Subject 0".
 */
function inboxOf(count: number): MailApi {
  return mailApi(
    Array.from({ length: count }, (_, n) => conversation(n)),
    one,
  );
}

/**
 * openOnFirstRow opens the Inbox of api with focus on its first row, and
 * returns its query client.
 */
async function openOnFirstRow(api: MailApi) {
  const { client } = await open(api);
  const first = rowOf(api.conversations.length - 1);
  await expect.element(first).toBeVisible();
  first.element().focus();
  return client;
}

/**
 * backAtTop waits until the list has scrolled back to its top.
 *
 * DESIGN: it waits for the scroll event, not for a row in sight or in focus:
 * the list's own scroll handler runs on it, and until then new mail waits
 * behind a button.
 */
function backAtTop(): Promise<void> {
  const box = grid().element();
  return new Promise((resolve) => {
    box.addEventListener("scroll", function scrolled() {
      if (box.scrollTop > 0) return;
      box.removeEventListener("scroll", scrolled);
      resolve();
    });
  });
}

/**
 * holdOlderPages keeps back api's answers with the pages after a list's first
 * one until what it returns is resolved.
 */
function holdOlderPages(api: MailApi) {
  const older = held();
  api.server.on("GET", "/api/v0/conversations", async ({ url }, earlier) => {
    if (url.searchParams.has("before")) await older.promise;
    return earlier();
  });
  return older;
}

const firstPageFailure = () =>
  page.getByRole("alert").filter({ hasText: "Couldn't load these conversations." });
const tryAgain = () => page.getByRole("button", { name: "Try again" });

/**
 * openFailing opens an Inbox, or address in it, whose every read fails, each
 * with a request code that says its number, "request-1" the first. reads counts
 * them, and its hold keeps back the answers from then on until resolved.
 * readAnotherPage has the page read another list, after which this one tries
 * again by itself.
 */
async function openFailing(address?: string) {
  const api = mailApi([conversation(1)], one);
  let answers = Promise.resolve();
  const reads = {
    asked: 0,
    hold: () => {
      const answer = held();
      answers = answer.promise;
      return answer;
    },
  };
  api.server.on("GET", "/api/v0/conversations", async () => {
    reads.asked++;
    const answer = problem(serverError);
    answer.headers.set("X-Request-ID", `request-${reads.asked}`);
    await answers;
    return answer;
  });
  const { client } = await open(api, address);
  const readAnotherPage = () =>
    client.query({
      queryKey: ["another list", reads.asked],
      queryFn: () => null,
      meta: { loadSubsetOptions: { limit: 1 } },
    });
  return { client, readAnotherPage, reads };
}

/**
 * openWithNew opens an Inbox of 60 conversations, scrolls down in it, and
 * lets one more come, and returns the button that offers it.
 */
async function openWithNew() {
  const api = mailApi(
    Array.from({ length: 60 }, (_, n) => conversation(n)),
    one,
  );
  const { client } = await open(api);
  await expect.element(page.getByRole("row", { name: /Subject 59,/ })).toBeVisible();
  await toLastRowUntil(() => expect(askedNewCount(api)).toBe(true));
  api.conversations.push(conversation(100));
  await refreshNewest(client);
  const button = page.getByRole("button", { name: "1 new conversation" });
  await expect.element(button).toBeVisible();
  return { api, client, button };
}

describe("ConversationList", () => {
  it("shows the row after the one the keyboard reaches at its own lower edge, with a toast showing", async () => {
    // Given
    const api = mailApi(
      Array.from({ length: 40 }, (_, n) => conversation(n)),
      one,
    );
    await open(api);
    await page.viewport(phoneSize.width, 400);
    const row = grid().getByRole("row").first();
    await expect.element(row).toBeVisible();
    showError("Couldn't archive the conversation");
    await expect.element(page.getByRole("alertdialog")).toBeVisible();
    const first = row.element();
    if (first instanceof HTMLElement) first.focus();

    // When
    await userEvent.keyboard("{ArrowDown}".repeat(8));

    // Then: the page makes no room for toasts; they step aside.
    await expect.element(page.getByRole("row", { name: /Subject 31,/ })).toHaveFocus();
    const reached = page.getByRole("row", { name: /Subject 31,/ });
    await expect.element(reached).toBeInside(grid());
    await expect.element(rowOf(30)).toLineUpWith(grid(), "bottom");
  });

  it("lists a place newest first and ends where the copied mail ends", async () => {
    const api = mailApi(
      Array.from({ length: 70 }, (_, n) => conversation(n)),
      one,
    );
    await open(api);
    await expect.element(page.getByRole("row", { name: /^Bo Tan, Subject 69,/ })).toBeVisible();
    const rows = grid().getByRole("row");
    await expect.element(rows.nth(0)).toHaveAccessibleName(/Subject 69/);
    await expect.element(rows.nth(1)).toHaveAccessibleName(/Subject 68/);

    const end = page.getByText("That's everything amplop has copied.", { exact: false });
    // The first page's last row loads the next page.
    await toLastRow();
    await everyPageShown();
    // The oldest is the last row once everything is loaded.
    const oldest = page.getByRole("row", { name: /Subject 0,/ });
    await toLastRow();
    await waitFor(() => expect(document.activeElement).toBe(oldest.element()));
    await expect.element(end).toBeInside(grid());
    // Every read was a page: none asked for the whole place.
    const reads = api.requests.filter((r) => r.startsWith("/api/v0/conversations?"));
    expect(reads.every((r) => r.includes("limit="))).toBe(true);
    expect(reads.some((r) => r.includes("before="))).toBe(true);
  });

  it("ends with its words close under the last row", async () => {
    await open(mailApi([conversation(1)], one));
    const words = page.getByText("That's everything amplop has copied.", { exact: false });
    await expect.element(words).toBeVisible();

    const row = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(words).toBeBelow(row);
    // Not touching it, and nearer than another row would be.
    const gap = boxOf(words).top - boxOf(row).bottom;
    expect(gap).toBeGreaterThan(0);
    expect(gap).toBeLessThan(boxOf(row).height);
  });

  it("keeps new mail behind a button while the member is scrolled down", async () => {
    const api = mailApi(
      Array.from({ length: 60 }, (_, n) => conversation(n)),
      one,
    );
    const { client } = await open(api);
    await expect.element(page.getByRole("row", { name: /Subject 59,/ })).toBeVisible();
    const last = page.getByRole("row", { name: /Subject 10,/ });
    // The first page's last row is the last until the next page shows.
    await toLastRowUntil(() => expect(document.activeElement).toBe(last.element()));
    await anchored(api);
    // The second page shows: before that, new rows would push the last ones out.
    await everyPageShown();
    api.conversations.push(conversation(100), conversation(101));
    await refreshNewest(client);

    const button = page.getByRole("button", { name: "2 new conversations" });
    await expect.element(button).toBeVisible();
    // The list stays where it was: the new ones wait above, undrawn.
    await expect.element(last).toBeVisible();
    expect(page.getByRole("row", { name: /Subject 101,/ }).query()).toBeNull();

    await userEvent.click(button);
    await expect.element(page.getByRole("row", { name: /Subject 101,/ })).toBeVisible();
    await expect.element(button).not.toBeInTheDocument();
  });

  it("shows new mail at once at the top of the list", async () => {
    const api = mailApi([conversation(1)], one);
    const { client } = await open(api);
    await expect.element(page.getByRole("row", { name: /Subject 1,/ })).toBeVisible();
    api.conversations.push(conversation(2));
    await refreshNewest(client);
    await expect.element(page.getByRole("row", { name: /Subject 2,/ })).toBeVisible();
    expect(page.getByRole("button", { name: /new conversation/ }).query()).toBeNull();
  });

  it("asks for a first account when there is none", async () => {
    await open(mailApi([], []));
    await expect
      .element(page.getByRole("heading", { name: "Connect your first account", level: 2 }))
      .toBeVisible();
    await expect.element(page.getByRole("link", { name: "Connect Gmail" })).toBeVisible();
  });

  it("says a place is empty, and that mail is still being copied", async () => {
    const syncing = listedAccount(1, "ana@example.com");
    syncing.sync.status = "running";
    await open(mailApi([], [syncing]));
    await expect.element(page.getByRole("heading", { name: "Nothing in Inbox" })).toBeVisible();
    await expect
      .element(page.getByText("Some accounts are still syncing.", { exact: false }))
      .toBeVisible();
  });

  it("names Spam's own empty state", async () => {
    await open(mailApi([conversation(1)], one), "/mail/spam");
    await expect.element(page.getByRole("heading", { name: "No spam" })).toBeVisible();
  });

  it("offers Try again when the first page fails", async () => {
    const api = mailApi([conversation(1)], one);
    api.failNext = serverError;
    await open(api);
    await expect.element(page.getByText("Couldn't load these conversations.")).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Try again" }));
    await expect.element(page.getByRole("row", { name: /Subject 1,/ })).toBeVisible();
  });

  it("reads a conversation ahead when the pointer rests on its row", async () => {
    const api = mailApi([conversation(1)], one);
    await open(api);
    const row = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(row).toBeVisible();
    pointTo(row.element());
    await waitFor(() =>
      expect(api.requests).toContain(`/api/v0/conversations/${conversation(1).id}`),
    );
  });

  it("names a starred conversation's row Starred", async () => {
    await open(mailApi([conversation(1, { starred: true })], one));
    await expect.element(page.getByRole("row", { name: /Subject 1, .*Starred/ })).toBeVisible();
  });

  it("lists several senders in order when the first one's name is right to left", async () => {
    const noor = { name: "نور الهدى", address: "noor@example.com" };
    const bo = { name: "Bo Tan", address: "bo@example.com" };
    await open(mailApi([conversation(1, { participants: [noor, bo] })], one));

    const row = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(row).toBeVisible();
    const names = [...row.element().querySelectorAll("bdi")];
    expect(names.map((name) => name.textContent)).toEqual(["نور", "Bo"]);
    // The line keeps the page's direction, so Bo stays after نور.
    await expect.element(names[0]).toBeLeftOf(names[1]);
  });

  it("rings each row in its account's colour and names the account when accounts mix", async () => {
    const api = mailApi(
      [conversation(1), conversation(2, { accountId: 2 })],
      [listedAccount(1, "ana@example.com"), listedAccount(2, "ana@work.example", 3)],
    );
    await open(api);
    await expect
      .element(page.getByRole("row", { name: /Subject 2, .*ana@work\.example$/ }))
      .toBeVisible();
    const ring = avatarRing(page.getByRole("row", { name: /Subject 2,/ }).element());
    expect(Number.parseFloat(ring.borderTopWidth)).toBeGreaterThan(0);
    expect(ring.borderTopColor).toBe(themeColor("account-3"));
    // The other account's ring is another colour.
    expect(
      avatarRing(page.getByRole("row", { name: /Subject 1,/ }).element()).borderTopColor,
    ).not.toBe(ring.borderTopColor);
  });

  it("adds an opened conversation to the history, and replaces it with the next", async () => {
    const { router } = await open(
      mailApi([conversation(1), conversation(2), conversation(3)], one),
    );
    const before = router.history.length;

    await userEvent.click(page.getByRole("row", { name: /Subject 1,/ }));
    await expect
      .poll(() => router.state.location.pathname)
      .toBe(`/mail/inbox/${conversation(1).id}`);
    expect(router.history.length).toBe(before + 1);
    // With one open, each next takes its place.
    await userEvent.click(page.getByRole("row", { name: /Subject 2,/ }));
    await expect
      .poll(() => router.state.location.pathname)
      .toBe(`/mail/inbox/${conversation(2).id}`);
    await userEvent.click(page.getByRole("row", { name: /Subject 3,/ }));
    await expect
      .poll(() => router.state.location.pathname)
      .toBe(`/mail/inbox/${conversation(3).id}`);
    expect(router.history.length).toBe(before + 1);
    router.history.back();
    await expect.poll(() => router.state.location.pathname).toBe("/mail/inbox");
  });

  it("goes back to the list from the last of two conversations opened at once", async () => {
    // Given
    const { router } = await open(mailApi([conversation(1), conversation(2)], one));
    const first = page.getByRole("row", { name: /Subject 1,/ });
    const second = page.getByRole("row", { name: /Subject 2,/ });
    await expect.element(first).toBeVisible();
    const before = router.history.length;

    // When: in one task, so the first has moved the address and nothing has drawn.
    for (const element of [first.element(), second.element()])
      if (element instanceof HTMLElement) element.click();

    // Then
    await expect.element(second).toHaveAttribute("aria-current", "page");
    expect(router.history.length).toBe(before + 1);
    expect(router.state.location.state.fromList).toBe(true);
    router.history.back();
    await expect.poll(() => router.state.location.pathname).toBe("/mail/inbox");
  });

  it("marks the conversation the reading pane shows", async () => {
    await open(
      mailApi([conversation(1), conversation(2)], one),
      `/mail/inbox/${conversation(1).id}`,
    );
    await expect
      .element(page.getByRole("row", { name: /Subject 1,/ }))
      .toHaveAttribute("aria-current", "page");
    await expect
      .element(page.getByRole("row", { name: /Subject 2,/ }))
      .not.toHaveAttribute("aria-current");
  });
});

/**
 * starOf returns the star button of the row named like name.
 */
function starOf(name: RegExp) {
  return page.getByRole("row", { name }).getByRole("button", { name: "Star" });
}

describe("one account's list", () => {
  const two = [listedAccount(1, "ana@example.com"), listedAccount(2, "ana@work.example", 3)];

  it("shows only that account's mail, without rings", async () => {
    await open(
      mailApi([conversation(1), conversation(2, { accountId: 2 })], two),
      "/mail/inbox?account=2",
    );
    const row = page.getByRole("row", { name: /Subject 2,/ });
    await expect.element(row).toBeVisible();
    expect(page.getByRole("row", { name: /Subject 1,/ }).query()).toBeNull();
    // The heading names the account, so its rows don't.
    expect(row.element().getAttribute("aria-label")).not.toContain("ana@work.example");
    // The avatar keeps its hairline edge, in no account's colour.
    const ring = avatarRing(row.element());
    expect(ring.borderTopColor).not.toBe(themeColor("account-3"));
  });

  it("names the place when its list is empty, and the account still syncing", async () => {
    const syncing = listedAccount(2, "ana@work.example", 3);
    syncing.sync.status = "running";
    await open(mailApi([conversation(1)], [two[0], syncing]), "/mail/inbox?account=2");
    await expect.element(page.getByRole("heading", { name: "Nothing in Inbox" })).toBeVisible();
    await expect
      .element(page.getByText("ana@work.example is still syncing.", { exact: false }))
      .toBeVisible();
  });
});

describe("the list's rows", () => {
  it("follow a text size changed while the list is open", async () => {
    const api = mailApi([conversation(1), conversation(2)], one);
    await open(api);
    const row = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(row).toBeVisible();
    const usual = boxOf(row).height;
    doubleTextSize();
    await expect.poll(() => boxOf(row).height).toBeCloseTo(2 * usual, 0);
  });

  it("fit their text at a larger text size, set before the list opens", async () => {
    doubleTextSize();
    await open(mailApi([conversation(1)], one));
    const row = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(row).toBeVisible();

    for (const text of ["Bo Tan", "Subject 1", "Preview 1"])
      // oxlint-disable-next-line no-await-in-loop -- one line of the row at a time.
      await expect.element(row.getByText(text, { exact: true })).toBeInside(row);
  });
});

describe("the row's star", () => {
  it("shows on every row, and stars the conversation at Gmail", async () => {
    const api = mailApi([conversation(1), conversation(2, { starred: true })], one);
    await open(api);
    // At rest: the pointer off every row, wherever an earlier test left it.
    await userEvent.hover(page.getByRole("heading", { level: 1 }));
    const star = starOf(/^Bo Tan, Subject 1,/);
    await expect.element(star).toBeVisible();
    await expect.element(star).toHaveStyle("opacity: 1");
    await expect.element(starOf(/^Bo Tan, Subject 2,/)).toHaveStyle("opacity: 1");

    await userEvent.click(star);
    await expect.element(star).toHaveAttribute("aria-pressed", "true");
    expect(api.actions).toEqual([{ action: "star", ids: [conversation(1).id] }]);
    await expect.element(page.getByRole("row", { name: /Subject 1, .*Starred/ })).toBeVisible();
  });

  it("is reached from its row with the arrow keys, ← going straight to it", async () => {
    const api = mailApi([conversation(1)], one);
    await open(api);
    const row = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(row).toBeVisible();
    row.element().focus();
    await userEvent.keyboard("{ArrowLeft}");
    const star = starOf(/Subject 1,/);
    await expect.element(star).toHaveFocus();
    await userEvent.keyboard(" ");
    await expect.element(star).toHaveAttribute("aria-pressed", "true");
  });

  it("goes back and says why when Gmail refuses", async () => {
    const api = mailApi([conversation(1)], one);
    api.refuse[conversation(1).id] = "failed";
    await open(api);
    const row = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(row).toBeVisible();
    await userEvent.click(starOf(/Subject 1,/));
    await expect.element(page.getByText("Couldn't star the conversation")).toBeVisible();
    await expect.element(page.getByText("Gmail didn't answer. Try again.")).toBeVisible();
    await expect.element(starOf(/Subject 1,/)).toHaveAttribute("aria-pressed", "false");
  });

  it("removes a conversation Gmail no longer has, as the reading pane's actions do", async () => {
    const api = mailApi([conversation(2), conversation(1)], one);
    api.refuse[conversation(1).id] = "not-found";
    await open(api);
    await expect.element(page.getByRole("row", { name: /Subject 1,/ })).toBeVisible();
    // Gone at Gmail, and from amplop's lists once its poll noticed.
    api.conversations = [conversation(2)];

    await userEvent.click(starOf(/Subject 1,/));

    await expect.element(page.getByText("It's no longer in Gmail.")).toBeVisible();
    await expect.element(page.getByRole("row", { name: /Subject 1,/ })).not.toBeInTheDocument();
    expect(page.getByRole("button", { name: "Undo" }).query()).toBeNull();
  });

  it("goes back when the request fails", async () => {
    const api = mailApi([conversation(1, { starred: true })], one);
    api.failAction = serverError;
    await open(api);
    await userEvent.click(starOf(/Subject 1,/));
    await expect.element(page.getByText("Couldn't remove the star")).toBeVisible();
    await expect.element(starOf(/Subject 1,/)).toHaveAttribute("aria-pressed", "true");
  });
});

/**
 * readAndUnread returns an API listing an unread conversation, 1, above a
 * read one, 2.
 */
function readAndUnread() {
  return mailApi([conversation(1, { unread: true }), conversation(2)], one);
}

/**
 * subjectStyle returns the computed style of conversation n's subject text.
 */
function subjectStyle(n: number) {
  return getComputedStyle(page.getByText(`Subject ${n}`, { exact: true }).element());
}

/**
 * avatarRing returns the computed style of the edge drawn on row's avatar,
 * which is its account's ring when accounts mix.
 */
function avatarRing(row: Element): CSSStyleDeclaration {
  // The avatar has no role or name: it repeats the sender the row names.
  const avatar = row.querySelector('[data-slot="avatar"]');
  if (!avatar) throw new Error("the row has no avatar");
  return getComputedStyle(avatar, "::after");
}

/**
 * bar returns the computed style of row's edge mark.
 */
function bar(row: Element) {
  return getComputedStyle(row, "::before");
}

/**
 * rowActions returns the hovered-row actions of the row named like name.
 */
function rowActions(name: RegExp): HTMLElement {
  const row = page.getByRole("row", { name }).element();
  const actions = row.querySelector<HTMLElement>("[data-slot=row-actions]");
  if (!actions) throw new Error("the row has no actions");
  return actions;
}

/**
 * fillOf returns row's fill once no colour in it fades any more.
 */
async function fillOf(row: Locator): Promise<string> {
  await expect.poll(() => row.element().getAnimations({ subtree: true })).toEqual([]);
  return getComputedStyle(row.element()).backgroundColor;
}

/**
 * expectOnFillOf expects row's actions on its own fill, once both faded in.
 */
async function expectOnFillOf(row: Locator, actions: HTMLElement): Promise<void> {
  await expect.element(row).not.toHaveStyle("background-color: transparent");
  const fill = await fillOf(row);
  expect(actions).toHaveStyle(`background-color: ${fill}`);
}

describe("the open row", () => {
  it("looks like no other, a hovered one neither", async () => {
    // Given
    const { id } = conversation(1);
    await open(mailApi([conversation(1), conversation(2)], one), `/mail/inbox/${id}`);
    const opened = page.getByRole("row", { name: /Subject 1,/ });
    const hovered = page.getByRole("row", { name: /Subject 2,/ });

    // When
    await userEvent.unhover(hovered);
    await userEvent.hover(hovered);

    // Then
    await expect.element(hovered).not.toHaveStyle("background-color: transparent");
    await expect.poll(() => hovered.element().getAnimations()).toEqual([]);
    const { backgroundColor } = getComputedStyle(opened.element());
    expect(backgroundColor).not.toBe(getComputedStyle(hovered.element()).backgroundColor);
    expect(backgroundColor).not.toBe(getComputedStyle(document.body).backgroundColor);
    expect(opened).not.toHaveStyle("background-color: transparent");
  });
});

describe("a hovered row's actions", () => {
  it("show over the date only while the row is hovered, on the row's own fill", async () => {
    await open(mailApi([conversation(1), conversation(2)], one));
    const row = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(row).toBeVisible();
    // At rest: the pointer off every row, wherever an earlier test left it.
    await userEvent.hover(page.getByRole("heading", { level: 1 }));
    expect(rowActions(/Subject 1,/)).toHaveStyle("opacity: 0");
    expect(rowActions(/Subject 1,/)).toHaveStyle("pointer-events: none");

    await userEvent.hover(row);
    await expect.element(rowActions(/Subject 1,/)).toHaveStyle("opacity: 1");
    expect(rowActions(/Subject 2,/)).toHaveStyle("opacity: 0");
    // The toolbar's, but the star the row already has, and Report spam.
    const names = [...row.element().querySelectorAll("button")].map((b) => b.ariaLabel);
    expect(names).toEqual(["Archive", "Delete", "Mark unread", "Star"]);
    await expectOnFillOf(row, rowActions(/Subject 1,/));
  });

  it("are on the open row's fill there, which stays its own", async () => {
    // Given
    await open(mailApi([conversation(1)], one), `/mail/inbox/${conversation(1).id}`);
    const row = page.getByRole("row", { name: /Subject 1,/ });
    await userEvent.unhover(row);
    await expect.element(rowActions(/Subject 1,/)).toHaveStyle("opacity: 0");
    const atRest = await fillOf(row);

    // When
    await userEvent.hover(row);

    // Then
    await expect.element(rowActions(/Subject 1,/)).toHaveStyle("opacity: 1");
    expect(await fillOf(row)).toBe(atRest);
    await expectOnFillOf(row, rowActions(/Subject 1,/));
  });

  it("are in the row's arrow-key path, showing while one has keyboard focus", async () => {
    await open(mailApi([conversation(1, { unread: true })], one));
    const row = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(row).toBeVisible();
    await userEvent.hover(page.getByRole("heading", { level: 1 }));
    row.element().focus();
    // Focus on the row keeps its date.
    expect(rowActions(/Subject 1,/)).toHaveStyle("opacity: 0");
    await userEvent.keyboard("{ArrowRight}");
    await expect.element(row.getByRole("button", { name: "Archive" })).toHaveFocus();
    expect(rowActions(/Subject 1,/)).toHaveStyle("opacity: 1");
    await userEvent.keyboard("{ArrowRight}");
    await expect.element(row.getByRole("button", { name: "Delete" })).toHaveFocus();
    await userEvent.keyboard("{ArrowRight}");
    await expect.element(row.getByRole("button", { name: "Mark read" })).toHaveFocus();
    await userEvent.keyboard("{ArrowRight}");
    await expect.element(starOf(/Subject 1,/)).toHaveFocus();
  });

  it("archive a row with an Undo, focus going to the row that took its place", async () => {
    const api = mailApi([conversation(1), conversation(2), conversation(3)], one);
    await open(api);
    const row = page.getByRole("row", { name: /Subject 2,/ });
    await userEvent.unhover(row);
    await userEvent.hover(row);
    await userEvent.click(row.getByRole("button", { name: "Archive" }));
    await expect.element(row).not.toBeInTheDocument();
    expect(api.actions).toEqual([{ action: "archive", ids: [conversation(2).id] }]);
    await expect.element(page.getByRole("button", { name: "Undo" })).toBeVisible();
    await expect.element(page.getByRole("row", { name: /Subject 1,/ })).toHaveFocus();
  });

  it("take the open conversation's row back to the list, as the toolbar does", async () => {
    const api = mailApi([conversation(1), conversation(2)], one);
    const { router } = await open(api, `/mail/inbox/${conversation(2).id}`);
    const row = page.getByRole("row", { name: /Subject 2,/ });
    await userEvent.unhover(row);
    await userEvent.hover(row);
    await userEvent.click(row.getByRole("button", { name: "Archive" }));
    await expect.poll(() => router.state.location.pathname).toBe("/mail/inbox");
    await expect.element(page.getByRole("row", { name: /Subject 1,/ })).toHaveFocus();
  });

  it("take the open row back to the list after Mark unread, focus staying on the button", async () => {
    const api = mailApi([conversation(1), conversation(2)], one);
    const { router } = await open(api, `/mail/inbox/${conversation(2).id}`);
    const row = page.getByRole("row", { name: /Subject 2,/ });
    await userEvent.unhover(row);
    await userEvent.hover(row);
    await userEvent.click(row.getByRole("button", { name: "Mark unread" }));
    await expect.poll(() => router.state.location.pathname).toBe("/mail/inbox");
    expect(api.actions).toEqual([{ action: "unread", ids: [conversation(2).id] }]);
    // Read, the row now offers the other action from the same button.
    await expect.element(row.getByRole("button", { name: "Mark read" })).toHaveFocus();
  });

  it("know a row opened after the list drew it as the open one", async () => {
    const api = mailApi([conversation(1), conversation(2)], one);
    const { router } = await open(api);
    const row = page.getByRole("row", { name: /Subject 2,/ });
    // React Aria keeps a drawn row, and the callbacks it was drawn with.
    await userEvent.click(row);
    await expect
      .poll(() => router.state.location.pathname)
      .toBe(`/mail/inbox/${conversation(2).id}`);
    await expect.element(row).toHaveAttribute("aria-current", "page");
    await userEvent.unhover(row);
    await userEvent.hover(row);
    await userEvent.click(row.getByRole("button", { name: "Mark unread" }));
    await expect.poll(() => router.state.location.pathname).toBe("/mail/inbox");
    expect(api.actions).toEqual([{ action: "unread", ids: [conversation(2).id] }]);
  });

  it("keep a mark on a row that is not open in place, its button keeping focus", async () => {
    const api = mailApi([conversation(1, { unread: true })], one);
    const { router } = await open(api);
    const row = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(row).toBeVisible();
    row.element().focus();
    await userEvent.keyboard("{ArrowRight}{ArrowRight}{ArrowRight}");
    await userEvent.keyboard("{Enter}");
    // One slot, so focus stays as its action turns to Mark unread.
    await expect.element(row.getByRole("button", { name: "Mark unread" })).toHaveFocus();
    expect(api.actions).toEqual([{ action: "read", ids: [conversation(1).id] }]);
    expect(router.state.location.pathname).toBe("/mail/inbox");
  });

  it("act once on a double click, whatever the first click put under the pointer", async () => {
    // Given
    const api = mailApi([conversation(1), conversation(2), conversation(3)], one);
    const { router } = await open(api);
    const row = page.getByRole("row", { name: /Subject 2,/ });
    await userEvent.unhover(row);
    await userEvent.hover(row);

    // When: the second click lands on the row that slid into its place.
    await userEvent.dblClick(row.getByRole("button", { name: "Archive" }));

    // Then
    await expect.element(row).not.toBeInTheDocument();
    expect(api.actions).toEqual([{ action: "archive", ids: [conversation(2).id] }]);
    expect(router.state.location.pathname).toBe("/mail/inbox");
  });

  it("act on no double click that begins with a menu open, which hides them", async () => {
    // Given
    const api = mailApi([conversation(1), conversation(2)], one);
    const { router } = await open(api);
    const row = page.getByRole("row", { name: /Subject 2,/ });
    await userEvent.unhover(row);
    await userEvent.hover(row);
    const archive = row.getByRole("button", { name: "Archive" }).element();
    const member = page.getByRole("button", { name: "ana@example.com", exact: true });
    await userEvent.click(member);
    await expect.element(member).toHaveAttribute("aria-expanded", "true");

    // When: the first click closes the menu, which shows the buttons, and the
    // second lands on one. It is sent by hand, once the row shows them, which
    // a real double click may not wait for.
    await userEvent.click(document.documentElement, { position: middleOf(archive), force: true });
    await expect.element(row).toHaveAttribute("data-hovered", "true");
    const second = { bubbles: true, cancelable: true, pointerType: "mouse", detail: 2 };
    for (const type of ["pointerdown", "pointerup", "click"]) {
      archive.dispatchEvent(new PointerEvent(type, second));
    }

    // Then
    await expect.element(member).toHaveAttribute("aria-expanded", "false");
    expect(api.actions).toEqual([]);
    expect(router.state.location.pathname).toBe("/mail/inbox");
  });

  it("act once on a double click on a button that turns into its opposite", async () => {
    // Given
    const api = mailApi([conversation(1)], one);
    await open(api);
    const row = page.getByRole("row", { name: /Subject 1,/ });
    await userEvent.unhover(row);
    await userEvent.hover(row);

    // When
    await userEvent.dblClick(row.getByRole("button", { name: "Mark unread" }));

    // Then
    await expect.element(row.getByRole("button", { name: "Mark read" })).toBeInTheDocument();
    expect(api.actions).toEqual([{ action: "unread", ids: [conversation(1).id] }]);
  });

  it("are left out of a row too narrow for them, e.g. at twice the text size", async () => {
    await open(mailApi([conversation(1)], one));
    const row = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(row).toBeVisible();
    document.documentElement.style.fontSize = "32px";
    try {
      // The list's 373 px at 1440 is under 16rem at 32 px text.
      await expect.element(rowActions(/Subject 1,/)).toHaveStyle("display: none");
      row.element().focus();
      await userEvent.keyboard("{ArrowRight}");
      await expect.element(starOf(/Subject 1,/)).toHaveFocus();
    } finally {
      document.documentElement.style.fontSize = "";
    }
    await expect.element(rowActions(/Subject 1,/)).toHaveStyle("display: flex");
  });

  it("are left out while the list is picking", async () => {
    await open(mailApi([conversation(1), conversation(2)], one));
    const row = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(row).toBeVisible();
    row.element().focus();
    await userEvent.keyboard(" ");
    await expect.element(row).toHaveAttribute("aria-selected", "true");
    expect(document.querySelector("[data-slot=row-actions]")).toBeNull();
  });
});

describe("an unread row", () => {
  it("stands out by weight, a bar at its edge, and a read row's quieter text", async () => {
    await open(readAndUnread());
    const unread = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(unread).toBeVisible();
    const read = page.getByRole("row", { name: /Subject 2,/ }).element();

    expect(Number(subjectStyle(1).fontWeight)).toBeGreaterThan(Number(subjectStyle(2).fontWeight));
    expect(subjectStyle(2).color).not.toBe(subjectStyle(1).color);
    expect(bar(unread.element()).content).not.toBe("none");
    expect(Number.parseFloat(bar(unread.element()).width)).toBeGreaterThan(0);
    expect(bar(unread.element()).backgroundColor).not.toBe(
      getComputedStyle(unread.element()).backgroundColor,
    );
    expect(bar(read).content).toBe("none");
  });
});

describe("the Inbox chip", () => {
  it("marks a conversation still in the Inbox outside the Inbox, e.g. in All mail", async () => {
    await open(mailApi([conversation(1), conversation(2, { inbox: false })], one), "/mail/all");

    const inbox = page.getByRole("row", { name: /Subject 1, .*In Inbox/ });
    await expect.element(inbox).toBeVisible();
    await expect.element(inbox.getByText("Inbox", { exact: true })).toBeVisible();
    const archived = page.getByRole("row", { name: /Subject 2,/ });
    expect(archived.element().getAttribute("aria-label")).not.toContain("In Inbox");
    expect(archived.getByText("Inbox", { exact: true }).query()).toBeNull();
  });

  it("keeps its shape on a hovered row, whose surface is its own fill", async () => {
    await open(mailApi([conversation(1)], one), "/mail/all");
    const row = page.getByRole("row", { name: /Subject 1, .*In Inbox/ });
    const chip = row.getByText("Inbox", { exact: true });
    await expect.element(chip).toBeVisible();

    // From off the row: a pointer an earlier test left where this row now
    // is enters it without moving, which reports no hover.
    await userEvent.unhover(row);
    await expect.element(row).toHaveStyle("background-color: transparent");
    await userEvent.hover(row);
    // The hover shows as the row's own fill, once it has faded in.
    await expect.element(row).not.toHaveStyle("background-color: transparent");
    await expect.poll(() => row.element().getAnimations()).toEqual([]);
    // The chip, around its name.
    const badge = chip.element().closest("[data-slot=badge]")!;
    expect(getComputedStyle(badge).backgroundColor).not.toBe(
      getComputedStyle(row.element()).backgroundColor,
    );
  });

  it("marks nothing in the Inbox, where every row is", async () => {
    await open(mailApi([conversation(1)], one));

    const row = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(row).toBeVisible();
    expect(row.element().getAttribute("aria-label")).not.toContain("In Inbox");
    expect(row.getByText("Inbox", { exact: true }).query()).toBeNull();
  });
});

describe("the list's failures", () => {
  it("keeps its rows and stops when an older page fails, then tries again", async () => {
    const clock = fakeClock();
    const api = mailApi(
      Array.from({ length: 300 }, (_, n) => conversation(n)),
      one,
    );
    await open(api);
    await expect.element(page.getByRole("row", { name: /Subject 299,/ })).toBeVisible();
    api.failOlder = serverError;
    const before = api.requests.length;
    const failed = page
      .getByRole("alert")
      .filter({ hasText: "Couldn't load older conversations." });
    await toLastRowUntil(() => expect(failed.query()).not.toBeNull());
    await expect.element(failed).toBeVisible();
    await rounds(clock, 15);
    // No storm: the failed page, not a read of the whole place.
    const reads = api.requests.slice(before).filter((r) => r.startsWith("/api/v0/conversations?"));
    expect(reads.length).toBeLessThanOrEqual(2);
    expect(reads.every((r) => r.includes("before="))).toBe(true);
    // The rows already loaded stay, down to the last one.
    await expect.element(page.getByRole("row", { name: /Subject 250,/ })).toBeVisible();

    api.failOlder = undefined;
    await userEvent.click(page.getByRole("button", { name: "Try again" }));
    await expect.element(failed).not.toBeInTheDocument();
    // The member's place in the list stays, and the older rows follow it.
    await expect.element(page.getByRole("row", { name: /Subject 250,/ })).toBeVisible();
    await toLastRowUntil(() =>
      expect(page.getByRole("row", { name: /Subject 200,/ }).query()).not.toBeNull(),
    );
  });

  it("leaves the words beside Try again where they are as it reads an older page again", async () => {
    // Given
    const api = mailApi(
      Array.from({ length: 300 }, (_, n) => conversation(n)),
      one,
    );
    await open(api);
    api.failOlder = serverError;
    const words = page.getByText("Couldn't load older conversations.");
    await toLastRowUntil(() => expect(words.query()).not.toBeNull());
    const { width } = boxOf(words);
    const read = held();
    api.server.on("GET", "/api/v0/conversations", async (_, earlier) => {
      await read.promise;
      return earlier();
    });

    // When
    await userEvent.click(page.getByRole("button", { name: "Try again" }));

    // Then
    await expect.element(page.getByRole("button", { name: "Trying again..." })).toBeVisible();
    expect(boxOf(words).width).toBe(width);
    read.resolve();
  });

  it("keeps its rows when a refresh finds the session ended", async () => {
    const clock = fakeClock();
    const api = mailApi([conversation(1)], one);
    // A new message with something typed is work the page holds, so the
    // session-end rule keeps the page instead of opening sign-in.
    const { client } = await open(api, "/compose");
    const row = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(row).toBeVisible();
    await userEvent.type(page.getByRole("textbox", { name: "Subject" }), "Lunch");
    api.signedOut = true;

    await refreshNewest(client);

    // The session-end rule answers with a banner over the page kept to
    // copy from: the rows stay to copy from too.
    await expect.element(page.getByRole("region", { name: "Signed out" })).toBeVisible();
    await rounds(clock, 3);
    await expect.element(row).toBeVisible();
  });

  it("keeps its rows and says since when after a refresh fails", async () => {
    const api = mailApi([conversation(1)], one);
    const { client } = await open(api);
    const row = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(row).toBeVisible();
    api.failNext = serverError;
    await refreshNewest(client);
    await expect
      .element(page.getByRole("status").filter({ hasText: "Couldn't refresh." }))
      .toBeVisible();
    await expect.element(row).toBeVisible();
  });

  it("loads a first page that failed at the next check for new mail, with no press", async () => {
    // Given
    const api = mailApi([conversation(1)], one);
    let answers = false;
    api.server.on("GET", "/api/v0/conversations", (_, earlier) => (answers ? earlier() : noCopy()));
    const { client } = await open(api);
    await expect.element(firstPageFailure()).toBeVisible();

    // When amplop answers again as the newest page is refreshed, as at each poll.
    answers = true;
    await refreshNewest(client);

    // Then
    await expect.element(page.getByRole("row", { name: /Subject 1,/ })).toBeVisible();
    await expect.element(firstPageFailure()).not.toBeInTheDocument();
  });

  it("reads only the newest page at each refresh while an older page fails", async () => {
    // Given rows shown, and an older page that failed.
    const clock = fakeClock();
    const api = mailApi(
      Array.from({ length: 300 }, (_, n) => conversation(n)),
      one,
    );
    const { client } = await open(api);
    await expect.element(page.getByRole("row", { name: /Subject 299,/ })).toBeVisible();
    api.failOlder = serverError;
    const failed = page
      .getByRole("alert")
      .filter({ hasText: "Couldn't load older conversations." });
    await toLastRowUntil(() => expect(failed.query()).not.toBeNull());
    await rounds(clock, 15);
    const before = api.requests.length;

    // When the newest page is refreshed, as at each poll.
    for (let polls = 0; polls < 4; polls++) {
      // oxlint-disable-next-line eslint/no-await-in-loop -- one refresh at a time.
      await refreshNewest(client);
      // oxlint-disable-next-line eslint/no-await-in-loop -- as above.
      await rounds(clock, 3);
    }

    // Then each read one page, and the failure still waits for a press.
    const reads = api.requests.slice(before).filter((r) => r.startsWith("/api/v0/conversations?"));
    expect(reads).toHaveLength(4);
    await expect.element(failed).toBeVisible();
  });

  it("changes nothing on the page while a failed first page tries again by itself", async () => {
    // Given
    const clock = fakeClock();
    const { readAnotherPage, reads } = await openFailing();
    await expect.element(firstPageFailure()).toMatchTextContent("request-1");

    // When
    const answer = reads.hold();
    await readAnotherPage();
    await waitFor(() => expect(reads.asked).toBe(2));

    // Then, while that try runs and after it failed with a code of its own.
    await expect.element(tryAgain()).toBeVisible();
    answer.resolve();
    await rounds(clock, 3);
    await expect.element(tryAgain()).toBeVisible();
    await expect.element(firstPageFailure()).toMatchTextContent("request-1");
  });

  it("shows the try of a failed first page once the member presses Try again", async () => {
    // Given the list's own try on its way.
    fakeClock();
    const { readAnotherPage, reads } = await openFailing();
    await expect.element(firstPageFailure()).toMatchTextContent("request-1");
    const answer = reads.hold();
    await readAnotherPage();
    await waitFor(() => expect(reads.asked).toBe(2));

    // When
    await userEvent.click(tryAgain());

    // Then that try shows, and how it failed, with no second one beside it.
    await expect.element(page.getByRole("button", { name: "Trying again..." })).toBeVisible();
    answer.resolve();
    await expect.element(firstPageFailure()).toMatchTextContent("request-2");
    expect(reads.asked).toBe(2);
  });
});

describe("a failed first page beside other reads", () => {
  it("still says Trying again... after a press, as another list is read", async () => {
    // Given
    const clock = fakeClock();
    const { readAnotherPage, reads } = await openFailing();
    await expect.element(firstPageFailure()).toBeVisible();
    const answer = reads.hold();
    await userEvent.click(tryAgain());
    const running = page.getByRole("button", { name: "Trying again..." });
    await expect.element(running).toBeVisible();

    // When
    await readAnotherPage();
    await rounds(clock, 3);

    // Then
    await expect.element(running).toBeVisible();
    answer.resolve();
    await expect.element(tryAgain()).toBeVisible();
  });

  it("starts no try of its own when only the open conversation was read", async () => {
    // Given a conversation open beside the failure.
    const clock = fakeClock();
    const row = conversation(1);
    const { client, reads } = await openFailing(`/mail/inbox/${row.id}`);
    await expect.element(firstPageFailure()).toBeVisible();
    await expect.element(page.getByRole("heading", { name: "Subject 1" })).toBeVisible();
    await rounds(clock, 3);
    const before = reads.asked;

    // When the pages open are refreshed, as at each poll.
    await refreshNewest(client);
    await rounds(clock, 3);

    // Then the list's newest page was read by the poll alone.
    expect(reads.asked).toBe(before + 1);
  });
});

describe("the list's order and refreshes", () => {
  it("lists tied dates across a page's end in the server's order", async () => {
    // Groups of seven on one date, some with a fraction Go would write
    // shorter ("...:00.5Z"), so text order is not time order.
    const rows = Array.from({ length: 70 }, (_, n) =>
      conversation(n, {
        date: `2026-11-13T08:${String(Math.floor(n / 7)).padStart(2, "0")}:00${n % 7 === 0 ? ".5" : ""}Z`,
      }),
    );
    await open(mailApi(rows, one));
    await expect.element(grid()).toBeVisible();
    const expected = rows
      .map((row) => ({ subject: row.subject, date: Date.parse(row.date), id: row.id }))
      // oxlint-disable-next-line unicorn/no-array-sort -- a new array; tsconfig's lib has no toSorted.
      .sort((a, b) => b.date - a.date || (a.id < b.id ? 1 : -1))
      .map((row) => row.subject);
    const first = grid().getByRole("row").first().element();
    if (first instanceof HTMLElement) first.focus();
    const seen: string[] = [];
    for (const subject of expected) {
      // oxlint-disable-next-line eslint/no-await-in-loop -- one row at a time, as the member moves.
      await waitFor(() => {
        const label = document.activeElement?.getAttribute("aria-label") ?? "";
        expect(label).toContain(`${subject},`);
      });
      seen.push(subject);
      // oxlint-disable-next-line eslint/no-await-in-loop -- one row at a time.
      await userEvent.keyboard("{ArrowDown}");
    }
    expect(seen).toEqual(expected);
    // 70 key presses, each waiting for its row: slow on a busy machine.
  }, 60_000);

  it("refreshes only the newest page", async () => {
    const api = mailApi(
      Array.from({ length: 200 }, (_, n) => conversation(n)),
      one,
    );
    const { client } = await open(api);
    await expect.element(page.getByRole("row", { name: /Subject 199,/ })).toBeVisible();
    // Two older pages. End again until each is asked for: an End before a
    // page's rows are drawn stays on the last row and asks for nothing.
    const older = () => api.requests.filter((r) => r.includes("before=")).length;
    for (const pages of [1, 2]) {
      // oxlint-disable-next-line eslint/no-await-in-loop -- one page at a time.
      await toLastRowUntil(() => expect(older()).toBeGreaterThanOrEqual(pages));
    }
    const before = api.requests.length;
    const paged = new Set(api.requests.filter((r) => r.includes("before=")));
    await refreshNewest(client);
    // The list may still be asking for a further page meanwhile; the
    // refresh reads the newest page and none of the older ones again.
    const reads = api.requests.slice(before).filter((r) => r.startsWith("/api/v0/conversations?"));
    expect(reads.filter((r) => !r.includes("before="))).toHaveLength(1);
    expect(reads.filter((r) => paged.has(r))).toEqual([]);
  });

  it("keeps the first row in place when one above it moves to the top", async () => {
    const api = mailApi(
      Array.from({ length: 60 }, (_, n) => conversation(n)),
      one,
    );
    const { client } = await open(api);
    await expect.element(page.getByRole("row", { name: /Subject 59,/ })).toBeVisible();
    await toLastRowUntil(() => expect(askedNewCount(api)).toBe(true));
    // The second page shows: before that, new rows would push the last ones out.
    await everyPageShown();
    const box = grid().element();
    const top = box.getBoundingClientRect().top + 4;
    const atTop = () =>
      grid()
        .getByRole("row")
        .elements()
        // By the rows' boxes: React Aria turns the rows' pointer events off
        // for 300 ms after the list scrolls, and elementFromPoint skips them.
        .find((row) => {
          const { top: rowTop, bottom } = row.getBoundingClientRect();
          return rowTop <= top && bottom > top;
        })
        ?.getAttribute("aria-label");
    const shown = atTop();
    // A reply to Subject 40, above the screen: it becomes the newest.
    const replied = api.conversations.find((c) => c.subject === "Subject 40");
    if (replied) replied.date = new Date(Date.UTC(2026, 10, 13, 9, 30)).toISOString();
    await refreshNewest(client);
    await waitFor(() =>
      expect(page.getByRole("button", { name: /new conversation/ }).query()).not.toBeNull(),
    );
    expect(atTop()).toBe(shown);
  });

  it("says it shows the new conversations while it reads them, then puts focus on the newest row", async () => {
    // Given
    const { api, button } = await openWithNew();
    const read = held();
    api.server.on("GET", "/api/v0/conversations", async (_, earlier) => {
      await read.promise;
      return earlier();
    });
    button.element().focus();

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    const showing = page.getByRole("button", { name: "Showing..." });
    await expect.element(showing).toHaveFocus();
    expect(page.getByRole("row", { name: /Subject 100,/ }).query()).toBeNull();
    read.resolve();
    await expect.element(page.getByRole("row", { name: /Subject 100,/ })).toHaveFocus();
    await expect.element(showing).not.toBeInTheDocument();
  });

  it("offers new conversations again after a read for them failed", async () => {
    // Given
    const { api, button } = await openWithNew();
    const read = held();
    api.server.on("GET", "/api/v0/conversations", async () => {
      await read.promise;
      return problem(serverError);
    });
    await userEvent.click(button);
    const showing = page.getByRole("button", { name: "Showing..." });
    await expect.element(showing).toBeVisible();

    // When
    read.resolve();

    // Then: the list shows what it had read, and counts the next one.
    await expect.element(page.getByRole("row", { name: /Subject 100,/ })).toBeVisible();
    await expect.element(showing).not.toBeInTheDocument();
    api.conversations.push(conversation(101));
    await toLastRowUntil(() => expect(button.query()).not.toBeNull());
  });

  it("shows the new conversations it has at once while offline", async () => {
    // Given
    const { button } = await openWithNew();
    onlineManager.setOnline(false);

    // When
    await userEvent.click(button);

    // Then
    await expect.element(page.getByRole("row", { name: /Subject 100,/ })).toBeVisible();
    await expect.element(button).not.toBeInTheDocument();
  });

  it("keeps its new conversations button inside the list in the narrowest window with large text", async () => {
    // Given
    await page.viewport(narrowestWidth, railSize.height);
    doubleTextSize();
    const { api, button } = await openWithNew();
    const read = held();
    api.server.on("GET", "/api/v0/conversations", async (_, earlier) => {
      await read.promise;
      return earlier();
    });

    // With room at both sides for its focus ring.
    await expect.element(button).toBeInside(grid());
    button.element().focus();
    await userEvent.keyboard("{Shift}");
    expect(focusRingCut(button.element())).toBeUndefined();
    const [list, atRest] = [boxOf(grid()), boxOf(button)];

    // When
    await userEvent.click(button);

    // Then
    const showing = page.getByRole("button", { name: "Showing..." });
    await expect.element(showing).toBeVisible();
    expect(boxOf(grid()).top).toBeCloseTo(list.top, 0);
    expect(boxOf(showing).width).toBeCloseTo(atRest.width, 0);
    expect(boxOf(showing).height).toBeCloseTo(atRest.height, 0);
    read.resolve();
  });

  it("leaves focus on the heading when new mail comes to a list an action emptied", async () => {
    // Given
    const api = mailApi([conversation(1)], one);
    const { client } = await open(api, `/mail/inbox/${conversation(1).id}`);
    const archive = page
      .getByRole("toolbar", { name: "Conversation actions" })
      .getByRole("button", { name: "Archive" });
    await expect.element(archive).toBeVisible();
    archive.element().focus();
    await userEvent.keyboard("{Enter}");
    const heading = page.getByRole("heading", { level: 1, name: "Inbox" });
    await expect.element(heading).toHaveFocus();
    api.conversations.push(conversation(2));

    // When
    await refreshNewest(client);

    // Then
    await expect.element(page.getByRole("row", { name: /Subject 2,/ })).toBeVisible();
    await expect.element(heading).toHaveFocus();
  });

  it("marks the star without a button, and shows no actions, on an account that takes none", async () => {
    // Usable, as when no Google client is set up: only allowedActions says.
    const api = mailApi(
      [conversation(1, { starred: true }), conversation(2, { accountId: 2 })],
      [
        { ...listedAccount(1, "ana@example.com"), allowedActions: ["rename", "disconnect"] },
        listedAccount(2, "ana@work.example"),
      ],
    );
    await open(api);
    const starred = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(starred).toBeVisible();
    // The row's name still says it is starred.
    await expect.element(starred).toHaveAccessibleName(/Starred/);
    expect(starred.getByRole("button", { name: "Star" }).query()).toBeNull();
    await expect.element(starOf(/Subject 2,/)).toBeInTheDocument();
    // Hovered, it offers nothing; its neighbour of the other account does.
    await userEvent.unhover(starred);
    await userEvent.hover(starred);
    // The hover shows as the row's own fill.
    await expect.element(starred).not.toHaveStyle("background-color: transparent");
    expect(starred.element().querySelector("[data-slot=row-actions]")).toBeNull();
    expect(rowActions(/Subject 2,/)).not.toBeNull();
  });

  it("sends a quick star and unstar one after the other", async () => {
    const api = mailApi([conversation(1)], one);
    await open(api);
    const row = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(row).toBeVisible();
    await userEvent.hover(row);
    const star = starOf(/Subject 1,/);
    await userEvent.click(star);
    await userEvent.click(star);
    await waitFor(() => expect(api.actions.map((a) => a.action)).toEqual(["star", "unstar"]));
    await expect.element(star).toHaveAttribute("aria-pressed", "false");
    expect(api.conversations[0]?.starred).toBe(false);
  });
});

/**
 * checkAccounts returns two accounts amplop can use and one Google stopped
 * accepting.
 */
function checkAccounts() {
  return [
    listedAccount(1, "ana@example.com"),
    listedAccount(2, "ana@work.example"),
    {
      ...listedAccount(3, "ana@old.example"),
      status: "needs-reconnect" as const,
      allowedActions: ["reconnect" as const, "rename" as const, "disconnect" as const],
    },
  ];
}

describe("Check for new mail", () => {
  it("checks every account the list shows that amplop can use", async () => {
    const api = mailApi([conversation(1)], checkAccounts());
    await open(api);

    await userEvent.click(page.getByRole("button", { name: "Check for new mail" }));

    await expect.poll(() => new Set(api.syncs)).toEqual(new Set([1, 2]));
  });

  it("checks only the account the list is filtered to", async () => {
    const api = mailApi([conversation(1)], checkAccounts());
    await open(api, "/mail/inbox?account=2");

    await userEvent.click(page.getByRole("button", { name: "Check for new mail" }));

    await expect.poll(() => api.syncs).toEqual([2]);
  });

  it("says which account it could not check, and checks the others", async () => {
    const api = mailApi([conversation(1)], checkAccounts());
    api.refuseSync[2] = { status: 409, type: "/api/v0/problems/account-needs-reconnect" };
    await open(api);

    await userEvent.click(page.getByRole("button", { name: "Check for new mail" }));

    await expect.element(page.getByText("Couldn't check for new mail")).toBeVisible();
    await expect
      .element(page.getByText("Reconnect ana@work.example in Connected accounts to get its mail."))
      .toBeVisible();
    expect(api.syncs).toEqual([1]);
  });

  it("says the browser is offline instead of checking", async () => {
    const api = mailApi([conversation(1)], checkAccounts());
    await open(api);
    onlineManager.setOnline(false);
    try {
      await userEvent.click(page.getByRole("button", { name: "Check for new mail" }));

      await expect
        .element(page.getByText("You're offline, so amplop can't check for new mail."))
        .toBeVisible();
      expect(api.syncs).toEqual([]);
    } finally {
      onlineManager.setOnline(true);
    }
  });

  it("does nothing more once the member signs out while it checks", async () => {
    const clock = fakeClock();
    const api = mailApi([conversation(1)], checkAccounts());
    // A refusal would show a toast naming the previous member's account.
    api.refuseSync[2] = { status: 409, type: "/api/v0/problems/account-needs-reconnect" };
    const answer = held();
    let asked = 0;
    api.server.on("POST", "/api/v0/connected-accounts/{id}/sync", async (_, earlier) => {
      asked++;
      await answer.promise;
      return earlier();
    });
    const { client } = await open(api);
    await userEvent.click(page.getByRole("button", { name: "Check for new mail" }));
    await expect.poll(() => asked).toBe(2);

    // Sign-out: the page goes and the member's data ends; the next page,
    // e.g. sign-in, has the app's toasts.
    await cleanup();
    clearAccountData(client);
    await render(<Toaster />);
    answer.resolve();
    await answer.promise;
    await rounds(clock, 3);

    // No toast names the previous member's account, and no mail came back
    // for them, nor its refresh timers.
    expect(page.getByText("Couldn't check for new mail").elements()).toHaveLength(0);
    expect(currentMail(client)).toBeUndefined();
  });

  it("takes a check started moments ago as started, and reads the mail again soon", async () => {
    const clock = fakeClock();
    const api = mailApi([conversation(1)], checkAccounts());
    api.refuseSync[1] = { status: 429, type: "/api/v0/problems/sync-throttled" };
    // Only the throttled account, so the re-read comes from it alone.
    const { client } = await open(api, "/mail/inbox?account=1");
    await expect.element(grid().getByRole("row").first()).toBeVisible();
    // The list's pages, and the accounts, whose status the page shows.
    const lists = () =>
      api.requests.filter((request) => request.startsWith("/api/v0/conversations?")).length;
    const accounts = () =>
      api.requests.filter((request) => request === "/api/v0/connected-accounts").length;
    const listsBefore = lists();
    const accountsBefore = accounts();

    await userEvent.click(page.getByRole("button", { name: "Check for new mail" }));
    // The check's answer, which starts the re-reads.
    await expect.poll(() => api.requests.some((request) => request.endsWith("/sync"))).toBe(true);
    await expect.poll(() => client.isMutating()).toBe(0);
    await clock.advance(0);
    expect(lists()).toBe(listsBefore);

    // The first re-read comes 2 s after the check, well before the lists'
    // own 30 s timer.
    await clock.advance(checkingEveryMs);
    await expect.poll(lists).toBeGreaterThan(listsBefore);
    expect(accounts()).toBeGreaterThan(accountsBefore);
    expect(api.syncs).toEqual([]);
    expect(page.getByText("Couldn't check for new mail").elements()).toHaveLength(0);
  });

  it("says so when no account the list shows can be checked", async () => {
    const api = mailApi([conversation(1, { accountId: 3 })], checkAccounts());
    await open(api, "/mail/inbox?account=3");

    await userEvent.click(page.getByRole("button", { name: "Check for new mail" }));

    await expect.element(page.getByText("Couldn't check for new mail")).toBeVisible();
    expect(api.syncs).toEqual([]);
  });
});

describe("the list's first and last row", () => {
  it("End reaches the last row of a page that came after Home", async () => {
    // Given
    // 56: a second page of 6 rows, shorter than what the list asks for beyond
    // its ends, so the area it asked for looks large enough for every row.
    const api = inboxOf(56);
    const secondPage = holdOlderPages(api);
    await openOnFirstRow(api);
    await userEvent.keyboard("{End}");
    await expect.element(rowOf(6)).toHaveFocus();
    await userEvent.keyboard("{Home}");
    await expect.element(rowOf(55)).toHaveFocus();
    secondPage.resolve();
    await everyPageShown();

    // When
    await userEvent.keyboard("{End}");

    // Then
    await expect.element(rowOf(0)).toHaveFocus();
  });

  it("End reaches the last row after new conversations came in on top", async () => {
    // Given
    const api = inboxOf(40);
    const client = await openOnFirstRow(api);
    await userEvent.keyboard("{End}");
    await expect.element(rowOf(0)).toHaveFocus();
    const top = backAtTop();
    await userEvent.keyboard("{Home}");
    await top;
    await expect.element(rowOf(39)).toHaveFocus();
    // 8: enough to push the last rows past where the list ended before.
    api.conversations.push(...Array.from({ length: 8 }, (_, n) => conversation(100 + n)));
    await refreshNewest(client);
    await expect.element(rowOf(107)).toBeVisible();

    // When
    await userEvent.keyboard("{End}");

    // Then
    await expect.element(rowOf(0)).toHaveFocus();
  });

  it("Home reaches the first row after the window changed size further down", async () => {
    // Given
    await openOnFirstRow(inboxOf(30));
    // 13 rows down: far enough that the first rows are outside what the list
    // asks for anew as its box changes size.
    await userEvent.keyboard("{ArrowDown}".repeat(13));
    await expect.element(rowOf(16)).toHaveFocus();
    const { height } = boxOf(grid());
    await page.viewport(railSize.width, railSize.height);
    await expect.poll(() => boxOf(grid()).height).not.toBe(height);
    await userEvent.keyboard("{ArrowDown}".repeat(16));
    await expect.element(rowOf(0)).toHaveFocus();

    // When
    await userEvent.keyboard("{Home}");

    // Then
    await expect.element(rowOf(29)).toHaveFocus();
  });

  it("Page Down reaches the last row of a list two windows tall", async () => {
    // Given
    // 18: more rows than one window shows, and fewer than two do: a Page Down
    // goes a window less a row, so the second one reaches the last.
    await openOnFirstRow(inboxOf(18));
    await userEvent.keyboard("{PageDown}");
    await expect.element(rowOf(17)).not.toHaveFocus();

    // When
    await userEvent.keyboard("{PageDown}");

    // Then
    await expect.element(rowOf(0)).toHaveFocus();
  });
});

describe("the row a key moves to", () => {
  it("Up brings a row whole into a list too low for two", async () => {
    // Given
    // 60: a second page, whose failure takes its room from the list.
    const api = inboxOf(60);
    api.failOlder = serverError;
    // A window of 1280 by 1024 px at 400% zoom (WCAG 2.2, 1.4.10).
    await page.viewport(narrowestWidth, 256);
    await openOnFirstRow(api);
    await userEvent.keyboard("{End}");
    await expect.element(rowOf(10)).toHaveFocus();
    await expect
      .element(page.getByRole("alert").filter({ hasText: "Couldn't load older conversations." }))
      .toBeVisible();
    expect(boxOf(grid()).height).toBeLessThan(2 * boxOf(rowOf(10)).height);

    // When
    await userEvent.keyboard("{ArrowUp}".repeat(3));

    // Then
    await expect.element(rowOf(13)).toHaveFocus();
    await expect.element(rowOf(13)).toBeInside(grid());
  });
});
