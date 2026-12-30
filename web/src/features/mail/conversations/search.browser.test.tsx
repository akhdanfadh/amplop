import { onlineManager } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import type { ConversationRow, PlaceCount } from "@/api/generated/model";
import { searchAfterMs } from "@/features/mail/conversations/search-box";
import { appRouter } from "@/test/app-router";
import { fakeClock, type Clock } from "@/test/clock";
import { boxOf } from "@/test/layout";
import { conversation, listedAccount, mailApi, type MailApi } from "@/test/mail-api";
import { data, held, holdReads } from "@/test/server";
import { doubleTextSize, textSize } from "@/test/text-size";
import { drawerSize, fullSize, narrowestWidth, phoneSize } from "@/test/viewport";
import { repeatUntil, twoFrames, waitFor } from "@/test/wait";
import { olderResultsFailed, resultsEnd, resultsLoadingMore, resultsOffline } from "./text";

const label = "11111111-1111-4111-8111-111111111111";
let api: MailApi;

/**
 * rows are the mail the tests search: two invoices, one in a label, and
 * a lunch.
 */
const rows: ConversationRow[] = [
  conversation(1, { subject: "Invoice from Shop" }),
  conversation(2, { subject: "Lunch on Friday" }),
  conversation(3, { subject: "Your invoice", labelIds: [label], inbox: false }),
];

/**
 * open renders the app width wide at address over rows, one account's,
 * with a label, Receipts, and more labels when given, and returns its
 * router.
 */
async function open(address: string, width = fullSize.width, more: PlaceCount[] = []) {
  await page.viewport(width, fullSize.height);
  api = mailApi(
    rows.map((row) => ({ ...row })),
    [listedAccount(1, "ana@example.com")],
  );
  api.places = [{ accountId: 1, name: "Receipts", parent: null, place: label, unread: 0 }, ...more];
  const router = await appRouter(address, api.server);
  await render(<RouterProvider router={router} />);
  return router;
}

/**
 * openOver renders the app at address over conversations, of accounts
 * (one when left out), with each later search page starting shift results
 * early.
 */
async function openOver(
  address: string,
  conversations: ConversationRow[],
  shift = 0,
  accounts = [listedAccount(1, "ana@example.com")],
) {
  api = mailApi(conversations, accounts);
  api.searchShift = shift;
  const router = await appRouter(address, api.server);
  await render(<RouterProvider router={router} />);
  return router;
}

/**
 * openWithManyPlaces renders a search of twenty places, the API's limit:
 * four views and sixteen of seventeen labels, neither Spam nor Trash.
 */
async function openWithManyPlaces() {
  const many = Array.from(
    { length: 17 },
    (_, n) => `22222222-2222-4222-8222-${String(n + 1).padStart(12, "0")}`,
  );
  const picked = ["inbox", "starred", "sent", "all", ...many.slice(0, 16)];
  return open(
    `/mail/search?q=invoice&place=${encodeURIComponent(JSON.stringify(picked))}`,
    fullSize.width,
    many.map((place, n) => ({
      accountId: 1,
      name: `Label ${String(n + 1).padStart(2, "0")}`,
      parent: null,
      place,
      unread: 0,
    })),
  );
}

/**
 * toEnd scrolls grid to its end and returns how many second pages the
 * search has asked for, for a poll that scrolls until the list loads more.
 */
function toEnd(grid: Element): number {
  grid.scrollTop = grid.scrollHeight;
  return searches().filter((request) => request.includes("page=2")).length;
}

const moreFailed = () => page.getByText("Couldn't load more results.");

/**
 * openMany opens a search that finds more than one page of results.
 */
async function openMany() {
  const many = Array.from({ length: 120 }, (_, n) => conversation(n, { subject: `Invoice ${n}` }));
  await openOver("/mail/search?q=invoice", many);
  await expect.element(results().getByRole("row").first()).toBeVisible();
}

/**
 * openHalfOdd opens a search for "invoice" that finds 160 conversations, every
 * second of them "odd" too, scrolled down by 20 results, the keyboard on
 * Invoice 1 odd. It needs the fake clock.
 */
async function openHalfOdd() {
  await openOver(
    "/mail/search?q=invoice",
    Array.from({ length: 160 }, (_, n) =>
      conversation(n, { subject: `Invoice ${n}${n % 2 ? " odd" : ""}` }),
    ),
  );
  const row = results().getByRole("row", { name: /Invoice 1 odd,/ });
  await expect.element(row).toBeVisible();
  row.element().focus();
  // The list scrolls the row in focus into view a frame later.
  await twoFrames();
  await scrollDown(20);
}

/**
 * scrollDown scrolls the results down to count of them from their top.
 */
async function scrollDown(count: number): Promise<void> {
  const grid = results().element();
  const top = count * boxOf(results().getByRole("row").first()).height;
  await waitFor(() => {
    grid.scrollTop = top;
    expect(grid.scrollTop).toBe(top);
  });
  await twoFrames();
}

/**
 * searchFor types words in the box and moves clock on until they search.
 */
async function searchFor(clock: Clock, words: string): Promise<void> {
  await userEvent.fill(box(), words);
  await rested(clock);
}

/**
 * toFailure scrolls to the results' end until the page says that more failed.
 */
async function toFailure(): Promise<void> {
  await expect
    .poll(() => {
      toEnd(results().element());
      return moreFailed().query();
    })
    .not.toBeNull();
}

/**
 * rowsAtEnd scrolls grid to its end and returns how many rows it says the
 * list holds, for a poll that scrolls until every page is in: each page
 * that arrives moves the end further down.
 */
function rowsAtEnd(grid: Element): string | null {
  grid.scrollTop = grid.scrollHeight;
  return grid.getAttribute("aria-rowcount");
}

function box() {
  return page.getByRole("searchbox", { name: "Search mail" });
}

function results() {
  return page.getByRole("grid", { name: "Results" });
}

/**
 * pickedBar returns the picking bar.
 */
function pickedBar() {
  return page.getByRole("toolbar", { name: "Picked conversations" });
}

/**
 * pickResult picks the result named like name by its box.
 */
async function pickResult(name: RegExp): Promise<void> {
  const row = results().getByRole("row", { name });
  await userEvent.hover(row);
  const pick = row.element().querySelector("[data-slot=pick-box]");
  if (!(pick instanceof HTMLElement)) throw new Error("the result has no box");
  await userEvent.click(pick);
}

/**
 * searches returns the searches api was asked, as path and search.
 */
function searches(): string[] {
  return api.requests.filter((request) => request.startsWith("/api/v0/conversations/search"));
}

/**
 * rounds moves clock on by 100 ms, times over, the page drawing after
 * each. A check that nothing more happens uses it: what a timer began
 * takes the page's turn and then the clock's (TanStack Query's
 * setTimeout(0)), so each move lets one more round of it run.
 */
async function rounds(clock: Clock, times: number): Promise<void> {
  if (times === 0) return;
  await clock.advance(100);
  await rounds(clock, times - 1);
}

/**
 * rested moves clock past the wait the box gives typing before it
 * searches, and two rounds on, so a search the wait began has moved the
 * page and reached the server.
 */
async function rested(clock: Clock): Promise<void> {
  await clock.advance(searchAfterMs);
  await rounds(clock, 2);
}

/**
 * drawn waits until the label's page names its account, under its
 * heading. A test with a fake clock waits for it before it types: the
 * page learns its account from a read that answers a moment after it
 * opens, on the clock's next move, and the box then drops what was typed
 * (useSearchBox: typing for the page before).
 */
async function drawn(): Promise<void> {
  await expect.element(page.getByRole("main").getByText("ana@example.com")).toBeVisible();
}

describe("search", () => {
  it("shows results once two characters rest, keeping the box focused", async () => {
    const clock = fakeClock();
    const router = await open("/mail/inbox");
    await userEvent.click(box());
    await userEvent.keyboard("i");
    // One character searches nothing.
    await rested(clock);
    expect(searches()).toEqual([]);
    expect(router.state.location.pathname).toBe("/mail/inbox");

    await userEvent.keyboard("nv");
    await clock.advance(searchAfterMs);
    await expect.element(results()).toBeVisible();
    expect(router.state.location.pathname).toBe("/mail/search");
    expect(router.state.location.search).toEqual({ q: "inv" });
    await expect.element(box()).toHaveFocus();
    await expect.element(results().getByRole("row", { name: /invoice/i })).toHaveLength(2);
  });

  it.each([
    ["opens the results", "/mail/inbox", "invoice"],
    ["searches again", "/mail/search?q=in", "voice"],
  ])("leaves focus on what the member left the box for before it %s", async (_, address, typed) => {
    // Given
    const clock = fakeClock();
    const router = await open(address);
    await expect.element(page.getByRole("row").first()).toBeVisible();
    await userEvent.click(box());
    await userEvent.keyboard(`{End}${typed}{Shift>}{Tab}{/Shift}`);
    const next = document.activeElement;
    expect(next?.closest("[data-slot=page]")).toBeNull();

    // When
    await rested(clock);

    // Then
    await expect
      .element(
        results()
          .getByRole("row", { name: /invoice/i })
          .first(),
      )
      .toBeVisible();
    expect(router.state.location.search).toEqual({ q: "invoice" });
    expect(document.activeElement).toBe(next);
  });

  it("keeps the box focused, with its words, as more of them search again", async () => {
    // Given
    const clock = fakeClock();
    const router = await open("/mail/inbox");
    await userEvent.click(box());
    await userEvent.keyboard("inv");
    await clock.advance(searchAfterMs);
    await expect.element(results()).toBeVisible();

    // When
    await userEvent.keyboard("oice");
    await rested(clock);

    // Then
    await expect.poll(() => router.state.location.search).toEqual({ q: "invoice" });
    await expect.poll(() => router.state.status).toBe("idle");
    await expect.element(box()).toHaveFocus();
    await expect.element(box()).toHaveValue("invoice");
  });

  it("drops typing not yet searched when the member opens another place", async () => {
    const clock = fakeClock();
    const router = await open("/mail/inbox");
    // In one step, so the press lands within the time the box waits,
    // however busy the machine.
    await userEvent.fill(box(), "invoice");
    await userEvent.click(page.getByRole("link", { name: "Starred" }));
    await expect.poll(() => router.state.location.pathname).toBe("/mail/starred");
    await rested(clock);
    expect(router.state.location.pathname).toBe("/mail/starred");
    await expect.element(box()).toHaveValue("");
  });

  it("shows the words of a search Back returns to, not what was being typed", async () => {
    const clock = fakeClock();
    const router = await open("/mail/search?q=invoice");
    await router.navigate({
      to: "/mail/$place",
      params: { place: "search" },
      search: { q: "lunch" },
    });
    await userEvent.click(box());
    await userEvent.keyboard(" plan");
    // Within the time the box waits, the history moves back.
    router.history.back();
    await expect.poll(() => router.state.location.search).toEqual({ q: "invoice" });
    await rested(clock);
    expect(router.state.location.search).toEqual({ q: "invoice" });
    await expect.element(box()).toHaveValue("invoice");
  });

  it("says when the words are longer than the API takes, and sends nothing", async () => {
    await open(`/mail/search?q=${"a".repeat(201)}`);
    await expect.element(page.getByText("Search with 200 characters or fewer.")).toBeVisible();
    expect(searches()).toEqual([]);
  });

  it("doesn't offer Spam and Trash past the API's limit of places", async () => {
    await openWithManyPlaces();
    // Spam and Trash would make 22: not offered.
    await expect.element(page.getByText(/Spam and Trash are not searched/)).toBeVisible();
    await expect
      .element(page.getByRole("button", { name: "Search them too" }))
      .not.toBeInTheDocument();
  });

  it("takes no more places in the menu at the API's limit, saying so", async () => {
    await openWithManyPlaces();
    await userEvent.click(page.getByRole("button", { name: /Inbox, Starred and 18 more/ }));
    await expect.element(page.getByText("Search up to 20 places at once.")).toBeVisible();
    await expect
      .element(page.getByRole("menuitemcheckbox", { name: "Label 17" }))
      .toHaveAttribute("aria-disabled", "true");
    await expect
      .element(page.getByRole("menuitemcheckbox", { name: "Label 01" }))
      .not.toHaveAttribute("aria-disabled");
  });

  it("keeps the list drawn and scrolled as the next page arrives", async () => {
    const many = Array.from({ length: 120 }, (_, n) =>
      conversation(n + 1, { subject: `Invoice ${n + 1}` }),
    );
    await openOver("/mail/search?q=invoice", many);
    await expect.element(results().getByRole("row", { name: /Invoice 1\b/ })).toBeVisible();
    const grid = results().element();
    await expect.poll(() => toEnd(grid)).toBe(1);
    await expect.poll(() => Number(grid.getAttribute("aria-rowcount"))).toBeGreaterThan(50);
    // The same list, still scrolled down: never swapped for placeholders.
    expect(results().element()).toBe(grid);
    expect(grid.scrollTop).toBeGreaterThan(0);
  });

  it("keeps the last results on screen until the next arrive", async () => {
    // Given
    const clock = fakeClock();
    await open("/mail/search?q=lunch");
    const lunch = results().getByRole("row", { name: /Lunch/ });
    await expect.element(lunch).toBeVisible();
    const read = holdReads(api.server, "/api/v0/conversations/search");

    // When
    await searchFor(clock, "invoice");

    // Then
    expect(searches().at(-1)).toContain("q=invoice");
    await expect.element(lunch).toBeVisible();
    expect(document.querySelector("main [aria-busy='true']")).toBeNull();
    read.resolve();
    await expect.element(results().getByRole("row", { name: /Your invoice/ })).toBeVisible();
  });

  it("starts new words' results at their top, the keyboard on the first", async () => {
    // Given
    const clock = fakeClock();
    await openHalfOdd();

    // When
    await searchFor(clock, "odd");

    // Then
    const first = results().getByRole("row", { name: /Invoice 1 odd,/ });
    await expect.element(results()).toHaveAttribute("aria-rowcount", "50");
    await expect
      .element(results().getByRole("row", { name: /Invoice 2,/ }))
      .not.toBeInTheDocument();
    await expect.element(first).toBeInside(results());
    expect(results().element().scrollTop).toBe(0);
    await repeatUntil(
      () => userEvent.keyboard("{Tab}"),
      () => expect(results().element().contains(document.activeElement)).toBe(true),
    );
    await expect.element(first).toHaveFocus();
  });

  it("starts at its top too when its words failed before and are typed again", async () => {
    // Given words that failed, others typed in their place, and the first again.
    const clock = fakeClock();
    await openHalfOdd();
    api.failSearch = 500;
    await searchFor(clock, "odd");
    await expect.element(page.getByRole("button", { name: "Try again" })).toBeVisible();
    api.failSearch = undefined;
    const read = holdReads(api.server, "/api/v0/conversations/search");
    await searchFor(clock, "oddly");
    await searchFor(clock, "odd");
    // The results of the search before show meanwhile, and the member scrolls them.
    await expect.element(results()).toBeVisible();
    await scrollDown(20);

    // When
    read.resolve();

    // Then
    await expect
      .element(results().getByRole("row", { name: /Invoice 1 odd,/ }))
      .toBeInside(results());
    expect(results().element().scrollTop).toBe(0);
  });

  it("shows the message a result matches by once the search is read again", async () => {
    // Given
    const [row] = rows;
    api = mailApi([row], [listedAccount(1, "ana@example.com")]);
    let preview = "The first invoice";
    api.server.on("GET", "/api/v0/conversations/search", () =>
      data({
        results: [
          {
            conversation: row,
            match: {
              messageId: "11111111-1111-4111-8111-000000000001",
              date: row.date,
              from: row.latestFrom,
              subject: row.subject,
              subjectMatches: [],
              preview,
              previewMatches: [],
            },
          },
        ],
        total: 1,
      }),
    );
    const router = await appRouter("/mail/search?q=invoice", api.server);
    await render(<RouterProvider router={router} />);
    await expect.element(results().getByText("The first invoice")).toBeVisible();

    // When the connection returns, by which the search is read again.
    preview = "The second invoice";
    onlineManager.setOnline(false);
    onlineManager.setOnline(true);

    // Then
    await expect.element(results().getByText("The second invoice")).toBeVisible();
    expect(results().getByText("The first invoice").query()).toBeNull();
  });

  it("grows its results with a text size changed while they are open", async () => {
    await open("/mail/search?q=invoice");
    const row = results().getByRole("row", { name: /Invoice from Shop/ });
    await expect.element(row).toBeVisible();
    const usual = row.element().getBoundingClientRect().height;

    doubleTextSize();
    await expect.poll(() => row.element().getBoundingClientRect().height).toBeGreaterThan(usual);
  });

  it("shows a conversation once when a later page repeats it", async () => {
    const many = Array.from({ length: 120 }, (_, n) =>
      conversation(n + 1, { subject: `Invoice ${n + 1}` }),
    );
    const errors = vi.spyOn(console, "error");
    await openOver("/mail/search?q=invoice", many, 1);
    await expect.element(results().getByRole("row", { name: /Invoice 1\b/ })).toBeVisible();
    const grid = results().element();
    // Every page in: page 2 repeated page 1's last, page 3 page 2's.
    await expect.poll(() => rowsAtEnd(grid)).toBe("120");
    // Two rows of one key would have React say so.
    expect(errors.mock.calls.flat().join(" ")).not.toMatch(/same key/i);
  });

  it("pages on past a page whose hits are gone, to the total's last page", async () => {
    const many = Array.from({ length: 120 }, (_, n) =>
      conversation(n + 1, { subject: `Invoice ${n + 1}` }),
    );
    await openOver("/mail/search?q=invoice", many);
    api.searchDropped = [2];
    await expect.element(results().getByRole("row", { name: /Invoice 1\b/ })).toBeVisible();
    const grid = results().element();
    // Page 2 came back empty; page 3 still holds 20 of the 120.
    await expect.poll(() => rowsAtEnd(grid)).toBe("70");
    await expect.element(page.getByText("That's every match.")).toBeInTheDocument();
    // Three pages of 50 cover 120: no fourth is asked for.
    expect(searches().filter((request) => request.includes("page=4"))).toEqual([]);
  });

  it("marks the matched words where the API placed them", async () => {
    await open("/mail/search?q=invoice");
    const row = results().getByRole("row", { name: /Invoice from Shop/ });
    await expect.element(row).toBeVisible();
    const marks = [...row.element().querySelectorAll("mark")].map((mark) => mark.textContent);
    expect(marks).toEqual(["Invoice"]);
  });

  it.each([
    { first: "the Inbox", places: ["inbox", label] },
    { first: "the label", places: [label, "inbox"] },
  ])(
    "marks the Inbox and a label on the results of a search in both, $first chosen first",
    async ({ places }) => {
      // Given
      const place = encodeURIComponent(JSON.stringify(places));

      // When
      await open(`/mail/search?q=invoice&place=${place}`);

      // Then
      await expect
        .element(page.getByRole("row", { name: /Invoice from Shop/ }))
        .toHaveAccessibleName(/In Inbox/);
      await expect
        .element(page.getByRole("row", { name: /Your invoice/ }))
        .toHaveAccessibleName(/Receipts/);
    },
  );

  it("marks one place at most on a result, then how many more, so the snippet keeps its room", async () => {
    const travel = "22222222-2222-4222-8222-222222222222";
    api = mailApi(
      [conversation(1, { subject: "Invoice from Shop", labelIds: [label, travel] })],
      [listedAccount(1, "ana@example.com")],
    );
    api.places = [
      { accountId: 1, name: "Receipts", parent: null, place: label, unread: 0 },
      { accountId: 1, name: "Travel", parent: null, place: travel, unread: 0 },
    ];
    const router = await appRouter("/mail/search?q=invoice", api.server);
    await render(<RouterProvider router={router} />);
    const row = results().getByRole("row", { name: /Invoice from Shop/ });
    await expect.element(row).toHaveAccessibleName(/Labels Receipts and Travel$/);

    const marks = row.element().querySelector("[aria-hidden=true][title]");
    const shown = [...(marks?.children ?? [])]
      .filter((mark) => mark.checkVisibility())
      .map((mark) => mark.textContent);
    expect(shown).toEqual(["Inbox", "+2"]);
  });

  it("picks results, the bar taking the sentence's place, and acts on the ones it changes", async () => {
    await open("/mail/search?q=invoice");
    await pickResult(/Invoice from Shop/);
    await pickResult(/Your invoice/);

    // The box keeps the words; the sentence and its count wait.
    await expect.element(pickedBar()).toBeVisible();
    await expect.element(pickedBar().getByText("All 2", { exact: true })).toBeVisible();
    await expect.element(box()).toHaveValue("invoice");
    expect(page.getByText(/^Searching/).query()).toBeNull();

    // One is in the Inbox, the other archived: Archive takes only the first,
    // and both stay, as the search looks in All mail.
    await userEvent.click(pickedBar().getByRole("button", { name: "Archive" }));
    await expect.poll(() => api.actions).toEqual([{ action: "archive", ids: [rows[0].id] }]);
    await expect
      .element(results().getByRole("row", { name: /Invoice from Shop/ }))
      .toHaveAttribute("aria-selected", "true");

    await userEvent.keyboard("{Escape}");
    await expect.element(pickedBar()).not.toBeInTheDocument();
    await expect.element(page.getByText(/^Searching/)).toBeVisible();
  });

  it("puts the bar in a phone's top bar, the box coming back when picking stops", async () => {
    await open("/mail/search?q=invoice", phoneSize.width);
    await pickResult(/Invoice from Shop/);

    await expect.element(pickedBar()).toBeVisible();
    expect(box().query()).toBeNull();
    expect(page.getByText(/^Searching/).query()).toBeNull();

    await userEvent.click(pickedBar().getByRole("button", { name: "Stop picking" }));
    await expect.element(box()).toHaveValue("invoice");
    await expect.element(page.getByText(/^Searching/)).toBeVisible();
    // Focus goes back to the results, as in a place's list: the box coming
    // back doesn't take it.
    await expect.element(results()).toContainFocus();
    await expect.element(box()).not.toHaveFocus();
  });

  it("keeps the sentence while every picked result an action took waits for its answer", async () => {
    await open("/mail/search?q=invoice");
    await pickResult(/Invoice from Shop/);
    // The action's answer waits until let go.
    const waiting: (() => void)[] = [];
    api.server.on("POST", "/api/v0/conversations/actions", async (_, earlier) => {
      await new Promise<void>((done) => waiting.push(done));
      return earlier();
    });

    await userEvent.click(pickedBar().getByRole("button", { name: "Delete" }));
    await expect
      .element(results().getByRole("row", { name: /Invoice from Shop/ }))
      .not.toBeInTheDocument();
    // No bar with nothing in it, and one heading: the place page's.
    await expect.element(pickedBar()).not.toBeInTheDocument();
    await expect.element(page.getByText(/^Searching/)).toBeVisible();
    expect(document.querySelectorAll("#place-heading")).toHaveLength(1);
    for (const done of waiting) done();
    await expect.poll(() => api.actions).toEqual([{ action: "trash", ids: [rows[0].id] }]);
  });

  it("ends picking when new words search, which one Back still leaves", async () => {
    const clock = fakeClock();
    const router = await open("/mail/inbox");
    await userEvent.fill(box(), "invoice");
    await clock.advance(searchAfterMs);
    await expect.element(results().getByRole("row", { name: /Invoice from Shop/ })).toBeVisible();
    await pickResult(/Invoice from Shop/);
    await expect.element(pickedBar()).toBeVisible();

    // The result matches the new words too, but they are a new search.
    await userEvent.fill(box(), "invoice shop");
    await clock.advance(searchAfterMs);
    await expect.poll(() => router.state.location.search).toMatchObject({ q: "invoice shop" });
    await expect.element(pickedBar()).not.toBeInTheDocument();
    await expect
      .element(results().getByRole("row", { name: /Invoice from Shop/ }))
      .not.toHaveAttribute("aria-selected", "true");

    router.history.back();
    await expect.poll(() => router.state.location.pathname).toBe("/mail/inbox");
  });

  it("ends picking when Back returns to an earlier search that finds the picked row too", async () => {
    // Given: a result open between the two searches, so each has its own entry.
    const clock = fakeClock();
    const router = await open("/mail/inbox");
    await userEvent.fill(box(), "invoice");
    await clock.advance(searchAfterMs);
    await userEvent.click(results().getByText("Your invoice"));
    await expect.poll(() => router.state.location.pathname).toBe(`/mail/search/${rows[2].id}`);
    await userEvent.fill(box(), "invoice shop");
    await clock.advance(searchAfterMs);
    await expect.poll(() => router.state.location.search).toMatchObject({ q: "invoice shop" });
    await pickResult(/Invoice from Shop/);
    await expect.element(pickedBar()).toBeVisible();

    // When
    router.history.back();

    // Then
    await expect.poll(() => router.state.location.search).toMatchObject({ q: "invoice" });
    await expect.element(pickedBar()).not.toBeInTheDocument();
    await expect
      .element(results().getByRole("row", { name: /Invoice from Shop/ }))
      .not.toHaveAttribute("aria-selected", "true");
  });

  it("ends picking when Back returns to the same words with other filters", async () => {
    // Given
    const router = await open("/mail/search?q=invoice");
    await expect.element(results()).toBeVisible();
    await router.navigate({
      to: "/mail/$place",
      params: { place: "search" },
      search: { q: "invoice", place: ["inbox"] },
    });
    await pickResult(/Invoice from Shop/);
    await expect.element(pickedBar()).toBeVisible();

    // When
    router.history.back();

    // Then
    await expect.poll(() => router.state.location.search).not.toHaveProperty("place");
    await expect.element(pickedBar()).not.toBeInTheDocument();
    await expect
      .element(results().getByRole("row", { name: /Invoice from Shop/ }))
      .not.toHaveAttribute("aria-selected", "true");
  });

  it("takes a deleted result out, focus going to the one after it", async () => {
    await open("/mail/search?q=invoice");
    await pickResult(/Invoice from Shop/);

    await userEvent.click(pickedBar().getByRole("button", { name: "Delete" }));
    await expect
      .element(results().getByRole("row", { name: /Invoice from Shop/ }))
      .not.toBeInTheDocument();
    await expect.element(results().getByRole("row", { name: /Your invoice/ })).toHaveFocus();
  });

  it("keeps the first result in place when picked ones above it are deleted", async () => {
    // Given
    await openMany();
    results().getByRole("row").first().element().focus();
    await userEvent.keyboard("{ }{ArrowDown}{ }");
    await scrollDown(3.5);
    const first = results().getByRole("row", { name: /Invoice 3,/ });
    const cut = boxOf(results()).top - boxOf(first).top;
    expect(cut).toBeGreaterThan(0);

    // When
    await userEvent.click(pickedBar().getByRole("button", { name: "Delete" }));

    // Then
    await expect.element(results().getByRole("row", { name: /Invoice 2,/ })).toHaveFocus();
    await twoFrames();
    // The picking bar gave way to the sentence, so the list's own edge moved.
    expect(boxOf(results()).top - boxOf(first).top).toBeCloseTo(cut, 0);
  });

  it.each([
    { action: "Delete", of: "Invoice 2", focused: /Invoice 3,/ },
    { action: "Delete", of: "Invoice 4", focused: /Invoice 3,/ },
    { action: "Mark unread", of: "Invoice 2", focused: /Invoice 2,/ },
    { action: "Mark unread", of: "Lunch 5", focused: /Invoice 1,/ },
  ])("focuses $focused after $action of $of, opened by its address", async (tried) => {
    // Given
    const mail = ["Invoice 1", "Invoice 2", "Invoice 3", "Invoice 4", "Lunch 5"].map((subject, i) =>
      conversation(i + 1, { subject }),
    );
    const opened = mail.find((row) => row.subject === tried.of);
    await openOver(`/mail/search/${opened?.id}?q=invoice`, mail);
    await expect.element(results().getByRole("row", { name: /Invoice 1,/ })).toBeVisible();
    const button = page
      .getByRole("toolbar", { name: "Conversation actions" })
      .getByRole("button", { name: tried.action });
    await expect.element(button).toBeVisible();

    // When
    button.element().focus();
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(results().getByRole("row", { name: tried.focused })).toHaveFocus();
  });

  it("gives focus to the words that nothing matches when an action leaves no result", async () => {
    // Given
    await open("/mail/search?q=lunch");
    await pickResult(/Lunch on Friday/);

    // When
    pickedBar().getByRole("button", { name: "Delete" }).element().focus();
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(results()).not.toBeInTheDocument();
    await expect.element(page.getByRole("heading", { name: /^Nothing matches/ })).toHaveFocus();
  });

  it("does so on a phone too, from the open conversation", async () => {
    // Given
    await page.viewport(phoneSize.width, phoneSize.height);
    const lunch = conversation(1, { subject: "Lunch" });
    await openOver(`/mail/search/${lunch.id}?q=lunch`, [lunch]);
    const button = page
      .getByRole("toolbar", { name: "Conversation actions" })
      .getByRole("button", { name: "Delete" });
    await expect.element(button).toBeVisible();

    // When
    button.element().focus();
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(page.getByRole("heading", { name: /^Nothing matches/ })).toHaveFocus();
  });

  it("gives focus to the search box when Clear filters leaves nothing to search for", async () => {
    // Given
    await openOver("/mail/search?has=attachment", []);
    const clear = page.getByRole("button", { name: "Clear filters" });
    await expect.element(clear).toBeVisible();

    // When
    clear.element().focus();
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(clear).not.toBeInTheDocument();
    await expect.element(box()).toHaveFocus();
  });

  it("opens a result from its text while picking, as a place's list does", async () => {
    const router = await open("/mail/search?q=invoice");
    await pickResult(/Invoice from Shop/);

    await userEvent.click(
      results()
        .getByRole("row", { name: /Your invoice/ })
        .getByText("Your invoice"),
    );
    await expect.poll(() => router.state.location.pathname).toBe(`/mail/search/${rows[2].id}`);
    // At the message that matched, the search kept.
    expect(router.state.location.search).toMatchObject({
      q: "invoice",
      message: rows[2].id.replace("00000000-0000-4000-8000", "11111111-1111-4111-8111"),
    });
    await expect
      .element(results().getByRole("row", { name: /Invoice from Shop/ }))
      .toHaveAttribute("aria-selected", "true");
    // Back returns to the results still picking.
    router.history.back();
    await expect.poll(() => router.state.location.pathname).toBe("/mail/search");
    await expect.element(pickedBar()).toBeVisible();
  });

  it("searches the label it starts in, and names it in the box", async () => {
    const clock = fakeClock();
    const router = await open(`/mail/${label}?account=1`);
    await expect.element(box()).toHaveAttribute("placeholder", "Search Receipts");
    await drawn();
    await userEvent.click(box());
    await userEvent.keyboard("invoice");
    await clock.advance(searchAfterMs);
    await expect.element(results()).toBeVisible();
    expect(router.state.location.search).toEqual({ account: 1, q: "invoice", place: [label] });
    await expect.element(results().getByRole("row", { name: /invoice/i })).toHaveLength(1);
    expect(searches().at(-1)).toContain(`place=${label}`);
  });

  it("returns to the place it started from on Escape, the box still focused", async () => {
    const clock = fakeClock();
    const router = await open(`/mail/${label}?account=1`);
    await drawn();
    await userEvent.click(box());
    await userEvent.keyboard("invoice");
    await clock.advance(searchAfterMs);
    await expect.element(results()).toBeVisible();
    await userEvent.keyboard("{Escape}");
    await expect.poll(() => router.state.location.pathname).toBe(`/mail/${label}`);
    await expect.element(box()).toHaveValue("");
    await expect.element(box()).toHaveFocus();
  });

  it("leaves a search that has only filters on Escape", async () => {
    // Given
    const router = await open(`/mail/search?place=${encodeURIComponent(JSON.stringify([label]))}`);
    await expect.element(results()).toBeVisible();
    await userEvent.click(box());
    await expect.element(box()).toHaveValue("");

    // When
    await userEvent.keyboard("{Escape}");

    // Then
    await expect.poll(() => router.state.location.pathname).toBe(`/mail/${label}`);
  });

  it("returns to the place with the box focused after its clear button", async () => {
    const clock = fakeClock();
    const router = await open("/mail/inbox");
    await userEvent.click(box());
    await userEvent.keyboard("lunch");
    await clock.advance(searchAfterMs);
    await expect.element(results()).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Clear search" }));
    await expect.poll(() => router.state.location.pathname).toBe("/mail/inbox");
    await expect.element(box()).toHaveFocus();
  });

  it.each([
    ["refuses a typed day after today, saying why", "20112099", "Pick days up to today."],
    [
      "waits for a day typed only in part, the year still empty",
      "0211",
      "Finish typing the day, or clear it.",
    ],
  ])("%s", async (_, typed, why) => {
    const router = await open("/mail/search?q=invoice");
    await userEvent.click(page.getByRole("button", { name: "any time" }));
    await userEvent.click(page.getByRole("spinbutton", { name: /^day, Since/ }));
    await userEvent.keyboard(typed);
    await expect.element(page.getByText(why)).toBeVisible();
    await expect.element(page.getByRole("button", { name: "Apply" })).toBeDisabled();
    expect(router.state.location.search).toEqual({ q: "invoice" });
  });

  it("waits for a year deleted to be typed again", async () => {
    await open("/mail/search?q=invoice&since=2025-11-02");
    await userEvent.click(page.getByRole("button", { name: /^since 2 Nov 2025/ }));
    await userEvent.click(page.getByRole("spinbutton", { name: /^year, Since/ }));
    await userEvent.keyboard("{Backspace}{Backspace}{Backspace}{Backspace}{Backspace}");
    await expect.element(page.getByRole("button", { name: "Apply" })).toBeDisabled();
  });

  it("rings the From field while its input has keyboard focus", async () => {
    await open("/mail/search?q=invoice");
    await userEvent.click(page.getByRole("button", { name: "anyone" }));
    const input = page.getByRole("dialog", { name: "From" }).getByRole("textbox");
    await expect.element(input).toHaveFocus();
    // To Done and back, by keyboard.
    await userEvent.tab();
    await userEvent.tab({ shift: true });
    await expect.element(input).toHaveFocus();
    const field = input.element().closest("[data-slot=recipient-input]");
    expect(field).toHaveStyle("outline-style: solid");
  });

  it("opens a result at the message that matched", async () => {
    const router = await open("/mail/search?q=lunch");
    await userEvent.click(results().getByRole("row", { name: /Lunch on Friday/ }));
    await expect.poll(() => router.state.location.pathname).toBe(`/mail/search/${rows[1].id}`);
    expect(router.state.location.search).toMatchObject({
      q: "lunch",
      message: "11111111-1111-4111-8111-000000000002",
    });
  });

  it("leaves an open result's message out of the search it changes", async () => {
    const router = await open(
      `/mail/search/${rows[1].id}?q=lunch&message=11111111-1111-4111-8111-000000000002`,
    );
    await userEvent.click(page.getByRole("button", { name: "Search them too" }));
    await expect
      .poll(() => router.state.location.search)
      .toEqual({ q: "lunch", place: ["all", "spam", "trash"] });
  });

  it("stars a result at once", async () => {
    await open("/mail/search?q=lunch");
    const star = results().getByRole("button", { name: "Star" });
    await userEvent.click(star);
    await expect.element(star).toHaveAttribute("aria-pressed", "true");
    await expect.poll(() => api.actions).toEqual([{ action: "star", ids: [rows[1].id] }]);
  });

  it("offers each result its own actions on hover, as its reading pane would", async () => {
    await open("/mail/search?q=invoice");
    const archived = results().getByRole("row", { name: /Your invoice/ });
    await userEvent.hover(archived);
    const names = [...archived.element().querySelectorAll("button")].map((b) => b.ariaLabel);
    expect(names).toEqual(["Move to Inbox", "Delete", "Mark unread", "Star"]);

    const inInbox = results().getByRole("row", { name: /Invoice from Shop/ });
    await userEvent.hover(inInbox);
    await userEvent.click(inInbox.getByRole("button", { name: "Archive" }));
    await expect.poll(() => api.actions).toEqual([{ action: "archive", ids: [rows[0].id] }]);
    // Still in All mail, which the search looks in.
    await expect.element(inInbox.getByRole("button", { name: "Move to Inbox" })).toBeVisible();
  });

  it("says what found nothing, with a way to clear the filters", async () => {
    const router = await open("/mail/search?q=parcel&has=attachment");
    await expect
      .element(page.getByRole("heading", { name: 'Nothing matches "parcel"' }))
      .toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Clear filters" }));
    await expect.poll(() => router.state.location.search).toEqual({ q: "parcel" });
  });

  it("names every account still syncing when it found nothing", async () => {
    const work = listedAccount(1, "ana@example.com");
    work.sync.status = "running";
    const home = listedAccount(2, "ana@home.example", 2);
    home.sync.status = "waiting";
    await openOver("/mail/search?q=parcel", [], 0, [work, home]);
    await expect
      .element(
        page.getByText(
          "ana@example.com and ana@home.example are still syncing, so some of their mail can't be found yet.",
        ),
      )
      .toBeVisible();
  });

  it("offers Spam and Trash when it found nothing without filters", async () => {
    const router = await open("/mail/search?q=parcel");
    await userEvent.click(page.getByRole("button", { name: "Search Spam and Trash too" }));
    await expect
      .poll(() => router.state.location.search)
      .toEqual({ q: "parcel", place: ["all", "spam", "trash"] });
  });

  it("says when search isn't answering, with Try again", async () => {
    const clock = fakeClock();
    await open("/mail/inbox");
    api.failSearch = 503;
    await userEvent.click(box());
    await userEvent.keyboard("lunch");
    await clock.advance(searchAfterMs);
    await expect
      .element(page.getByText("Search isn't answering right now. Try again in a moment."))
      .toBeVisible();
    api.failSearch = undefined;
    await userEvent.click(page.getByRole("button", { name: "Try again" }));
    await expect.element(results().getByRole("row", { name: /Lunch/ })).toBeVisible();
  });

  it.each([
    {
      by: "scrolling",
      height: 250,
      percent: 100,
      go: async (grid: HTMLElement) => {
        toEnd(grid);
        await twoFrames();
      },
    },
    { by: "End", height: 250, percent: 100, go: () => userEvent.keyboard("{End}") },
    // The box was higher than a result until the text grew.
    {
      by: "End, once the text has grown,",
      height: 450,
      percent: 150,
      go: () => userEvent.keyboard("{End}"),
    },
  ])("loads more at its end by $by in a box lower than one result", async (tried) => {
    // Given
    await page.viewport(drawerSize.width, tried.height);
    await openMany();
    textSize(tried.percent);
    const grid = results().element();
    const first = results().getByRole("row").first().element();
    if (!(grid instanceof HTMLElement) || !(first instanceof HTMLElement)) throw new Error("drawn");
    await expect.poll(() => grid.clientHeight).toBeLessThan(first.offsetHeight);
    await twoFrames();
    first.focus();
    const count = Number(grid.getAttribute("aria-rowcount"));

    // When
    await tried.go(grid);

    // Then
    await waitFor(() => expect(Number(grid.getAttribute("aria-rowcount"))).toBeGreaterThan(count));
  });

  it("shows a spinner midway between its last result and its lower edge while more load", async () => {
    // Given
    await openMany();
    const read = holdReads(api.server, "/api/v0/conversations/search");
    const grid = results().element();

    // When
    await expect.poll(() => toEnd(grid)).toBe(1);

    // Then
    const last = results().getByRole("row", { name: /Invoice 49,/ });
    const spinner = () => grid.querySelector("[data-slot=spinner]");
    const between = () =>
      new DOMRect(boxOf(last).x, boxOf(last).bottom, 1, boxOf(grid).bottom - boxOf(last).bottom);
    await waitFor(() => {
      toEnd(grid);
      expect(spinner()).toLineUpWith(between, "middle");
    });
    read.resolve();
  });

  it("stays at its end as the connection returns and more results load", async () => {
    // Given
    await page.viewport(phoneSize.width, phoneSize.height);
    await openMany();
    onlineManager.setOnline(false);
    const grid = results().element();
    const words = page.getByText(resultsOffline);
    await expect.element(words).toBeInTheDocument();
    await waitFor(() => {
      toEnd(grid);
      expect(boxOf(words).bottom).toBeLessThanOrEqual(boxOf(grid).bottom);
    });
    await twoFrames();
    const { scrollTop } = grid;
    const count = Number(grid.getAttribute("aria-rowcount"));

    // When
    onlineManager.setOnline(true);

    // Then
    await waitFor(() => expect(Number(grid.getAttribute("aria-rowcount"))).toBeGreaterThan(count));
    await twoFrames();
    expect(grid.scrollTop).toBe(scrollTop);
  });

  it("says offline that more results load later, and then loads them", async () => {
    // Given
    await openMany();
    const later = page.getByText(resultsOffline);

    // When
    onlineManager.setOnline(false);
    await waitFor(() => {
      toEnd(results().element());
      expect(later).toBeInside(results());
    });

    // Then
    await expect.element(later).toBeVisible();
    expect(page.getByText(resultsLoadingMore).query()).toBeNull();
    onlineManager.setOnline(true);
    await expect
      .poll(() => Number(results().element().getAttribute("aria-rowcount")))
      .toBeGreaterThan(50);
    await expect.element(later).not.toBeInTheDocument();
  });

  it("says that it shows every match offline too", async () => {
    // Given
    await open("/mail/search?q=invoice");
    await expect.element(page.getByText(resultsEnd)).toBeVisible();

    // When
    onlineManager.setOnline(false);

    // Then
    await expect.element(page.getByRole("region", { name: "Offline" })).toBeVisible();
    await expect.element(page.getByText(resultsEnd)).toBeVisible();
    expect(page.getByText(resultsOffline).query()).toBeNull();
  });

  it("asks for more results once, also as the member scrolls on while they load", async () => {
    // Given
    await openMany();
    const read = holdReads(api.server, "/api/v0/conversations/search");
    const grid = results().element();
    await expect.poll(() => toEnd(grid)).toBe(1);
    // Away from the end, and back to it.
    grid.scrollTop = 0;
    await twoFrames();
    await expect.element(results().getByRole("row", { name: /Invoice 0,/ })).toBeVisible();

    // When
    toEnd(grid);
    await expect.element(results().getByRole("row", { name: /Invoice 49,/ })).toBeVisible();
    await twoFrames();

    // Then
    expect(toEnd(grid)).toBe(1);
    read.resolve();
  });

  it("says nothing of a failed later page on a page kept signed out", async () => {
    // Given a message being written, which keeps the page as the session ends.
    await openMany();
    await userEvent.click(page.getByRole("button", { name: "Compose" }));
    await userEvent.type(page.getByRole("textbox", { name: "Subject" }), "Lunch");
    api.signedOut = true;

    // When
    await expect.poll(() => toEnd(results().element())).toBe(1);

    // Then the banner says why nothing loads.
    await expect.element(page.getByRole("region", { name: "Signed out" })).toBeVisible();
    await twoFrames();
    expect(page.getByText(olderResultsFailed).query()).toBeNull();
    await expect.element(results().getByRole("row").first()).toBeVisible();
  });

  it("keeps its results when more fail", async () => {
    // Given
    await openMany();
    api.failSearch = 500;

    // When
    await toFailure();

    // Then
    await expect.element(results().getByRole("row").first()).toBeVisible();
  });

  it("puts Try again under its words, where they start, in the narrowest window at large text", async () => {
    // Given room for the button beside these short words, but not beside longer ones.
    await openMany();
    await page.viewport(narrowestWidth, phoneSize.height);
    textSize(125);
    api.failSearch = 500;

    // When
    await toFailure();

    // Then
    const button = page.getByRole("button", { name: "Try again" });
    await expect.element(button).toBeBelow(moreFailed());
    await expect.element(button).toLineUpWith(moreFailed(), "left");
  });

  it("moves nothing as Try again reads more results again", async () => {
    // Given
    await openMany();
    api.failSearch = 500;
    await toFailure();
    const { width } = boxOf(moreFailed());
    api.failSearch = undefined;
    const read = held();
    api.server.on("GET", "/api/v0/conversations/search", async (_, earlier) => {
      await read.promise;
      return earlier();
    });

    // When
    await userEvent.click(page.getByRole("button", { name: "Try again" }));

    // Then
    await expect.element(page.getByRole("button", { name: "Trying again..." })).toBeVisible();
    expect(boxOf(moreFailed()).width).toBe(width);
  });

  it("has more results in place of why they failed once Try again has read them", async () => {
    // Given
    await openMany();
    api.failSearch = 500;
    await toFailure();
    api.failSearch = undefined;
    const before = Number(results().element().getAttribute("aria-rowcount"));

    // When
    await userEvent.click(page.getByRole("button", { name: "Try again" }));

    // Then
    await expect.element(moreFailed()).not.toBeInTheDocument();
    const after = Number(results().element().getAttribute("aria-rowcount"));
    expect(after).toBeGreaterThan(before);
  });

  it("changes the places from the sentence's menu", async () => {
    const router = await open("/mail/search?q=invoice");
    await userEvent.click(page.getByRole("button", { name: "all mail" }));
    await userEvent.click(page.getByRole("menuitemcheckbox", { name: "Receipts" }));
    await userEvent.click(page.getByRole("menuitemcheckbox", { name: "Inbox" }));
    // In the menu's order, whatever order they were picked in.
    await expect
      .poll(() => router.state.location.search)
      .toEqual({ q: "invoice", place: ["inbox", label] });
    await userEvent.keyboard("{Escape}");
    await expect.element(page.getByRole("button", { name: "Inbox and Receipts" })).toBeVisible();
  });

  it("picks a date relative to today", async () => {
    const router = await open("/mail/search?q=invoice");
    await userEvent.click(page.getByRole("button", { name: "any time" }));
    await userEvent.click(page.getByRole("button", { name: "Past 7 days" }));
    await expect.poll(() => router.state.location.search).toEqual({ q: "invoice", date: "7d" });
    await expect.element(page.getByRole("button", { name: "in the past 7 days" })).toBeVisible();
    expect(searches().at(-1)).toContain("since=");
  });

  it("takes a range typed as days, Before left out", async () => {
    const router = await open("/mail/search?q=invoice");
    await userEvent.click(page.getByRole("button", { name: "any time" }));
    // The Since field is the first focused; days are British, day first.
    await userEvent.click(page.getByRole("spinbutton", { name: /^day, Since/ }));
    await userEvent.keyboard("02112025");
    await userEvent.click(page.getByRole("spinbutton", { name: /^day, Before/ }));
    await userEvent.keyboard("10112025");
    await userEvent.click(page.getByRole("button", { name: "Apply" }));
    await expect
      .poll(() => router.state.location.search)
      .toEqual({ q: "invoice", since: "2025-11-02", before: "2025-11-10" });
    await expect
      .element(page.getByRole("button", { name: "since 2 Nov 2025 and before 10 Nov 2025" }))
      .toBeVisible();
  });

  it("keeps a long unbroken search word inside the empty title", async () => {
    const word = "Rechnungsbenachrichtigungseinstellungsänderungsbestätigung".repeat(2);
    await open(`/mail/search?q=${word}`, narrowestWidth);
    const title = page.getByRole("heading", { name: /Nothing matches/ });
    // The title grows with a word that does not wrap, so the page tells.
    await expect.element(title).toBeInside(page.getByRole("main"));
    await expect.element(title).not.toBeCutOff();
  });

  it("scrolls the date chooser on a short phone, so Apply stays in reach", async () => {
    const router = await open("/mail/search?q=invoice", narrowestWidth);
    await page.viewport(narrowestWidth, 568);
    await userEvent.click(page.getByRole("button", { name: "any time" }));
    const apply = page.getByRole("button", { name: "Apply" });
    apply.element().scrollIntoView({ block: "nearest" });
    const { bottom } = apply.element().getBoundingClientRect();
    expect(bottom).toBeLessThanOrEqual(window.innerHeight);
    await userEvent.click(page.getByRole("spinbutton", { name: /^day, Since/ }));
    await userEvent.keyboard("02112025");
    await userEvent.click(apply);
    await expect.poll(() => router.state.location.search).toMatchObject({ since: "2025-11-02" });
  });

  it("cuts a long sender address in the sentence, whole in its tooltip", async () => {
    const address = "bartholomew.fitzgerald@northwind-industries-holdings.example.com";
    await open(
      `/mail/search?q=invoice&from=${encodeURIComponent(JSON.stringify([address]))}`,
      phoneSize.width,
    );
    const phrase = page.getByRole("button", { name: address });
    await expect.element(phrase).toBeVisible();
    expect(phrase.element().getBoundingClientRect().width).toBeLessThanOrEqual(phoneSize.width);
    await userEvent.hover(phrase);
    await expect.element(page.getByRole("tooltip")).toHaveTextContent(address);
  });

  it("gives focus back to the phone's search button when the box closes unused", async () => {
    // Given
    await open("/mail/inbox", phoneSize.width);
    const opener = page.getByRole("button", { name: "Search", exact: true });
    await userEvent.click(opener);
    await expect.element(box()).toHaveFocus();

    // When
    page.getByRole("button", { name: "Close search" }).element().focus();
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(opener).toHaveFocus();
  });

  it("closes the phone's box, unused, on Escape", async () => {
    // Given
    await open("/mail/inbox", phoneSize.width);
    const opener = page.getByRole("button", { name: "Search", exact: true });
    await userEvent.click(opener);
    await expect.element(box()).toHaveFocus();

    // When
    await userEvent.keyboard("{Escape}");

    // Then
    await expect.element(box()).not.toBeInTheDocument();
    await expect.element(opener).toHaveFocus();
  });

  it("opens from the phone's top bar and gives focus back on leaving", async () => {
    const clock = fakeClock();
    const router = await open("/mail/inbox", phoneSize.width);
    const opener = page.getByRole("button", { name: "Search", exact: true });
    await userEvent.click(opener);
    await expect.element(box()).toHaveFocus();
    await userEvent.keyboard("lunch");
    await clock.advance(searchAfterMs);
    await expect.element(results()).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Close search" }));
    await expect.poll(() => router.state.location.pathname).toBe("/mail/inbox");
    await expect.element(page.getByRole("button", { name: "Search", exact: true })).toHaveFocus();
  });

  it("closes the phone's box, focus on its button, when Back leaves the results", async () => {
    // Given
    const clock = fakeClock();
    const router = await open("/mail/inbox", phoneSize.width);
    const opener = page.getByRole("button", { name: "Search", exact: true });
    await userEvent.click(opener);
    await expect.element(box()).toHaveFocus();
    await userEvent.keyboard("lunch");
    await clock.advance(searchAfterMs);
    await expect.element(results()).toBeVisible();

    // When
    router.history.back();

    // Then
    await expect.poll(() => router.state.location.pathname).toBe("/mail/inbox");
    await expect.element(box()).not.toBeInTheDocument();
    await expect.element(opener).toHaveFocus();
  });
});
