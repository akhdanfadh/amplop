import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, type Locator } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import type { MessageContent } from "@/api/generated/model";
import { appRouter } from "@/test/app-router";
import { conversation, listedAccount, mailApi, message } from "@/test/mail-api";
import { data } from "@/test/server";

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
 * are an hour apart. startAt is the message the address names.
 */
async function open(count: number, { startAt }: { startAt?: number } = {}) {
  await page.viewport(1280, 700);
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
}

/**
 * nthMessage returns open message n.
 */
const nthMessage = (n: number) => page.getByRole("article", { name: new RegExp(`^Sender ${n}, `) });

/**
 * foldOf returns open message n's avatar, which folds it.
 */
const foldOf = (n: number) =>
  page.getByRole("button", { name: `Fold the message from Sender ${n}`, exact: true });

/**
 * newestReply returns the Reply after the last message.
 */
const newestReply = () => page.getByRole("button", { name: "Reply", exact: true }).last();

const topOf = (one: Locator) => one.element().getBoundingClientRect().top;
const toolbar = () => page.getByRole("toolbar", { name: "Conversation actions" });

/**
 * bar returns the pane's toolbar with all that is pinned beside it.
 */
function bar(): Element {
  const pinned = toolbar().element().closest(".sticky");
  if (!pinned) throw new Error("the toolbar is not pinned");
  return pinned;
}

/**
 * below returns where the pinned toolbar ends, and the text in sight begins.
 */
const below = () => bar().getBoundingClientRect().bottom;

describe("the reading pane's pinned toolbar", () => {
  it("covers no message the address names", async () => {
    // Given
    await open(25, { startAt: 18 });

    // Then
    expect(topOf(nthMessage(18))).toBeGreaterThanOrEqual(below());
    await expect.element(foldOf(18)).toBeInViewport();
  });
});
