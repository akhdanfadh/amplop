import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent, type Locator } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import type { MessageContent } from "@/api/generated/model";
import { appRouter } from "@/test/app-router";
import { conversation, listedAccount, mailApi, message } from "@/test/mail-api";
import { messagePath } from "@/test/message-server";
import { data } from "@/test/server";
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
 * "Sender n", taller than the pane. Every message is unread, so open, and they
 * are an hour apart. startAt is the message the address names. The window is
 * width wide. It returns the app's router.
 */
async function open(
  count: number,
  { startAt, width = 1280 }: { startAt?: number; width?: number } = {},
) {
  await page.viewport(width, 700);
  const api = mailApi([row], [studio]);
  const nth = (n: number) =>
    message(row, {
      id: id(n),
      from: [{ name: `Sender ${n}`, address: `sender${n}@example.com` }],
      date: new Date(Date.UTC(2026, 10, 1, n)).toISOString(),
      unread: true,
    });
  api.messages[row.id] = Array.from({ length: count }, (_, i) => nth(i + 1));
  api.server.on("GET", "/api/v0/messages/{id}/content", () => data(text(1)));
  const search = startAt === undefined ? "" : `?message=${id(startAt)}`;
  const router = await appRouter(`/mail/inbox/${row.id}${search}`, api.server);
  await render(<RouterProvider router={router} />);
  await expect.element(newestReply()).toBeInTheDocument();
  const client = router.options.context.queryClient;
  // Every message's content has come, so nothing moves by itself.
  await expect.element(page.getByText("Loading message...").first()).not.toBeInTheDocument();
  await expect.poll(() => client.isFetching()).toBe(0);
  return router;
}

/**
 * nthMessage returns open message n.
 */
const nthMessage = (n: number) => page.getByRole("article", { name: new RegExp(`^Sender ${n}, `) });

/**
 * replyOf returns open message n's Reply, and foldOf its avatar, which folds it.
 */
const replyOf = (n: number) => nthMessage(n).getByRole("button", { name: "Reply", exact: true });
const foldOf = (n: number) =>
  page.getByRole("button", { name: `Fold the message from Sender ${n}`, exact: true });

/**
 * newestReply returns the Reply after the last message.
 */
const newestReply = () => page.getByRole("button", { name: "Reply", exact: true }).last();

const field = () => page.getByRole("textbox", { name: "Message" });
const topOf = (one: Locator) => one.element().getBoundingClientRect().top;

/**
 * action returns the toolbar's button called name.
 */
const action = (name: string) => toolbar().getByRole("button", { name });
const toolbar = () => page.getByRole("toolbar", { name: "Conversation actions" });

/**
 * bar returns the pane's toolbar with all that is pinned beside it, and pane
 * the box around it, which scrolls.
 */
function bar(): Element {
  const pinned = toolbar().element().closest(".sticky");
  if (!pinned) throw new Error("the toolbar is not pinned");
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
const below = () => bar().getBoundingClientRect().bottom;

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

describe("the reading pane's pinned toolbar", () => {
  it("leaves the text in place as focus goes into it", async () => {
    // Given
    await open(25);
    await scrollBy(900);
    const top = topOf(nthMessage(12));

    // When
    action("Star").element().focus();

    // Then
    expect(topOf(nthMessage(12))).toBeCloseTo(top, 0);
  });

  it("pages down by no more than the text in sight, with focus in it", async () => {
    // Given
    await open(25);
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
    const router = await open(25, { startAt: 18 });

    // Then
    expect(topOf(nthMessage(18))).toBeGreaterThanOrEqual(below());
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
    expect(topOf(nthMessage(9))).toBeGreaterThanOrEqual(below());
  });

  it("leaves no room for itself above a message the address names where it is not pinned", async () => {
    // Given
    // Under 20em the toolbar scrolls away with the text.
    await open(25, { width: 310, startAt: 18 });
    expect(getComputedStyle(bar()).position).toBe("static");

    // Then
    const start = topOf(nthMessage(18)) - pane().getBoundingClientRect().top;
    expect(start).toBeGreaterThanOrEqual(0);
    expect(start).toBeLessThan(bar().getBoundingClientRect().height);
  });

  it("covers no button that takes focus once a wider window pins it", async () => {
    // Given
    // Narrow enough that it is not pinned.
    await open(25, { width: 310 });
    expect(getComputedStyle(bar()).position).toBe("static");
    await page.viewport(390, 700);
    await expect.poll(() => getComputedStyle(bar()).position).toBe("sticky");
    const fold = foldOf(12);
    await scrollBy(topOf(fold) - below() + 20);
    expect(topOf(fold)).toBeLessThan(below());

    // When
    fold.element().focus();

    // Then
    expect(topOf(fold)).toBeGreaterThanOrEqual(below());
  });

  it("covers no link of an email as Shift+Tab goes back to it", async () => {
    // Given
    // The pane alone: the test server's emails are not at the API's address,
    // the only one a conversation shows an email from.
    await page.viewport(1280, 700);
    await render(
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
    const linkTop = () =>
      (frame?.getBoundingClientRect().top ?? 0) + link.getBoundingClientRect().top;
    frame?.contentWindow?.focus();
    next.focus();
    await scrollBy(linkTop() - below() + 30);
    expect(linkTop()).toBeLessThan(below());

    // When
    await userEvent.keyboard("{Shift>}{Tab}{/Shift}");

    // Then
    await expect.poll(() => frame?.contentDocument?.activeElement).toBe(link);
    await expect.poll(linkTop).toBeGreaterThanOrEqual(below());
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
    const third = () =>
      topOf(field()) +
      Number.parseFloat(paddingTop) +
      2 * height +
      (height - Number.parseFloat(fontSize)) / 2;
    const end = lines.slice(0, 3).join("\n").length;
    area.setSelectionRange(end, end);
    await scrollBy(third() - below() + 30);
    expect(third()).toBeLessThan(below());

    // When
    await userEvent.keyboard("x");

    // Then
    await expect.poll(third).toBeGreaterThanOrEqual(below());
  });
});
