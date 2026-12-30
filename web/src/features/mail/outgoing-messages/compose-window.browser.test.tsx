import { RouterProvider } from "@tanstack/react-router";
import { beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { page, userEvent, type Locator } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import type {
  ConversationRow,
  ListedAccount,
  ListedSessions,
  OutgoingMessage,
  TotpStatus,
} from "@/api/generated/model";
import { clearAccountData } from "@/api/account-data";
import { showError } from "@/components/ui/toast";
import { androidBack } from "@/test/android-back";
import { appRouter } from "@/test/app-router";
import { fakeClock } from "@/test/clock";
import { focusMoves } from "@/test/focus-moves";
import { focusRingCut } from "@/test/focus-ring";
import { boxOf } from "@/test/layout";
import { conversation, mailApi, message, outgoingMessage, type MailApi } from "@/test/mail-api";
import { tap } from "@/test/press";
import { data, fakeServer, held, memberSession, problem } from "@/test/server";
import { doubleTextSize } from "@/test/text-size";
import { withFinger } from "@/test/touch";
import { drawerSize, fullSize, narrowestWidth, phoneSize, railSize } from "@/test/viewport";
import { ComposeStore } from "./compose-store";
import { closesAfterSentMs } from "./compose-window";
import { editNote } from "./text";

const created = 201;
const notFound = 404;
const unprocessable = 422;
const fault = 500;

const studio: ListedAccount = {
  id: 7,
  provider: "gmail",
  email: "studio@example.com",
  name: "Studio",
  color: 1,
  status: "usable",
  createdAt: "2026-11-01T00:00:00Z",
  needsReconnectSince: null,
  allowedActions: ["sync", "send", "reconnect", "rename", "disconnect"],
  sync: {
    status: "complete",
    failure: null,
    failedAt: null,
    lastSyncedAt: "2026-11-13T08:00:00Z",
    messagesSoFar: null,
  },
};

/**
 * The message the server saves, which Gmail has already taken.
 */
const saved = outgoingMessage({
  id: "019a0000-0000-7000-8000-0000000000cc",
  status: "sent",
  sentAt: "2026-11-16T08:00:01Z",
  outstanding: false,
});

const twoFactorOff: TotpStatus = {
  status: "off",
  backupCodesLeft: 0,
  backupCodesWaiting: false,
  offered: true,
};

/**
 * The member's one signed-in browser, this one.
 */
const browsers: ListedSessions = {
  maxSessions: 100,
  lastActiveDelaySeconds: 3600,
  sessions: [
    {
      id: "0193c8a0-0000-7000-8000-000000000001",
      browser: "Firefox",
      os: "Linux",
      signedInAt: "2026-11-01T10:00:00Z",
      signedInFrom: "203.0.113.7",
      lastActiveAt: "2026-11-01T10:00:00Z",
      current: true,
    },
  ],
};

/**
 * The API's answers as open sets them: conversation, when given, is the
 * member's one conversation, with one message; accounts are the member's,
 * which every read of them answers unless accountsFail is the status it
 * fails with; sent is
 * what Send Message saves, which a read of it answers; again is the copy
 * Send Message Again saves, which a read of it answers; outbox answers a
 * read of the Outbox, which gives their status, by default with sent alone.
 */
type Answers = {
  conversation: ConversationRow;
  accounts: ListedAccount[];
  accountsFail: number;
  sent: OutgoingMessage;
  again: OutgoingMessage;
  outbox: () => Response;
};

/**
 * A message Gmail refused, whose status offers Edit and send.
 */
const refused: OutgoingMessage = {
  ...saved,
  status: "failed",
  failure: "refused",
  allowedActions: ["send-again", "dismiss"],
  sentAt: null,
  subject: "Refused",
};

/**
 * The Outbox's page with refused open in its reading pane, whose status
 * offers Edit and send.
 */
const refusedPage = `/mail/outbox/${refused.id}`;

let api: MailApi;

/**
 * open renders the app at address, the Inbox by default, with answers, by
 * default for a member whose one account is Studio, Send Message saving
 * saved. It returns the app's router; api is its server.
 */
async function open(address = "/mail/inbox", answers: Partial<Answers> = {}) {
  const { accounts = [studio], sent = saved, again, conversation: row } = answers;
  api = mailApi(row ? [row] : [], accounts);
  api.failAccounts = answers.accountsFail;
  const { server } = api;
  // The one message of row, from Bo to Studio, for a reply to answer.
  if (row) api.messages[row.id] = [message(row, { to: [{ name: "", address: studio.email }] })];
  server.on(
    "GET",
    "/api/v0/outgoing-messages",
    answers.outbox ?? (() => data({ messages: [sent] })),
  );
  server.on("POST", "/api/v0/outgoing-messages", () => data(sent, created));
  server.on("GET", "/api/v0/outgoing-messages/{id}", ({ params }) => {
    if (params.id === sent.id) return data(sent);
    if (params.id === again?.id) return data(again);
    return problem(notFound, "/api/v0/problems/not-found");
  });
  server.on("POST", "/api/v0/outgoing-messages/{id}/send-again", ({ params }) =>
    again && params.id === sent.id
      ? data(again, created)
      : problem(notFound, "/api/v0/problems/not-found"),
  );
  const router = await appRouter(address, server);
  await render(<RouterProvider router={router} />);
  return router;
}

/**
 * sendAgainCalls returns the app's calls to Send Message Again for
 * refused, as the server got them.
 */
function sendAgainCalls() {
  return api.server.requests.filter(
    (asked) =>
      asked.method === "POST" &&
      asked.url.pathname === `/api/v0/outgoing-messages/${refused.id}/send-again`,
  );
}

/**
 * editAndSend returns the open message's Edit and send, in the reading
 * pane's status.
 */
function editAndSend() {
  return page.getByRole("button", { name: "Edit and send" });
}

/**
 * compose returns the mail sidebar's Compose, on a wide window.
 */
function compose() {
  return page.getByRole("navigation", { name: "Mail" }).getByRole("button", { name: "Compose" });
}

/**
 * composeInDrawer opens the sidebar's drawer, as a phone has it, presses
 * its Compose, and returns once the drawer has gone.
 */
async function composeInDrawer(): Promise<void> {
  await userEvent.click(page.getByRole("button", { name: "Open sidebar" }));
  await userEvent.click(page.getByRole("button", { name: "Compose" }));
  // It lies over the window until its closing animation ends.
  await expect.element(page.getByRole("dialog", { name: "Mail" })).not.toBeInTheDocument();
}

/**
 * Place is a point of the page, in its pixels.
 */
type Place = { x: number; y: number };

/**
 * barEnd returns a place in the empty end of the bar that holds the compose
 * window's Send.
 */
function barEnd(): Place {
  const bar = page.getByRole("button", { name: "Send" }).element().parentElement;
  if (!bar) throw new Error("no bar around Send");
  const { right, top } = bar.getBoundingClientRect();
  return { x: right - 5, y: top + 5 };
}

/**
 * besideWindow returns a place in the empty Inbox: left of the docked compose
 * window and, at full screen, below it.
 */
function besideWindow(): Place {
  return { x: innerWidth / 2, y: innerHeight - 10 };
}

/**
 * pressPage presses whatever is at start and lets go at end. A press that ends
 * where it starts is as short as a tap, over before React Aria gives a covering
 * window its focus back.
 */
async function pressPage(start: Place, end: Place): Promise<void> {
  const root = document.documentElement;
  if (start.x === end.x && start.y === end.y)
    return userEvent.click(root, { position: start, force: true });
  return userEvent.dragAndDrop(root, root, {
    sourcePosition: start,
    targetPosition: end,
    force: true,
  });
}

/**
 * A message longer than any window shows.
 */
const longMessage = "One line of many.\n".repeat(60);

/**
 * writeLong fills the open compose window with longMessage, from Studio to
 * Ana, and returns its text field.
 */
async function writeLong(): Promise<Locator> {
  // To before From, which comes up where a phone's Compose was just pressed:
  // a press on it at once would be the second of a double click
  // (dropQuickRepeats).
  await userEvent.type(page.getByRole("textbox", { name: "To" }), "ana@example.com,");
  await userEvent.click(page.getByRole("button", { name: /From/ }));
  await userEvent.click(page.getByRole("option", { name: "studio@example.com Studio" }));
  const text = page.getByRole("textbox", { name: "Message" });
  await userEvent.fill(text, longMessage);
  return text;
}

/**
 * textLayout returns the space above and below the lines of the text field
 * text finds, and the height of one line, in CSS pixels.
 */
function textLayout(text: Locator): { padding: number; lineHeight: number } {
  const { paddingTop, lineHeight } = getComputedStyle(text.element());
  return { padding: Number.parseFloat(paddingTop), lineHeight: Number.parseFloat(lineHeight) };
}

/**
 * lineAt returns a box one line high, its middle down pixels below the top of
 * the text field text finds.
 */
function lineAt(text: Locator, down: number): DOMRect {
  const { left, top, width } = boxOf(text);
  const { lineHeight } = textLayout(text);
  return new DOMRect(left, top + down - lineHeight / 2, width, lineHeight);
}

/**
 * firstLine returns the box of the first line of the text field text finds.
 */
function firstLine(text: Locator): DOMRect {
  const { padding, lineHeight } = textLayout(text);
  return lineAt(text, padding + lineHeight / 2);
}

/**
 * putCaret moves the caret of the text field text finds to at, scrolling
 * nothing.
 */
function putCaret(text: Locator, at: number): void {
  const field = text.element();
  if (field instanceof HTMLTextAreaElement) field.setSelectionRange(at, at);
}

/**
 * failSends makes every send fail with a fault that names its request, the
 * longest reason a send fails for.
 */
function failSends(): void {
  api.server.on("POST", "/api/v0/outgoing-messages", () => {
    const answer = problem(fault, "/api/v0/problems/internal-error");
    answer.headers.set("X-Request-ID", "0193c8a0-0000-7000-8000-0000000000dd");
    return answer;
  });
}

/**
 * expectShownWhole expects all of the element locator finds in the window,
 * with nothing drawn over its middle.
 */
async function expectShownWhole(locator: Locator): Promise<void> {
  await expect.element(locator).toBeInViewport({ ratio: 1 });
  await expect.element(locator).not.toBeCovered();
}

/**
 * surface returns the nearest box around element, or element itself, that
 * paints a background.
 */
function surface(element: Element | null): Element | null {
  let painted = element;
  while (painted && getComputedStyle(painted).backgroundColor === "rgba(0, 0, 0, 0)")
    painted = painted.parentElement;
  return painted;
}

/**
 * pageColor returns the page's own background colour, which lets nothing
 * show through.
 */
function pageColor(): string {
  return getComputedStyle(document.body).backgroundColor;
}

/**
 * drawn waits until the page has drawn a frame, by when the window has
 * scrolled its rows for a new height, or left them.
 */
async function drawn(): Promise<void> {
  await new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)));
}

/**
 * phoneKeyboard stands in for the browser's visual viewport, which no
 * Chromium on a desktop shrinks for a keyboard
 * (https://drafts.csswg.org/css-viewport/#visualviewport). Call it before
 * the window opens. shows says what stays in sight, and pans moves that
 * part down the window, as Safari does to show a field.
 */
function phoneKeyboard() {
  const area = { offsetTop: 0, height: innerHeight, scale: 1 };
  const viewport = Object.assign(new EventTarget(), area);
  vi.stubGlobal("visualViewport", viewport);
  const added = vi.spyOn(viewport, "addEventListener");
  const removed = vi.spyOn(viewport, "removeEventListener");
  return {
    /**
     * listeners returns how many listeners the page has on it.
     */
    listeners: () => added.mock.calls.length - removed.mock.calls.length,
    shows(next: Partial<typeof area>): void {
      Object.assign(viewport, next);
      viewport.dispatchEvent(new Event("resize"));
    },
    pans(offsetTop: number): void {
      viewport.offsetTop = offsetTop;
      viewport.dispatchEvent(new Event("scroll"));
    },
  };
}

describe("ComposeWindow", () => {
  beforeEach(async () => {
    await page.viewport(fullSize.width, fullSize.height);
  });

  it("opens docked as a named region, with focus in From", async () => {
    await open();
    await userEvent.click(compose());

    const window = page.getByRole("region", { name: "New message" });
    await expect.element(window).toBeVisible();
    await expect.element(window.getByRole("button", { name: /From/ })).toHaveFocus();
  });

  it("gives focus to From's list after a click with no pointer behind it, as an assistive tool's", async () => {
    // Given
    await open();
    await userEvent.click(compose());
    const from = page.getByRole("button", { name: /From/ });
    await expect.element(from).toHaveFocus();

    // When
    const element = from.element();
    if (element instanceof HTMLElement) element.click();

    // Then
    await expect.element(page.getByRole("listbox")).toContainFocus();
  });

  it("keeps the text while minimised, and comes back to the field it left", async () => {
    await open();
    await userEvent.click(compose());
    await userEvent.type(page.getByRole("textbox", { name: "Subject" }), "Lunch");

    await userEvent.click(page.getByRole("button", { name: "Minimise", exact: true }));
    await expect.element(page.getByRole("textbox", { name: "Subject" })).not.toBeInTheDocument();
    await expect.element(page.getByRole("button", { name: "Lunch" })).toHaveFocus();

    await userEvent.click(page.getByRole("button", { name: "Restore", exact: true }));
    await expect.element(page.getByRole("textbox", { name: "Subject" })).toHaveValue("Lunch");
    await expect.element(page.getByRole("textbox", { name: "Subject" })).toHaveFocus();
  });

  // A touch screen's buttons are higher, and the strip with them.
  it.each(["mouse", "finger"])("keeps its strip clear of a toast, for a %s", async (by) => {
    // Given
    if (by === "finger") await withFinger();
    await open();
    await userEvent.click(compose());
    showError("Failure");
    const toast = page.getByRole("alertdialog", { name: "Failure" });
    await expect.element(toast).toBeVisible();
    const overEdge = window.innerHeight - toast.element().getBoundingClientRect().bottom;

    // When
    await userEvent.click(page.getByRole("button", { name: "Minimise", exact: true }));

    // Then
    const restore = page.getByRole("button", { name: "Restore", exact: true });
    await expect.element(restore).toBeVisible();
    const strip = page.getByRole("region", { name: "New message" });
    await expect.element(strip).toBeBelow(toast);
    // As far above the strip as above the window's edge without one.
    expect(boxOf(strip).top - boxOf(toast).bottom).toBeCloseTo(overEdge, 0);
    expect(restore).toBeInside(strip);
    await expect.element(restore).toBeInViewport({ ratio: 1 });
  });

  it("covers the page at full screen, and Escape docks it again without closing", async () => {
    await open();
    await userEvent.click(compose());
    await userEvent.click(page.getByRole("button", { name: "Full screen", exact: true }));

    await expect.element(page.getByRole("dialog", { name: "New message" })).toBeVisible();
    expect(document.querySelector("[inert]")).not.toBeNull();

    await userEvent.keyboard("{Escape}");
    await expect.element(page.getByRole("region", { name: "New message" })).toBeVisible();
    // Docked, not minimised, whose strip has no fields.
    await expect.element(page.getByRole("textbox", { name: "Subject" })).toBeVisible();
    expect(document.querySelector("[inert]")).toBeNull();
  });

  it("docks from full screen on Android's Back", async () => {
    // Given
    const back = androidBack();
    await open();
    await userEvent.click(compose());
    await userEvent.click(page.getByRole("button", { name: "Full screen", exact: true }));
    await expect.element(page.getByRole("dialog", { name: "New message" })).toBeVisible();

    // When
    const isTaken = back();

    // Then: docked, not minimised, whose strip has no fields.
    expect(isTaken).toBe(true);
    await expect.element(page.getByRole("region", { name: "New message" })).toBeVisible();
    await expect.element(page.getByRole("textbox", { name: "Subject" })).toBeVisible();
  });

  it("closes From's list on Android's Back, and stays at full screen", async () => {
    // Given
    const back = androidBack();
    await open();
    await userEvent.click(compose());
    await userEvent.click(page.getByRole("button", { name: "Full screen", exact: true }));
    await userEvent.click(page.getByRole("button", { name: /From/ }));
    const list = page.getByRole("listbox");
    await expect.element(list).toBeVisible();

    // When
    back();

    // Then
    await expect.element(list).not.toBeInTheDocument();
    await expect.element(page.getByRole("dialog", { name: "New message" })).toBeVisible();
  });

  it("leaves Android's Back to the browser while docked", async () => {
    // Given
    const back = androidBack();
    await open();
    await userEvent.click(compose());
    await expect.element(page.getByRole("region", { name: "New message" })).toBeVisible();

    // When
    const isTaken = back();

    // Then
    expect(isTaken).toBe(false);
  });

  it("leaves Android's Back to the browser while minimised", async () => {
    // Given
    const back = androidBack();
    await open();
    await userEvent.click(compose());
    await userEvent.click(page.getByRole("button", { name: "Minimise", exact: true }));
    await expect.element(page.getByRole("button", { name: "Restore", exact: true })).toBeVisible();

    // When
    const isTaken = back();

    // Then
    expect(isTaken).toBe(false);
  });

  it("does nothing on Escape while docked", async () => {
    await open();
    await userEvent.click(compose());
    await userEvent.keyboard("{Escape}");
    await expect.element(page.getByRole("region", { name: "New message" })).toBeVisible();
  });

  it("stays while the member moves to another page", async () => {
    const router = await open();
    // What Security reads.
    api.server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
    api.server.on("GET", "/api/v0/sessions", () => data(browsers));
    await userEvent.click(compose());
    await userEvent.type(page.getByRole("textbox", { name: "Subject" }), "Lunch");

    await router.navigate({ href: "/settings/security" });
    await expect.element(page.getByRole("heading", { name: "Security" })).toBeVisible();
    await expect.element(page.getByRole("textbox", { name: "Subject" })).toHaveValue("Lunch");
  });

  it("asks before Close drops typed text, then gives focus back to Compose", async () => {
    await open();
    await userEvent.click(compose());
    await userEvent.type(page.getByRole("textbox", { name: "Subject" }), "Lunch");

    await userEvent.click(page.getByRole("button", { name: "Close", exact: true }));
    await userEvent.click(
      page.getByRole("alertdialog").getByRole("button", { name: "Keep editing" }),
    );
    await expect.element(page.getByRole("textbox", { name: "Subject" })).toHaveValue("Lunch");

    await userEvent.click(page.getByRole("button", { name: "Close", exact: true }));
    await userEvent.click(page.getByRole("alertdialog").getByRole("button", { name: "Discard" }));
    await expect.element(page.getByRole("region", { name: "Lunch" })).not.toBeInTheDocument();
    await expect.element(compose()).toHaveFocus();
  });

  it("gives focus back to Compose when closed by keyboard from full screen", async () => {
    // Given
    await open();
    await expect.element(compose()).toBeVisible();
    compose().element().focus();
    await userEvent.keyboard("{Enter}");
    const fullScreen = page.getByRole("button", { name: "Full screen", exact: true });
    await expect.element(fullScreen).toBeVisible();
    fullScreen.element().focus();
    await userEvent.keyboard("{Enter}");
    const window = page.getByRole("dialog", { name: "New message" });
    await expect.element(window).toBeVisible();

    // When
    window.getByRole("button", { name: "Close", exact: true }).element().focus();
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(window).not.toBeInTheDocument();
    await expect.element(compose()).toHaveFocus();
  });

  it("gives focus to the page's heading when closed with nothing that opened it", async () => {
    // Given
    await open("/compose");
    const window = page.getByRole("region", { name: "New message" });
    await expect.element(window.getByRole("button", { name: /From/ })).toHaveFocus();

    // When
    window.getByRole("button", { name: "Close", exact: true }).element().focus();
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(window).not.toBeInTheDocument();
    await expect.element(page.getByRole("heading", { name: "Inbox", level: 1 })).toHaveFocus();
  });

  it.each([
    {
      where: "beside an open conversation on a phone",
      address: "/mail/inbox/c1",
      width: phoneSize.width,
    },
    {
      where: "over a search's results",
      address: "/mail/search?q=Subject",
      width: drawerSize.width,
    },
  ])("gives focus to the drawer's button when Compose was in it, $where", async (at) => {
    // Given
    await page.viewport(at.width, railSize.height);
    const row = conversation(1);
    await open(at.address.replace("c1", row.id), { conversation: row });
    await userEvent.click(page.getByRole("button", { name: "Open sidebar" }));
    const composeButton = page.getByRole("button", { name: "Compose" });
    await expect.element(composeButton).toBeVisible();
    composeButton.element().focus();
    await userEvent.keyboard("{Enter}");
    const from = page.getByRole("button", { name: /From/ });
    await expect.element(from).toHaveFocus();

    // When
    page.getByRole("button", { name: "Close", exact: true }).element().focus();
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(from).not.toBeInTheDocument();
    await expect.element(page.getByRole("button", { name: "Open sidebar" })).toHaveFocus();
  });

  it("gives focus back to the row the member went to while it was docked", async () => {
    // Given
    const row = conversation(1);
    await open("/mail/inbox", { conversation: row });
    await userEvent.click(compose());
    const window = page.getByRole("region", { name: "New message" });
    await expect.element(window.getByRole("button", { name: /From/ })).toHaveFocus();
    const listed = page.getByRole("row", { name: new RegExp(row.subject) });
    listed.element().focus();
    await expect.element(listed).toHaveFocus();

    // When
    window.getByRole("button", { name: "Close", exact: true }).element().focus();
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(window).not.toBeInTheDocument();
    await expect.element(listed).toHaveFocus();
  });

  it.each([
    { press: "on an empty part of it", look: "region", start: barEnd, end: barEnd },
    { press: "on the page beside it", look: "region", start: besideWindow, end: besideWindow },
    { press: "from it to the page", look: "region", start: barEnd, end: besideWindow },
    { press: "on the dimmed page", look: "dialog", start: besideWindow, end: besideWindow },
  ] as const)("gives focus back to Compose when closed after a press $press", async (at) => {
    // Given
    await open();
    await userEvent.click(compose());
    const from = page.getByRole("button", { name: /From/ });
    await expect.element(from).toHaveFocus();
    if (at.look === "dialog")
      await userEvent.click(page.getByRole("button", { name: "Full screen", exact: true }));
    await expect.element(page.getByRole(at.look, { name: "New message" })).toBeVisible();
    await pressPage(at.start(), at.end());

    // When
    await userEvent.click(page.getByRole("button", { name: "Close", exact: true }));

    // Then
    await expect.element(from).not.toBeInTheDocument();
    await expect.element(compose()).toHaveFocus();
  });

  it("closes an empty window at once", async () => {
    await open();
    await userEvent.click(compose());
    await userEvent.click(page.getByRole("button", { name: "Close", exact: true }));
    await expect.element(page.getByRole("region", { name: "New message" })).not.toBeInTheDocument();
  });

  it("brings back the message being written when Compose is pressed again", async () => {
    await open();
    await userEvent.click(compose());
    await userEvent.type(page.getByRole("textbox", { name: "Subject" }), "Lunch");
    await userEvent.click(page.getByRole("button", { name: "Minimise", exact: true }));

    await userEvent.click(compose());
    await expect.element(page.getByRole("textbox", { name: "Subject" })).toHaveValue("Lunch");
    await expect.element(page.getByRole("textbox", { name: "Subject" })).toHaveFocus();
  });

  it("closes when the member's data is cleared, e.g. on sign-out", async () => {
    const router = await open();
    await userEvent.click(compose());
    await userEvent.type(page.getByRole("textbox", { name: "Subject" }), "Lunch");

    clearAccountData(router.options.context.queryClient);
    await expect.element(page.getByRole("region", { name: "Lunch" })).not.toBeInTheDocument();
    expect(router.options.context.compose.snapshot().message).toBeNull();
  });

  it("keeps the editor when a later read finds no account able to send", async () => {
    const router = await open();
    await userEvent.click(compose());
    await userEvent.type(page.getByRole("textbox", { name: "Subject" }), "Lunch");

    api.accounts = [
      {
        ...studio,
        status: "needs-reconnect",
        allowedActions: ["reconnect", "rename", "disconnect"],
      },
    ];
    await router.options.context.queryClient.invalidateQueries();
    // The new read has drawn: From now marks the account.
    await userEvent.click(page.getByRole("button", { name: /From/ }));
    await expect.element(page.getByRole("option", { name: /needs reconnecting/ })).toBeVisible();
    await userEvent.keyboard("{Escape}");
    await expect.element(page.getByRole("textbox", { name: "Subject" })).toHaveValue("Lunch");
  });

  it("asks before Edit and send replaces the message being written", async () => {
    await open(refusedPage, { sent: refused });
    await userEvent.click(compose());
    await userEvent.type(page.getByRole("textbox", { name: "Subject" }), "Mine");

    await userEvent.click(editAndSend());
    await userEvent.click(
      page.getByRole("alertdialog").getByRole("button", { name: "Keep writing" }),
    );
    await expect.element(page.getByRole("textbox", { name: "Subject" })).toHaveValue("Mine");

    await userEvent.click(editAndSend());
    await userEvent.click(page.getByRole("alertdialog").getByRole("button", { name: "Replace" }));
    await expect.element(page.getByRole("textbox", { name: "Subject" })).toHaveValue("Refused");
  });

  it("shows the sent message's status, then closes 3 s after Gmail takes it", async () => {
    const clock = fakeClock();
    await open();
    await userEvent.click(compose());
    await userEvent.click(page.getByRole("button", { name: /From/ }));
    await userEvent.click(page.getByRole("option", { name: "studio@example.com Studio" }));
    await userEvent.type(page.getByRole("textbox", { name: "To" }), "ana@example.com,");
    await userEvent.type(page.getByRole("textbox", { name: "Subject" }), "Lunch");
    await userEvent.click(page.getByRole("button", { name: "Send" }));

    const status = page
      .getByRole("region", { name: "Lunch" })
      .getByRole("region", { name: "Status" });
    await expect.element(status).toHaveFocus();
    await expect.element(status).toMatchTextContent("Sent to ana@example.com");
    // Away from the window, so nothing holds it open.
    await userEvent.unhover(status);
    // Still open: the clock has not reached the close.
    expect(page.getByRole("region", { name: "Lunch" }).query()).not.toBeNull();

    await clock.advance(closesAfterSentMs);
    await expect.element(page.getByRole("region", { name: "Lunch" })).not.toBeInTheDocument();
    await expect.element(compose()).toHaveFocus();
  });

  it("gives focus, its ring whole, to the status when Send is pressed by keyboard", async () => {
    // Given
    // Still sending, so the window stays open.
    await open("/mail/inbox", { sent: { ...saved, status: "sending", sentAt: null } });
    await userEvent.click(compose());
    await userEvent.click(page.getByRole("button", { name: /From/ }));
    await userEvent.click(page.getByRole("option", { name: "studio@example.com Studio" }));
    await userEvent.type(page.getByRole("textbox", { name: "To" }), "ana@example.com,");
    await userEvent.type(page.getByRole("textbox", { name: "Message" }), "Noon works.");
    await userEvent.keyboard("{Tab}");
    await expect.element(page.getByRole("button", { name: "Send" })).toHaveFocus();

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    const status = page.getByRole("region", { name: "Status" });
    await expect.element(status).toHaveFocus();
    // Read again until the window has risen into place.
    await expect.poll(() => focusRingCut(status.element())).toBeUndefined();
  });

  it("opens from a status's Edit and send with that message's content, from its account", async () => {
    await open(refusedPage, { sent: refused });
    await userEvent.click(editAndSend());

    const window = page.getByRole("region", { name: "Refused" });
    await expect.element(window.getByRole("textbox", { name: "Subject" })).toHaveValue("Refused");
    await expect.element(window).toMatchTextContent(editNote);
    // The copy goes from the same account: From is text, not a choice.
    await expect.element(window).toMatchTextContent(/From\s*studio@example\.com/);
    await expect.element(window.getByRole("button", { name: /From/ })).not.toBeInTheDocument();
    await expect.element(window.getByRole("textbox", { name: "Message" })).toHaveFocus();
  });

  it("sends Edit and send's edits through Send again, with no key, then shows the copy", async () => {
    const copy: OutgoingMessage = {
      ...saved,
      id: "019a0000-0000-7000-8000-0000000000dd",
      subject: "Refused, fixed",
    };
    await open(refusedPage, { sent: refused, again: copy });
    await userEvent.click(editAndSend());
    await userEvent.fill(page.getByRole("textbox", { name: "Subject" }), "Refused, fixed");
    await userEvent.click(page.getByRole("button", { name: "Send" }));

    await expect.poll(() => sendAgainCalls()).toHaveLength(1);
    const [asked] = sendAgainCalls();
    expect(asked.body).toEqual({
      to: ["ana@example.com"],
      cc: [],
      bcc: [],
      subject: "Refused, fixed",
      body: "Noon?",
    });
    expect(asked.headers.has("Idempotency-Key")).toBe(false);
    await expect.element(page.getByRole("textbox", { name: "Message" })).not.toBeInTheDocument();
    await expect
      .element(page.getByRole("region", { name: "Refused, fixed" }))
      .toMatchTextContent("Sent to ana@example.com");
  });

  it("keeps a refused reply's subject, which the API keeps", async () => {
    await open(refusedPage, { sent: { ...refused, reply: true, subject: "Re: Lunch" } });
    await userEvent.click(editAndSend());

    const window = page.getByRole("region", { name: "Re: Lunch" });
    await expect.element(window).toMatchTextContent(/Subject\s*Re: Lunch/);
    await expect.element(window.getByRole("textbox", { name: "Subject" })).not.toBeInTheDocument();
    // Two lines hold it whole, so nothing to unfold.
    await expect.element(window.getByRole("button", { name: "Show all" })).not.toBeInTheDocument();
  });

  // A reply's subject runs to 500 characters; 2 lines show, then Show all
  // unfolds the rest, which takes focus, as a message's details do.
  it("cuts a long fixed subject to 2 lines, with Show all to read it whole", async () => {
    const subject =
      `Re: ${"Quarterly review of the warehouse leases and the revised floor plans, ".repeat(6)}`.slice(
        0,
        500,
      );
    await open(refusedPage, { sent: { ...refused, reply: true, subject } });
    await userEvent.click(editAndSend());

    const showAll = page.getByRole("button", { name: "Show all" });
    // The window's title shows it too, first; the row's is the last.
    const text = page.getByText(subject, { exact: true }).last();
    await expect.element(showAll).toBeVisible();
    expect(text.element().scrollHeight).toBeGreaterThan(text.element().clientHeight);
    await userEvent.click(showAll);

    await expect.element(showAll).not.toBeInTheDocument();
    await expect.element(text).toHaveFocus();
    expect(text.element().scrollHeight).toBe(text.element().clientHeight);
  });

  it("opens from /compose over the Inbox, which history keeps in its place", async () => {
    const router = await appRouter("/compose", fakeServer(memberSession));
    expect(router.state.location.pathname).toBe("/mail/inbox");
    expect(router.history.length).toBe(1);
    expect(router.options.context.compose.snapshot().message).not.toBeNull();
  });

  it("says the accounts can't send yet when the server lists none able to", async () => {
    // Usable, as when no Google client is set up: only allowedActions says.
    await open("/mail/inbox", {
      accounts: [{ ...studio, allowedActions: ["rename", "disconnect"] }],
    });
    await userEvent.click(compose());

    const window = page.getByRole("region", { name: "New message" });
    await expect.element(window).toMatchTextContent("Your Gmail accounts can't send yet.");
    await expect
      .element(window.getByRole("link", { name: "Open Connected accounts" }))
      .toBeVisible();
    await expect.element(window.getByRole("textbox", { name: "Subject" })).not.toBeInTheDocument();
  });

  it("says the accounts could not be read, and opens the editor once Try again reads them", async () => {
    await open("/mail/inbox", { accountsFail: fault });
    await userEvent.click(compose());

    const window = page.getByRole("region", { name: "New message" });
    const failure = window.getByRole("alert");
    await expect.element(failure).toMatchTextContent("Could not load your connected accounts.");
    await expect.element(window.getByRole("textbox", { name: "Subject" })).not.toBeInTheDocument();

    api.failAccounts = undefined;
    await userEvent.click(failure.getByRole("button", { name: "Try again" }));

    await expect.element(window.getByRole("textbox", { name: "Subject" })).toBeVisible();
    await expect.element(failure).not.toBeInTheDocument();
  });

  it("gives each window an id no later page load repeats", () => {
    // A reload makes a new store; a phone's history entry keeps the old id.
    const before = new ComposeStore();
    const after = new ComposeStore();
    before.open();
    after.open();
    expect(after.snapshot().message?.window).not.toBe(before.snapshot().message?.window);
  });

  it("follows the copy Send again saves, reading the Outbox again", async () => {
    const failed: OutgoingMessage = {
      ...saved,
      status: "failed",
      failure: "gave-up",
      sentAt: null,
      allowedActions: ["send-again", "dismiss"],
    };
    // Its own read says sending; only the Outbox's says it went out.
    const copy: OutgoingMessage = {
      ...saved,
      id: "019a0000-0000-7000-8000-0000000000dd",
      status: "sending",
      sentAt: null,
    };
    let tried = false;
    await open("/mail/inbox", {
      sent: failed,
      again: copy,
      outbox: () =>
        data({
          messages: tried
            ? [
                { ...copy, status: "sent", sentAt: saved.sentAt },
                { ...failed, sentAgainAs: copy.id },
              ]
            : [failed],
        }),
    });
    await userEvent.click(compose());
    await userEvent.click(page.getByRole("button", { name: /From/ }));
    await userEvent.click(page.getByRole("option", { name: "studio@example.com Studio" }));
    await userEvent.type(page.getByRole("textbox", { name: "To" }), "ana@example.com,");
    await userEvent.click(page.getByRole("button", { name: "Send" }));

    const window = page.getByRole("region", { name: "Lunch" });
    await expect.element(window.getByRole("button", { name: "Send again" })).toBeVisible();
    tried = true;
    await userEvent.click(window.getByRole("button", { name: "Send again" }));

    await expect.element(window.getByText("Sent to ana@example.com")).toBeVisible();
  });

  it("says nothing of the first message's failed Dismiss once Send again has saved its copy", async () => {
    // Given
    const failed: OutgoingMessage = { ...refused, failure: "gave-up", subject: "Lunch" };
    const copy: OutgoingMessage = {
      ...saved,
      id: "019a0000-0000-7000-8000-0000000000dd",
      status: "waiting",
      sentAt: null,
    };
    await open("/mail/inbox", { sent: failed, again: copy });
    api.server.on("POST", "/api/v0/outgoing-messages/{id}/dismiss", () =>
      problem(fault, "/api/v0/problems/internal-error"),
    );
    await userEvent.click(compose());
    await userEvent.click(page.getByRole("button", { name: /From/ }));
    await userEvent.click(page.getByRole("option", { name: "studio@example.com Studio" }));
    await userEvent.type(page.getByRole("textbox", { name: "To" }), "ana@example.com,");
    await userEvent.click(page.getByRole("button", { name: "Send" }));
    const window = page.getByRole("region", { name: "Lunch" });
    await userEvent.click(window.getByRole("button", { name: "Dismiss" }));
    await expect.element(window.getByRole("alert")).toBeVisible();

    // When
    await userEvent.click(window.getByRole("button", { name: "Send again" }));

    // Then
    await expect.element(window.getByText(/^Sending to/)).toBeVisible();
    await expect.element(window.getByRole("alert")).not.toBeInTheDocument();
  });

  it("keeps the status, saying it may be out of date, when a reread fails", async () => {
    await open("/mail/inbox", {
      sent: { ...saved, status: "sending", sentAt: null },
      outbox: () => problem(fault, "/api/v0/problems/internal-error"),
    });
    await userEvent.click(compose());
    await userEvent.click(page.getByRole("button", { name: /From/ }));
    await userEvent.click(page.getByRole("option", { name: "studio@example.com Studio" }));
    await userEvent.type(page.getByRole("textbox", { name: "To" }), "ana@example.com,");
    await userEvent.click(page.getByRole("button", { name: "Send" }));

    await expect.element(page.getByText(/may be out of date/)).toBeVisible();
    await expect.element(page.getByText("Sending to ana@example.com...")).toBeVisible();
    await expect.element(page.getByRole("button", { name: "Try again" })).toBeVisible();
  });

  // 1280 by 1024 at 400% zoom leaves a page of 320 by 256 (WCAG 2.2, 1.4.10).
  it("keeps Send and Discard in the window when a send fails at 400% zoom", async () => {
    // Given
    await open();
    await userEvent.click(compose());
    await writeLong();
    failSends();
    await page.viewport(narrowestWidth, 256);

    // When
    await userEvent.click(page.getByRole("button", { name: "Send" }));

    // Then
    await expect
      .element(page.getByRole("alert"))
      .toMatchTextContent("Try again: it won't be sent twice.");
    await expectShownWhole(page.getByRole("button", { name: "Send" }));
    await expectShownWhole(page.getByRole("button", { name: "Discard" }));
  });

  it("keeps a short message in sight as a send fails in a low window after a press below its text", async () => {
    // Given
    await page.viewport(drawerSize.width, 380);
    await open();
    await userEvent.click(page.getByRole("button", { name: "Open sidebar" }));
    await userEvent.click(page.getByRole("button", { name: "Compose" }));
    await userEvent.click(page.getByRole("button", { name: /From/ }));
    await userEvent.click(page.getByRole("option", { name: "studio@example.com Studio" }));
    await userEvent.type(page.getByRole("textbox", { name: "To" }), "ana@example.com,");
    const text = page.getByRole("textbox", { name: "Message" });
    await userEvent.fill(text, "See you tomorrow at noon.");
    failSends();
    text.element().scrollIntoView({ block: "end" });
    await userEvent.click(text, { position: { x: 60, y: boxOf(text).height - 16 } });

    // When
    await userEvent.keyboard("{Control>}{Enter}{/Control}");

    // Then
    await expect.element(page.getByRole("alert")).toBeVisible();
    await drawn();
    const title = page.getByRole("button", { name: "Minimise", exact: true });
    await expect.element(text).toBeBelow(title);
  });

  it("shows a refused long message's error above the buttons in a low window", async () => {
    // Given
    await open();
    await userEvent.click(compose());
    await writeLong();
    await page.viewport(drawerSize.width, 300);
    api.server.on("POST", "/api/v0/outgoing-messages", () =>
      problem(unprocessable, "/api/v0/problems/validation-error", {
        errors: [{ location: "body.body", message: "Write a shorter message." }],
      }),
    );

    // When
    await userEvent.click(page.getByRole("button", { name: "Send" }));

    // Then
    const error = page.getByText("Write a shorter message.");
    await expectShownWhole(error);
  });

  it("stays where it is while docked as an on-screen keyboard opens", async () => {
    // Given
    const keyboard = phoneKeyboard();
    await open();
    await userEvent.click(compose());
    const window = page.getByRole("region", { name: "New message" });
    await expect.element(window).toBeVisible();
    await expect.poll(() => boxOf(window).bottom).toBe(innerHeight);

    // When
    keyboard.shows({ height: 384 });

    // Then
    await drawn();
    expect(boxOf(window).bottom).toBe(innerHeight);
  });

  it("keeps focus in the field Enter sent it from while docked", async () => {
    // Given
    await open();
    await userEvent.click(compose());
    await writeLong();
    failSends();
    await userEvent.click(page.getByRole("textbox", { name: "Subject" }));

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(page.getByRole("alert")).toBeVisible();
    await expect.element(page.getByRole("textbox", { name: "Subject" })).toHaveFocus();
  });

  it.each([
    { where: "the message", field: () => page.getByRole("textbox", { name: "Message" }) },
    { where: "a recipient", field: () => page.getByRole("row", { name: "ana@example.com" }) },
  ])("moves focus nowhere from $where as a send from it fails", async ({ field }) => {
    // Given
    await open();
    await userEvent.click(compose());
    await writeLong();
    failSends();
    await userEvent.click(field());
    await expect.element(field()).toHaveFocus();
    const moves = focusMoves();

    // When
    await userEvent.keyboard("{Control>}{Enter}{/Control}");

    // Then
    await expect.element(page.getByRole("alert")).toBeVisible();
    await expect.element(field()).toHaveFocus();
    expect(moves).toEqual([]);
  });

  it("keeps focus on Send, not back on From, when a send pressed from From fails", async () => {
    // Given
    await open();
    await userEvent.click(compose());
    await writeLong();
    failSends();
    page.getByRole("button", { name: /From/ }).element().focus();
    const send = page.getByRole("button", { name: "Send" }).element();
    const moves = focusMoves();

    // When
    // By a script, as a tool that works the page for a member may press it.
    if (send instanceof HTMLElement) send.click();

    // Then
    await expect.element(page.getByRole("alert")).toBeVisible();
    await expect.element(page.getByRole("button", { name: "Send" })).toHaveFocus();
    expect(moves).toEqual([send]);
  });

  it("keeps the other rows in sight beside a long message while docked", async () => {
    // Given
    await open();
    await userEvent.click(compose());
    const text = await writeLong();
    putCaret(text, longMessage.length);

    // When
    await userEvent.keyboard("The last words.");

    // Then
    await drawn();
    await expectShownWhole(page.getByRole("textbox", { name: "Subject" }));
  });

  it("leaves its rows where they are while docked as the browser's window gets lower with focus on Send", async () => {
    // Given
    await open();
    await userEvent.click(compose());
    await writeLong();
    const from = page.getByRole("button", { name: /From/ });
    await expectShownWhole(from);
    const send = page.getByRole("button", { name: "Send" });
    send.element().focus();

    // When
    await page.viewport(fullSize.width, 300);

    // Then
    await expectShownWhole(send);
    await drawn();
    await expectShownWhole(from);
  });

  it("lets both the failure and the rows be read at 400% zoom", async () => {
    // Given
    await open();
    await userEvent.click(compose());
    await writeLong();
    failSends();
    await page.viewport(narrowestWidth, 256);

    // When
    await userEvent.click(page.getByRole("button", { name: "Send" }));

    // Then
    const reference = page.getByText(/^Code for reporting this problem/);
    await expect.element(reference).toBeInTheDocument();
    reference.element().scrollIntoView({ block: "nearest" });
    await expectShownWhole(reference);
    const subject = page.getByRole("textbox", { name: "Subject" });
    subject.element().scrollIntoView({ block: "nearest" });
    // The rows have less height left than one row: its words show, not all of it.
    await expect.element(subject).not.toBeCovered();
  });

  describe("on a phone", () => {
    beforeEach(async () => {
      await page.viewport(phoneSize.width, phoneSize.height);
    });

    it("gives focus to From's list after a click with no pointer behind it, as an assistive tool's", async () => {
      // Given
      await open();
      await composeInDrawer();
      const from = page.getByRole("button", { name: /From/ });
      await expect.element(from).toHaveFocus();

      // When
      const element = from.element();
      if (element instanceof HTMLElement) element.click();

      // Then
      await expect.element(page.getByRole("listbox")).toContainFocus();
    });

    it("is a full-screen dialog with Send at the top, and Back closes it", async () => {
      const router = await open();
      await composeInDrawer();

      const window = page.getByRole("dialog", { name: "New message" });
      await expect.element(window).toBeVisible();
      await expect.element(window.getByRole("button", { name: "Send" })).toBeVisible();
      await expect
        .element(window.getByRole("button", { name: "Minimise" }))
        .not.toBeInTheDocument();

      router.history.back();
      await expect.element(window).not.toBeInTheDocument();
    });

    // NOTE: TanStack's memory history asks its blockers only before a push
    // or a replace, never before Back, which the browser's history does;
    // leaving by a link takes the same way out of the window's entry.
    it("asks before leaving its entry drops typed text", async () => {
      const router = await open();
      await composeInDrawer();
      await userEvent.type(page.getByRole("textbox", { name: "Subject" }), "Lunch");

      void router.navigate({ href: "/mail/starred" });
      await userEvent.click(
        page.getByRole("alertdialog").getByRole("button", { name: "Keep editing" }),
      );
      await expect.element(page.getByRole("textbox", { name: "Subject" })).toHaveValue("Lunch");

      void router.navigate({ href: "/mail/starred" });
      await userEvent.click(page.getByRole("alertdialog").getByRole("button", { name: "Discard" }));
      await expect.element(page.getByRole("dialog", { name: "Lunch" })).not.toBeInTheDocument();
      await expect.element(page.getByRole("heading", { name: "Starred" })).toBeVisible();
    });

    it("keeps Send in the narrowest window with large text", async () => {
      // Given
      await open();
      await composeInDrawer();
      const send = page
        .getByRole("dialog", { name: "New message" })
        .getByRole("button", { name: "Send" });
      await expect.element(send).toBeVisible();

      // When
      await page.viewport(narrowestWidth, railSize.height);
      doubleTextSize();

      // Then
      await expect.poll(() => boxOf(send).right).toBeLessThanOrEqual(innerWidth);
      // Inside its bar, whose lower border would cross it.
      const bar = send.element().parentElement;
      if (!bar) throw new Error("no bar");
      expect(send).toBeInside(bar);
    });

    it("keeps Tab going round its own controls", async () => {
      await open();
      await composeInDrawer();
      const window = page.getByRole("dialog", { name: "New message" });
      await expect.element(window).toBeVisible();

      // Discard is its last control.
      window.getByRole("button", { name: "Discard" }).element().focus();
      await userEvent.tab();
      await expect.element(window.getByRole("button", { name: "Close" })).toHaveFocus();
    });

    it("keeps why a send failed in sight while a long message scrolls", async () => {
      // Given
      await page.viewport(phoneSize.width, 400);
      await open();
      await composeInDrawer();
      const text = await writeLong();
      failSends();
      await userEvent.click(page.getByRole("button", { name: "Send" }));
      const failure = page.getByRole("alert");
      await expect.element(failure).toMatchTextContent("Try again: it won't be sent twice.");
      text.element().scrollIntoView({ block: "end" });
      await expectShownWhole(failure);

      // When
      page.getByRole("button", { name: /From/ }).element().scrollIntoView();

      // Then
      await expectShownWhole(failure);
    });

    it("keeps Send and why a send failed above the phone's keyboard", async () => {
      // Given
      const keyboard = phoneKeyboard();
      await open();
      await composeInDrawer();
      await writeLong();
      failSends();
      keyboard.shows({ height: 384 });
      keyboard.pans(34);
      await userEvent.click(page.getByRole("textbox", { name: "Subject" }));

      // When
      await userEvent.keyboard("{Enter}");

      // Then
      const failure = page.getByRole("alert");
      await expect.element(failure).toMatchTextContent("Try again: it won't be sent twice.");
      await expect.poll(() => boxOf(failure).bottom).toBeLessThanOrEqual(34 + 384);
      await expectShownWhole(failure);
      expect(boxOf(page.getByRole("button", { name: "Send" })).top).toBeGreaterThanOrEqual(34);
    });

    it("moves focus from the field to Send as it sends, which closes the keyboard", async () => {
      // Given
      await open();
      await composeInDrawer();
      await writeLong();
      // An answer that never comes.
      api.server.on("POST", "/api/v0/outgoing-messages", async () => {
        await held().promise;
        return data(saved, created);
      });
      await userEvent.click(page.getByRole("textbox", { name: "Subject" }));

      // When
      await userEvent.keyboard("{Enter}");

      // Then
      await expect.element(page.getByRole("button", { name: "Sending..." })).toHaveFocus();
    });

    it("gives focus from Send to the status once the message is saved", async () => {
      // Given
      // Still sending, so the window stays open.
      const sending: OutgoingMessage = { ...saved, status: "sending", sentAt: null };
      await open("/mail/inbox", { sent: sending });
      await composeInDrawer();
      await writeLong();
      const answer = held();
      api.server.on("POST", "/api/v0/outgoing-messages", async () => {
        await answer.promise;
        return data(sending, created);
      });
      await userEvent.click(page.getByRole("textbox", { name: "Subject" }));
      await userEvent.keyboard("{Enter}");
      await expect.element(page.getByRole("button", { name: "Sending..." })).toHaveFocus();

      // When
      answer.resolve();

      // Then
      await expect.element(page.getByRole("region", { name: "Status" })).toHaveFocus();
    });

    it("keeps the field being typed in in sight as the keyboard opens", async () => {
      // Given
      const keyboard = phoneKeyboard();
      await open();
      await composeInDrawer();
      const subject = page.getByRole("textbox", { name: "Subject" });
      await userEvent.click(subject);

      // When
      keyboard.shows({ height: 220 });

      // Then
      await expectShownWhole(subject);
    });

    it("scrolls the other rows away with a long message, never Send", async () => {
      // Given
      const keyboard = phoneKeyboard();
      await open();
      await composeInDrawer();
      const text = await writeLong();
      keyboard.shows({ height: 384 });
      const window = page.getByRole("dialog", { name: "New message" });
      await expect.poll(() => boxOf(window).bottom).toBe(384);
      const subject = page.getByRole("textbox", { name: "Subject" });
      page.getByRole("button", { name: /From/ }).element().scrollIntoView();
      await expectShownWhole(subject);
      putCaret(text, longMessage.length);

      // When
      await userEvent.keyboard("The last words.");

      // Then
      await expect.poll(() => boxOf(subject).bottom).toBeLessThan(0);
      await expectShownWhole(page.getByRole("button", { name: "Send" }));
    });

    it("keeps the line pressed in a long message in sight as the keyboard opens", async () => {
      // Given
      const keyboard = phoneKeyboard();
      await open();
      await composeInDrawer();
      const text = await writeLong();
      const pressed = 600;
      const down = pressed - boxOf(text).top;

      // When
      await userEvent.click(text, { position: { x: 100, y: down } });
      keyboard.shows({ height: 384 });

      // Then
      const discard = page.getByRole("button", { name: /Discard/ });
      await expect.poll(() => boxOf(discard).bottom).toBeLessThan(384);
      await expect.element(discard).toBeBelow(() => lineAt(text, down));
      expect(lineAt(text, down)).toBeBelow(page.getByRole("button", { name: "Send" }));
    });

    it("keeps a short message in sight when the press lands below its text", async () => {
      // Given
      const keyboard = phoneKeyboard();
      await open();
      await composeInDrawer();
      const text = page.getByRole("textbox", { name: "Message" });
      await userEvent.fill(text, "See you tomorrow at noon.");

      // When
      await userEvent.click(text, { position: { x: 100, y: 700 - boxOf(text).top } });
      keyboard.shows({ height: 384 });

      // Then
      const window = page.getByRole("dialog", { name: "New message" });
      await expect.poll(() => boxOf(window).bottom).toBe(384);
      await drawn();
      await expectShownWhole(page.getByRole("button", { name: /From/ }));
      expect(page.getByRole("button", { name: /Discard/ })).toBeBelow(firstLine(text));
    });

    it("keeps the line pressed in sight as the keyboard grows", async () => {
      // Given
      const keyboard = phoneKeyboard();
      await open();
      await composeInDrawer();
      const text = await writeLong();
      const down = 600 - boxOf(text).top;
      await userEvent.click(text, { position: { x: 100, y: down } });
      keyboard.shows({ height: 384 });
      const discard = page.getByRole("button", { name: /Discard/ });
      await expect.poll(() => boxOf(discard).bottom).toBeLessThan(384);

      // When
      keyboard.shows({ height: 320 });

      // Then
      // At once, or the keyboard covers the window's end as it grows.
      await drawn();
      expect(boxOf(page.getByRole("dialog", { name: "New message" })).bottom).toBe(320);
      await expect.element(discard).toBeBelow(() => lineAt(text, down));
    });

    it("keeps the last line in sight as the keyboard grows when the press lands below it", async () => {
      // Given
      const keyboard = phoneKeyboard();
      await open();
      await composeInDrawer();
      const text = page.getByRole("textbox", { name: "Message" });
      await userEvent.fill(text, "One line of ten.\n".repeat(9) + "The last.");
      await userEvent.click(text, { position: { x: 100, y: 780 - boxOf(text).top } });
      const window = page.getByRole("dialog", { name: "New message" });
      keyboard.shows({ height: 384 });
      await expect.poll(() => boxOf(window).bottom).toBe(384);
      await drawn();

      // When
      keyboard.shows({ height: 320 });

      // Then
      await expect.poll(() => boxOf(window).bottom).toBe(320);
      const discard = page.getByRole("button", { name: /Discard/ });
      await expect.element(discard).toBeBelow(text);
    });

    it("leaves the rows where the member scrolled them as the keyboard grows", async () => {
      // Given
      const keyboard = phoneKeyboard();
      await open();
      await composeInDrawer();
      const text = await writeLong();
      const from = page.getByRole("button", { name: /From/ });
      // A line near the message's start, which even a shrink counted from the
      // whole window would reach.
      from.element().scrollIntoView();
      await userEvent.click(text, { position: { x: 100, y: 600 - boxOf(text).top } });
      keyboard.shows({ height: 384 });
      await expect.poll(() => boxOf(from).bottom).toBeLessThan(0);
      from.element().scrollIntoView();

      // When
      keyboard.shows({ height: 320 });

      // Then
      const window = page.getByRole("dialog", { name: "New message" });
      await expect.poll(() => boxOf(window).bottom).toBe(320);
      await drawn();
      await expectShownWhole(from);
    });

    it("keeps the line typed in in sight as the phone turns on its side and back", async () => {
      // Given
      const keyboard = phoneKeyboard();
      await open();
      await composeInDrawer();
      const text = await writeLong();
      page.getByRole("button", { name: /From/ }).element().scrollIntoView();
      await userEvent.click(text, { position: { x: 100, y: 600 - boxOf(text).top } });
      keyboard.shows({ height: 384 });
      putCaret(text, 0);
      await userEvent.keyboard("First words. ");
      const send = page.getByRole("button", { name: "Send" });
      await expect.poll(() => firstLine(text)).toBeBelow(send);
      const window = page.getByRole("dialog", { name: "New message" });
      keyboard.shows({ height: 150 });
      await expect.poll(() => boxOf(window).bottom).toBe(innerHeight);
      await drawn();

      // When
      keyboard.shows({ height: 384 });

      // Then
      await expect.poll(() => boxOf(window).bottom).toBe(384);
      await drawn();
      expect(firstLine(text)).toBeBelow(send);
    });

    it("keeps the line typed in above the error of a message that is too long", async () => {
      // Given
      const keyboard = phoneKeyboard();
      const body = "One line of many.\n".repeat(5600);
      await open(refusedPage, { sent: { ...refused, body } });
      await userEvent.click(editAndSend());
      const text = page.getByRole("textbox", { name: "Message" });
      await expect.element(text).toBeVisible();
      await userEvent.click(page.getByRole("button", { name: "Send" }));
      keyboard.shows({ height: 384 });
      const error = page.getByText(/^Must be at most/);
      await expectShownWhole(error);
      putCaret(text, body.length);

      // When
      await userEvent.keyboard("{Backspace}");

      // Then
      const { padding } = textLayout(text);
      await expect.poll(() => boxOf(text).bottom).toBeLessThan(innerHeight);
      expect(boxOf(text).bottom - padding).toBeLessThanOrEqual(boxOf(error).top);
      // Its own surface, or the lines that scroll behind it show through.
      const own = surface(error.element());
      expect(own?.contains(text.element())).toBe(false);
      expect(own && getComputedStyle(own).backgroundColor).toBe(pageColor());
    });

    it("keeps the line pressed in sight after the phone was turned and turned back", async () => {
      // Given
      const keyboard = phoneKeyboard();
      await open();
      await composeInDrawer();
      const text = await writeLong();
      const window = page.getByRole("dialog", { name: "New message" });
      keyboard.shows({ height: 384 });
      await expect.poll(() => boxOf(window).bottom).toBe(384);
      await page.viewport(phoneSize.height, phoneSize.width);
      keyboard.shows({ height: 150 });
      await expect.poll(() => boxOf(window).bottom).toBe(phoneSize.width);
      await page.viewport(phoneSize.width, phoneSize.height);
      keyboard.shows({ height: phoneSize.height });
      await expect.poll(() => boxOf(window).bottom).toBe(phoneSize.height);
      page.getByRole("button", { name: /From/ }).element().scrollIntoView();
      const down = 600 - boxOf(text).top;

      // When
      await userEvent.click(text, { position: { x: 100, y: down } });
      keyboard.shows({ height: 384 });

      // Then
      const discard = page.getByRole("button", { name: /Discard/ });
      await expect.poll(() => boxOf(discard).bottom).toBeLessThan(384);
      await expect.element(discard).toBeBelow(() => lineAt(text, down));
    });

    it("opens Edit and send at the message's start, wherever the one before was pressed", async () => {
      // Given
      const keyboard = phoneKeyboard();
      await open("/mail/inbox", { sent: { ...refused, body: longMessage } });
      await composeInDrawer();
      const text = await writeLong();
      page.getByRole("button", { name: /From/ }).element().scrollIntoView();
      await userEvent.click(text, { position: { x: 100, y: 700 - boxOf(text).top } });
      await userEvent.click(page.getByRole("button", { name: "Send" }));
      await userEvent.click(editAndSend());
      await expect.element(text).toHaveFocus();

      // When
      keyboard.shows({ height: 384 });

      // Then
      const window = page.getByRole("dialog", { name: "Refused" });
      await expect.poll(() => boxOf(window).bottom).toBe(384);
      await drawn();
      await expect.element(text).toBeBelow(page.getByRole("button", { name: "Send" }));
    });

    it("keeps the line pressed above the error of a message that is too long", async () => {
      // Given
      const keyboard = phoneKeyboard();
      const body = "One line of many.\n".repeat(5600);
      await open(refusedPage, { sent: { ...refused, body } });
      await userEvent.click(editAndSend());
      const text = page.getByRole("textbox", { name: "Message" });
      await expect.element(text).toBeVisible();
      await userEvent.click(page.getByRole("button", { name: "Send" }));
      const error = page.getByText(/^Must be at most/);
      await expectShownWhole(error);
      const down = 600 - boxOf(text).top;

      // When
      await userEvent.click(text, { position: { x: 100, y: down } });
      keyboard.shows({ height: 384 });

      // Then
      await expect.poll(() => boxOf(error).bottom).toBeLessThan(384);
      await expect.element(error).toBeBelow(() => lineAt(text, down));
    });

    it("follows the part in sight as the browser moves it to show a field", async () => {
      // Given
      const keyboard = phoneKeyboard();
      await open();
      await composeInDrawer();
      const window = page.getByRole("dialog", { name: "New message" });
      await expect.element(window).toBeVisible();
      keyboard.shows({ height: 384 });
      await expect.poll(() => boxOf(window).bottom).toBe(384);

      // When: a fraction of a pixel more, as a zoomed screen gives.
      keyboard.pans(34.4);

      // Then
      await expect.poll(() => boxOf(window).top).toBe(34);
    });

    it("does not follow a member looking round the page zoomed in", async () => {
      // Given
      const keyboard = phoneKeyboard();
      await open();
      await composeInDrawer();
      const window = page.getByRole("dialog", { name: "New message" });
      await expect.element(window).toBeVisible();
      keyboard.shows({ height: 384 });
      keyboard.pans(34);
      await expect.poll(() => boxOf(window).top).toBe(34);

      // When
      keyboard.shows({ height: 192, scale: 2, offsetTop: 200 });

      // Then
      await expect.poll(() => boxOf(window).top).toBe(0);
      expect(boxOf(window).bottom).toBe(384);
    });

    it("keeps the first line in sight as the phone turns after an edit with no key", async () => {
      // Given
      const keyboard = phoneKeyboard();
      await open();
      await composeInDrawer();
      const text = await writeLong();
      const from = page.getByRole("button", { name: /From/ });
      from.element().scrollIntoView();
      await userEvent.click(text, { position: { x: 100, y: 600 - boxOf(text).top } });
      keyboard.shows({ height: 384 });
      // As dictation, or a paste from the phone's own menu, edits.
      await userEvent.fill(text, `First words. ${longMessage}`);
      from.element().scrollIntoView();
      const send = page.getByRole("button", { name: "Send" });
      await expect.poll(() => firstLine(text)).toBeBelow(send);
      const window = page.getByRole("dialog", { name: "New message" });
      keyboard.shows({ height: 150 });
      await expect.poll(() => boxOf(window).bottom).toBe(innerHeight);
      await drawn();

      // When
      keyboard.shows({ height: 384 });

      // Then
      await expect.poll(() => boxOf(window).bottom).toBe(384);
      await drawn();
      expect(firstLine(text)).toBeBelow(send);
    });

    it("hides the page behind it while the keyboard is open", async () => {
      // Given
      const keyboard = phoneKeyboard();
      await open();
      await composeInDrawer();
      const window = page.getByRole("dialog", { name: "New message" });
      await expect.element(window).toBeVisible();

      // When
      keyboard.shows({ height: 384 });

      // Then
      await expect.poll(() => boxOf(window).bottom).toBe(384);
      // The page is inert, which hides it from elementFromPoint: with nothing
      // over it, the box around both answers.
      const over = document.elementFromPoint(innerWidth / 2, 600);
      expect(over?.contains(window.element())).toBe(false);
      expect(over && getComputedStyle(over).backgroundColor).toBe(pageColor());
    });

    it.each([
      ["the keyboard closes", { height: phoneSize.height }],
      ["the height is a rounded fraction short", { height: phoneSize.height - 1.4 }],
      ["the member zooms in", { height: phoneSize.height / 2, scale: 2, offsetTop: 200 }],
      ["the keyboard leaves too little to write in", { height: 150 }],
    ])("fills the screen when %s", async (_when, area) => {
      // Given
      const keyboard = phoneKeyboard();
      await open();
      await composeInDrawer();
      const window = page.getByRole("dialog", { name: "New message" });
      await expect.element(window).toBeVisible();
      keyboard.shows({ height: 384 });
      await expect.poll(() => boxOf(window).bottom).toBe(384);

      // When
      keyboard.shows(area);

      // Then
      await expect.poll(() => boxOf(window).top).toBe(0);
      await expect.poll(() => boxOf(window).bottom).toBe(innerHeight);
    });

    it("fills the screen in a browser that does not say what is in sight", async () => {
      // Given
      vi.stubGlobal("visualViewport", null);
      await open();

      // When
      await composeInDrawer();

      // Then
      const window = page.getByRole("dialog", { name: "New message" });
      await expect.poll(() => boxOf(window).top).toBe(0);
      expect(boxOf(window).bottom).toBe(innerHeight);
    });

    // Nothing visible says that a closed window still listens.
    it("follows the keyboard no more once closed", async () => {
      // Given
      const keyboard = phoneKeyboard();
      await open();
      const before = keyboard.listeners();
      await composeInDrawer();
      const window = page.getByRole("dialog", { name: "New message" });
      await expect.element(window).toBeVisible();
      expect(keyboard.listeners()).toBeGreaterThan(before);

      // When
      await userEvent.click(window.getByRole("button", { name: "Close", exact: true }));

      // Then
      await expect.element(window).not.toBeInTheDocument();
      expect(keyboard.listeners()).toBe(before);
    });

    // Safari on iOS enlarges the page for a field with smaller text.
    it("writes the message in at least 16 px", async () => {
      // When
      await open();
      await composeInDrawer();

      // Then
      const text = page.getByRole("textbox", { name: "Message" });
      await expect.element(text).toBeVisible();
      expect(parseFloat(getComputedStyle(text.element()).fontSize)).toBeGreaterThanOrEqual(16);
    });

    // On a phone Compose sits in the drawer, which closes as it opens the
    // window, so the status's Edit and send is the opener that stays.
    it("gives focus back to what opened it when Back closes it", async () => {
      const router = await open(refusedPage, { sent: refused });
      await userEvent.click(editAndSend());
      await expect.poll(() => router.history.location.state.composeWindow).toBeDefined();

      router.history.back();
      await expect.element(editAndSend()).toHaveFocus();
    });

    it("gives focus back to what opened it when it closes by itself after a tap on an empty part of it", async () => {
      // Given
      const clock = fakeClock();
      const copy = { ...saved, id: "019a0000-0000-7000-8000-0000000000dd" };
      await open(refusedPage, { sent: refused, again: copy });
      await userEvent.click(editAndSend());
      await userEvent.click(page.getByRole("button", { name: "Send" }));
      const window = page.getByRole("dialog", { name: copy.subject });
      const status = window.getByRole("region", { name: "Status" });
      await expect.element(status).toMatchTextContent("Sent to");
      await expect.element(status).toHaveFocus();
      await tap(window.element());
      expect(document.activeElement).toBe(document.body);

      // When
      await clock.advance(closesAfterSentMs);

      // Then
      await expect.element(window).not.toBeInTheDocument();
      await expect.element(editAndSend()).toHaveFocus();
    });

    it("keeps its one history entry when Edit and send replaces the message", async () => {
      // Gmail refuses the message, so the window's status offers Edit and send.
      const router = await open("/mail/inbox", { sent: refused });
      await composeInDrawer();
      await expect.poll(() => router.history.location.state.composeWindow).toBeDefined();
      const entries = router.history.length;
      // To before From: From comes up where Compose was pressed, so a press on
      // it at once would be the second of a double click (dropQuickRepeats).
      await userEvent.type(page.getByRole("textbox", { name: "To" }), "ana@example.com,");
      await userEvent.click(page.getByRole("button", { name: /From/ }));
      await userEvent.click(page.getByRole("option", { name: "studio@example.com Studio" }));
      await userEvent.click(page.getByRole("button", { name: "Send" }));

      await userEvent.click(editAndSend());
      await expect.element(page.getByRole("textbox", { name: "Subject" })).toHaveValue("Refused");
      expect(router.history.length).toBe(entries);

      await userEvent.click(page.getByRole("button", { name: "Close", exact: true }));
      await expect.element(page.getByRole("dialog", { name: "Refused" })).not.toBeInTheDocument();
      await expect.poll(() => router.history.location.state.composeWindow).toBeUndefined();
    });

    it("takes its history entry and closes past a page that warns before it is left", async () => {
      // A conversation with a reply being typed warns before it is left.
      const row = conversation(1, { accountId: studio.id });
      const router = await open(`/mail/inbox/${row.id}`, { conversation: row });
      await userEvent.click(page.getByRole("button", { name: "Reply", exact: true }).last());
      await userEvent.type(page.getByRole("textbox", { name: "Message" }), "See you at nine.");
      // A phone's reading pane has no Compose, and a link to /compose
      // would leave the page: only the store opens the window here.
      router.options.context.compose.open();
      await expect.poll(() => router.history.location.state.composeWindow).toBeDefined();

      const window = page.getByRole("dialog", { name: "New message" });
      await userEvent.click(window.getByRole("button", { name: "Close", exact: true }));
      await expect.element(window).not.toBeInTheDocument();
      await expect.poll(() => router.history.location.state.composeWindow).toBeUndefined();
      expect(page.getByRole("alertdialog").query()).toBeNull();
    });

    it("steps back through history when closed", async () => {
      const router = await open();
      await composeInDrawer();
      await expect.poll(() => router.history.location.state.composeWindow).toBeDefined();

      await userEvent.click(page.getByRole("button", { name: "Close", exact: true }));
      await expect
        .element(page.getByRole("dialog", { name: "New message" }))
        .not.toBeInTheDocument();
      await expect.poll(() => router.history.location.state.composeWindow).toBeUndefined();
    });
  });
});
