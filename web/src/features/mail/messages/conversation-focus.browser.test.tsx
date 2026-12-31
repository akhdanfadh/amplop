import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent, type Locator } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { getGetConversationQueryKey } from "@/api/generated/amplop";
import type { MessageContent } from "@/api/generated/model";
import { appRouter } from "@/test/app-router";
import { focusRingCut } from "@/test/focus-ring";
import { boxOf, theWindow } from "@/test/layout";
import { conversation, listedAccount, mailApi, message, outgoingMessage } from "@/test/mail-api";
import { messagePath } from "@/test/message-server";
import { renderWithQueries } from "@/test/render-with-queries";
import { data, problem } from "@/test/server";
import { threeBanners } from "@/test/three-banners";
import { fullSize, narrowestWidth, phoneSize } from "@/test/viewport";
import { twoFrames } from "@/test/wait";
import { HtmlBody } from "./html-body";
import { ReadingPane } from "./reading-pane";

const studio = listedAccount(1, "ana@example.com");
const row = conversation(1);

/**
 * id returns the ID of message n of the conversation.
 */
const id = (n: number) => `019a0000-0000-7000-8000-0000000002${String(n).padStart(2, "0")}`;

/**
 * text returns a message's content, one text body of lines lines.
 */
function text(lines: number): MessageContent {
  const body = Array.from({ length: lines }, (_, i) => `Line ${i + 1}`).join("\n");
  return {
    remote: "none",
    attachments: [],
    bodies: [
      {
        type: "text",
        partId: "0",
        text: body,
        clipped: false,
        url: "/api/v0/body",
        remoteUrl: null,
      },
    ],
  };
}

/**
 * open renders the app at a conversation of count messages, message n from
 * "Sender n", taller than the pane. Every message is unread, so open, unless
 * read says otherwise. They are an hour apart, or of one date once sameDate;
 * toOthers says which someone else received too, content gives each one's text,
 * by default one line, and startAt is the message the address names. The
 * provider shows the conversation at providerUrl. The window is width wide.
 *
 * It returns the fake API, the app's router, and what can happen on another
 * device: remove deletes messages, add brings message n, and reconnect has the
 * account need reconnecting, so it takes no actions.
 */
async function open(
  count: number,
  {
    read = () => false,
    toOthers = () => false,
    content = () => data(text(1)),
    sameDate = false,
    startAt,
    providerUrl = "https://mail.google.com/mail/#all/18c2",
    width = fullSize.width,
  }: {
    read?: (n: number) => boolean;
    toOthers?: (n: number) => boolean;
    content?: (n: number) => Response;
    sameDate?: boolean;
    startAt?: number;
    providerUrl?: string | null;
    width?: number;
  } = {},
) {
  await page.viewport(width, fullSize.height);
  const api = mailApi([row], [studio]);
  const nth = (n: number) =>
    message(row, {
      id: id(n),
      from: [{ name: `Sender ${n}`, address: `sender${n}@example.com` }],
      date: new Date(Date.UTC(2026, 10, 1, sameDate ? 0 : n)).toISOString(),
      to: [studio.email, ...(toOthers(n) ? ["ben@example.com"] : [])].map((address) => ({
        name: "",
        address,
      })),
      unread: !read(n),
    });
  api.messages[row.id] = Array.from({ length: count }, (_, i) => nth(i + 1));
  api.server.on("GET", "/api/v0/conversations/{id}", () =>
    data({ conversation: row, messages: api.messages[row.id], providerUrl }),
  );
  api.server.on("GET", "/api/v0/messages/{id}/content", ({ params }) =>
    content(Number(params.id.slice(-2))),
  );
  const search = startAt === undefined ? "" : `?message=${id(startAt)}`;
  const router = await appRouter(`/mail/inbox/${row.id}${search}`, api.server);
  await render(<RouterProvider router={router} />);
  await expect.element(newestReply()).toBeInTheDocument();
  const client = router.options.context.queryClient;
  // Every message's content has come, so nothing moves by itself.
  await expect.element(page.getByText("Loading message...").first()).not.toBeInTheDocument();
  await expect.poll(() => client.isFetching()).toBe(0);
  const reread = () =>
    client.refetchQueries({ queryKey: getGetConversationQueryKey(row.id), exact: true });

  return {
    api,
    router,
    remove: async (...gone: number[]) => {
      const ids = new Set(gone.map(id));
      api.messages[row.id] = api.messages[row.id].filter((one) => !ids.has(one.id));
      await reread();
    },
    add: async (n: number) => {
      api.messages[row.id] = [...api.messages[row.id], nth(n)];
      await reread();
    },
    reconnect: async () => {
      api.accounts = [
        {
          ...studio,
          status: "needs-reconnect",
          allowedActions: ["reconnect", "rename", "disconnect"],
        },
      ];
      await client.refetchQueries();
    },
  };
}

/**
 * nthMessage returns open message n.
 */
const nthMessage = (n: number) => page.getByRole("article", { name: new RegExp(`^Sender ${n}, `) });

/**
 * detailsOf returns open message n's Details button, replyOf its Reply, and
 * foldOf its avatar, which folds it.
 */
const detailsOf = (n: number) => nthMessage(n).getByRole("button", { name: "Details" });
const replyOf = (n: number) => nthMessage(n).getByRole("button", { name: "Reply", exact: true });
const foldOf = (n: number) =>
  page.getByRole("button", { name: `Fold the message from Sender ${n}`, exact: true });

/**
 * foldedRow returns the row of folded message n, which opens it.
 */
const foldedRow = (n: number) =>
  page.getByRole("button", { name: new RegExp(`Sender ${n}(?!\\d)`), expanded: false });

/**
 * newestReply returns the Reply after the last message.
 */
const newestReply = () => page.getByRole("button", { name: "Reply", exact: true }).last();

const button = (name: string) => page.getByRole("button", { name, exact: true });
const title = () => page.getByRole("heading", { level: 2, name: row.subject });
const deletedLine = () => page.getByText("The message you're answering was deleted.");
const field = () => page.getByRole("textbox", { name: "Message" });

/**
 * action returns the toolbar's button called name.
 */
const action = (name: string) => toolbar().getByRole("button", { name });
const toolbar = () => page.getByRole("toolbar", { name: "Conversation actions" });

/**
 * bar returns the pane's toolbar with all that is pinned beside it, and pane
 * the box around it, which scrolls.
 */
function bar(): HTMLElement {
  const pinned = toolbar().element().closest<HTMLElement>("[data-toolbar]");
  if (!pinned) throw new Error("the pane has no toolbar");
  return pinned;
}
function pane(): Element {
  const box = bar().parentElement;
  if (!box) throw new Error("the toolbar has no pane");
  return box;
}

/**
 * below returns where the pinned toolbar ends, and the text in sight begins.
 */
const below = () => boxOf(bar()).bottom;

/**
 * expectInPlace expects the words that the answered message was deleted, with
 * the editor under them, where that message was: in sight, above message next.
 */
async function expectInPlace(next: number): Promise<void> {
  await expect.element(deletedLine()).toBeInViewport();
  await expect.element(field()).toBeInViewport();
  await expect.element(field()).toBeBelow(deletedLine());
  await expect.element(nthMessage(next)).toBeBelow(field());
}

/**
 * press scrolls one to the middle of the pane and presses it by keyboard.
 */
async function press(one: Locator): Promise<void> {
  one.element().scrollIntoView({ block: "center" });
  one.element().focus();
  await userEvent.keyboard("{Enter}");
}

/**
 * scrollBy scrolls the pane by pixels, as the member reads on, until the page
 * has seen what that puts out of sight.
 */
async function scrollBy(pixels: number): Promise<void> {
  pane().scrollBy({ top: pixels });
  await twoFrames();
}

describe("a conversation's focus, as its address opens it", () => {
  // A window of WCAG 2.2, 1.4.10, where the banners leave the page no room.
  it("starts in sight under many banners in a low window", async () => {
    // Given
    await page.viewport(narrowestWidth, 256);
    const api = mailApi([row], [studio]);
    api.messages[row.id] = [message(row)];
    const bannersShown = threeBanners(api.server, [studio]);

    // When
    const router = await appRouter(`/mail/inbox/${row.id}`, api.server);
    await render(<RouterProvider router={router} />);

    // Then
    await bannersShown();
    await expect.element(title()).toHaveFocus();
    await expect.element(title()).toBeInside(theWindow);
  });
});

describe("a conversation's focus, as another device deletes messages", () => {
  it.each([
    { what: "the message", gone: [15], next: 16 },
    { what: "it and the next one", gone: [15, 16], next: 17 },
  ])("goes from a button in $what to the message that takes its place", async ({ gone, next }) => {
    // Given
    const { remove } = await open(25);
    await press(detailsOf(15));
    await twoFrames();
    const top = boxOf(nthMessage(14)).top;

    // When
    await remove(...gone);

    // Then
    await expect.element(foldOf(next)).toHaveFocus();
    await expect.element(foldOf(next)).toBeInViewport();
    expect(boxOf(nthMessage(14)).top).toBeCloseTo(top, 0);
  });

  it("goes there without a scroll once the member has read on", async () => {
    // Given
    const { remove } = await open(25);
    await press(detailsOf(12));
    await scrollBy(700);
    const top = boxOf(nthMessage(20)).top;

    // When
    await remove(12);

    // Then
    await expect.element(foldOf(13)).toHaveFocus();
    expect(boxOf(nthMessage(20)).top).toBeCloseTo(top, 0);
  });

  it("goes from the last message to the one before it", async () => {
    // Given
    const { remove } = await open(25);
    await press(detailsOf(25));
    await twoFrames();

    // When
    await remove(25);

    // Then
    await expect.element(foldOf(24)).toHaveFocus();
    await expect.element(foldOf(24)).toBeInViewport();
  });

  it("goes past folded messages to the next one that shows", async () => {
    // Given
    // Message 10 alone lies open between two "N more messages", which then join.
    const { remove } = await open(25, { read: (n) => n !== 10 });
    await press(detailsOf(10));
    await twoFrames();

    // When
    await remove(10);

    // Then
    await expect.element(foldedRow(23)).toHaveFocus();
    await expect.element(foldedRow(23)).toBeInViewport();
  });

  it("leaves in sight the top of a next message taller than the pane", async () => {
    // Given
    const { remove } = await open(6, { content: () => data(text(80)) });
    await press(detailsOf(3));
    await twoFrames();
    const top = boxOf(nthMessage(3)).top;

    // When
    await remove(3);

    // Then
    await expect.element(foldOf(4)).toHaveFocus();
    await expect.element(foldOf(4)).toBeInViewport();
    expect(boxOf(nthMessage(4)).top).toBeCloseTo(top, 0);
  });

  it("stays put when it closes the compose window over what the member read on", async () => {
    // Given
    const { remove } = await open(25);
    await userEvent.click(button("Compose"));
    const subject = page.getByRole("textbox", { name: "Subject" });
    await expect.element(subject).toBeVisible();
    await press(detailsOf(12));
    subject.element().focus();
    // Read on beside the window, by the mouse's wheel.
    await scrollBy(700);
    await remove(12);
    await expect.element(nthMessage(12)).not.toBeInTheDocument();
    const top = boxOf(nthMessage(20)).top;

    // When
    button("Close").element().focus();
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(foldOf(13)).toHaveFocus();
    expect(boxOf(nthMessage(20)).top).toBeCloseTo(top, 0);
  });
});

describe("a reply to a message deleted on another device", () => {
  it("stays in its place, focus going from the message to the words above it", async () => {
    // Given
    const { remove } = await open(25);
    await press(replyOf(15));
    await expect.element(field()).toHaveFocus();
    await press(detailsOf(15));
    await twoFrames();
    const top = boxOf(nthMessage(14)).top;

    // When
    await remove(15);

    // Then
    await expect.element(deletedLine()).toHaveFocus();
    await expectInPlace(16);
    expect(boxOf(nthMessage(14)).top).toBeCloseTo(top, 0);
  });

  it.each([
    { dates: "their own dates", sameDate: false },
    { dates: "one date", sameDate: true },
  ])("stays in its place while it is typed, among messages of $dates", async ({ sameDate }) => {
    // Given
    const { remove } = await open(25, { sameDate });
    await press(replyOf(5));
    await expect.element(field()).toHaveFocus();
    await userEvent.keyboard("Noon ");

    // When
    await remove(5);
    await expect.element(deletedLine()).toBeInTheDocument();
    await userEvent.keyboard("works.");

    // Then
    await expect.element(field()).toHaveFocus();
    await expect.element(field()).toHaveValue("Noon works.");
    await expectInPlace(6);
  });

  it("stays after the others when that message was the last", async () => {
    // Given
    const { remove } = await open(5);
    await press(replyOf(5));
    await expect.element(field()).toHaveFocus();

    // When
    await remove(5);

    // Then
    await expect.element(deletedLine()).toBeInViewport();
    await expect.element(deletedLine()).toBeBelow(nthMessage(4));
    await expect.element(field()).toBeBelow(deletedLine());
  });

  it("opens in its place from Edit and send, though another was answered since", async () => {
    // Given
    const { api, remove } = await open(12);
    const refused = outgoingMessage({
      connectedAccountId: studio.id,
      from: studio.email,
      status: "failed",
      failure: "refused",
      allowedActions: ["send-again", "dismiss"],
    });
    api.server.on("POST", "/api/v0/messages/{id}/replies", () => data(refused, 201));
    api.server.on("GET", "/api/v0/outgoing-messages", () => data({ messages: [refused] }));
    api.server.on("GET", "/api/v0/outgoing-messages/{id}", () => data(refused));
    await press(replyOf(5));
    await userEvent.keyboard("Noon works.{Control>}{Enter}{/Control}");
    await expect.element(button("Edit and send")).toBeVisible();
    await press(replyOf(7));
    await press(button("Discard"));
    await expect.element(replyOf(7)).toHaveFocus();
    await remove(5);
    await expect.element(nthMessage(5)).not.toBeInTheDocument();

    // When
    await press(button("Edit and send"));

    // Then
    await expect.element(field()).toHaveFocus();
    await expectInPlace(6);
  });

  it("gives focus to the next message on Discard", async () => {
    // Given
    const { remove } = await open(25);
    await press(replyOf(5));
    await remove(5);
    await expect.element(deletedLine()).toBeInTheDocument();

    // When
    await press(button("Discard"));

    // Then
    await expect.element(foldOf(6)).toHaveFocus();
    await expect.element(foldOf(6)).toBeInViewport();
  });

  it("does not draw focus back to it from the conversation's end", async () => {
    // Given
    const { add, remove } = await open(25, { toOthers: (n) => n === 25 });
    await press(replyOf(5));
    await press(button("Discard"));
    await expect.element(replyOf(5)).toHaveFocus();
    await remove(5);
    await expect.element(nthMessage(5)).not.toBeInTheDocument();
    const replyAll = button("Reply all").last();
    replyAll.element().focus();
    await twoFrames();

    // When
    // The new last message went to the account alone.
    await add(26);

    // Then
    await expect.element(newestReply()).toHaveFocus();
    await expect.element(newestReply()).toBeInViewport();
  });
});

describe("a conversation's focus, as a button goes", () => {
  it("goes to a message's row on Discard, once the message is folded", async () => {
    // Given
    await open(25);
    await press(replyOf(5));
    await press(foldOf(5));
    await expect.element(foldedRow(5)).toHaveFocus();

    // When
    await press(button("Discard"));

    // Then
    await expect.element(foldedRow(5)).toHaveFocus();
    await expect.element(foldedRow(5)).toBeInViewport();
  });

  it("leaves in place a message whose tall text comes on Try again", async () => {
    // Given
    let fails = true;
    await open(6, {
      content: (n) =>
        n === 3 && fails
          ? problem(500, "/api/v0/problems/internal-error")
          : data(text(n === 3 ? 80 : 1)),
    });
    const tryAgain = nthMessage(3).getByRole("button", { name: "Try again" });
    await expect.element(tryAgain).toBeVisible();
    tryAgain.element().focus();
    await twoFrames();
    const top = boxOf(nthMessage(3)).top;
    fails = false;

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(foldOf(3)).toHaveFocus();
    expect(boxOf(nthMessage(3)).top).toBeCloseTo(top, 0);
  });

  it.each([
    { where: "beside the list", width: fullSize.width },
    // Its toolbar starts with Back to list, which stays too.
    { where: "on a phone", width: phoneSize.width },
  ])(
    "goes to More as the account needs reconnecting, the text in place, $where",
    async (window_) => {
      // Given
      const { reconnect } = await open(25, window_);
      action("Archive").element().focus();
      await scrollBy(900);
      const top = boxOf(nthMessage(12)).top;

      // When
      await reconnect();

      // Then
      await expect.element(action("More actions")).toHaveFocus();
      expect(boxOf(nthMessage(12)).top).toBeCloseTo(top, 0);
    },
  );

  it("shows the title below the toolbar, its ring whole, when the toolbar has no button left", async () => {
    // Given
    // No address at the provider, so no Open in Gmail, all More then holds.
    const { reconnect } = await open(25, { providerUrl: null });
    await userEvent.keyboard("{Tab}");
    const pinned = bar();
    action("Archive").element().focus();
    // The title half under the toolbar.
    await scrollBy(boxOf(title()).top - pinned.getBoundingClientRect().bottom + 12);

    // When
    await reconnect();

    // Then
    await expect.element(title()).toHaveFocus();
    expect(focusRingCut(title().element())).toBeUndefined();
    const { outlineWidth, outlineOffset } = getComputedStyle(title().element());
    const ring = Number.parseFloat(outlineWidth) + Number.parseFloat(outlineOffset);
    expect(boxOf(title()).top - ring).toBeGreaterThanOrEqual(pinned.getBoundingClientRect().bottom);
  });
});

describe("the reading pane's pinned toolbar", () => {
  it("leaves the text in place as focus goes into it", async () => {
    // Given
    await open(25);
    await scrollBy(900);
    const top = boxOf(nthMessage(12)).top;

    // When
    action("Star").element().focus();

    // Then
    expect(boxOf(nthMessage(12)).top).toBeCloseTo(top, 0);
  });

  it("pages down by no more than the text in sight, with focus in it", async () => {
    // Given: Chromium pages by seven eighths of the pane
    // (kMinFractionToStepWhenPaging in its cc/input/scroll_utils.h), which is
    // more than the text under the toolbar only where the window is low.
    await open(25);
    await page.viewport(fullSize.width, 300);
    action("Star").element().focus();
    const inSight = pane().getBoundingClientRect().bottom - below();
    const first = pane().scrollTop;
    const ended = new Promise((done) => {
      pane().addEventListener("scrollend", done, { once: true });
    });

    // When
    await userEvent.keyboard("{PageDown}");
    await ended;

    // Then
    expect(pane().scrollTop).toBeGreaterThan(first);
    expect(pane().scrollTop - first).toBeLessThanOrEqual(inSight);
  });

  it("covers no message the address names, opened there or gone to with focus in it", async () => {
    // Given
    const { router } = await open(25, { startAt: 18 });

    // Then
    await expect.element(nthMessage(18)).toBeBelow(bar());
    await expect.element(foldOf(18)).toBeInViewport();

    // When
    action("Star").element().focus();
    await router.navigate({
      to: "/mail/$place/$conversationId",
      params: { place: "inbox", conversationId: row.id },
      search: { message: id(9) },
    });

    // Then
    await expect.element(foldOf(9)).toBeInViewport();
    await expect.element(nthMessage(9)).toBeBelow(bar());
  });

  it("covers no message the address names where the messages were read before, its title focused", async () => {
    // Given
    const { router } = await open(25);
    await router.navigate({ to: "/mail/$place", params: { place: "inbox" } });
    await expect.element(title()).not.toBeInTheDocument();

    // When
    await router.navigate({
      to: "/mail/$place/$conversationId",
      params: { place: "inbox", conversationId: row.id },
      search: { message: id(18) },
    });

    // Then
    await expect.element(title()).toHaveFocus();
    await expect.element(foldOf(18)).toBeInViewport();
    await expect.element(nthMessage(18)).toBeBelow(bar());
  });

  it("leaves no room for itself above a message the address names where it is not pinned", async () => {
    // Given
    // Under 20em the toolbar scrolls away with the text.
    await open(25, { width: 310, startAt: 18 });
    expect(bar()).toHaveStyle("position: static");

    // Then
    const start = boxOf(nthMessage(18)).top - pane().getBoundingClientRect().top;
    expect(start).toBeGreaterThanOrEqual(0);
    expect(start).toBeLessThan(bar().getBoundingClientRect().height);
  });

  it("covers no button that takes focus once a wider window pins it", async () => {
    // Given
    // Narrow enough that it is not pinned.
    await open(25, { width: 310 });
    expect(bar()).toHaveStyle("position: static");
    await page.viewport(phoneSize.width, phoneSize.height);
    await expect.element(bar()).toHaveStyle("position: sticky");
    const fold = foldOf(12);
    await scrollBy(boxOf(fold).top - below() + 20);
    expect(fold).not.toBeBelow(bar());

    // When
    fold.element().focus();

    // Then
    expect(fold).toBeBelow(bar());
  });

  it("covers no link of an email as Shift+Tab goes back to it", async () => {
    // Given
    // The pane alone: the test server's emails are not at the API's address,
    // the only one a conversation shows an email from.
    await page.viewport(fullSize.width, fullSize.height);
    await renderWithQueries(
      <div className="h-dvh">
        <ReadingPane
          title="News"
          byline=""
          actions={<button type="button">Star</button>}
          actionsLabel="Conversation actions"
        >
          <HtmlBody url={`${messagePath}links`} title="Message" />
        </ReadingPane>
      </div>,
    );
    // As tall as its text, once that shows.
    await expect
      .poll(() => document.querySelector("iframe")?.offsetHeight)
      .toBeGreaterThan(pane().clientHeight);
    const frame = document.querySelector("iframe");
    const [link, next] = [...(frame?.contentDocument?.querySelectorAll("a") ?? [])].slice(30);
    frame?.contentWindow?.focus();
    next.focus();
    await scrollBy(boxOf(link).top - below() + 30);
    expect(link).not.toBeBelow(bar());

    // When
    await userEvent.keyboard("{Shift>}{Tab}{/Shift}");

    // Then
    await expect.poll(() => frame?.contentDocument?.activeElement).toBe(link);
    await expect.poll(() => link).toBeBelow(bar());
  });

  it("covers no line of a reply as it is typed", async () => {
    // Given
    await open(12);
    await press(replyOf(5));
    await expect.element(field()).toHaveFocus();
    const lines = Array.from({ length: 12 }, (_, i) => `Line ${i + 1}`);
    await userEvent.fill(field(), lines.join("\n"));
    const area = field().element();
    if (!(area instanceof HTMLTextAreaElement)) throw new Error("no text area");
    const { fontSize, lineHeight, paddingTop } = getComputedStyle(area);
    const height = Number.parseFloat(lineHeight);
    // Where the third line's letters start: they lie in the middle of it.
    const size = Number.parseFloat(fontSize);
    const third = () => {
      const { left, top, width } = boxOf(field());
      const start = top + Number.parseFloat(paddingTop) + 2 * height + (height - size) / 2;
      return new DOMRect(left, start, width, size);
    };
    const end = lines.slice(0, 3).join("\n").length;
    area.setSelectionRange(end, end);
    await scrollBy(third().top - below() + 30);
    expect(third()).not.toBeBelow(bar());

    // When
    await userEvent.keyboard("x");

    // Then
    await expect.poll(third).toBeBelow(bar());
  });
});
