import { onlineManager, type QueryClient } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it, vi } from "vite-plus/test";
import { page, userEvent, type Locator } from "vite-plus/test/browser/context";
import { cleanup, render } from "vitest-browser-react";
import { showError, Toaster } from "@/components/ui/toast";
import { clearAccountData } from "@/api/account-data";
import { getListConnectedAccountsQueryKey } from "@/api/generated/amplop";
import { ApiError } from "@/api/transport";
import { appRouter } from "@/test/app-router";
import { fakeClock, type Clock } from "@/test/clock";
import { middleOf } from "@/test/double-click";
import { focusRingCut } from "@/test/focus-ring";
import { boxOf } from "@/test/layout";
import { conversation, listedAccount, mailApi, message, type MailApi } from "@/test/mail-api";
import { pointTo } from "@/test/pointer";
import { connection, data, held, holdReads, noCopy, problem } from "@/test/server";
import { doubleTextSize, textSize } from "@/test/text-size";
import { themeColor } from "@/test/theme-color";
import { drawerSize, fullSize, narrowestWidth, phoneSize, railSize } from "@/test/viewport";
import { runAction } from "./actions";
import { checkingEveryMs, currentMail, mailData, refreshNewest } from "./mail-data";
import { repeatUntil, twoFrames, waitFor } from "@/test/wait";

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
 * rounds moves clock on by ms, 100 unless said, times over, the page drawing
 * after each. A check that nothing more happens uses it: what follows a read's
 * answer takes the page's turn (the answer) and then the clock's
 * (TanStack Query's setTimeout(0)), so each move lets one more round of
 * it run, where one long move would let one.
 */
async function rounds(clock: Clock, times: number, ms = 100): Promise<void> {
  if (times === 0) return;
  await clock.advance(ms);
  await rounds(clock, times - 1, ms);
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
 * openScrolled opens the Inbox of api scrolled down by count rows, so with
 * 5.5 half of the sixth row shows, and returns its query client.
 */
async function openScrolled(api: MailApi, count: number) {
  const client = await openOnFirstRow(api);
  // The list scrolls the row in focus into view a frame later.
  await twoFrames();
  grid().element().scrollTop = count * boxOf(rowOf(api.conversations.length - 1)).height;
  await anchored(api);
  return client;
}

/**
 * focusOn moves focus to place at once, as the keyboard would.
 */
function focusOn(place: Locator) {
  const element = place.element();
  if (element instanceof HTMLElement) element.focus();
}

/**
 * aboveEdge returns how many pixels of row are above the list's upper edge.
 */
function aboveEdge(row: Locator): number {
  return boxOf(grid()).top - boxOf(row).top;
}

/**
 * clickPlaceOf clicks where element is, without scrolling it into view first
 * as a click on a row cut by the list's edge would.
 */
async function clickPlaceOf(element: Element): Promise<void> {
  await userEvent.click(document.documentElement, { position: middleOf(element), force: true });
}

/**
 * takesPointer waits until row takes the pointer, which React Aria turns off
 * for the rows until the list's scroll has ended.
 */
async function takesPointer(row: Locator): Promise<void> {
  await expect.poll(() => row.element()).toHaveStyle("pointer-events: auto");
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
 * holdScrollEvents keeps the list's scroll events from the page, as a slow
 * frame does, and returns the function that lets them through again, the last
 * one with it: the list's box has moved, and nothing has heard of it yet.
 */
function holdScrollEvents(): () => void {
  const box = grid().element();
  const hold = (event: Event) => {
    if (event.target === box) event.stopImmediatePropagation();
  };
  window.addEventListener("scroll", hold, { capture: true });
  return () => {
    window.removeEventListener("scroll", hold, { capture: true });
    box.dispatchEvent(new Event("scroll"));
  };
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

/**
 * gateReads keeps back api's answers with a list's pages. next lets the oldest
 * one held through, or fails it, once the page has drawn what came before; it
 * waits for one, and throws when none comes. rest does the same to every other one
 * held, and to each that comes from then on.
 */
function gateReads(api: MailApi) {
  type How = "answers" | "fails";
  const waiting: ((how: How) => void)[] = [];
  let later: How | undefined;
  api.server.on("GET", "/api/v0/conversations", async (_, earlier) => {
    const how =
      later ??
      (await new Promise<How>((resolve) => {
        waiting.push(resolve);
      }));
    return how === "fails" ? problem(serverError) : earlier();
  });
  return {
    next: async (how: How) => {
      await twoFrames();
      await waitFor(() => expect(waiting).not.toHaveLength(0));
      waiting.shift()?.(how);
      await twoFrames();
    },
    rest: (how: How) => {
      later = how;
      for (const answer of waiting.splice(0)) answer(how);
    },
  };
}

const firstPageFailure = () =>
  page.getByRole("alert").filter({ hasText: "Couldn't load these conversations." });
const olderFailure = () =>
  page.getByRole("alert").filter({ hasText: "Couldn't load older conversations." });
const tryAgain = () => page.getByRole("button", { name: "Try again" });

/**
 * aboveBottomOfFailure returns how many pixels words start above the lower edge
 * of the bar that says that older conversations could not be loaded.
 */
function aboveBottomOfFailure(words: Locator): number {
  return boxOf(olderFailure()).bottom - boxOf(words).top;
}

/**
 * rowsLoaded returns how many rows the list says it holds, drawn or not.
 */
function rowsLoaded(): number {
  return Number(grid().element().getAttribute("aria-rowcount"));
}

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
 * placesRead checks for new mail and returns the place of each list it read, a
 * list the member left included until TanStack DB has let go of it, which it
 * does once the browser is idle.
 */
async function placesRead(api: MailApi, client: QueryClient) {
  const before = api.requests.length;
  await refreshNewest(client);
  return api.requests
    .slice(before)
    .filter((r) => r.startsWith("/api/v0/conversations?"))
    .map((r) => new URLSearchParams(r.split("?")[1]).get("place"));
}

/**
 * openFailedAnew opens an Inbox of 300 with two pages or more shown, and lets one
 * more conversation come, after which its older pages can't be read. Under a fake
 * clock it waits until TanStack DB has let go of the load that failed, and asked
 * for the whole place instead, which is refused (WholePlaceRefused).
 */
async function openFailedAnew() {
  const clock = fakeClock();
  const api = inboxOf(300);
  const { client } = await open(api);
  await expect.element(rowOf(299)).toBeVisible();
  await toLastRowUntil(() => expect(rowsLoaded()).toBeGreaterThanOrEqual(100));
  // The last End can have asked for one more page, which would fail in place of
  // the rows shown. Once it has come, the list's last row is out of sight.
  await waitFor(() => expect(rowOf(300 - rowsLoaded()).query()).toBeNull());
  api.failOlder = serverError;
  api.conversations.push(conversation(300));
  await refreshNewest(client);
  await expect.element(olderFailure()).toBeVisible();
  await rounds(clock, 5);
  return { api, client, clock };
}

/**
 * refreshHeld has the list read its newest page, which must have changed, and
 * then its rows again, whose answer waits until the test calls resolve. refresh
 * reads the newest page once more, and whatever is read after it waits too.
 */
async function refreshHeld(api: MailApi, client: QueryClient) {
  const answer = held();
  let reads = 0;
  api.server.on("GET", "/api/v0/conversations", async (_, earlier) => {
    reads++;
    if (reads > 1) await answer.promise;
    return earlier();
  });
  const refresh = () => {
    reads = 0;
    return refreshNewest(client);
  };
  void refresh();
  await expect.poll(() => reads).toBeGreaterThan(1);
  return { refresh, resolve: answer.resolve };
}

/**
 * subjectsShown returns the subjects of the rows drawn, from the top.
 */
function subjectsShown() {
  return grid()
    .getByRole("row")
    .elements()
    .map((row) => /Subject \d+/.exec(row.getAttribute("aria-label") ?? "")?.[0]);
}

/**
 * archiveRow presses Archive on rowOf(n).
 */
async function archiveRow(n: number) {
  // The pointer can rest where the row is, from the test before; a row shows
  // its buttons only as the pointer comes to it.
  await userEvent.unhover(rowOf(n));
  await userEvent.hover(rowOf(n));
  await userEvent.click(rowOf(n).getByRole("button", { name: "Archive" }));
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

  it("shows the line that ends the list whole by the keyboard, at twice the text size in a low window", async () => {
    // Given
    await page.viewport(844, 390);
    doubleTextSize();
    await open(inboxOf(5));
    await everyPageShown();
    const words = page.getByText("That's everything amplop has copied.", { exact: false });
    await toLastRowUntil(() => expect(document.activeElement).toBe(rowOf(0).element()));

    // When
    // The window is too low for the last row and the whole line, so one more
    // key goes on to the line.
    await userEvent.keyboard("{ArrowDown}");

    // Then
    await waitFor(() => expect(boxOf(words).bottom).toBeLessThanOrEqual(boxOf(grid()).bottom));
    await expect.element(rowOf(0)).toHaveFocus();
  });

  it("goes on to the end of its last line while Arrow Down is held, however large the text", async () => {
    // Given
    await page.viewport(844, 390);
    textSize(300);
    await open(inboxOf(5));
    await everyPageShown();
    const words = page.getByText("That's everything amplop has copied.", { exact: false });
    await toLastRowUntil(() => expect(document.activeElement).toBe(rowOf(0).element()));

    // When
    await userEvent.keyboard("{ArrowDown>9/}");

    // Then
    await waitFor(() => expect(boxOf(words).bottom).toBeLessThanOrEqual(boxOf(grid()).bottom));
  });

  it("scrolls back to the whole of its only row by the keyboard, at twice the text size in a low window", async () => {
    // Given
    await page.viewport(844, 390);
    doubleTextSize();
    await openOnFirstRow(inboxOf(1));
    await everyPageShown();
    await userEvent.keyboard("{ArrowDown}");
    await waitFor(() => expect(aboveEdge(rowOf(0))).toBeGreaterThan(0));

    // When
    await userEvent.keyboard("{ArrowUp}");

    // Then
    await waitFor(() => expect(aboveEdge(rowOf(0))).toBe(0));
  });

  it("does not scroll from its first row by Arrow Down with Cmd held", async () => {
    // Given
    await openOnFirstRow(inboxOf(40));
    await everyPageShown();
    await twoFrames();

    // When
    await userEvent.keyboard("{Meta>}{ArrowDown}{/Meta}");

    // Then
    await twoFrames();
    expect(grid().element().scrollTop).toBe(0);
  });

  it("has no empty row after its last one while no more rows load", async () => {
    // Given an Inbox with a second page, which is asked for only near the end.
    const api = inboxOf(60);

    // When
    await open(api);
    await expect.element(rowOf(59)).toBeVisible();
    await twoFrames();

    // Then
    for (const row of grid().getByRole("row").elements()) expect(row).toMatchTextContent("Subject");
  });

  it("keeps its place on a phone while a conversation is open and not every row has loaded", async () => {
    // Given
    await page.viewport(phoneSize.width, phoneSize.height);
    const { router } = await open(inboxOf(60));
    await expect.element(rowOf(59)).toBeVisible();
    const list = grid().element();
    const scrollTop = 5 * boxOf(rowOf(59)).height;
    // Again until it holds: the list undoes a scroll made in its first frames.
    await repeatUntil(
      async () => {
        list.scrollTop = scrollTop;
        await twoFrames();
      },
      () => expect(list.scrollTop).toBe(scrollTop),
    );

    // When
    await router.navigate({
      to: "/mail/$place/$conversationId",
      params: { place: "inbox", conversationId: conversation(1).id },
    });
    await waitFor(() => expect(list.clientHeight).toBe(0));
    await twoFrames();
    router.history.back();

    // Then
    await waitFor(() => expect(list.clientHeight).toBeGreaterThan(0));
    await twoFrames();
    expect(list.scrollTop).toBe(scrollTop);
  });

  it("stays at its end on a phone while a conversation is open, however tall its last line", async () => {
    // Given
    await page.viewport(narrowestWidth, phoneSize.height);
    doubleTextSize();
    const { router } = await open(inboxOf(30));
    await everyPageShown();
    const list = grid().element();
    const words = page.getByText("That's everything amplop has copied.", { exact: false });
    await waitFor(() => {
      list.scrollTop = list.scrollHeight;
      expect(boxOf(words).bottom).toBeLessThanOrEqual(boxOf(grid()).bottom);
    });
    await twoFrames();
    const { scrollTop } = list;

    // When
    await router.navigate({
      to: "/mail/$place/$conversationId",
      params: { place: "inbox", conversationId: conversation(1).id },
    });
    await waitFor(() => expect(list.clientHeight).toBe(0));
    await twoFrames();
    router.history.back();

    // Then
    await waitFor(() => expect(list.clientHeight).toBeGreaterThan(0));
    await twoFrames();
    expect(list.scrollTop).toBe(scrollTop);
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

  it("shows new mail at once after the member scrolled back to the top", async () => {
    // Given
    const api = inboxOf(40);
    const client = await openOnFirstRow(api);
    await userEvent.keyboard("{End}");
    await expect.element(rowOf(0)).toHaveFocus();
    const top = backAtTop();
    await userEvent.keyboard("{Home}");
    await top;
    api.conversations.push(conversation(100));

    // When
    await refreshNewest(client);

    // Then
    await expect.element(rowOf(100)).toBeInside(grid());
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
    // Given
    const clock = fakeClock();
    const api = mailApi([conversation(1)], one);
    await open(api);
    const row = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(row).toBeVisible();

    // When
    pointTo(row.element());
    // Longer than any rest that reads one ahead.
    await clock.advance(1000);

    // Then
    await waitFor(() =>
      expect(api.requests).toContain(`/api/v0/conversations/${conversation(1).id}`),
    );
  });

  it("reads a conversation ahead when focus rests on its row", async () => {
    // Given
    const clock = fakeClock();
    const api = inboxOf(2);
    await open(api);
    await expect.element(rowOf(1)).toBeVisible();

    // When
    focusOn(rowOf(1));
    // Longer than any rest that reads one ahead.
    await clock.advance(1000);

    // Then
    await waitFor(() =>
      expect(api.requests).toContain(`/api/v0/conversations/${conversation(1).id}`),
    );
  });

  it("reads no conversation ahead when focus goes on from its row at once", async () => {
    // Given
    const clock = fakeClock();
    const api = inboxOf(2);
    await open(api);
    await expect.element(rowOf(1)).toBeVisible();
    focusOn(rowOf(1));

    // When
    focusOn(page.getByRole("button", { name: "Compose" }));

    // Then
    // Longer than any rest that reads one ahead. A read begun by then would
    // come before the one of the row focus rests on next.
    await clock.advance(1000);
    focusOn(rowOf(0));
    await clock.advance(1000);
    await waitFor(() =>
      expect(api.requests).toContain(`/api/v0/conversations/${conversation(0).id}`),
    );
    expect(api.requests).not.toContain(`/api/v0/conversations/${conversation(1).id}`);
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

  it("says its place is empty while another account's conversation is open beside it", async () => {
    // Given
    const other = conversation(1, { accountId: 1 });
    const api = mailApi([other], two);

    // When
    await open(api, `/mail/inbox/${other.id}?account=2`);

    // Then
    await expect.element(page.getByRole("heading", { name: "Subject 1" })).toBeVisible();
    await expect.element(page.getByRole("heading", { name: "Nothing in Inbox" })).toBeVisible();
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

  it("keep the first one on screen when the text size changes further down", async () => {
    // Given
    const api = inboxOf(30);
    await openScrolled(api, 5.5);
    const { height } = boxOf(rowOf(24));
    expect(aboveEdge(rowOf(24))).toBeCloseTo(height / 2, 0);

    // When
    doubleTextSize();
    await expect.poll(() => boxOf(rowOf(24)).height).toBeCloseTo(2 * height, 0);

    // Then
    // The same share of the row, half of it, is above the edge.
    await expect.poll(() => aboveEdge(rowOf(24))).toBeCloseTo(height, 0);
  });

  it("keep the first one on screen when the text gets smaller near the list's end", async () => {
    // Given
    textSize(125);
    const api = inboxOf(40);
    await openScrolled(api, 10);
    const { height } = boxOf(rowOf(29));
    grid().element().scrollTop = 28.4 * height;
    await twoFrames();
    expect(aboveEdge(rowOf(11))).toBeCloseTo(0.4 * height, 0);

    // When
    textSize(100);
    await expect.poll(() => boxOf(rowOf(11)).height).toBeCloseTo(height / 1.25, 0);

    // Then
    await expect.poll(() => aboveEdge(rowOf(11))).toBeCloseTo((0.4 * height) / 1.25, 0);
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

  it("offer a star no more once their account stops taking actions", async () => {
    // Given
    const api = mailApi([conversation(1)], one);
    const { client } = await open(api);
    await expect.element(starOf(/Subject 1,/)).toBeInTheDocument();

    // When
    api.accounts = [{ ...one[0], status: "needs-reconnect", allowedActions: ["reconnect"] }];
    await client.refetchQueries({ queryKey: getListConnectedAccountsQueryKey() });

    // Then
    await expect.element(starOf(/Subject 1,/)).not.toBeInTheDocument();
  });

  it("show Yesterday for today's mail once the day changes", async () => {
    // Given half a minute before the midnight after its date.
    const clock = fakeClock();
    vi.setSystemTime(new Date(conversation(1).date).setHours(23, 59, 30));
    await open(mailApi([conversation(1)], one));
    await expect.element(rowOf(1)).toBeVisible();
    expect(rowOf(1).getByText("Yesterday").query()).toBeNull();

    // When
    await clock.advance(60_000);

    // Then
    await expect.element(rowOf(1).getByText("Yesterday")).toBeVisible();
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
    // The star stays in view, so the button that set it takes it back.
    expect(page.getByRole("button", { name: "Undo" }).query()).toBeNull();
  });

  it("stays on as the conversation opens while a read ahead from before the star is on its way", async () => {
    // Given
    const row = conversation(1);
    const api = mailApi([row, conversation(2)], one);
    api.messages[row.id] = [message(row)];
    const readAhead = held();
    api.server.on("GET", "/api/v0/conversations/{id}", async (_, earlier) => {
      const answer = await earlier();
      await readAhead.promise;
      return answer;
    });
    await open(api);
    const listed = page.getByRole("row", { name: /Subject 1,/ });
    await expect.element(listed).toBeVisible();
    pointTo(listed.element());
    await waitFor(() => expect(api.requests).toContain(`/api/v0/conversations/${row.id}`));
    await userEvent.click(starOf(/Subject 1,/));
    await expect.poll(() => api.conversations[0].starred).toBe(true);

    // When
    await userEvent.click(listed);
    await expect.element(page.getByRole("heading", { level: 2, name: "Subject 1" })).toBeVisible();
    readAhead.resolve();

    // Then
    await expect.element(page.getByText("<bo@example.com>")).toBeVisible();
    await expect.element(starOf(/Subject 1,/)).toHaveAttribute("aria-pressed", "true");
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

  it("goes back to the list when Gmail no longer has the open conversation its star was pressed on", async () => {
    // Given
    const api = mailApi([conversation(2), conversation(1)], one);
    api.refuse[conversation(1).id] = "not-found";
    const { router } = await open(api, `/mail/inbox/${conversation(1).id}`);
    await expect.element(rowOf(1)).toHaveAttribute("aria-current", "page");
    api.conversations = [conversation(2)];

    // When
    await userEvent.click(starOf(/Subject 1,/));

    // Then
    await expect.element(page.getByText("It's no longer in Gmail.")).toBeVisible();
    await expect.poll(() => router.state.location.pathname).toBe("/mail/inbox");
    await expect.element(rowOf(1)).not.toBeInTheDocument();
  });

  it("takes the open conversation's row out of Starred with its star, and keeps it open", async () => {
    // Given
    const api = mailApi(
      [1, 2].map((n) => conversation(n, { starred: true })),
      one,
    );
    const { router } = await open(api, `/mail/starred/${conversation(2).id}`);
    await expect.element(rowOf(2)).toHaveAttribute("aria-current", "page");

    // When
    await userEvent.click(starOf(/Subject 2,/));

    // Then
    await expect.element(rowOf(2)).not.toBeInTheDocument();
    await expect.element(rowOf(1)).toHaveFocus();
    await expect.poll(() => api.conversations[1].starred).toBe(false);
    expect(router.state.location.pathname).toBe(`/mail/starred/${conversation(2).id}`);
    await expect.element(page.getByRole("heading", { level: 2, name: "Subject 2" })).toBeVisible();
  });

  it("goes back to Starred when Gmail no longer has the open conversation its star was taken off", async () => {
    // Given
    const api = mailApi(
      [1, 2].map((n) => conversation(n, { starred: true })),
      one,
    );
    api.refuse[conversation(2).id] = "not-found";
    const { router } = await open(api, `/mail/starred/${conversation(2).id}`);
    await expect.element(rowOf(2)).toHaveAttribute("aria-current", "page");
    api.conversations = api.conversations.slice(0, 1);

    // When
    await userEvent.click(starOf(/Subject 2,/));

    // Then
    await expect.element(page.getByText("It's no longer in Gmail.")).toBeVisible();
    await expect.poll(() => router.state.location.pathname).toBe("/mail/starred");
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

  it.each([
    { how: "reads again", online: true, says: "Trying again..." },
    {
      how: "waits for the connection",
      online: false,
      says: "Tries again when you're back online.",
    },
  ])(
    "keeps Try again under its words, where they start, in a narrow window with large text as it $how",
    async ({ online, says }) => {
      // Given
      await page.viewport(phoneSize.width, phoneSize.height);
      doubleTextSize();
      const api = inboxOf(60);
      await open(api);
      api.failOlder = serverError;
      await toLastRowUntil(() => expect(olderFailure().query()).not.toBeNull());
      const words = page.getByText("Couldn't load older conversations.");
      await expect.element(tryAgain()).toBeBelow(words);
      await expect.element(tryAgain()).toLineUpWith(words, "left");
      const { height } = boxOf(olderFailure());
      const wordsWere = aboveBottomOfFailure(words);
      holdOlderPages(api);
      onlineManager.setOnline(online);

      // When
      await userEvent.click(tryAgain());

      // Then
      const waiting = page.getByRole("button", { name: says });
      await expect.element(waiting).toBeVisible();
      await expect.element(waiting).toLineUpWith(words, "left");
      expect(boxOf(olderFailure()).height).toBe(height);
      expect(aboveBottomOfFailure(words)).toBe(wordsWere);
    },
  );

  it("keeps Try again beside its words, as far from the right as they are from the left, on a phone", async () => {
    // Given
    await page.viewport(phoneSize.width, phoneSize.height);
    const api = inboxOf(60);
    await open(api);
    api.failOlder = serverError;

    // When
    await toLastRowUntil(() => expect(olderFailure().query()).not.toBeNull());

    // Then
    const words = page.getByText("Couldn't load older conversations.");
    await expect.element(words).toBeLeftOf(tryAgain());
    const around = boxOf(olderFailure());
    expect(around.right - boxOf(tryAgain()).right).toBeCloseTo(boxOf(words).left - around.left, 0);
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

  it("reads only the newest page and the failed one at each refresh while an older page fails", async () => {
    // Given three pages shown, and the one after them that failed.
    const clock = fakeClock();
    const api = inboxOf(300);
    const { client } = await open(api);
    await expect.element(rowOf(299)).toBeVisible();
    await toLastRowUntil(() => expect(rowsLoaded()).toBeGreaterThanOrEqual(150));
    api.failOlder = serverError;
    await toLastRowUntil(() => expect(olderFailure().query()).not.toBeNull());
    await rounds(clock, 15);
    const before = api.requests.length;

    // When the newest page is refreshed, as at each poll.
    for (let polls = 0; polls < 4; polls++) {
      // oxlint-disable-next-line eslint/no-await-in-loop -- one refresh at a time.
      await refreshNewest(client);
      // oxlint-disable-next-line eslint/no-await-in-loop -- as above.
      await rounds(clock, 3);
    }

    // Then each also asked once whether the failed page can be read, and read
    // none of the pages between.
    const reads = api.requests.slice(before).filter((r) => r.startsWith("/api/v0/conversations?"));
    const older = reads.filter((r) => r.includes("before="));
    expect(older).toHaveLength(4);
    expect(new Set(older).size).toBe(1);
    expect(reads).toHaveLength(8);
    await expect.element(olderFailure()).toBeVisible();
  });

  it("reads a page that fails once at each check, also when single rows below it answer", async () => {
    // Given
    const clock = fakeClock();
    const api = inboxOf(120);
    const reads: string[] = [];
    api.server.on("GET", "/api/v0/conversations", ({ url }, earlier) => {
      if (!url.searchParams.has("before")) reads.push("newest page");
      else if (url.searchParams.get("limit") === "1") reads.push("one row");
      else {
        reads.push("failing page");
        return problem(serverError);
      }
      return earlier();
    });
    const { client } = await open(api);
    await expect.element(rowOf(119)).toBeVisible();
    await toLastRowUntil(() => expect(olderFailure().query()).not.toBeNull());
    await rounds(clock, 15);
    reads.length = 0;

    // When
    await refreshNewest(client);
    await rounds(clock, 5);
    await refreshNewest(client);
    await rounds(clock, 5);

    // Then
    expect(reads).toEqual(["newest page", "failing page", "newest page", "failing page"]);
  });

  it("reads only the newest page at each check once Try again read a first page that had failed", async () => {
    // Given
    const clock = fakeClock();
    const api = inboxOf(300);
    let answers = false;
    api.server.on("GET", "/api/v0/conversations", (_, earlier) =>
      answers ? earlier() : problem(serverError),
    );
    const { client } = await open(api);
    await expect.element(firstPageFailure()).toBeVisible();
    const listReads = () => api.requests.filter((r) => r.startsWith("/api/v0/conversations?"));
    const [firstPage] = listReads();
    answers = true;
    await userEvent.click(tryAgain());
    await expect.element(rowOf(299)).toBeVisible();
    await rounds(clock, 5);
    const before = listReads().length;

    // When
    await refreshNewest(client);
    await rounds(clock, 5);
    await refreshNewest(client);
    await rounds(clock, 5);

    // Then
    expect(listReads().slice(before)).toEqual([firstPage, firstPage]);
  });

  it("loads older conversations again by itself once amplop answers", async () => {
    // Given a row archived while amplop did not answer, so the list read on
    // below its last one, and the archive's failure, which brought the row back.
    const api = inboxOf(120);
    const { client } = await open(api);
    await expect.element(rowOf(119)).toBeVisible();
    const archive = held();
    let away = true;
    api.server.on("GET", "/api/v0/conversations", (_, earlier) =>
      away ? problem(serverError) : earlier(),
    );
    api.server.on("POST", "/api/v0/conversations/actions", async () => {
      await archive.promise;
      return problem(serverError);
    });
    await archiveRow(119);
    await expect.element(olderFailure()).toBeVisible();
    archive.resolve();
    await expect.element(rowOf(119)).toBeVisible();

    // When amplop answers the next check for new mail.
    away = false;
    await refreshNewest(client);

    // Then
    await expect.element(olderFailure()).not.toBeInTheDocument();
    await expect.element(rowOf(119)).toBeVisible();
    await toLastRowUntil(() => expect(rowOf(0).query()).not.toBeNull());
  });

  it.each([
    { read: "first", archived: 247 },
    { read: "second", archived: 200 },
  ])(
    "shows every conversation after one was archived in the $read read of its try",
    async ({ read, archived }) => {
      // Given an Inbox of 250 with an old conversation open, so the pane holds its
      // row, and a page of older ones that failed.
      const api = inboxOf(250);
      const { client } = await open(api, `/mail/inbox/${conversation(3).id}`);
      await expect.element(rowOf(249)).toBeVisible();
      api.failOlder = serverError;
      await toLastRowUntil(() => expect(olderFailure().query()).not.toBeNull());
      api.failOlder = undefined;

      // When one is archived while the list is read anew, in two reads,
      const long = held();
      let anew = false;
      let asked = false;
      api.server.on("GET", "/api/v0/conversations", async ({ url }, earlier) => {
        const answer = earlier();
        const first = !url.searchParams.has("before");
        if (first && Number(url.searchParams.get("limit")) > 60) anew = true;
        if (anew && first === (read === "first")) {
          asked = true;
          await long.promise;
        }
        return answer;
      });
      await refreshNewest(client);
      await waitFor(() => expect(asked).toBe(true));
      await runAction(
        { client, ...mailData(client) },
        { action: "archive", ids: [conversation(archived).id] },
      );
      long.resolve();
      await expect.poll(() => olderFailure().query()).toBeNull();

      // Then the list ends with the oldest one, and holds every one before it.
      await toLastRowUntil(() => expect(rowOf(0).query()).not.toBeNull());
      await expect.element(grid()).toHaveAttribute("aria-rowcount", "249");
    },
  );

  describe.each([
    { by: "the member's try", pressed: true },
    { by: "its own try", pressed: false },
  ])("loads again once amplop answers, after an archive answered during $by", ({ pressed }) => {
    /**
     * tryDuringArchive opens an Inbox of two with one archived, whose list could
     * not read what follows, and starts a try, during which the archive is
     * answered. It returns the reads the list still waits for.
     */
    async function tryDuringArchive() {
      const api = inboxOf(2);
      const { client } = await open(api);
      await expect.element(rowOf(1)).toBeVisible();
      const reads = gateReads(api);
      const archive = held();
      api.server.on("POST", "/api/v0/conversations/actions", async (_, earlier) => {
        await archive.promise;
        return earlier();
      });
      await archiveRow(1);
      await reads.next("fails");
      await expect.element(olderFailure()).toBeVisible();
      if (pressed) {
        archive.resolve();
        await userEvent.click(tryAgain());
      } else {
        void refreshNewest(client);
        await reads.next("answers");
        archive.resolve();
      }
      return { api, client, reads };
    }

    it.each([
      { and: "its last read failed", third: "fails" },
      { and: "only the three reads it needs were answered", third: "answers" },
    ] as const)("and $and", async ({ third }) => {
      // Given
      const { api, client, reads } = await tryDuringArchive();
      await reads.next("answers");
      await reads.next("answers");
      await reads.next(third);
      reads.rest("fails");
      await twoFrames();

      // When amplop answers every read, and the next checks for new mail.
      reads.rest("answers");
      api.conversations.push(conversation(2));
      await refreshNewest(client);
      await refreshNewest(client);

      // Then the list holds the one left of the two, and the one that came.
      await expect.element(olderFailure()).not.toBeInTheDocument();
      await expect.element(rowOf(2)).toBeVisible();
      await expect.element(rowOf(0)).toBeVisible();
      await expect.element(rowOf(1)).not.toBeInTheDocument();
    });
  });

  it("reads the page that failed once, and the list anew once at each check while that fails", async () => {
    // Given a list whose older page failed, and answers again, while the read of
    // the whole list that follows fails. The clock stands still: a moment later
    // TanStack DB would let go of what that read was for by itself.
    const clock = fakeClock();
    const api = inboxOf(300);
    const { client } = await open(api);
    await expect.element(rowOf(299)).toBeVisible();
    api.failOlder = serverError;
    await toLastRowUntil(() => expect(olderFailure().query()).not.toBeNull());
    api.failOlder = undefined;
    const firstPage = new Set(
      api.requests.filter((r) => r.startsWith("/api/v0/conversations?") && !r.includes("before=")),
    );
    const reads = { page: 0, whole: 0 };
    api.server.on("GET", "/api/v0/conversations", ({ url }, earlier) => {
      if (firstPage.has(url.pathname + url.search)) return earlier();
      if (url.searchParams.has("before")) {
        reads.page++;
        return earlier();
      }
      reads.whole++;
      return problem(serverError);
    });
    await refreshNewest(client);
    await rounds(clock, 5, 0);
    expect(reads).toEqual({ page: 1, whole: 1 });

    // When
    await refreshNewest(client);
    await rounds(clock, 5, 0);

    // Then
    expect(reads).toEqual({ page: 1, whole: 2 });
    await expect.element(olderFailure()).toBeVisible();
  });

  it("reads nothing more when Try again is pressed while the list reads the page that failed by itself", async () => {
    // Given
    const clock = fakeClock();
    const api = inboxOf(300);
    const { client } = await open(api);
    await expect.element(rowOf(299)).toBeVisible();
    api.failOlder = serverError;
    await toLastRowUntil(() => expect(olderFailure().query()).not.toBeNull());
    await rounds(clock, 15);
    api.failOlder = undefined;
    const older = holdOlderPages(api);
    const before = api.requests.length;
    await refreshNewest(client);
    await waitFor(() =>
      expect(api.requests.slice(before).some((r) => r.includes("before="))).toBe(true),
    );
    const sent = api.requests.length;

    // When
    await userEvent.click(tryAgain());

    // Then
    await expect.element(page.getByRole("button", { name: "Trying again..." })).toBeVisible();
    await rounds(clock, 3);
    expect(api.requests.slice(sent)).toEqual([]);
    older.resolve();
    await expect.element(olderFailure()).not.toBeInTheDocument();
  });

  it("loads again once amplop answers, after it could not read the rest of the mail of one date", async () => {
    // Given an Inbox whose second page ends among 50 conversations of one date,
    // which the list reads apart.
    const api = mailApi(
      Array.from({ length: 120 }, (_, n) =>
        conversation(n, n < 50 ? { date: conversation(0).date } : {}),
      ),
      one,
    );
    let away = true;
    api.server.on("GET", "/api/v0/conversations", ({ url }, earlier) => {
      const ofOneDate = url.searchParams.get("before") === conversation(0).date;
      return away && ofOneDate ? problem(serverError) : earlier();
    });
    const { client } = await open(api);
    await expect.element(rowOf(119)).toBeVisible();
    await toLastRowUntil(() => expect(olderFailure().query()).not.toBeNull());

    // When
    away = false;
    await refreshNewest(client);

    // Then
    await expect.element(olderFailure()).not.toBeInTheDocument();
    await toLastRowUntil(() => expect(rowOf(0).query()).not.toBeNull());
  });

  it("shows one account's mail alone once it loaded older conversations again by itself", async () => {
    // Given one account's Inbox of 100 whose older page failed, and as much mail in
    // another account.
    const api = mailApi(
      Array.from({ length: 200 }, (_, n) => conversation(n, { accountId: (n % 2) + 1 })),
      [listedAccount(1, "ana@example.com"), listedAccount(2, "ana@work.example")],
    );
    const { client } = await open(api, "/mail/inbox?account=2");
    await expect.element(rowOf(199)).toBeVisible();
    api.failOlder = serverError;
    await toLastRowUntil(() => expect(olderFailure().query()).not.toBeNull());
    api.failOlder = undefined;

    // When
    await refreshNewest(client);

    // Then
    await expect.element(olderFailure()).not.toBeInTheDocument();
    await toLastRowUntil(() => expect(rowOf(1).query()).not.toBeNull());
    await expect.element(grid()).toHaveAttribute("aria-rowcount", "100");
  });

  it("loads older conversations again by itself, also while a page of a list the member left still fails", async () => {
    // Given Starred, whose older page fails each time, left for the Inbox, whose
    // own failed.
    const api = mailApi(
      Array.from({ length: 120 }, (_, n) => conversation(n, { starred: true })),
      one,
    );
    let inboxFails = true;
    api.server.on("GET", "/api/v0/conversations", ({ url }, earlier) =>
      url.searchParams.has("before") && (inboxFails || url.searchParams.get("place") === "starred")
        ? problem(serverError)
        : earlier(),
    );
    const { client, router } = await open(api, "/mail/starred");
    await expect.element(rowOf(119)).toBeVisible();
    await toLastRowUntil(() => expect(olderFailure().query()).not.toBeNull());
    await router.navigate({ to: "/mail/$place", params: { place: "inbox" } });
    await expect.element(olderFailure()).not.toBeInTheDocument();
    await expect.element(rowOf(119)).toBeVisible();
    // Until then, Starred's pages count as pages of a list open.
    await expect.poll(() => placesRead(api, client)).toEqual(["inbox"]);
    await toLastRowUntil(() => expect(olderFailure().query()).not.toBeNull());
    inboxFails = false;

    // When
    await refreshNewest(client);

    // Then
    await expect.element(olderFailure()).not.toBeInTheDocument();
    await toLastRowUntil(() => expect(rowOf(0).query()).not.toBeNull());
  });

  it("keeps the failure and Trying again... until the older page itself has come", async () => {
    // Given
    const api = inboxOf(300);
    await open(api);
    await expect.element(rowOf(299)).toBeVisible();
    api.failOlder = serverError;
    await toLastRowUntil(() => expect(olderFailure().query()).not.toBeNull());
    api.failOlder = undefined;
    const reads = gateReads(api);

    // When the page that failed answers, and the list is still to be read anew.
    await userEvent.click(tryAgain());
    await reads.next("answers");
    await twoFrames();

    // Then
    await expect.element(olderFailure()).toBeVisible();
    await expect.element(page.getByRole("button", { name: "Trying again..." })).toBeVisible();
    reads.rest("answers");
    await expect.element(olderFailure()).not.toBeInTheDocument();
    await expect.poll(rowsLoaded).toBeGreaterThan(50);
  });

  it("keeps the member's place in several pages as it loads older conversations again by itself", async () => {
    // Given three pages shown, the next one failed, and a member who scrolled
    // back up into the second.
    const api = inboxOf(300);
    const { client } = await open(api);
    await expect.element(rowOf(299)).toBeVisible();
    await toLastRowUntil(() => expect(rowsLoaded()).toBeGreaterThanOrEqual(150));
    api.failOlder = serverError;
    await toLastRowUntil(() => expect(olderFailure().query()).not.toBeNull());
    const loaded = rowsLoaded();
    const list = grid().element();
    list.scrollTop = 70 * boxOf(grid().getByRole("row").first()).height;
    await expect.element(rowOf(228)).toBeInside(grid());
    const place = boxOf(rowOf(228)).top - boxOf(grid()).top;
    api.failOlder = undefined;

    // When
    await refreshNewest(client);

    // Then
    await expect.element(olderFailure()).not.toBeInTheDocument();
    await expect.poll(rowsLoaded).toBeGreaterThan(loaded);
    await twoFrames();
    expect(boxOf(rowOf(228)).top - boxOf(grid()).top).toBe(place);
  });

  it("keeps its rows when Try again is pressed while amplop does not answer", async () => {
    // Given
    const api = inboxOf(300);
    await open(api);
    await expect.element(rowOf(299)).toBeVisible();
    await toLastRowUntil(() => expect(rowsLoaded()).toBeGreaterThanOrEqual(100));
    let asked = 0;
    api.server.on("GET", "/api/v0/conversations", () => {
      asked++;
      return problem(serverError);
    });
    await toLastRowUntil(() => expect(olderFailure().query()).not.toBeNull());
    // The list gets lower as the failure comes under it.
    await twoFrames();
    const { scrollTop } = grid().element();
    const loaded = rowsLoaded();
    asked = 0;

    // When
    await userEvent.click(tryAgain());
    await expect.poll(() => asked).toBeGreaterThan(0);

    // Then
    await expect.element(tryAgain()).toBeVisible();
    await twoFrames();
    await expect.element(olderFailure()).toBeVisible();
    expect(rowsLoaded()).toBe(loaded);
    expect(grid().element().scrollTop).toBe(scrollTop);
  });

  it("keeps its rows and what it could read when Try again reads one page and then no more", async () => {
    // Given
    const api = inboxOf(300);
    let answers: "all" | "newest" | "two" = "all";
    let asked = 0;
    api.server.on("GET", "/api/v0/conversations", ({ url }, earlier) => {
      asked++;
      const fails =
        (answers === "newest" && url.searchParams.has("before")) ||
        (answers === "two" && asked > 2);
      return fails ? problem(serverError) : earlier();
    });
    const { client } = await open(api);
    await expect.element(rowOf(299)).toBeVisible();
    await toLastRowUntil(() => expect(rowsLoaded()).toBeGreaterThanOrEqual(100));
    answers = "newest";
    await toLastRowUntil(() => expect(olderFailure().query()).not.toBeNull());
    const loaded = rowsLoaded();

    // When the page that failed answers, and one more read, but none after them.
    asked = 0;
    answers = "two";
    await userEvent.click(tryAgain());
    await expect.poll(() => asked).toBeGreaterThan(2);

    // Then
    await expect.element(tryAgain()).toBeVisible();
    await expect.element(olderFailure()).toBeVisible();
    expect(rowsLoaded()).toBeGreaterThanOrEqual(loaded);
    answers = "all";
    await refreshNewest(client);
    await expect.element(olderFailure()).not.toBeInTheDocument();
  });

  it("says a place is empty once its pages can be read again, after its last rows were archived meanwhile", async () => {
    // Given
    const api = inboxOf(3);
    const { client } = await open(api);
    await everyPageShown();
    let away = true;
    api.server.on("GET", "/api/v0/conversations", (_, earlier) =>
      away ? problem(serverError) : earlier(),
    );
    await archiveShown();
    await expect.element(firstPageFailure()).toBeVisible();

    // When
    away = false;
    await refreshNewest(client);

    // Then
    await expect.element(page.getByRole("heading", { name: "Nothing in Inbox" })).toBeVisible();
    await expect.element(firstPageFailure()).not.toBeInTheDocument();
  });

  it("takes a row archived elsewhere out once amplop answers again, after a read that followed newer mail failed", async () => {
    // Given a refresh that found a reply, and then could not read the rows
    // below it, by which the list takes no change any more.
    const api = inboxOf(12);
    const { client } = await open(api);
    await everyPageShown();
    api.failOlder = serverError;
    const replied = conversation(6, { date: conversation(20).date });
    api.conversations = api.conversations.map((row) => (row.id === replied.id ? replied : row));
    await refreshNewest(client);
    await expect.element(olderFailure()).toBeVisible();

    // When amplop answers again, and a row is archived on another device.
    api.failOlder = undefined;
    await refreshNewest(client);
    api.conversations = api.conversations.filter((row) => row.id !== conversation(10).id);
    await refreshNewest(client);

    // Then
    await expect.element(rowOf(10)).not.toBeInTheDocument();
    await expect.poll(() => subjectsShown()[0]).toBe("Subject 6");
  });

  it("puts focus on the row above Try again as that goes, and keeps the list's place", async () => {
    // Given a member who left the first row for the list's end, by mouse, and
    // scrolled a little back up. The clock stands still, so for the list that
    // scroll is still going on, and it draws the rows above last in the page.
    fakeClock();
    const api = inboxOf(300);
    await openOnFirstRow(api);
    // The list scrolls the row in focus into view a frame later.
    await twoFrames();
    api.failOlder = serverError;
    const list = grid().element();
    await waitFor(() => {
      list.scrollTop = list.scrollHeight;
      expect(olderFailure().query()).not.toBeNull();
    });
    await twoFrames();
    list.scrollTop -= 3 * boxOf(rowOf(250)).height;
    await twoFrames();
    const above = rowOf(253);
    await expect.element(above).toBeInside(grid());
    api.failOlder = undefined;

    // When
    await userEvent.click(tryAgain());

    // Then
    await expect.element(olderFailure()).not.toBeInTheDocument();
    await waitFor(() => expect(grid()).toContainFocus());
    await twoFrames();
    await expect.element(above).toBeInside(grid());
    // That row, or a next one, once the room the failure took shows it whole.
    const focused = document.activeElement ?? document.body;
    expect(focused).toBeInside(grid());
    expect(boxOf(grid()).bottom - boxOf(focused).bottom).toBeLessThan(boxOf(above).height);
  });

  it("puts focus on the last row as Try again goes from a list short enough to show its last line", async () => {
    // Given a list of 5, one archived, which could not be read again.
    const api = inboxOf(5);
    await open(api);
    await everyPageShown();
    let fails = true;
    api.server.on("GET", "/api/v0/conversations", (_, earlier) =>
      fails ? problem(serverError) : earlier(),
    );
    await archiveRow(4);
    await expect.element(olderFailure()).toBeVisible();
    fails = false;

    // When
    await userEvent.click(tryAgain());

    // Then
    await expect.element(olderFailure()).not.toBeInTheDocument();
    await everyPageShown();
    await expect.element(rowOf(0)).toHaveFocus();
  });

  it("keeps the list's place as Try again goes in a box lower than a row", async () => {
    // Given a member at the end of a list in a window too low to show a row
    // whole, also once the failure's room is the list's.
    const api = inboxOf(60);
    await open(api);
    api.failOlder = serverError;
    await toLastRowUntil(() => expect(olderFailure().query()).not.toBeNull());
    api.failOlder = undefined;
    const row = boxOf(rowOf(10)).height;
    await page.viewport(drawerSize.width, 120);
    await twoFrames();
    expect(boxOf(grid()).height + boxOf(olderFailure()).height).toBeLessThan(row);
    const { scrollTop } = grid().element();
    expect(scrollTop).toBeGreaterThan(10 * row);

    // When
    focusOn(tryAgain());
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(olderFailure()).not.toBeInTheDocument();
    await waitFor(() => expect(grid()).toContainFocus());
    await twoFrames();
    expect(Math.abs(grid().element().scrollTop - scrollTop)).toBeLessThan(row);
  });

  it("never says a place is empty while Try again reads a list whose loaded rows all left", async () => {
    // Given an Inbox of 60 whose loaded rows, 50 shown and one more, are
    // archived while the rows after them can't be read.
    const clock = fakeClock();
    const api = inboxOf(60);
    await open(api);
    api.failOlder = serverError;
    await archiveLoaded();
    await expect.element(firstPageFailure()).toBeVisible();

    api.failOlder = undefined;
    const reads = gateReads(api);

    // When
    await userEvent.click(tryAgain());
    await rounds(clock, 3);

    // Then
    await expect.element(firstPageFailure()).toBeVisible();
    await expect.element(page.getByRole("button", { name: "Trying again..." })).toBeVisible();
    // The rows of the page that failed show as soon as it is read.
    await reads.next("answers");
    await expect.element(page.getByRole("row", { name: /Subject 8,/ })).toBeVisible();
    await expect.element(olderFailure()).toBeVisible();
    reads.rest("answers");
    await expect.element(olderFailure()).not.toBeInTheDocument();
    await expect.element(page.getByRole("row", { name: /Subject 8,/ })).toBeVisible();
  });

  it("gives the code of the latest failure once Try again failed on such a list", async () => {
    // Given
    const api = inboxOf(60);
    await open(api);
    let code = 0;
    let failing = false;
    api.server.on("GET", "/api/v0/conversations", (_, earlier) => {
      if (!failing) return earlier();
      code++;
      const answer = problem(serverError);
      answer.headers.set("X-Request-ID", `request-${code}`);
      return answer;
    });
    await expect.element(page.getByRole("row", { name: /Subject 59,/ })).toBeVisible();
    failing = true;
    await archiveLoaded();
    await expect.element(firstPageFailure()).toMatchTextContent("request-1");

    // When
    await userEvent.click(tryAgain());

    // Then
    await waitFor(() => expect(code).toBeGreaterThan(1));
    await expect.element(firstPageFailure()).toMatchTextContent(`request-${code}`);
  });

  it("gives the code of a failure that comes after one Try again met and mended", async () => {
    // Given a list whose Try again failed once and then worked.
    const api = inboxOf(60);
    await open(api);
    let code = 0;
    let failing = false;
    api.server.on("GET", "/api/v0/conversations", (_, earlier) => {
      if (!failing) return earlier();
      code++;
      const answer = problem(serverError);
      answer.headers.set("X-Request-ID", `request-${code}`);
      return answer;
    });
    await expect.element(rowOf(59)).toBeVisible();
    failing = true;
    await archiveLoaded();
    await expect.element(firstPageFailure()).toMatchTextContent("request-1");
    await userEvent.click(tryAgain());
    await waitFor(() => expect(code).toBeGreaterThan(1));
    await expect.element(firstPageFailure()).toMatchTextContent(`request-${code}`);
    failing = false;
    await userEvent.click(tryAgain());
    await everyPageShown();
    const before = code;

    // When its last rows leave, and what follows can't be read.
    failing = true;
    await archiveShown();

    // Then
    await expect.element(firstPageFailure()).toBeVisible();
    await expect.element(firstPageFailure()).toMatchTextContent(`request-${before + 1}`);
  });

  it("says offline that a list whose loaded rows all left waits, and loads it once back online", async () => {
    // Given
    const api = inboxOf(60);
    await open(api);
    api.failOlder = serverError;
    await archiveLoaded();
    await expect.element(firstPageFailure()).toBeVisible();
    api.failOlder = undefined;
    onlineManager.setOnline(false);

    // When
    await userEvent.click(tryAgain());

    // Then
    const waits = page.getByRole("button", { name: "Tries again when you're back online." });
    await expect.element(waits).toBeVisible();
    await expect.element(firstPageFailure()).toBeVisible();
    onlineManager.setOnline(true);
    await expect.element(page.getByRole("row", { name: /Subject 8,/ })).toBeVisible();
    await expect.element(firstPageFailure()).not.toBeInTheDocument();
  });

  it.each([
    { what: "the page that failed", nth: 1 },
    { what: "the list anew", nth: 2 },
  ])(
    "reads no mail once the member's data is dropped while Try again reads $what",
    async ({ nth }) => {
      // Given
      const clock = fakeClock();
      const api = inboxOf(60);
      const { client } = await open(api);
      api.failOlder = serverError;
      await archiveLoaded();
      await expect.element(firstPageFailure()).toBeVisible();
      api.failOlder = undefined;
      let asked = 0;
      const answer = held();
      api.server.on("GET", "/api/v0/conversations", async (_, earlier) => {
        asked++;
        if (asked === nth) await answer.promise;
        return earlier();
      });
      await userEvent.click(tryAgain());
      await waitFor(() => expect(asked).toBe(nth));

      // When, as at a sign-out.
      clearAccountData(client);
      answer.resolve();
      await rounds(clock, 5);

      // Then
      expect(asked).toBe(nth);
    },
  );

  it("loads older conversations again, also after all that was shown was read again and failed", async () => {
    // Given
    const { api } = await openFailedAnew();
    api.failOlder = undefined;

    // When
    await userEvent.click(tryAgain());

    // Then
    await expect.element(olderFailure()).not.toBeInTheDocument();
    await toLastRowUntil(() => expect(rowOf(0).query()).not.toBeNull());
  });

  it("reads no mail once the member's data is dropped while Try again reads a page it had read before", async () => {
    // Given an outage that met the newest page too, read before: the one load
    // of mail left that failed.
    const { api, client, clock } = await openFailedAnew();
    const failedLoads = () =>
      client.getQueryCache().findAll({
        type: "active",
        predicate: ({ state }) => state.error instanceof ApiError,
      });
    expect(failedLoads()).toHaveLength(0);
    api.failNext = serverError;
    await refreshNewest(client);
    expect(failedLoads()).toHaveLength(1);
    api.failOlder = undefined;
    let asked = 0;
    const answer = held();
    api.server.on("GET", "/api/v0/conversations", async (_, earlier) => {
      asked++;
      await answer.promise;
      return earlier();
    });
    await userEvent.click(tryAgain());
    await waitFor(() => expect(asked).toBe(1));

    // When, as at a sign-out.
    clearAccountData(client);
    answer.resolve();
    await rounds(clock, 5);

    // Then
    expect(asked).toBe(1);
  });

  it("shows older conversations read again while the open conversation is still being read", async () => {
    // Given
    const api = inboxOf(300);
    await open(api, `/mail/inbox/${conversation(299).id}`);
    api.failOlder = serverError;
    const failed = page.getByText("Couldn't load older conversations.");
    await toLastRowUntil(() => expect(failed.query()).not.toBeNull());
    api.failOlder = undefined;
    const answer = held();
    api.server.on("GET", "/api/v0/conversations/{id}", async (_, earlier) => {
      await answer.promise;
      return earlier();
    });

    // When
    await userEvent.click(tryAgain());

    // Then
    await expect.element(failed).not.toBeInTheDocument();
    answer.resolve();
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

/**
 * archiveShown picks every conversation the list shows and archives them, in
 * requests of 25 (the contract's conversationActionBodyIdsMax).
 */
async function archiveShown() {
  await expect.element(grid()).toBeVisible();
  const first = grid().getByRole("row").first().element();
  if (first instanceof HTMLElement) first.focus();
  await userEvent.keyboard("{ControlOrMeta>}a{/ControlOrMeta}");
  await userEvent.click(page.getByRole("button", { name: "Archive" }).first());
}

/**
 * archiveLoaded archives every conversation the list has read of an Inbox of
 * 60, whose next page can't come: the 50 it shows, then the few it read ahead
 * to know that there are more, which show in their place.
 */
async function archiveLoaded() {
  await archiveShown();
  await expect.element(page.getByRole("row", { name: /Subject 9,/ })).toBeVisible();
  await archiveShown();
  await expect.element(grid().getByRole("row", { name: /Subject/ })).not.toBeInTheDocument();
}

const everything = () => page.getByText(/^That's everything amplop has copied/);
const later = () =>
  page.getByText("You're offline. Older conversations load when the connection returns.");

describe("the list's end", () => {
  it("says offline that older conversations load later", async () => {
    // Given
    await open(inboxOf(60));
    await expect.element(grid()).toBeVisible();
    connection().drop();

    // When
    await toLastRowUntil(() => expect(later().query()).not.toBeNull());

    // Then
    await expect.element(later()).toBeVisible();
    expect(everything().query()).toBeNull();
  });

  it("loads the older conversations by itself once the connection returns", async () => {
    // Given
    await open(inboxOf(60));
    await expect.element(grid()).toBeVisible();
    const net = connection();
    net.drop();
    await toLastRowUntil(() => expect(later().query()).not.toBeNull());

    // When
    net.restore();

    // Then: the first after the 50 the list had shown.
    await expect.element(page.getByRole("row", { name: /Subject 9,/ })).toBeInTheDocument();
    await expect.element(later()).not.toBeInTheDocument();
  });

  it("is still named offline where nothing older is left", async () => {
    // Given
    await open(inboxOf(3));
    await expect.element(everything()).toBeVisible();

    // When
    onlineManager.setOnline(false);

    // Then
    await expect.element(page.getByRole("region", { name: "Offline" })).toBeVisible();
    await expect.element(everything()).toBeVisible();
    await expect.element(later()).not.toBeInTheDocument();
  });

  it("says the same once every loaded conversation was archived, though the browser says offline", async () => {
    // Given: an amplop the browser still reaches, e.g. on a home network.
    await open(inboxOf(60));
    await expect.element(grid()).toBeVisible();
    onlineManager.setOnline(false);

    // When
    await archiveLoaded();

    // Then
    await expect.element(later()).toBeVisible();
    expect(everything().query()).toBeNull();
  });

  it("gives way to the next rows while Archive of every one it shows waits for its answer", async () => {
    // Given
    const api = inboxOf(60);
    const answer = held();
    api.server.on("POST", "/api/v0/conversations/actions", async (_, act) => {
      await answer.promise;
      return act();
    });
    await open(api);

    // When
    await archiveShown();

    // Then: the list had not read this one ahead.
    await expect.element(page.getByRole("row", { name: /Subject 4,/ })).toBeVisible();
    expect(api.actions).toEqual([]);
    answer.resolve();
  });

  it("says that older ones load as they are read after Archive of every one it shows", async () => {
    // Given
    const api = inboxOf(60);
    await open(api);
    await expect.element(grid()).toBeVisible();
    const read = holdReads(api.server, "/api/v0/conversations");

    // When: the few read ahead take their place.
    await archiveShown();
    await expect.element(page.getByRole("row", { name: /Subject 9,/ })).toBeVisible();

    // Then
    await expect.element(grid().getByText("Loading older conversations...")).toBeInTheDocument();
    read.resolve();
  });

  it("is not named while the next rows are being read after every loaded one was archived", async () => {
    // Given
    const api = inboxOf(60);
    await open(api);
    await expect.element(grid()).toBeVisible();
    const read = holdReads(api.server, "/api/v0/conversations");

    // When
    await archiveLoaded();

    // Then: the rows' placeholder, as while a place is first read.
    await expect.poll(() => document.querySelector("main [aria-busy='true']")).not.toBeNull();
    expect(everything().query()).toBeNull();
    expect(page.getByText("Nothing in Inbox").query()).toBeNull();
    read.resolve();
    await expect.element(page.getByRole("row", { name: /Subject 4,/ })).toBeVisible();
  });

  it("says at once that the place is empty when its last conversations are archived", async () => {
    // Given
    const api = inboxOf(3);
    await open(api);
    await expect.element(everything()).toBeVisible();
    const read = holdReads(api.server, "/api/v0/conversations");

    // When
    await archiveShown();

    // Then
    await expect.element(page.getByRole("heading", { name: "Nothing in Inbox" })).toBeVisible();
    read.resolve();
  });

  it("says that the place is empty once a read of the next ones finds that they left it too", async () => {
    // Given: every loaded one archived, and the rest archived elsewhere.
    const api = inboxOf(60);
    const { client } = await open(api);
    await expect.element(grid()).toBeVisible();
    const { conversations } = mailData(client);
    api.conversations = api.conversations.filter((row) => conversations.has(row.id));
    const read = holdReads(api.server, "/api/v0/conversations");
    await archiveLoaded();
    await expect.poll(() => api.conversations.some((row) => row.inbox)).toBe(false);
    await expect.poll(() => document.querySelector("main [aria-busy='true']")).not.toBeNull();

    // When
    read.resolve();

    // Then
    await expect.element(page.getByRole("heading", { name: "Nothing in Inbox" })).toBeVisible();
  });

  it("offers Try again when no row is left and the next ones can't be read", async () => {
    // Given
    const api = inboxOf(60);
    await open(api);
    await expect.element(grid()).toBeVisible();
    api.server.on("GET", "/api/v0/conversations", () => problem(serverError));

    // When
    await archiveLoaded();
    await expect.poll(() => api.actions.length).toBe(3);
    await twoFrames();

    // Then
    await expect.element(firstPageFailure()).toBeVisible();
    await expect.element(tryAgain()).toBeVisible();
    expect(everything().query()).toBeNull();
  });
});

describe("the rows while changes wait for one before them", () => {
  it("draw none anew, and keep focus, as the first is answered", async () => {
    // Given: two archived, the first of which is on its way.
    await page.viewport(fullSize.width, fullSize.height);
    const api = mailApi(
      Array.from({ length: 6 }, (_, n) => conversation(n + 1)),
      one,
    );
    const answer = held();
    api.server.once("POST", "/api/v0/conversations/actions", async (_, act) => {
      await answer.promise;
      return act();
    });
    await open(api);
    await archiveRow(6);
    await expect.element(rowOf(6)).not.toBeInTheDocument();
    await archiveRow(5);
    await expect.element(rowOf(5)).not.toBeInTheDocument();
    const focused = document.activeElement;
    const drawn: Node[] = [];
    const watch = new MutationObserver((records) => {
      drawn.push(...records.flatMap((record) => [...record.addedNodes]));
    });
    watch.observe(grid().element(), { childList: true, subtree: true });

    // When
    answer.resolve();
    await expect.poll(() => api.actions.length).toBe(2);
    await twoFrames();
    watch.disconnect();

    // Then
    expect(drawn).toEqual([]);
    expect(document.activeElement).toBe(focused);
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

  it("reads a list no more at a check for new mail once the member left it", async () => {
    // Given the Inbox left for Starred.
    const clock = fakeClock();
    const api = mailApi([conversation(2, { starred: true }), conversation(1)], one);
    const { client, router } = await open(api);
    await expect.element(rowOf(1)).toBeVisible();
    await router.navigate({ to: "/mail/$place", params: { place: "starred" } });
    await expect.element(rowOf(1)).not.toBeInTheDocument();
    await expect.element(rowOf(2)).toBeVisible();

    // When less than the 5 s passed that TanStack DB would keep the Inbox's rows
    // by itself.
    await clock.advance(100);

    // Then
    await expect.poll(() => placesRead(api, client)).toEqual(["starred"]);
  });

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

  it("shows every conversation when the member comes back while an archive waits", async () => {
    // Given an old conversation open, so the pane holds its row, and two archived.
    const api = inboxOf(120);
    const answers = [held(), held()];
    let sent = 0;
    api.server.on("POST", "/api/v0/conversations/actions", async (_, earlier) => {
      await answers[sent++].promise;
      return earlier();
    });
    const { client, router } = await open(api, `/mail/inbox/${conversation(3).id}`);
    await expect.element(rowOf(119)).toBeVisible();
    const mail = { client, ...mailData(client) };
    const archives = [117, 118].map((n) =>
      runAction(mail, { action: "archive", ids: [conversation(n).id] }),
    );

    // When the first is answered while the member is in another place, whose list
    // has none of these rows, and they come back before the second is, the open
    // conversation read before the list,
    await router.navigate({ to: "/mail/$place", params: { place: "sent" } });
    await waitFor(() => expect(mail.conversations.has(conversation(119).id)).toBe(false));
    answers[0].resolve();
    await archives[0];
    const list = held();
    api.server.on("GET", "/api/v0/conversations", async (_, earlier) => {
      const answer = earlier();
      await list.promise;
      return answer;
    });
    router.history.back();
    await waitFor(() => expect(mail.conversations.has(conversation(3).id)).toBe(true));
    list.resolve();
    await expect.element(rowOf(119)).toBeVisible();
    await waitFor(() => expect(client.isFetching()).toBe(0));
    answers[1].resolve();
    await archives[1];

    // Then the list ends with the oldest one, and holds every one before it.
    await toLastRowUntil(() => expect(rowOf(0).query()).not.toBeNull());
    await expect.element(grid()).toHaveAttribute("aria-rowcount", "118");
  });

  it("shows every conversation when the member comes back after an archive", async () => {
    // Given an old conversation open, so the pane holds its row, one archived, and
    // another place opened.
    const api = inboxOf(120);
    const { client, router } = await open(api, `/mail/inbox/${conversation(3).id}`);
    await expect.element(rowOf(119)).toBeVisible();
    const mail = { client, ...mailData(client) };
    await runAction(mail, { action: "archive", ids: [conversation(117).id] });
    await router.navigate({ to: "/mail/$place", params: { place: "sent" } });
    await waitFor(() => expect(mail.conversations.has(conversation(119).id)).toBe(false));

    // When the member comes back,
    router.history.back();

    // Then the list ends with the oldest one, and holds every one before it.
    await expect.element(rowOf(119)).toBeVisible();
    await toLastRowUntil(() => expect(rowOf(0).query()).not.toBeNull());
    await expect.element(grid()).toHaveAttribute("aria-rowcount", "119");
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

  it("puts the next row in the first one's place when that one moves to the top", async () => {
    // Given
    const api = inboxOf(40);
    const client = await openScrolled(api, 10.5);
    const { height } = boxOf(rowOf(29));
    expect(aboveEdge(rowOf(29))).toBeCloseTo(height / 2, 0);
    const replied = api.conversations.find((c) => c.subject === "Subject 29");
    if (replied) replied.date = new Date(Date.UTC(2026, 10, 13, 9, 30)).toISOString();

    // When
    await refreshNewest(client);

    // Then
    await expect.element(page.getByRole("button", { name: "1 new conversation" })).toBeVisible();
    await expect.poll(() => aboveEdge(rowOf(28))).toBeCloseTo(height / 2, 0);
  });

  it("puts the next row in the first one's place when that one is archived with those above it", async () => {
    // Given
    const api = inboxOf(40);
    await openOnFirstRow(api);
    await userEvent.keyboard("{ }{ArrowDown}{ }{ArrowDown}{ }{ArrowDown}{ }");
    const { height } = boxOf(rowOf(36));
    grid().element().scrollTop = 3.5 * height;
    await anchored(api);
    expect(aboveEdge(rowOf(36))).toBeCloseTo(height / 2, 0);

    // When
    await userEvent.click(
      page
        .getByRole("toolbar", { name: "Picked conversations" })
        .getByRole("button", { name: "Archive" }),
    );

    // Then
    await expect.element(rowOf(35)).toHaveFocus();
    await expect.poll(() => aboveEdge(rowOf(35))).toBeCloseTo(height / 2, 0);
  });

  it("keeps the first row in place when the one picked row, above it, is archived", async () => {
    // Given
    const api = inboxOf(40);
    await openOnFirstRow(api);
    await userEvent.keyboard("{ }");
    const { height } = boxOf(rowOf(36));
    grid().element().scrollTop = 3.5 * height;
    await anchored(api);
    expect(aboveEdge(rowOf(36))).toBeCloseTo(height / 2, 0);

    // When
    await userEvent.click(
      page
        .getByRole("toolbar", { name: "Picked conversations" })
        .getByRole("button", { name: "Archive" }),
    );

    // Then
    await expect.element(rowOf(39)).not.toBeInTheDocument();
    await expect.element(rowOf(38)).toHaveFocus();
    await expect.poll(() => aboveEdge(rowOf(36))).toBeCloseTo(height / 2, 0);
  });

  it("keeps the first row in place when more rows above it leave than are left below the screen", async () => {
    // Given
    const api = inboxOf(40);
    const client = await openOnFirstRow(api);
    await userEvent.keyboard("{End}");
    await expect.element(rowOf(0)).toHaveFocus();
    await anchored(api);
    const { height } = boxOf(rowOf(0));
    // One row and a half is left below the screen, less than the three that go.
    grid().element().scrollTop -= 1.5 * height;
    await twoFrames();
    const first = rowOf(39 - Math.floor(grid().element().scrollTop / height));
    const above = aboveEdge(first);
    api.conversations.splice(30, 3);

    // When
    await refreshNewest(client);

    // Then
    await expect.element(grid()).toHaveAttribute("aria-rowcount", "37");
    await twoFrames();
    expect(aboveEdge(first)).toBeCloseTo(above, 0);
  });

  it("shows the row in focus when the picked rows above it are archived from the toolbar by key", async () => {
    // Given
    const api = inboxOf(40);
    await openOnFirstRow(api);
    await userEvent.keyboard("{ }{ArrowDown}{ }");
    grid().element().scrollTop = 3.5 * boxOf(rowOf(38)).height;
    await anchored(api);
    const archive = page
      .getByRole("toolbar", { name: "Picked conversations" })
      .getByRole("button", { name: "Archive" });
    archive.element().focus();

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(rowOf(37)).toHaveFocus();
    await twoFrames();
    await expect.element(rowOf(37)).toBeInside(grid());
  });

  it("brings the next row whole into view when the first one, cut, is archived by its own button by key", async () => {
    // Given
    const api = inboxOf(40);
    await openScrolled(api, 10);
    const first = rowOf(28);
    first.element().focus();
    await userEvent.keyboard("{ArrowRight}");
    await expect.element(first.getByRole("button", { name: "Archive" })).toHaveFocus();
    // The list scrolls what takes focus into view a frame later.
    await twoFrames();
    grid().element().scrollTop = 11.5 * boxOf(first).height;
    await twoFrames();

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(rowOf(27)).toHaveFocus();
    await expect.element(rowOf(27)).toBeInside(grid());
  });

  it("keeps the row at the upper edge in place when the one above it leaves, at a text size that gives rows a broken height", async () => {
    // Given
    // 19 px text: rows of 90.25 px. The browser stops the list at a whole
    // pixel, so a quarter of a pixel of the row above still shows.
    textSize(118.75);
    const api = inboxOf(40);
    const client = await openOnFirstRow(api);
    await userEvent.keyboard("{ArrowDown}".repeat(28));
    await expect.element(rowOf(11)).toHaveFocus();
    await userEvent.keyboard("{ArrowUp}".repeat(11));
    await expect.element(rowOf(22)).toHaveFocus();
    await anchored(api);
    await expect.element(rowOf(22)).toLineUpWith(grid(), "top");
    expect(aboveEdge(rowOf(22))).toBeLessThan(0);
    api.conversations.splice(23, 1);

    // When
    await refreshNewest(client);

    // Then
    await expect.element(rowOf(23)).not.toBeInTheDocument();
    await expect.element(rowOf(22)).toLineUpWith(grid(), "top");
  });

  it("keeps the first row in place when new mail comes just as the member scrolls", async () => {
    // Given
    const api = inboxOf(40);
    const client = await openOnFirstRow(api);
    await twoFrames();
    const { height } = boxOf(rowOf(39));
    const letThrough = holdScrollEvents();
    grid().element().scrollTop = 10.5 * height;
    api.conversations.push(conversation(100));

    // When
    await refreshNewest(client);
    letThrough();

    // Then
    await expect.poll(() => aboveEdge(rowOf(29))).toBeCloseTo(height / 2, 0);
  });

  it("keeps the first row in place on a phone when one above it leaves while a conversation covers the list", async () => {
    // Given
    const api = inboxOf(40);
    await page.viewport(phoneSize.width, phoneSize.height);
    const client = await openScrolled(api, 5);
    const { height } = boxOf(rowOf(34));
    grid().element().scrollTop = 10.5 * height;
    await twoFrames();
    await takesPointer(rowOf(27));
    await clickPlaceOf(rowOf(27).element());
    await expect.element(page.getByRole("button", { name: "Back to list" })).toBeVisible();
    api.conversations.splice(35, 1);
    await refreshNewest(client);

    // When
    await userEvent.click(page.getByRole("button", { name: "Back to list" }));

    // Then
    await expect.poll(() => aboveEdge(rowOf(29))).toBeCloseTo(height / 2, 0);
  });

  it("keeps the first row in place when a window made wider shows a list again that got shorter than its place", async () => {
    // Given
    const api = inboxOf(49);
    await page.viewport(phoneSize.width, phoneSize.height);
    const client = await openScrolled(api, 5);
    const { height } = boxOf(rowOf(43));
    grid().element().scrollTop = 25.5 * height;
    await twoFrames();
    await takesPointer(rowOf(21));
    await clickPlaceOf(rowOf(21).element());
    await expect.element(page.getByRole("button", { name: "Back to list" })).toBeVisible();
    // 18 of the 25 rows above the screen.
    api.conversations.splice(30, 18);
    await refreshNewest(client);
    // The list hears of them while it is hidden.
    await twoFrames();

    // When
    // The list shows beside the conversation, and focus stays there.
    await page.viewport(fullSize.width, fullSize.height);

    // Then
    await expect.element(rowOf(23)).toBeVisible();
    await twoFrames();
    expect(aboveEdge(rowOf(23))).toBeCloseTo(height / 2, 0);
  });

  it("keeps the first row in place on a phone when the conversation that covers the list is archived, after the list got shorter than its place", async () => {
    // Given
    const api = inboxOf(49);
    await page.viewport(phoneSize.width, phoneSize.height);
    const client = await openScrolled(api, 5);
    const { height } = boxOf(rowOf(43));
    grid().element().scrollTop = 25.5 * height;
    await twoFrames();
    await takesPointer(rowOf(21));
    await clickPlaceOf(rowOf(21).element());
    await expect.element(page.getByRole("button", { name: "Back to list" })).toBeVisible();
    // 18 of the 25 rows above the screen.
    api.conversations.splice(30, 18);
    await refreshNewest(client);
    // The list hears of them while it is hidden.
    await twoFrames();

    // When
    await userEvent.click(page.getByRole("button", { name: "Archive" }));

    // Then
    await expect.element(rowOf(23)).toBeVisible();
    await twoFrames();
    expect(aboveEdge(rowOf(23))).toBeCloseTo(height / 2, 0);
  });

  it("stays where the member scrolled just as the window gets lower, after a conversation covered the list", async () => {
    // Given
    const api = inboxOf(40);
    await page.viewport(phoneSize.width, phoneSize.height);
    await openScrolled(api, 5);
    const { height } = boxOf(rowOf(34));
    await takesPointer(rowOf(32));
    await clickPlaceOf(rowOf(32).element());
    await userEvent.click(page.getByRole("button", { name: "Back to list" }));
    await expect.poll(() => aboveEdge(rowOf(34))).toBeCloseTo(0, 0);
    await twoFrames();
    const before = boxOf(grid()).height;
    const letThrough = holdScrollEvents();
    grid().element().scrollTop = 10.5 * height;

    // When
    await page.viewport(phoneSize.width, phoneSize.height - height);
    await expect.poll(() => boxOf(grid()).height).toBeLessThan(before);
    await twoFrames();
    letThrough();

    // Then
    expect(grid().element().scrollTop).toBe(10.5 * height);
  });

  it("goes on to its place with the next change of rows when a lower window lets a list too short for it scroll further", async () => {
    // Given
    const api = inboxOf(40);
    const client = await openOnFirstRow(api);
    await userEvent.keyboard("{End}");
    await expect.element(rowOf(0)).toHaveFocus();
    await anchored(api);
    await twoFrames();
    const { height } = boxOf(rowOf(0));
    const first = rowOf(39 - Math.floor(grid().element().scrollTop / height));
    const above = aboveEdge(first);
    api.conversations.splice(0, 2);
    await refreshNewest(client);
    await expect.element(grid()).toHaveAttribute("aria-rowcount", "38");
    await twoFrames();
    // Lower by the two rows that left: the list can scroll as far as before.
    await page.viewport(fullSize.width, fullSize.height - 2 * height);
    await twoFrames();
    api.conversations.splice(4, 1, conversation(6, { unread: true }));

    // When
    await refreshNewest(client);

    // Then
    await expect.element(rowOf(6)).toHaveAccessibleName(/unread/i);
    await expect.poll(() => aboveEdge(first)).toBeCloseTo(above, 0);
  });

  it("keeps its place with no error from React", async () => {
    // Given
    const api = inboxOf(40);
    const client = await openScrolled(api, 10.5);
    const { height } = boxOf(rowOf(29));
    const errors = vi.spyOn(console, "error");
    api.conversations.splice(35, 1);

    // When
    await refreshNewest(client);

    // Then
    await expect.element(grid()).toHaveAttribute("aria-rowcount", "39");
    await expect.poll(() => aboveEdge(rowOf(29))).toBeCloseTo(height / 2, 0);
    expect(errors).not.toHaveBeenCalled();
  });

  it("opens a conversation at the first click after the list kept its place", async () => {
    // Given
    const api = inboxOf(40);
    const client = await openScrolled(api, 10.5);
    const { height } = boxOf(rowOf(29));
    if (document.activeElement instanceof HTMLElement) document.activeElement.blur();
    api.conversations.splice(35, 1);
    await refreshNewest(client);
    // Until the list hears of the change, its rows stand in the same place and
    // can take the pointer: a click then comes just as the list scrolls. The
    // browser's own event of that scroll comes a frame after it.
    await expect.element(grid()).toHaveAttribute("aria-rowcount", "39");
    await twoFrames();
    expect(aboveEdge(rowOf(29))).toBeCloseTo(height / 2, 0);
    await takesPointer(rowOf(27));

    // When
    await clickPlaceOf(rowOf(27).element());

    // Then
    await expect.element(rowOf(27)).toHaveAttribute("aria-current", "page");
  });

  it("opens a conversation at the first click after one left at the list's end", async () => {
    // Given
    const api = inboxOf(40);
    const client = await openOnFirstRow(api);
    await userEvent.keyboard("{End}");
    await expect.element(rowOf(0)).toHaveFocus();
    await anchored(api);
    if (document.activeElement instanceof HTMLElement) document.activeElement.blur();
    api.conversations.splice(4, 1);
    await refreshNewest(client);
    await expect.element(rowOf(4)).not.toBeInTheDocument();
    await twoFrames();
    await takesPointer(rowOf(3));
    // The rows change again, with the list still too short for its place: it
    // does not move, so a click right after counts.
    api.conversations.splice(5, 1, conversation(6, { unread: true }));
    await refreshNewest(client);
    await expect.element(rowOf(6)).toHaveAccessibleName(/unread/i);

    // When
    await clickPlaceOf(rowOf(3).element());

    // Then
    await expect.element(rowOf(3)).toHaveAttribute("aria-current", "page");
  });

  it("shows new mail at once when the list got short enough to fit", async () => {
    // Given
    const api = inboxOf(12);
    const client = await openOnFirstRow(api);
    const { height } = boxOf(rowOf(11));
    // Half a row more than 11 rows and the list's end line take.
    await page.viewport(fullSize.width, fullSize.height - boxOf(grid()).height + 12.5 * height);
    grid().element().scrollTop = height / 2;
    await anchored(api);
    api.conversations.splice(4, 1);
    await refreshNewest(client);
    await expect.element(rowOf(11)).toLineUpWith(grid(), "top");

    // When
    api.conversations.push(conversation(100));
    await refreshNewest(client);
    await expect.element(rowOf(100)).toBeInTheDocument();

    // Then
    await twoFrames();
    await expect.element(rowOf(100)).toBeInside(grid());
  });

  it("does not move a list that stands 1 px before a row when older mail comes below", async () => {
    // Given
    const api = inboxOf(80);
    const secondPage = holdOlderPages(api);
    await openScrolled(api, 36);
    const { height } = boxOf(rowOf(43));
    grid().element().scrollTop = 35 * height - 1;
    await twoFrames();

    // When
    secondPage.resolve();
    await expect.element(grid()).toHaveAttribute("aria-rowcount", "80");

    // Then
    await twoFrames();
    expect(grid().element().scrollTop).toBe(35 * height - 1);
  });

  it("lets a smooth scroll go on when older mail comes below", async () => {
    // Given
    const api = inboxOf(80);
    const secondPage = holdOlderPages(api);
    await openScrolled(api, 36);
    const { height } = boxOf(rowOf(43));
    grid()
      .element()
      .scrollTo({ top: 10 * height, behavior: "smooth" });
    await expect.poll(() => grid().element().scrollTop).toBeLessThan(35 * height);

    // When
    secondPage.resolve();
    await expect.element(grid()).toHaveAttribute("aria-rowcount", "80");

    // Then
    await expect.element(rowOf(69)).toLineUpWith(grid(), "top");
  });

  it("puts an archived row back in its place when the member undoes it", async () => {
    // Given
    const api = inboxOf(40);
    await openScrolled(api, 10.2);
    const { height } = boxOf(rowOf(29));
    const archive = rowOf(29).getByRole("button", { name: "Archive" });
    // A real mouse, which stays: rows take no pointer until the list's scroll
    // has ended. Until the row is drawn as hovered, a click there opens it.
    await userEvent.hover(document.documentElement, {
      position: middleOf(archive.element()),
      force: true,
    });
    await expect.element(archive).toHaveStyle("pointer-events: auto");
    await clickPlaceOf(archive.element());
    await expect.element(rowOf(29)).not.toBeInTheDocument();
    await expect.poll(() => aboveEdge(rowOf(28))).toBeCloseTo(0.2 * height, 0);

    // When
    await userEvent.click(page.getByRole("button", { name: "Undo" }));

    // Then
    await expect.poll(() => aboveEdge(rowOf(29))).toBeCloseTo(0.2 * height, 0);
  });

  it("shows a row that comes back after the next one was scrolled whole into view", async () => {
    // Given
    const api = inboxOf(40);
    const client = await openScrolled(api, 10.5);
    const [gone] = api.conversations.splice(29, 1);
    await refreshNewest(client);
    const { height } = boxOf(rowOf(28));
    await expect.poll(() => aboveEdge(rowOf(28))).toBeCloseTo(height / 2, 0);
    // As the list does for a row that takes focus by key.
    grid().element().scrollTop = 10 * height;
    await twoFrames();

    // When
    if (gone) api.conversations.splice(29, 0, gone);
    await refreshNewest(client);

    // Then
    await expect.element(rowOf(29)).toBeInside(grid());
  });

  it("goes back to its place when every row from the first on screen down leaves and comes back", async () => {
    // Given
    const api = inboxOf(40);
    const client = await openScrolled(api, 20.5);
    const { height } = boxOf(rowOf(19));
    const left = api.conversations.splice(0, 20);
    await refreshNewest(client);
    await expect.element(rowOf(20)).toBeInside(grid());

    // When
    api.conversations.unshift(...left);
    await refreshNewest(client);

    // Then
    await expect.poll(() => aboveEdge(rowOf(19))).toBeCloseTo(height / 2, 0);
  });

  it("keeps the first row in place at the list's very end when one comes back above it", async () => {
    // Given
    const api = inboxOf(40);
    const [gone] = api.conversations.splice(35, 1);
    const client = await openOnFirstRow(api);
    await userEvent.keyboard("{End}");
    await expect.element(rowOf(0)).toHaveFocus();
    await anchored(api);
    const above = aboveEdge(rowOf(0));

    // When
    if (gone) api.conversations.splice(35, 0, gone);
    await refreshNewest(client);

    // Then
    await expect.element(grid()).toHaveAttribute("aria-rowcount", "40");
    await expect.poll(() => aboveEdge(rowOf(0))).toBeCloseTo(above, 0);
  });

  it("puts a row of a page that came since in the first one's place", async () => {
    // Given
    const api = inboxOf(80);
    const secondPage = holdOlderPages(api);
    const client = await openScrolled(api, 36.5);
    const { height } = boxOf(rowOf(43));
    expect(aboveEdge(rowOf(43))).toBeCloseTo(height / 2, 0);
    secondPage.resolve();
    await everyPageShown();

    // When
    // Every row the list had as the member scrolled, from the first on screen
    // down, and one above it.
    api.conversations = api.conversations.filter((_, n) => n < 30 || (n > 43 && n !== 70));
    await refreshNewest(client);

    // Then
    await expect.element(rowOf(43)).not.toBeInTheDocument();
    await expect.poll(() => aboveEdge(rowOf(29))).toBeCloseTo(height / 2, 0);
  });

  it("takes an archived row out at once while the list's rows are read again", async () => {
    // Given
    const api = inboxOf(5);
    const { client } = await open(api);
    await expect.element(rowOf(4)).toBeVisible();
    api.conversations = api.conversations.filter((_, n) => n !== 3);
    const readAgain = await refreshHeld(api, client);

    // When
    await archiveRow(2);

    // Then
    await expect.element(rowOf(2)).not.toBeInTheDocument();
    readAgain.resolve();
  });

  it("brings a row back at once by Undo while the list's rows are read again", async () => {
    // Given
    const api = inboxOf(5);
    const { client } = await open(api);
    await archiveRow(2);
    await expect.element(rowOf(2)).not.toBeInTheDocument();
    const readAgain = await refreshHeld(api, client);

    // When
    await userEvent.click(page.getByRole("button", { name: "Undo" }));

    // Then
    await expect.element(rowOf(2)).toBeVisible();
    readAgain.resolve();
  });

  it("brings a row back among those of the same time in the server's order while the list's rows are read again", async () => {
    // Given
    const { date } = conversation(9);
    const api = mailApi(
      [4, 3, 2, 1, 0].map((n) => conversation(n, { date })),
      one,
    );
    const { client } = await open(api);
    await archiveRow(2);
    await expect.element(rowOf(2)).not.toBeInTheDocument();
    const readAgain = await refreshHeld(api, client);

    // When
    await userEvent.click(page.getByRole("button", { name: "Undo" }));

    // Then
    await expect.element(rowOf(2)).toBeVisible();
    // By ID, the highest first, as the API sorts one time's conversations. What
    // stands after them, while they are read, has no subject.
    expect(subjectsShown().filter(Boolean)).toEqual([4, 3, 2, 1, 0].map((n) => `Subject ${n}`));
    readAgain.resolve();
  });

  it("keeps a row out when Gmail no longer has the conversation archived on it", async () => {
    // Given
    const api = inboxOf(5);
    api.refuse[conversation(2).id] = "not-found";
    await open(api);
    await expect.element(rowOf(2)).toBeVisible();
    api.conversations = api.conversations.filter((row) => row.id !== conversation(2).id);

    // When
    await archiveRow(2);

    // Then
    await expect.element(page.getByText("It's no longer in Gmail.")).toBeVisible();
    await twoFrames();
    await expect.element(rowOf(2)).not.toBeInTheDocument();
    await expect.element(rowOf(1)).toBeVisible();
  });

  it("brings back the oldest row too at once while the list's rows are read again", async () => {
    // Given
    const api = inboxOf(5);
    const { client } = await open(api);
    await archiveRow(0);
    await expect.element(rowOf(0)).not.toBeInTheDocument();
    const readAgain = await refreshHeld(api, client);

    // When
    await userEvent.click(page.getByRole("button", { name: "Undo" }));

    // Then
    await expect.element(rowOf(0)).toBeVisible();
    readAgain.resolve();
  });

  it("shows no gap between new mail and its rows while they are read again", async () => {
    // Given
    const api = inboxOf(60);
    const { client } = await open(api);
    await expect.element(rowOf(59)).toBeVisible();
    // More than the newest page holds, so it does not reach the rows shown.
    for (let n = 60; n < 120; n++) api.conversations.push(conversation(n));

    // When
    const readAgain = await refreshHeld(api, client);
    await expect.poll(() => mailData(client).conversations.has(conversation(119).id)).toBe(true);
    await twoFrames();

    // Then
    // All rows are as they were, down to the last, and new mail comes with the
    // read's answer.
    expect(rowOf(119).query()).toBeNull();
    await expect.element(rowOf(59)).toBeVisible();
    await toLastRowUntil(() => expect(document.activeElement).toBe(rowOf(10).element()));
    readAgain.resolve();
    await expect.element(page.getByRole("button", { name: "60 new conversations" })).toBeVisible();
  });

  it("keeps an archived row out at the next refresh while the list's rows are read again", async () => {
    // Given
    const api = inboxOf(5);
    const { client } = await open(api);
    await expect.element(rowOf(4)).toBeVisible();
    api.conversations.push(conversation(5));
    const readAgain = await refreshHeld(api, client);
    await archiveRow(2);
    await expect.element(rowOf(2)).not.toBeInTheDocument();

    // When
    await readAgain.refresh();

    // Then
    // No read holds the row any more, so mail's data has dropped it.
    expect(mailData(client).conversations.has(conversation(2).id)).toBe(false);
    await twoFrames();
    await expect.element(rowOf(2)).not.toBeInTheDocument();
    readAgain.resolve();
  });

  it("keeps a row with a new reply in its place while the list's rows are read again", async () => {
    // Given
    const api = inboxOf(5);
    const { client } = await open(api);
    await expect.element(rowOf(4)).toBeVisible();
    const reply = conversation(2, { date: conversation(9).date });
    api.conversations = api.conversations.map((row) => (row.id === reply.id ? reply : row));

    // When
    const readAgain = await refreshHeld(api, client);
    const { conversations } = mailData(client);
    await expect.poll(() => conversations.get(reply.id)?.date).toBe(reply.date);
    await twoFrames();

    // Then
    // At the top it would stand over new mail the list does not have yet.
    expect(subjectsShown()[0]).toBe("Subject 4");
    readAgain.resolve();
    await expect.poll(() => subjectsShown()[0]).toBe("Subject 2");
  });

  it("keeps a replied row's time, as its hover shows it and as written, while the list's rows are read again", async () => {
    // Given
    const api = inboxOf(5);
    const { client } = await open(api);
    await expect.element(rowOf(4)).toBeVisible();
    const time = () => {
      const element = rowOf(2).element().querySelector("time");
      return { onHover: element?.title, written: element?.dateTime };
    };
    const before = time();
    const reply = conversation(2, { date: conversation(9).date });
    api.conversations = api.conversations.map((row) => (row.id === reply.id ? reply : row));

    // When
    const readAgain = await refreshHeld(api, client);
    const { conversations } = mailData(client);
    await expect.poll(() => conversations.get(reply.id)?.date).toBe(reply.date);
    await twoFrames();

    // Then
    expect(time()).toEqual(before);
    readAgain.resolve();
    await expect.poll(() => time().written).toBe(reply.date);
  });

  it("brings a refused row back at once though new mail pushed it out meanwhile", async () => {
    // Given
    const api = inboxOf(60);
    const { client } = await open(api);
    await expect.element(rowOf(59)).toBeVisible();
    const refusal = held();
    api.server.on("POST", "/api/v0/conversations/actions", async () => {
      await refusal.promise;
      return problem(serverError);
    });
    api.conversations = api.conversations.filter((row) => row.id !== conversation(58).id);
    const readAgain = await refreshHeld(api, client);
    const count = Number(grid().element().getAttribute("aria-rowcount"));
    const { conversations, placeCounts } = mailData(client);
    const target = conversation(11).id;
    const archived = runAction(
      { client, conversations, placeCounts },
      { action: "archive", ids: [target] },
    ).catch(() => "refused");
    await expect.element(grid()).toHaveAttribute("aria-rowcount", String(count - 1));
    for (let n = 60; n < 68; n++) api.conversations.push(conversation(n));
    await readAgain.refresh();

    // When
    refusal.resolve();

    // Then
    expect(await archived).toBe("refused");
    expect(conversations.has(target)).toBe(false);
    await expect.element(grid()).toHaveAttribute("aria-rowcount", String(count));
    readAgain.resolve();
  });

  it("lets new mail wait behind its button when the newest row had a reply while the rows are read again", async () => {
    // Given
    const api = inboxOf(60);
    const { client } = await open(api);
    await expect.element(rowOf(59)).toBeVisible();
    const reply = conversation(59, { date: conversation(70).date });
    api.conversations = api.conversations.map((row) => (row.id === reply.id ? reply : row));
    api.conversations.push(conversation(65));
    const readAgain = await refreshHeld(api, client);
    const { conversations } = mailData(client);
    await expect.poll(() => conversations.get(reply.id)?.date).toBe(reply.date);
    await twoFrames();

    // When
    grid().element().scrollTop = 900;
    await twoFrames();
    readAgain.resolve();

    // Then
    await expect.element(page.getByRole("button", { name: "2 new conversations" })).toBeVisible();
  });

  it("does not call a place empty while its new mail waits for the read", async () => {
    // Given
    const api = inboxOf(5);
    const { client } = await open(api);
    await expect.element(rowOf(4)).toBeVisible();
    for (let n = 5; n < 65; n++) api.conversations.push(conversation(n));
    const readAgain = await refreshHeld(api, client);
    const { conversations, placeCounts } = mailData(client);
    await expect.poll(() => conversations.has(conversation(64).id)).toBe(true);

    // When
    await runAction(
      { client, conversations, placeCounts },
      { action: "archive", ids: [0, 1, 2, 3, 4].map((n) => conversation(n).id) },
    );

    // Then
    await expect.element(rowOf(4)).not.toBeInTheDocument();
    expect(page.getByText("Nothing in Inbox").query()).toBeNull();
    readAgain.resolve();
    await expect.element(rowOf(64)).toBeVisible();
  });

  it("does not call a place empty when new mail comes after its rows left while they are read again", async () => {
    // Given
    const api = inboxOf(5);
    const { client } = await open(api);
    await expect.element(rowOf(4)).toBeVisible();
    const reply = conversation(2, { date: conversation(9).date });
    api.conversations = api.conversations.map((row) => (row.id === reply.id ? reply : row));
    const readAgain = await refreshHeld(api, client);
    const { conversations, placeCounts } = mailData(client);
    await runAction(
      { client, conversations, placeCounts },
      { action: "archive", ids: [0, 1, 2, 3, 4].map((n) => conversation(n).id) },
    );
    await expect.element(page.getByText("Nothing in Inbox")).toBeVisible();

    // When
    api.conversations.push(conversation(10));
    await readAgain.refresh();

    // Then
    await expect.element(page.getByText("Nothing in Inbox")).not.toBeInTheDocument();
    readAgain.resolve();
    await expect.element(rowOf(10)).toBeVisible();
  });

  it("shows the new mail behind its button once every row the member saw has left", async () => {
    // Given
    await page.viewport(fullSize.width, 700);
    const api = inboxOf(20);
    const { client } = await open(api);
    await everyPageShown();
    grid().element().scrollTop = 600;
    await anchored(api);
    api.conversations.push(conversation(20));
    await refreshNewest(client);
    await expect.element(page.getByRole("button", { name: "1 new conversation" })).toBeVisible();
    const { conversations, placeCounts } = mailData(client);

    // When
    await runAction(
      { client, conversations, placeCounts },
      { action: "archive", ids: Array.from({ length: 20 }, (_, n) => conversation(n).id) },
    );

    // Then
    await expect.element(rowOf(20)).toBeVisible();
  });

  it("shows a row Undo brings back below its last one only once those between are read", async () => {
    // Given
    const api = inboxOf(70);
    const { client } = await open(api);
    await expect.element(rowOf(69)).toBeVisible();
    // The last row loaded, which leaves, and then new mail, by which the rows
    // loaded end higher.
    const { conversations, placeCounts } = mailData(client);
    const mail = { client, conversations, placeCounts };
    const ids = [conversation(20).id];
    await runAction(mail, { action: "archive", ids });
    for (let n = 70; n < 75; n++) api.conversations.push(conversation(n));
    await refreshNewest(client);
    await expect.element(rowOf(74)).toBeVisible();
    const count = grid().element().getAttribute("aria-rowcount");

    // When
    await runAction(mail, { action: "unarchive", ids });

    // Then
    await twoFrames();
    await expect.element(grid()).toHaveAttribute("aria-rowcount", count);
  });

  it("brings no conversation of another account into a list by Undo", async () => {
    // Given
    const other = conversation(9, { accountId: 2 });
    const api = mailApi(
      [conversation(1), other],
      [listedAccount(1, "ana@example.com"), listedAccount(2, "ana@work.example")],
    );
    const { client } = await open(api, `/mail/inbox/${other.id}?account=1`);
    await expect.element(rowOf(1)).toBeVisible();
    const { conversations, placeCounts } = mailData(client);
    const mail = { client, conversations, placeCounts };
    await expect.poll(() => conversations.has(other.id)).toBe(true);
    await runAction(mail, { action: "archive", ids: [other.id] });

    // When
    await runAction(mail, { action: "unarchive", ids: [other.id] });

    // Then
    await twoFrames();
    await expect.element(rowOf(1)).toBeVisible();
    expect(rowOf(9).query()).toBeNull();
  });

  it("takes a row archived elsewhere out of a list the member came back to", async () => {
    // Given
    const api = inboxOf(5);
    const { client, router } = await open(api);
    await expect.element(rowOf(4)).toBeVisible();
    await router.navigate({ to: "/mail/$place", params: { place: "all" } });
    await expect.element(page.getByRole("heading", { name: "All mail" })).toBeVisible();
    await router.navigate({ to: "/mail/$place", params: { place: "inbox" } });
    await expect.element(rowOf(2)).toBeVisible();
    api.conversations = api.conversations.filter((row) => row.id !== conversation(2).id);

    // When
    await refreshNewest(client);

    // Then
    await expect.element(rowOf(2)).not.toBeInTheDocument();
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

  it("shows the new conversations from the list's top", async () => {
    // Given
    const api = inboxOf(40);
    const client = await openScrolled(api, 10.5);
    api.conversations.push(conversation(100));
    await refreshNewest(client);

    // When
    await userEvent.click(page.getByRole("button", { name: "1 new conversation" }));

    // Then
    await expect.element(rowOf(100)).toHaveFocus();
    await twoFrames();
    await expect.element(rowOf(100)).toBeInside(grid());
  });

  it("stays at its top on a phone after a conversation covered the list, when the new conversation it offered had gone again", async () => {
    // Given
    const api = inboxOf(40);
    await page.viewport(phoneSize.width, phoneSize.height);
    // One is counted, and has left the place before the list reads it: the
    // list is drawn anew with the rows it had.
    api.server.on("GET", "/api/v0/conversations/new-count", () => data({ count: 1 }));
    await openScrolled(api, 10.5);
    await userEvent.click(page.getByRole("button", { name: "1 new conversation" }));
    await expect.element(rowOf(39)).toHaveFocus();
    await takesPointer(rowOf(38));
    await clickPlaceOf(rowOf(38).element());
    await expect.element(page.getByRole("button", { name: "Back to list" })).toBeVisible();
    // The list hears that it is hidden.
    await twoFrames();

    // When
    await userEvent.click(page.getByRole("button", { name: "Back to list" }));

    // Then
    await expect.element(rowOf(38)).toHaveFocus();
    await twoFrames();
    await expect.element(rowOf(39)).toLineUpWith(grid(), "top");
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

    // It slides in from the list's upper edge, which cuts its ring until then.
    await expect.poll(() => button.element().getAnimations()).toEqual([]);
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
    await waitFor(() => expect(api.requests.some((r) => r.includes("before="))).toBe(true));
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

  it("End keeps its row in sight when the next page comes before the list hears of the scroll", async () => {
    // Given
    // 120: a third page, so the list has heard of an earlier scroll.
    const api = inboxOf(120);
    const thirdPage = held();
    const thirdPageAsked = held();
    let olderPages = 0;
    api.server.on("GET", "/api/v0/conversations", async ({ url }, earlier) => {
      if (url.searchParams.has("before") && ++olderPages === 2) {
        thirdPageAsked.resolve();
        await thirdPage.promise;
      }
      return earlier();
    });
    await openOnFirstRow(api);
    await userEvent.keyboard("{End}");
    await anchored(api);
    await expect.element(rowOf(69)).toBeVisible();
    const letThrough = holdScrollEvents();
    await userEvent.keyboard("{End}");
    // The list asks for the page once End has scrolled near its end.
    await thirdPageAsked.promise;

    // When
    thirdPage.resolve();
    await everyPageShown();
    letThrough();

    // Then
    await expect.element(rowOf(20)).toHaveFocus();
    await expect.element(rowOf(20)).toBeInside(grid());
  });
});
