import { RouterProvider } from "@tanstack/react-router";
import { afterEach, describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { getListConnectedAccountsQueryKey } from "@/api/generated/amplop";
import type { ConversationRow, PlaceCount } from "@/api/generated/model";
import { androidBack } from "@/test/android-back";
import { appRouter } from "@/test/app-router";
import { fakeClock } from "@/test/clock";
import { dblClickPlaceOf } from "@/test/double-click";
import { repeatEscape } from "@/test/held-key";
import { conversation, listedAccount, mailApi, type MailApi } from "@/test/mail-api";
import { fingerEvent, tap } from "@/test/press";
import { held, problem } from "@/test/server";
import { drawerSize, fullSize, phoneSize } from "@/test/viewport";
import { repeatUntil } from "@/test/wait";
import { refreshNewest } from "./mail-data";

let api: MailApi;

afterEach(() => {
  gated = false;
  waiting = [];
});

// Whether open's actions wait to be answered, and the ones waiting, each
// answered when its function runs.

let gated = false;
let waiting: (() => void)[] = [];

/**
 * open renders the app width wide at address over rows, one account's, or
 * accounts', with places, and returns its router once the list shows.
 */
async function open(
  rows: ConversationRow[],
  {
    address = "/mail/inbox",
    width = fullSize.width,
    accounts = [listedAccount(1, "ana@example.com")],
    places = [] as PlaceCount[],
  } = {},
) {
  await page.viewport(width, fullSize.height);
  api = mailApi(rows, accounts);
  if (places.length > 0) api.places = places;
  api.server.on("POST", "/api/v0/conversations/actions", async (_, earlier) => {
    if (gated) await new Promise<void>((done) => waiting.push(done));
    return earlier();
  });
  const router = await appRouter(address, api.server);
  await render(<RouterProvider router={router} />);
  await expect.element(list()).toBeVisible();
  return router;
}

/**
 * settled waits until router has loaded the page it is going to. A test
 * waits for it before it ends: a navigation left loading reads its
 * conversation after the test's fake server is gone.
 */
async function settled(router: { state: { status: string } }): Promise<void> {
  await expect.poll(() => router.state.status).toBe("idle");
}

/**
 * list returns the conversation list.
 */
function list() {
  return page.getByRole("grid", { name: "Conversations" });
}

/**
 * row returns the row of the conversation subject names.
 */
function row(subject: string) {
  return list().getByRole("row", { name: new RegExp(`${subject},`) });
}

/**
 * box returns the box at the start of subject's row, which picks it.
 */
function box(subject: string): HTMLElement {
  const element = row(subject).element().querySelector<HTMLElement>("[data-slot=pick-box]");
  if (!element) throw new Error(`No box on ${subject}'s row.`);
  return element;
}

/**
 * pickBox presses the box of subject's row, with Shift when shift is set.
 */
async function pickBox(subject: string, { shift = false } = {}): Promise<void> {
  // Playwright's own click option, which the provider passes on.
  await userEvent.click(box(subject), (shift ? { modifiers: ["Shift"] } : {}) as object);
}

/**
 * count returns the bar's count of n picked, "All n" when all is set.
 */
function count(n: number, all = false) {
  return bar().getByText(`${all ? "All " : ""}${n}`, { exact: true });
}

/**
 * pickAll returns the box of the bar's checkbox named name: its input is
 * hidden, under the box a pointer presses.
 */
function pickAll(name: string): HTMLElement {
  const input = bar().getByRole("checkbox", { name }).element();
  const shown = input
    .closest("[data-slot=checkbox]")
    ?.querySelector<HTMLElement>("[data-slot=checkbox-box]");
  if (!shown) throw new Error(`No box for ${name}.`);
  return shown;
}

/**
 * bar returns the picking bar.
 */
function bar() {
  return page.getByRole("toolbar", { name: "Picked conversations" });
}

const undoButton = () =>
  page.getByRole("region", { name: "Undo" }).getByRole("button", { name: "Undo" });

/**
 * archiveAll picks each of 120 conversations, more than four requests take,
 * and presses Archive, whose answers wait.
 */
async function archiveAll() {
  await open(Array.from({ length: 120 }, (_, n) => conversation(n)));
  // Each move to the last row loads the next page, until the end.
  const end = page.getByText("That's everything amplop has copied.", { exact: false });
  await repeatUntil(
    async () => {
      const last = list()
        .getByRole("row", { name: /Subject \d+,/ })
        .last()
        .element();
      if (last instanceof HTMLElement) last.focus();
      await userEvent.keyboard("{End}");
    },
    () => expect(end.query()).not.toBeNull(),
  );
  const first = list().getByRole("row").first().element();
  if (first instanceof HTMLElement) first.focus();
  // React Aria's select all: Cmd+A on a Mac, Ctrl+A elsewhere.
  await userEvent.keyboard("{ControlOrMeta>}a{/ControlOrMeta}");
  await expect.element(count(120, true)).toBeVisible();
  gated = true;
  await userEvent.click(bar().getByRole("button", { name: "Archive" }));
  await expect.poll(() => waiting.length).toBe(1);
}

/**
 * archiveWaiting picks the newer two of three conversations, and presses
 * Archive, whose answer waits.
 */
async function archiveWaiting() {
  const rows = [conversation(5), conversation(4), conversation(3)];
  const router = await open(rows);
  await pickBox("Subject 5");
  await pickBox("Subject 4");
  gated = true;
  await userEvent.click(bar().getByRole("button", { name: "Archive" }));
  await expect.element(row("Subject 5")).not.toBeInTheDocument();
  return { router, rows };
}

/**
 * openAndPickBeside opens Subject 4 from the list, then picks Subject 5 beside
 * it, and returns the app's router.
 */
async function openAndPickBeside() {
  const rows = [conversation(5), conversation(4), conversation(3)];
  const router = await open(rows);
  await userEvent.click(row("Subject 4").getByText("Preview 4"));
  await expect.poll(() => router.state.location.pathname).toBe(`/mail/inbox/${rows[1].id}`);
  await pickBox("Subject 5");
  await expect.element(count(1)).toBeVisible();
  return router;
}

/**
 * openNewLabelOverPicks picks Subject 5, and opens New label over the picker
 * of the bar's More, which it returns with it.
 */
async function openNewLabelOverPicks() {
  await open([conversation(5), conversation(4)]);
  await pickBox("Subject 5");
  await userEvent.click(bar().getByRole("button", { name: "More actions" }));
  await userEvent.click(page.getByRole("menuitem", { name: "Move to…" }));
  const picker = page.getByRole("dialog", { name: "Move to" });
  await expect.element(picker).toBeVisible();
  await userEvent.keyboard("Taxes");
  await userEvent.click(page.getByRole("menuitem", { name: 'New label "Taxes"…' }));
  const dialog = page.getByRole("dialog", { name: /^New label/ });
  await expect.element(dialog).toBeVisible();
  return { picker, dialog };
}

/**
 * openMoreThenLoseIt opens the bar's More menu over a picked row, whose account
 * then stops taking actions, so More goes. It returns More's button, and
 * recover, which has the account take actions again.
 */
async function openMoreThenLoseIt() {
  const router = await open([conversation(5), conversation(4)]);
  const readAccounts = () =>
    router.options.context.queryClient.refetchQueries({
      queryKey: getListConnectedAccountsQueryKey(),
    });
  const working = api.accounts;
  await pickBox("Subject 5");
  const more = bar().getByRole("button", { name: "More actions" });
  await userEvent.click(more);
  await expect.element(page.getByRole("menu")).toBeVisible();
  api.accounts = [
    {
      ...listedAccount(1, "ana@example.com"),
      status: "needs-reconnect",
      allowedActions: ["reconnect", "rename", "disconnect"],
    },
  ];
  await readAccounts();
  await expect.element(page.getByRole("menu")).not.toBeInTheDocument();
  const recover = () => {
    api.accounts = working;
    return readAccounts();
  };
  return { more, recover };
}

describe("picking", () => {
  it("picks a row by its box, and with Shift every row up to another", async () => {
    await open([conversation(5), conversation(4), conversation(3), conversation(2)]);

    await pickBox("Subject 5");
    await expect.element(count(1)).toBeVisible();
    await pickBox("Subject 3", { shift: true });

    await expect.element(count(3)).toBeVisible();
    await expect.element(row("Subject 4")).toHaveAttribute("aria-selected", "true");
    await expect.element(row("Subject 2")).toHaveAttribute("aria-selected", "false");
  });

  it("picks a further row once on a double click with Ctrl or Cmd", async () => {
    // Given
    await open([conversation(1), conversation(2)]);
    await userEvent.click(box("Subject 1"));
    await expect.element(row("Subject 1")).toHaveAttribute("aria-selected", "true");

    // When
    await dblClickPlaceOf(row("Subject 2").element(), ["ControlOrMeta"]);

    // Then
    await expect.element(row("Subject 2")).toHaveAttribute("aria-selected", "true");
  });

  it("opens a row pressed on its text while rows are picked, and keeps the picks", async () => {
    const rows = [conversation(5), conversation(4), conversation(3)];
    const router = await open(rows);
    await pickBox("Subject 5");

    await userEvent.click(row("Subject 3").getByText("Preview 3"));

    await expect.poll(() => router.state.location.pathname).toBe(`/mail/inbox/${rows[2].id}`);
    await expect.element(count(1)).toBeVisible();
    await expect.element(row("Subject 3")).toHaveAttribute("aria-selected", "false");
    await settled(router);
  });

  it("opens the focused row on Enter while rows are picked", async () => {
    const rows = [conversation(5), conversation(4)];
    const router = await open(rows);
    await pickBox("Subject 5");

    row("Subject 4").element().focus();
    await userEvent.keyboard("{Enter}");

    await expect.poll(() => router.state.location.pathname).toBe(`/mail/inbox/${rows[1].id}`);
    await expect.element(count(1)).toBeVisible();
    await settled(router);
  });

  it("goes back to the list from the last of two rows opened at once while rows are picked", async () => {
    // Given
    const rows = [conversation(5), conversation(4), conversation(3)];
    const router = await open(rows);
    await pickBox("Subject 5");
    const before = router.history.length;

    // When: in one task, so the first has moved the address and nothing has drawn.
    for (const subject of ["Subject 4", "Subject 3"])
      row(subject)
        .element()
        .dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));

    // Then
    await expect.element(row("Subject 3")).toHaveAttribute("aria-current", "page");
    expect(router.history.length).toBe(before + 1);
    expect(router.state.location.state.fromList).toBe(true);
    router.history.back();
    await expect.poll(() => router.state.location.pathname).toBe("/mail/inbox");
    await settled(router);
  });

  it("picks with Space, and Escape stops picking", async () => {
    await open([conversation(5), conversation(4)]);

    row("Subject 4").element().focus();
    await userEvent.keyboard(" ");
    await expect.element(count(1)).toBeVisible();
    await userEvent.keyboard("{Escape}");

    await expect.element(bar()).not.toBeInTheDocument();
    await expect.element(page.getByRole("heading", { name: "Inbox" })).toBeVisible();
  });

  it("leaves the list on Back while rows are picked, as picking adds no history entry", async () => {
    // Given
    const router = await open([conversation(5), conversation(4)], { address: "/mail/all" });
    await userEvent.click(page.getByRole("link", { name: /^Inbox/ }));
    await expect.poll(() => router.state.location.pathname).toBe("/mail/inbox");
    await settled(router);
    const entries = router.history.length;
    await pickBox("Subject 5");
    await expect.element(count(1)).toBeVisible();
    await settled(router);
    expect(router.history.length).toBe(entries);

    // When
    router.history.back();

    // Then
    await expect.poll(() => router.state.location.pathname).toBe("/mail/all");
    await expect.element(bar()).not.toBeInTheDocument();
    await settled(router);
  });

  it("stops picking on Android's Back, and leaves the next one to the browser", async () => {
    // Given
    const back = androidBack();
    const router = await open([conversation(5), conversation(4)], { width: phoneSize.width });
    await pickBox("Subject 5");
    await expect.element(bar()).toBeVisible();

    // When
    const isTaken = back();

    // Then
    expect(isTaken).toBe(true);
    await expect.element(bar()).not.toBeInTheDocument();
    expect(router.state.location.pathname).toBe("/mail/inbox");
    expect(back()).toBe(false);
  });

  it("stops picking on Android's Back before it closes the conversation beside the list", async () => {
    // Given
    const back = androidBack();
    const router = await openAndPickBeside();
    const reading = router.state.location.pathname;

    // When
    back();

    // Then
    await expect.element(bar()).not.toBeInTheDocument();
    expect(router.state.location.pathname).toBe(reading);
    expect(back()).toBe(false);
  });

  it("leaves Android's Back to a conversation that hides the picked rows on a phone", async () => {
    // Given
    const back = androidBack();
    const rows = [conversation(5), conversation(4)];
    const router = await open(rows, { width: phoneSize.width });
    await pickBox("Subject 5");
    row("Subject 4").element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.poll(() => router.state.location.pathname).toBe(`/mail/inbox/${rows[1].id}`);
    await expect.element(bar()).not.toBeInTheDocument();

    // When
    const isTaken = back();

    // Then
    expect(isTaken).toBe(false);
    await settled(router);
  });

  it("shows the picks again on Back from a conversation on a phone, also after Escape there", async () => {
    // Given
    const rows = [conversation(5), conversation(4)];
    const router = await open(rows, { width: phoneSize.width });
    await pickBox("Subject 5");
    row("Subject 4").element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.poll(() => router.state.location.pathname).toBe(`/mail/inbox/${rows[1].id}`);
    await expect.element(bar()).not.toBeInTheDocument();
    await settled(router);
    await userEvent.keyboard("{Escape}");

    // When
    router.history.back();

    // Then
    await expect.element(count(1)).toBeVisible();
    await settled(router);
  });

  it("closes an open picker on Android's Back before picks that a turned phone shows again", async () => {
    // Given: a conversation that hides the picked rows, with its picker open.
    const back = androidBack();
    const rows = [conversation(5), conversation(4)];
    const router = await open(rows, { width: phoneSize.width });
    await pickBox("Subject 5");
    row("Subject 4").element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.element(bar()).not.toBeInTheDocument();
    await userEvent.click(page.getByRole("button", { name: "More actions" }));
    await userEvent.click(page.getByRole("menuitem", { name: "Move to…" }));
    const picker = page.getByRole("dialog", { name: "Move to" });
    await expect.element(picker).toBeVisible();
    await page.viewport(fullSize.width, fullSize.height);
    await expect.element(count(1)).toBeInTheDocument();

    // When
    back();

    // Then
    await expect.element(picker).not.toBeInTheDocument();
    await expect.element(count(1)).toBeVisible();
    await settled(router);
  });

  it("leaves Android's Back to a message that covers the picked rows", async () => {
    // Given
    const back = androidBack();
    const router = await open([conversation(5), conversation(4)], { width: phoneSize.width });
    await pickBox("Subject 5");
    router.options.context.compose.open();
    const message = page.getByRole("dialog", { name: "New message" });
    await expect.element(message).toBeVisible();

    // When
    const isTaken = back();

    // Then
    expect(isTaken).toBe(false);
    await expect.element(message).toBeVisible();
  });

  it("stops picking on Android's Back once a message that covered the rows has closed", async () => {
    // Given
    const back = androidBack();
    const router = await open([conversation(5), conversation(4)], { width: phoneSize.width });
    await pickBox("Subject 5");
    router.options.context.compose.open();
    const message = page.getByRole("dialog", { name: "New message" });
    await expect.element(message).toBeVisible();
    router.options.context.compose.close();
    await expect.element(message).not.toBeInTheDocument();
    await expect.element(count(1)).toBeVisible();

    // When: the bar hears Back a moment after the message has gone.
    await expect.poll(() => back()).toBe(true);

    // Then
    await expect.element(bar()).not.toBeInTheDocument();
  });

  it("stops picking on Android's Back beside a docked message, which stays", async () => {
    // Given
    const back = androidBack();
    const router = await open([conversation(5), conversation(4)]);
    await pickBox("Subject 5");
    router.options.context.compose.open();
    const message = page.getByRole("region", { name: "New message" });
    await expect.element(message).toBeVisible();

    // When
    const isTaken = back();

    // Then
    expect(isTaken).toBe(true);
    await expect.element(bar()).not.toBeInTheDocument();
    await expect.element(message).toBeVisible();
  });

  it("stops picking and opens nothing on Escape just after a swipe across a row", async () => {
    // Given
    const clock = fakeClock();
    const router = await open([conversation(5), conversation(4)]);
    await pickBox("Subject 5");
    await expect.element(bar()).toBeVisible();
    const text = row("Subject 4").getByText("Preview 4").element();
    text.dispatchEvent(fingerEvent("pointerdown", 1));
    text.dispatchEvent(fingerEvent("pointerup", 120));

    // When
    await userEvent.keyboard("{Escape}");
    await expect.element(bar()).not.toBeInTheDocument();

    // Then: React Aria's own click has come (80 ms, usePress).
    await clock.advance(100);
    await settled(router);
    expect(router.state.location.pathname).toBe("/mail/inbox");
  });

  // React Aria picks at 500 ms (useLongPress), and presses what a finger let go
  // of 80 ms later (usePress).
  it.each([
    { name: "picks a row a finger is held still on", moved: 0, up: 600, picked: 1 },
    { name: "picks no row a finger moves slowly across", moved: 60, up: 600, picked: 0 },
    { name: "picks no row for a swipe up just before 500 ms", moved: 60, up: 450, picked: 0 },
  ])("$name", async ({ moved, up, picked }) => {
    // Given
    const clock = fakeClock();
    const router = await open([conversation(5), conversation(4)]);
    const text = row("Subject 4").getByText("Preview 4").element();

    // When
    text.dispatchEvent(fingerEvent("pointerdown", 1));
    text.dispatchEvent(fingerEvent("pointermove", 1 + moved));
    await clock.advance(up);
    text.dispatchEvent(fingerEvent("pointerup", 1 + moved));
    await clock.advance(200);

    // Then
    await settled(router);
    expect(bar().elements()).toHaveLength(picked);
    expect(router.state.location.pathname).toBe("/mail/inbox");
  });

  it("keeps the picks, and changes nothing else, when the open place is pressed", async () => {
    // Given
    const router = await open([conversation(5), conversation(4)]);
    await pickBox("Subject 5");
    const entries = router.history.length;

    // When
    await userEvent.click(page.getByRole("link", { name: /^Inbox/ }));

    // Then
    await settled(router);
    await expect.element(count(1)).toBeVisible();
    expect(router.history.length).toBe(entries);
  });

  it("closes only the conversation opened while picking when the open place is pressed", async () => {
    // Given
    const rows = [conversation(5), conversation(4)];
    const router = await open(rows);
    await pickBox("Subject 5");
    await userEvent.click(row("Subject 4").getByText("Preview 4"));
    await expect.poll(() => router.state.location.pathname).toBe(`/mail/inbox/${rows[1].id}`);

    // When
    await userEvent.click(page.getByRole("link", { name: /^Inbox/ }));

    // Then
    await expect.poll(() => router.state.location.pathname).toBe("/mail/inbox");
    await expect.element(count(1)).toBeVisible();
    await settled(router);
  });

  it("closes the pane and keeps the picks when its conversation, opened before them, is archived", async () => {
    // Given
    const router = await openAndPickBeside();

    // When
    await userEvent.click(
      page
        .getByRole("toolbar", { name: "Conversation actions" })
        .getByRole("button", { name: "Archive" }),
    );

    // Then
    await expect.poll(() => router.state.location.pathname).toBe("/mail/inbox");
    await expect.element(count(1)).toBeVisible();
    await settled(router);
  });

  it("archives the picked rows, with one Undo that puts them back unpicked", async () => {
    const rows = [conversation(5), conversation(4), conversation(3)];
    await open(rows);
    await pickBox("Subject 5");
    await pickBox("Subject 4");

    await userEvent.click(bar().getByRole("button", { name: "Archive" }));

    await expect.element(row("Subject 5")).not.toBeInTheDocument();
    await expect.element(bar()).not.toBeInTheDocument();
    // Focus goes to the row that took the first picked one's place.
    await expect.element(row("Subject 3")).toHaveFocus();
    await expect
      .element(page.getByText("Archived: 2 conversations. Find them in All mail."))
      .toBeInTheDocument();
    expect(api.actions).toEqual([{ action: "archive", ids: [rows[0].id, rows[1].id] }]);

    await userEvent.click(undoButton());

    await expect.element(row("Subject 5")).toBeVisible();
    await expect.element(row("Subject 5")).toHaveAttribute("aria-selected", "false");
    await expect.element(bar()).not.toBeInTheDocument();
    // Picking starts again as before.
    await pickBox("Subject 4");
    await expect.element(count(1)).toBeVisible();
  });

  it("unpicks them too while an earlier action on them waits", async () => {
    // Given
    await open([conversation(5, { unread: true }), conversation(4)]);
    await pickBox("Subject 5");
    gated = true;
    await userEvent.click(bar().getByRole("button", { name: "Mark read" }));
    await expect.element(bar().getByRole("button", { name: "Mark unread" })).toBeVisible();
    await userEvent.click(bar().getByRole("button", { name: "Archive" }));
    await expect.element(row("Subject 5")).not.toBeInTheDocument();

    // When
    await userEvent.click(undoButton());

    // Then
    await expect.element(row("Subject 5")).toHaveAttribute("aria-selected", "false");
    await expect.element(bar()).not.toBeInTheDocument();
  });

  it("leaves a refused row that comes back out of the picks made since", async () => {
    // Given
    const rows = [conversation(5), conversation(4), conversation(3)];
    await open(rows);
    api.refuse[rows[0].id] = "failed";
    gated = true;
    await pickBox("Subject 5");
    await userEvent.click(bar().getByRole("button", { name: "Archive" }));
    await expect.poll(() => waiting.length).toBe(1);
    await expect.element(bar()).not.toBeInTheDocument();
    await pickBox("Subject 4");
    await pickBox("Subject 3");

    // When
    waiting.shift()?.();

    // Then
    await expect.element(page.getByText("Couldn't archive 1 conversation")).toBeVisible();
    await expect.element(row("Subject 5")).toHaveAttribute("aria-selected", "false");
    await expect.element(count(2)).toBeVisible();
  });

  it("keeps a row picked that a refused action left in the list", async () => {
    // Given
    const rows = [conversation(5), conversation(4)];
    await open(rows);
    api.refuse[rows[0].id] = "failed";
    await pickBox("Subject 5");

    // When
    await userEvent.click(bar().getByRole("button", { name: "Star" }));

    // Then
    await expect.element(page.getByText("Couldn't star 1 conversation")).toBeVisible();
    await expect.element(row("Subject 5")).toHaveAttribute("aria-selected", "true");
    await expect.element(count(1)).toBeVisible();
  });

  it("picks a range from the last row picked, though new mail came since", async () => {
    // Given
    const rows = [conversation(5), conversation(4), conversation(3)];
    const router = await open(rows);
    await pickBox("Subject 5");
    api.conversations = [conversation(6), ...rows];
    await refreshNewest(router.options.context.queryClient);
    await expect.element(row("Subject 6")).toBeVisible();

    // When
    await pickBox("Subject 3", { shift: true });

    // Then
    await expect.element(count(3)).toBeVisible();
    await expect.element(row("Subject 5")).toHaveAttribute("aria-selected", "true");
  });

  it("ends with the picked rows an Archive on its way took: a finger's tap opens another", async () => {
    // Given
    const { router, rows } = await archiveWaiting();

    // When
    await tap(row("Subject 3").element());

    // Then
    await expect.poll(() => router.state.location.pathname).toBe(`/mail/inbox/${rows[2].id}`);
    await expect.element(bar()).not.toBeInTheDocument();
    await settled(router);
  });

  it("ends with the picked rows an Archive on its way took: another has its buttons", async () => {
    // Given
    await archiveWaiting();

    // When
    await userEvent.hover(row("Subject 3"));

    // Then
    await expect
      .element(row("Subject 3").getByRole("button", { name: "Archive" }))
      .toBeInTheDocument();
  });

  it("sends an action only to the picked rows it changes, which stay picked", async () => {
    const rows = [
      conversation(5, { unread: true }),
      conversation(4),
      conversation(3, { unread: true }),
    ];
    await open(rows);
    await pickBox("Subject 5");
    await pickBox("Subject 3", { shift: true });

    // Mark read while any is unread; Mark unread waits in More.
    await userEvent.click(bar().getByRole("button", { name: "Mark read" }));

    expect(api.actions).toEqual([{ action: "read", ids: [rows[0].id, rows[2].id] }]);
    await expect.element(count(3, true)).toBeVisible();
    await expect.element(page.getByText("Marked read: 2 conversations.")).toBeInTheDocument();
    await expect.element(bar().getByRole("button", { name: "Mark unread" })).toBeVisible();
  });

  it("sends an action only to picked rows whose account takes actions, the others staying picked", async () => {
    const rows = [conversation(5), conversation(4, { accountId: 2 })];
    await open(rows, {
      accounts: [
        listedAccount(1, "ana@example.com"),
        // Usable, as when no Google client is set up: only allowedActions says.
        { ...listedAccount(2, "bo@example.com"), allowedActions: ["rename", "disconnect"] },
      ],
    });
    await pickBox("Subject 5");
    await pickBox("Subject 4");

    await userEvent.click(bar().getByRole("button", { name: "Archive" }));

    expect(api.actions).toEqual([{ action: "archive", ids: [rows[0].id] }]);
    await expect.element(row("Subject 5")).not.toBeInTheDocument();
    await expect.element(row("Subject 4")).toHaveAttribute("aria-selected", "true");
    // Nothing is left that the bar can act on, so no More opens empty.
    await expect.element(bar().getByRole("button", { name: "Archive" })).not.toBeInTheDocument();
    expect(bar().getByRole("button", { name: "More actions" }).query()).toBeNull();
  });

  it("gives focus to the pick-all box when an action leaves the bar nothing to offer", async () => {
    const rows = [conversation(5), conversation(4, { accountId: 2 })];
    await open(rows, {
      accounts: [
        listedAccount(1, "ana@example.com"),
        { ...listedAccount(2, "bo@example.com"), allowedActions: ["rename", "disconnect"] },
      ],
    });
    await pickBox("Subject 5");
    await pickBox("Subject 4");

    bar().getByRole("button", { name: "Archive" }).element().focus();
    await userEvent.keyboard("{Enter}");

    await expect.element(row("Subject 5")).not.toBeInTheDocument();
    await expect.element(bar().getByRole("checkbox")).toHaveFocus();
  });

  it("reads the accounts again after a refusal to reconnect, and offers that account nothing", async () => {
    const rows = [conversation(5)];
    await open(rows);
    api.refuse[rows[0].id] = "needs-reconnect";
    // Google stops accepting the account as the action reaches the server,
    // after every read the page made before it.
    api.server.on("POST", "/api/v0/conversations/actions", (_, earlier) => {
      api.accounts = [
        {
          ...listedAccount(1, "ana@example.com"),
          status: "needs-reconnect",
          allowedActions: ["reconnect", "rename", "disconnect"],
        },
      ];
      return earlier();
    });
    await pickBox("Subject 5");

    await userEvent.click(bar().getByRole("button", { name: "Archive" }));

    await expect.element(page.getByText("Couldn't archive 1 conversation")).toBeVisible();
    await expect
      .element(row("Subject 5").getByRole("button", { name: "Star" }))
      .not.toBeInTheDocument();
    await pickBox("Subject 5");
    await expect.element(count(1, true)).toBeVisible();
    expect(bar().getByRole("button", { name: "Archive" }).query()).toBeNull();
  });

  it("brings a refused row back unpicked and says why in one toast, with details", async () => {
    const rows = [conversation(5), conversation(4), conversation(3)];
    await open(rows);
    api.refuse[rows[0].id] = "needs-reconnect";
    // Gone at Gmail, and from amplop's lists once its poll noticed.
    api.refuse[rows[1].id] = "not-found";
    api.conversations = [rows[0], rows[2]];
    await pickBox("Subject 5");
    await pickBox("Subject 3", { shift: true });

    await userEvent.click(bar().getByRole("button", { name: "Archive" }));

    await expect.element(page.getByText("Couldn't archive 2 conversations")).toBeVisible();
    await expect
      .element(
        page.getByText(
          "Reconnect ana@example.com in Connected accounts, then try again. 1 conversation is no longer in Gmail.",
        ),
      )
      .toBeVisible();
    await expect.element(row("Subject 5")).toHaveAttribute("aria-selected", "false");
    await expect.element(row("Subject 4")).not.toBeInTheDocument();
    await expect.element(bar()).not.toBeInTheDocument();
    // The Undo is for the one that changed.
    await expect
      .element(page.getByText("Archived: Subject 3. Find it in All mail."))
      .toBeInTheDocument();

    await userEvent.click(page.getByRole("button", { name: "Details" }));
    await expect.element(page.getByText("Account needs reconnecting")).toBeVisible();
    // One account: the lines name only their subjects.
    expect(
      page.getByRole("list", { name: "Account needs reconnecting" }).element().textContent,
    ).toBe("Subject 5");
    expect(page.getByRole("list", { name: "No longer in Gmail" }).element().textContent).toBe(
      "Subject 4",
    );
  });

  it("names each conversation's account in the details when they span several", async () => {
    const rows = [conversation(5), conversation(4, { accountId: 2 })];
    await open(rows, {
      accounts: [listedAccount(1, "ana@example.com"), listedAccount(2, "bo@example.com")],
    });
    api.refuse[rows[0].id] = "failed";
    api.refuse[rows[1].id] = "failed";
    await pickBox("Subject 5");
    await pickBox("Subject 4");

    await userEvent.click(bar().getByRole("button", { name: "Archive" }));
    await userEvent.click(page.getByRole("button", { name: "Details" }));

    const lines = page.getByRole("list", { name: "Gmail didn't answer" });
    await expect.element(lines.getByText("Subject 5· ana@example.com")).toBeVisible();
    await expect.element(lines.getByText("Subject 4· bo@example.com")).toBeVisible();
  });

  it("closes a failure's toast once a newer action changes each conversation it named", async () => {
    const rows = [conversation(5), conversation(4)];
    await open(rows);
    api.refuse[rows[0].id] = "failed";
    await pickBox("Subject 5");
    await pickBox("Subject 4");
    await userEvent.click(bar().getByRole("button", { name: "Archive" }));
    await expect.element(page.getByText("Couldn't archive 1 conversation")).toBeVisible();

    delete api.refuse[rows[0].id];
    await pickBox("Subject 5");
    await userEvent.click(bar().getByRole("button", { name: "Archive" }));

    await expect.element(page.getByText("Couldn't archive 1 conversation")).not.toBeInTheDocument();
  });

  it("picks every loaded row from the bar's checkbox, all of them once the list has ended", async () => {
    await open([conversation(5), conversation(4), conversation(3)]);
    await pickBox("Subject 4");

    await userEvent.click(pickAll("Pick all 3 loaded conversations"));
    await expect.element(count(3, true)).toBeVisible();
    await userEvent.click(pickAll("Unpick all"));

    await expect.element(bar()).not.toBeInTheDocument();
  });

  it("picks only the loaded rows, and says how many, while older ones are still to load", async () => {
    await open(Array.from({ length: 60 }, (_, n) => conversation(n)));
    await pickBox("Subject 59");

    await userEvent.click(pickAll("Pick all 50 loaded conversations"));

    await expect.element(count(50)).toBeVisible();
  });

  it("sends more picked than the contract takes in requests of its limit, one after another", async () => {
    // Given
    const clock = fakeClock();

    // When
    await archiveAll();

    // Then: each request waits for the one before to answer.
    // oxlint-disable no-await-in-loop -- each step needs the one before it answered.
    for (let sent = 1; sent <= 5; sent++) {
      await expect.poll(() => waiting.length).toBe(1);
      // No second request while the first waits.
      await clock.advance(100);
      expect(waiting.length).toBe(1);
      waiting.shift()?.();
      await expect.poll(() => api.actions.length).toBe(sent);
    }
    // oxlint-enable no-await-in-loop
    expect(api.actions.map((a) => a.ids.length)).toEqual([25, 25, 25, 25, 20]);
  });

  it("sends none of an action's requests that Undo finds waiting, and undoes the one on its way", async () => {
    // Given
    await archiveAll();
    await expect
      .element(page.getByText("Archived: 120 conversations. Find them in All mail."))
      .toBeInTheDocument();

    // When
    await userEvent.click(undoButton());

    // Then: the rows of the four not sent are back at once.
    await expect.element(row("Subject 94")).toBeVisible();
    waiting.shift()?.();
    await expect.poll(() => api.changes.length).toBe(1);
    await expect.element(row("Subject 119")).toBeVisible();
    expect(api.actions.map((a) => a.ids.length)).toEqual([25, 25]);
    expect(api.conversations.every((c) => c.inbox)).toBe(true);
  });

  it("gives an action from the bar its Undo though it changes one picked row", async () => {
    const rows = [conversation(5, { unread: true }), conversation(4), conversation(3)];
    await open(rows);
    await pickBox("Subject 5");
    await pickBox("Subject 3", { shift: true });

    await userEvent.click(bar().getByRole("button", { name: "Mark read" }));

    expect(api.actions).toEqual([{ action: "read", ids: [rows[0].id] }]);
    await expect.element(page.getByText("Marked read: Subject 5.")).toBeInTheDocument();
  });

  it("keeps focus on a bar button whose action changes, e.g. Star to Remove star", async () => {
    await open([conversation(5), conversation(4)]);
    await pickBox("Subject 5");
    bar().getByRole("button", { name: "Star" }).element().focus();

    await userEvent.keyboard("{Enter}");

    await expect.element(bar().getByRole("button", { name: "Remove star" })).toHaveFocus();
  });

  it("stops picking on Escape from the bar, after its tooltip, focus back on the list's row", async () => {
    await open([conversation(5), conversation(4)]);
    row("Subject 4").element().focus();
    await userEvent.keyboard(" ");
    bar().getByRole("button", { name: "Archive" }).element().focus();
    // The first Escape closes the button's tooltip, which focus showed.
    await userEvent.keyboard("{Escape}");
    await expect.element(bar()).toBeVisible();

    await userEvent.keyboard("{Escape}");

    await expect.element(bar()).not.toBeInTheDocument();
    await expect.element(row("Subject 4")).toHaveFocus();
  });

  it("stops picking on Escape from the open place's link", async () => {
    // Given
    const router = await open([conversation(5), conversation(4)]);
    await pickBox("Subject 5");
    const inbox = page.getByRole("link", { name: /^Inbox/ });
    await userEvent.click(inbox);
    await settled(router);
    await expect.element(inbox).toHaveFocus();

    // When
    await userEvent.keyboard("{Escape}");

    // Then
    await expect.element(bar()).not.toBeInTheDocument();
    await settled(router);
  });

  it("closes only More's menu on an Escape held down", async () => {
    // Given
    await open([conversation(5), conversation(4)]);
    await pickBox("Subject 5");
    bar().getByRole("button", { name: "More actions" }).element().focus();
    await userEvent.keyboard("{Enter}");
    const menu = page.getByRole("menu");
    await expect.element(menu).toBeVisible();

    // When: the browser repeats a held key.
    await userEvent.keyboard("{Escape}");
    await expect.element(menu).not.toBeInTheDocument();
    // The first closes the tooltip of the button focus came back to.
    await repeatEscape();
    await repeatEscape();

    // Then
    await expect.element(bar()).toBeVisible();
    await expect.element(count(1)).toBeVisible();
  });

  it("keeps the picks on Escape while a question over the page is being answered", async () => {
    // Given: a label's delete that has been sent, which Escape can't take back.
    const label = "00000000-0000-4000-8000-0000000000d3";
    const router = await open([conversation(5), conversation(4)], {
      address: "/mail/inbox?account=1",
      places: [{ accountId: 1, place: label, name: "Hiring", parent: null, unread: 0 }],
    });
    const answer = held();
    api.server.on("DELETE", "/api/v0/labels/{id}", async (_, earlier) => {
      await answer.promise;
      return earlier();
    });
    await pickBox("Subject 5");
    await userEvent.click(page.getByRole("button", { name: "Actions for Hiring" }));
    await userEvent.click(page.getByRole("menuitem", { name: "Delete label…" }));
    const question = page.getByRole("alertdialog", { name: "Delete Hiring?" });
    await userEvent.click(question.getByRole("button", { name: "Delete Hiring" }));
    await expect.element(question.getByRole("button", { name: "Cancel" })).toBeDisabled();

    // When
    await userEvent.keyboard("{Escape}");

    // Then
    answer.resolve();
    await expect.element(question).not.toBeInTheDocument();
    await expect.element(count(1)).toBeVisible();
    await settled(router);
  });

  it("keeps the picks on Escape in a message being written beside the list", async () => {
    // Given
    const router = await open([conversation(5), conversation(4)]);
    await pickBox("Subject 5");
    router.options.context.compose.open();
    const subject = page
      .getByRole("region", { name: "New message" })
      .getByRole("textbox", { name: "Subject" });
    await userEvent.click(subject);

    // When
    await userEvent.keyboard("{Escape}");

    // Then
    await expect.element(subject).toHaveFocus();
    await expect.element(count(1)).toBeVisible();
  });

  it("empties the search box on Escape before it stops picking", async () => {
    // Given: a letter, too short to search.
    await open([conversation(5), conversation(4)]);
    await pickBox("Subject 5");
    const search = page.getByRole("searchbox");
    await userEvent.fill(search, "l");

    // When
    await userEvent.keyboard("{Escape}");

    // Then
    await expect.element(search).toHaveValue("");
    await expect.element(count(1)).toBeVisible();
  });

  it("stops picking on Escape from the empty search box, which has nothing to leave", async () => {
    // Given
    const router = await open([conversation(5), conversation(4)]);
    await pickBox("Subject 5");
    await userEvent.click(page.getByRole("searchbox"));

    // When
    await userEvent.keyboard("{Escape}");

    // Then
    await expect.element(bar()).not.toBeInTheDocument();
    await settled(router);
  });

  it("reports the picked rows as spam from More, focus going to the next row", async () => {
    // Given
    await open([conversation(5), conversation(4), conversation(3)]);
    row("Subject 5").element().focus();
    await userEvent.keyboard(" ");
    await expect.element(count(1)).toBeVisible();
    bar().getByRole("button", { name: "More actions" }).element().focus();
    await userEvent.keyboard("{Enter}");
    const reportSpam = page.getByRole("menuitem", { name: "Report spam" });
    await expect.element(reportSpam).toBeVisible();
    reportSpam.element().focus();

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(bar()).not.toBeInTheDocument();
    await expect.element(row("Subject 4")).toHaveFocus();
  });

  it("closes only More's menu on Android's Back, focus back on More", async () => {
    // Given
    const back = androidBack();
    await open([conversation(5), conversation(4)]);
    row("Subject 4").element().focus();
    await userEvent.keyboard(" ");
    const more = bar().getByRole("button", { name: "More actions" });
    more.element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.element(page.getByRole("menu")).toBeVisible();

    // When
    back();

    // Then
    await expect.element(page.getByRole("menu")).not.toBeInTheDocument();
    await expect.element(count(1)).toBeVisible();
    await expect.element(more).toHaveFocus();
  });

  it("keeps More's menu closed once its account takes actions again", async () => {
    // Given
    const { more, recover } = await openMoreThenLoseIt();

    // When
    await recover();

    // Then
    await expect.element(more).toBeVisible();
    await expect.element(page.getByRole("menu")).not.toBeInTheDocument();
  });

  it("stops picking on the first Android's Back once More has gone with its open menu", async () => {
    // Given
    const back = androidBack();
    await openMoreThenLoseIt();

    // When
    back();

    // Then
    await expect.element(bar()).not.toBeInTheDocument();
  });

  it("closes New label, its picker, and then the picks on Android's Back, one at a time", async () => {
    // Given
    const back = androidBack();
    const { picker, dialog } = await openNewLabelOverPicks();

    // When
    back();

    // Then
    await expect.element(dialog).not.toBeInTheDocument();
    await expect.element(picker).toBeVisible();
    back();
    await expect.element(picker).not.toBeInTheDocument();
    await expect.element(count(1)).toBeVisible();
    back();
    await expect.element(bar()).not.toBeInTheDocument();
    expect(back()).toBe(false);
  });

  it("keeps New label, and all under it, on Android's Back while it sends", async () => {
    // Given
    const back = androidBack();
    const { picker, dialog } = await openNewLabelOverPicks();
    const answer = held();
    api.server.on("POST", "/api/v0/labels", async () => {
      await answer.promise;
      return problem(500);
    });
    await userEvent.click(dialog.getByRole("button", { name: /^Create/ }));
    await expect.element(dialog.getByRole("button", { name: "Cancel" })).toBeDisabled();

    // When
    const isTaken = back();

    // Then: once the answer is in, the dialog is not fading out either.
    expect(isTaken).toBe(true);
    answer.resolve();
    await expect.element(dialog.getByRole("button", { name: "Cancel" })).toBeEnabled();
    expect(document.querySelector("[data-exiting]")).toBeNull();
    await expect.element(picker).toBeInTheDocument();
    await expect.element(count(1)).toBeInTheDocument();
  });

  it("gives focus back to the list when the bar's checkbox unpicks every row", async () => {
    await open([conversation(5), conversation(4)]);
    row("Subject 5").element().focus();
    await userEvent.keyboard(" ");
    await userEvent.click(pickAll("Pick all 2 loaded conversations"));
    await expect.element(count(2, true)).toBeVisible();

    await userEvent.click(pickAll("Unpick all"));

    await expect.element(bar()).not.toBeInTheDocument();
    await expect.element(row("Subject 5")).toHaveFocus();
  });

  it("starts with none picked on coming back to a place", async () => {
    const router = await open([conversation(5), conversation(4, { inbox: false })]);
    await pickBox("Subject 5");
    await expect.element(count(1, true)).toBeVisible();

    await router.navigate({ to: "/mail/$place", params: { place: "all" } });
    await expect.element(row("Subject 4")).toBeVisible();
    await router.navigate({ to: "/mail/$place", params: { place: "inbox" } });

    await expect.element(row("Subject 5")).toHaveAttribute("aria-selected", "false");
    await expect.element(bar()).not.toBeInTheDocument();
  });

  it("puts focus on the list's row, not the bar's hidden heading, on coming back while picking", async () => {
    const rows = [conversation(5), conversation(4), conversation(3)];
    const router = await open(rows);
    await pickBox("Subject 5");
    await userEvent.click(row("Subject 3").getByText("Preview 3"));
    await expect.poll(() => router.state.location.pathname).toBe(`/mail/inbox/${rows[2].id}`);

    router.history.back();

    await expect.poll(() => router.state.location.pathname).toBe("/mail/inbox");
    await expect.element(row("Subject 3")).toHaveFocus();
    await expect.element(count(1)).toBeVisible();
  });

  it("keeps focus on the picked row when a narrower window moves the bar to the top bar", async () => {
    // Given
    await open([conversation(5), conversation(4)]);
    row("Subject 4").element().focus();
    await userEvent.keyboard(" ");
    await expect.element(count(1)).toBeVisible();

    // When
    await page.viewport(drawerSize.width, drawerSize.height);

    // Then
    await expect.poll(() => bar().element().closest("header")).not.toBeNull();
    await expect.element(row("Subject 4")).toHaveFocus();
  });

  it("is the top bar on a phone, after an arrow that stops picking", async () => {
    await open([conversation(5), conversation(4)], { width: phoneSize.width });
    await pickBox("Subject 5");

    await expect.element(bar()).toBeVisible();
    await expect
      .element(page.getByRole("button", { name: "Open sidebar" }))
      .not.toBeInTheDocument();
    await userEvent.click(bar().getByRole("button", { name: "Stop picking" }));

    await expect.element(bar()).not.toBeInTheDocument();
    await expect.element(page.getByRole("button", { name: "Open sidebar" })).toBeVisible();
  });

  it("takes a phone's top bar from an open search box, which stays closed after", async () => {
    await open([conversation(5), conversation(4)], { width: phoneSize.width });
    await userEvent.click(page.getByRole("button", { name: "Search", exact: true }));
    await expect.element(page.getByRole("button", { name: "Close search" })).toBeVisible();

    await pickBox("Subject 5");

    await expect.element(bar()).toBeVisible();
    await expect
      .element(page.getByRole("button", { name: "Close search" }))
      .not.toBeInTheDocument();
    await userEvent.click(bar().getByRole("button", { name: "Stop picking" }));
    await expect.element(page.getByRole("button", { name: "Search", exact: true })).toBeVisible();
    await expect.element(row("Subject 5")).toHaveFocus();
  });

  it("sits under the search box beside the list", async () => {
    const router = await open([conversation(5), conversation(4)]);
    await pickBox("Subject 5");

    await expect.element(bar()).toBeVisible();
    await expect.element(bar()).toBeBelow(page.getByRole("searchbox"));
    await settled(router);
  });
});
