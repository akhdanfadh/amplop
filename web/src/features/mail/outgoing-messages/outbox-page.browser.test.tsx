import type { QueryClient } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { cleanup, render } from "vitest-browser-react";
import {
  getGetOutgoingMessageQueryKey,
  getListOutgoingMessagesQueryKey,
} from "@/api/generated/amplop";
import type { ListedAccount, OutgoingMessage } from "@/api/generated/model";
import { retryDelay } from "@/api/retry";
import { ApiError } from "@/api/transport";
import { appRouter } from "@/test/app-router";
import { type Clock, fakeClock } from "@/test/clock";
import { focusMoves } from "@/test/focus-moves";
import { boxOf } from "@/test/layout";
import { mailApi, outgoingMessage } from "@/test/mail-api";
import { data, held, problem, type Server } from "@/test/server";
import { doubleTextSize } from "@/test/text-size";
import { fullSize, phoneSize, railSize } from "@/test/viewport";
import { waitFor } from "@/test/wait";
import { sendPollMs } from "./poll";
import { messageFailedTitle } from "./reader";
import { messageGoneTitle, messageStatusStale, noMessageOpen, outboxEnd } from "./text";

const ok = 200;
const created = 201;
const notFound = 404;
const conflict = 409;
const internalError = 500;
const badGateway = 502;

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
const personal: ListedAccount = { ...studio, id: 8, email: "me@example.org", name: null, color: 3 };

/**
 * A message Gmail took, from Studio.
 */
const sent = outgoingMessage({
  id: "019a0000-0000-7000-8000-0000000000a1",
  status: "sent",
  sentAt: "2026-11-16T08:00:05Z",
  outstanding: false,
});
/**
 * A message Gmail refused, to two people and one more in Cc.
 */
const refused: OutgoingMessage = {
  ...sent,
  id: "019a0000-0000-7000-8000-0000000000a2",
  to: ["budi@example.com", "citra@example.com"],
  cc: ["dewi@example.com"],
  subject: "Q4 deck",
  body: "The numbers changed.",
  status: "failed",
  failure: "refused",
  sentAt: null,
  outstanding: true,
  allowedActions: ["send-again"],
};
/**
 * A message that failed and was sent again, from the member's other account.
 */
const tried: OutgoingMessage = {
  ...refused,
  id: "019a0000-0000-7000-8000-0000000000a3",
  connectedAccountId: personal.id,
  from: personal.email,
  to: ["hadi@example.com"],
  cc: [],
  subject: "Weekly update",
  failure: "gave-up",
  sentAgainAs: sent.id,
  outstanding: false,
};

// The Outbox's API as serve sets it: the lists its reads answer in turn,
// the last one repeating, or failing with outbox's status from the read
// failFrom names (counting from 0); the member's accounts; the copy
// Send Message Again saves for the message again names; and whether
// Dismiss Outgoing Message dismisses the message dismiss names, or is
// refused because it changed meanwhile, or dismisses it but loses the
// answer, or answers only once hold settles. A test sets list or one to
// answer the reads of the list, or of one message, in place of the above.

type OutboxApi = {
  lists: OutgoingMessage[][];
  reads: number;
  failFrom: number;
  outbox: number;
  accounts: ListedAccount[];
  again?: { id: string; copy: OutgoingMessage };
  dismiss?: OutboxDismiss;
  busy: number;
  list?: Answer;
  one?: Answer;
};
type Answer = () => Response | Promise<Response>;
type OutboxDismiss = { id: string; refused?: boolean; lost?: boolean; hold?: Promise<void> };
let api: OutboxApi;

/**
 * serve sets the Outbox's API: its list holds messages, then each of later
 * in turn; it fails with outbox from the read failFrom names (from the
 * first by default, when outbox is a failure); the member has accounts;
 * again, when given, is what sending a message again saves; dismiss,
 * when given, the message Dismiss dismisses or refuses; and the first busy
 * answers to either are a proxy's 502, which saves nothing.
 */
function serve({
  messages = [sent, refused, tried],
  later = [],
  accounts = [studio, personal],
  outbox = ok,
  failFrom = 0,
  again,
  dismiss,
  busy = 0,
}: {
  messages?: OutgoingMessage[];
  later?: OutgoingMessage[][];
  accounts?: ListedAccount[];
  outbox?: number;
  failFrom?: number;
  again?: { id: string; copy: OutgoingMessage };
  dismiss?: OutboxDismiss;
  busy?: number;
} = {}): void {
  api = { lists: [messages, ...later], reads: 0, failFrom, outbox, accounts, again, dismiss, busy };
}

/**
 * proxyBusy answers a proxy's 502 while api.busy lasts, using one up, and
 * returns undefined after.
 */
function proxyBusy(): Response | undefined {
  if (api.busy === 0) return undefined;
  api.busy--;
  return problem(badGateway);
}

/**
 * sentAgainAs returns message once sent again as copy, no longer
 * outstanding, as the API then says.
 */
function sentAgainAs(message: OutgoingMessage, copy: OutgoingMessage): OutgoingMessage {
  return { ...message, sentAgainAs: copy.id, outstanding: false };
}

/**
 * dismissed returns message once dismissed, no longer outstanding or
 * dismissible, as the API then says.
 */
function dismissed(message: OutgoingMessage): OutgoingMessage {
  return {
    ...message,
    dismissedAt: "2026-11-17T09:00:00Z",
    outstanding: false,
    allowedActions: message.allowedActions.filter((action) => action !== "dismiss"),
  };
}

/**
 * withOutbox adds the Outbox's routes, answered from api, to server.
 */
function withOutbox(server: Server): Server {
  server.on("GET", "/api/v0/outgoing-messages", () => {
    const read = api.reads++;
    if (api.list) return api.list();
    if (api.outbox !== ok && read >= api.failFrom) return internalProblem(api.outbox);
    return data({ messages: api.lists[Math.min(read, api.lists.length - 1)] });
  });
  server.on("POST", "/api/v0/outgoing-messages/{id}/send-again", ({ params }, earlier) => {
    const again = api.again;
    if (params.id !== again?.id) return earlier();
    const busy = proxyBusy();
    if (busy) return busy;
    // The copy joins the list, and the message points to it.
    const before = api.lists[Math.min(api.reads, api.lists.length - 1)];
    const after = before.map((one) => (one.id === again.id ? sentAgainAs(one, again.copy) : one));
    api.lists = [[again.copy, ...after]];
    api.reads = 0;
    return data(again.copy, created);
  });
  server.on("POST", "/api/v0/outgoing-messages/{id}/dismiss", async ({ params }, earlier) => {
    const dismiss = api.dismiss;
    if (params.id !== dismiss?.id) return earlier();
    const busy = proxyBusy();
    if (busy) return busy;
    if (dismiss.refused) {
      return problem(conflict, "/api/v0/problems/not-dismissible", {
        title: "Message not dismissible",
        detail: "",
      });
    }
    const before = api.lists[Math.min(api.reads, api.lists.length - 1)];
    api.lists = [before.map((one) => (one.id === dismiss.id ? dismissed(one) : one))];
    api.reads = 0;
    // Saved, but the answer never arrives whole.
    if (dismiss.lost) return internalProblem(internalError);
    const one = api.lists[0].find((message) => message.id === dismiss.id);
    await dismiss.hold;
    return data(one);
  });
  server.on("GET", "/api/v0/outgoing-messages/{id}", ({ params }) => {
    if (api.one) return api.one();
    const known = [...api.lists.flat(), ...(api.again ? [api.again.copy] : [])];
    const one = known.find((message) => message.id === params.id);
    return one ? data(one) : internalProblem(notFound);
  });
  return server;
}

/**
 * waitOutBusy waits for the write in flight to count the proxy's 502, then
 * moves clock past the wait before its repeat.
 */
async function waitOutBusy(client: QueryClient, clock: Clock): Promise<void> {
  await expect.poll(() => client.getMutationCache().getAll().at(-1)?.state.failureCount).toBe(1);
  await clock.advance(retryDelay(0, new ApiError("http", { status: badGateway })));
  expect(api.busy).toBe(0);
}

/**
 * internalProblem returns the API's internal-error answer with status.
 */
function internalProblem(status: number): Response {
  return problem(status, "/api/v0/problems/internal-error", { title: "", detail: "" });
}

/**
 * whenOpen returns an answer that waits until open runs.
 */
function whenOpen(answer: Answer): { answer: Answer; open: () => void } {
  const gate = held();
  return {
    answer: async () => {
      await gate.promise;
      return answer();
    },
    open: gate.resolve,
  };
}

/**
 * gone answers that the Outbox has no such message.
 */
function gone(): Response {
  return problem(notFound, "/api/v0/problems/outgoing-message-not-found");
}

/**
 * enterRow opens the row of the message with subject by keyboard.
 */
async function enterRow(subject: string): Promise<void> {
  const row = page.getByRole("row", { name: new RegExp(subject) });
  await expect.element(row).toBeVisible();
  row.element().focus();
  await userEvent.keyboard("{Enter}");
}

/**
 * titled returns the title of the reading pane that says name.
 */
function titled(name: string) {
  return page.getByRole("heading", { name });
}

/**
 * show renders the app at path, an Outbox address, through its real routes,
 * at the window's width, once adjust has changed its server. It returns the
 * router.
 */
async function show(
  path = "/mail/outbox",
  width = fullSize.width,
  adjust: (server: Server) => void = () => {},
) {
  await page.viewport(width, railSize.height);
  const server = withOutbox(mailApi([], api.accounts).server);
  adjust(server);
  const router = await appRouter(path, server);
  await render(<RouterProvider router={router} />);
  return router;
}

/**
 * openFailed opens the page of refused in a window width wide, when neither its
 * own read nor the list can bring it. The list's next read answers once list
 * opens, and tryAgain presses the reading pane's Try again by keyboard.
 */
async function openFailed(width: number) {
  serve({ outbox: internalError });
  api.one = () => internalProblem(internalError);
  await show(`/mail/outbox/${refused.id}`, width);
  await expect.element(titled(messageFailedTitle)).toHaveFocus();
  const list = whenOpen(() => data({ messages: [refused] }));
  api.list = list.answer;
  const tryAgain = async () => {
    // On a phone the state is the page's main, else a region beside the list.
    const state =
      width === phoneSize.width
        ? page.getByRole("main").last()
        : page.getByRole("region", { name: messageFailedTitle });
    state.getByRole("button", { name: "Try again" }).element().focus();
    await userEvent.keyboard("{Enter}");
  };
  return { list, tryAgain };
}

describe("OutboxPage", () => {
  it.each([phoneSize.width, fullSize.width])(
    "focuses the message's row on Back from it, at %i px",
    async (width) => {
      // Given
      serve();
      const router = await show("/mail/outbox", width);
      const row = page.getByRole("row", { name: /Q4 deck/ });
      await expect.element(row).toBeVisible();
      row.element().focus();
      await userEvent.keyboard("{Enter}");
      await expect.element(page.getByRole("heading", { name: "Q4 deck", level: 2 })).toHaveFocus();

      // When
      router.history.back();

      // Then
      await expect.element(row).toHaveFocus();
    },
  );

  it("lists each message by its recipients, subject, and status", async () => {
    serve();
    await show();

    await expect.element(page.getByRole("heading", { name: "Outbox", level: 1 })).toBeVisible();
    const list = page.getByRole("grid", { name: "Messages sent from amplop" });
    // Recipients by mail's rules for names: several by their address's name.
    await expect
      .element(list.getByRole("row", { name: /^To ana@example.com, Lunch, Sent, / }))
      .toBeVisible();
    await expect
      .element(list.getByRole("row", { name: /^To budi, citra, dewi, Q4 deck, Not sent/ }))
      .toBeVisible();
    await expect
      .element(list.getByText("· Gmail refused it. Edit and send it again."))
      .toBeVisible();
    // A message sent again asks nothing more, whatever its own status.
    await expect
      .element(list.getByRole("row", { name: /Weekly update, Tried again/ }))
      .toBeVisible();
    await expect.element(list.getByText("· You sent it again as a new message.")).toBeVisible();
    await expect.element(list.getByText(/amplop keeps up to 50 messages here/)).toBeVisible();
  });

  it("keeps an address left to right, and each of several recipients in its own direction", async () => {
    const arabic = { ...sent, id: "019a0000-0000-7000-8000-0000000000a4", to: ["نور@example.org"] };
    serve({ messages: [arabic, refused] });
    await show();

    const one = page.getByRole("row", { name: /نور@example.org/ });
    await expect.element(one.getByText("نور@example.org")).toHaveAttribute("dir", "ltr");
    const several = page.getByRole("row", { name: /Q4 deck/ });
    await expect.element(several.getByText("budi", { exact: true })).toBeVisible();
    expect(several.element().querySelectorAll("bdi").length).toBe(3);
  });

  it("names each row's account only while accounts mix", async () => {
    serve();
    await show();
    await expect.element(page.getByRole("row", { name: /Lunch, Sent, .*, Studio$/ })).toBeVisible();

    await cleanup();
    serve({ messages: [sent], accounts: [studio] });
    await show();
    await expect.element(page.getByRole("row", { name: /Lunch, Sent, [^,]+$/ })).toBeVisible();
  });

  it("shows the line that ends the list whole in a window 1024 px wide", async () => {
    // Given
    // More messages than the window holds.
    const messages = Array.from({ length: 15 }, (_, n) => ({
      ...sent,
      id: `019a0000-0000-7000-8000-0000000001${n + 10}`,
    }));
    serve({ messages });
    await show("/mail/outbox", 1024);
    const words = page.getByText(outboxEnd);
    await expect.element(words).toBeInTheDocument();
    const list = page.getByRole("grid");
    list.element().focus();

    // When
    await userEvent.keyboard("{End}");

    // Then
    await waitFor(() => expect(boxOf(words).bottom).toBeLessThanOrEqual(boxOf(list).bottom));
  });

  it("opens a message in the reading pane, its status above it", async () => {
    serve();
    await show();
    await expect.element(page.getByText(noMessageOpen)).toBeVisible();

    await userEvent.click(page.getByRole("row", { name: /Q4 deck/ }));

    await expect.element(page.getByRole("heading", { name: "Q4 deck", level: 2 })).toHaveFocus();
    await expect
      .element(page.getByRole("row", { name: /Q4 deck/ }))
      .toHaveAttribute("aria-current", "page");
    const status = page.getByRole("region", { name: "Status" });
    await expect.element(status.getByText("Not sent", { exact: true })).toBeVisible();
    // Gmail would refuse it again, so it is edited instead.
    await expect.element(status.getByRole("button", { name: "Edit and send" })).toBeVisible();
    await expect
      .element(status.getByRole("button", { name: "Send again" }))
      .not.toBeInTheDocument();
    // Already in the Outbox, so no link to it.
    await expect
      .element(status.getByRole("link", { name: "Open in Outbox" }))
      .not.toBeInTheDocument();
    await expect.element(page.getByText("The numbers changed.")).toBeVisible();
    await expect
      .element(page.getByText("to budi@example.com, citra@example.com, dewi@example.com"))
      .toBeVisible();
  });

  it("lists the messages not sent yet first, under their heading, then the done ones", async () => {
    // In the API's order: outstanding first.
    serve({ messages: [refused, sent, tried] });
    await show();

    const list = page.getByRole("grid", { name: "Messages sent from amplop" });
    const notSent = list.getByRole("rowgroup", { name: "Not sent yet" });
    const done = list.getByRole("rowgroup", { name: "Done" });
    await expect.element(notSent.getByRole("row", { name: /Q4 deck, Not sent/ })).toBeVisible();
    await expect.element(done.getByRole("row", { name: /Lunch, Sent/ })).toBeVisible();
    await expect
      .element(done.getByRole("row", { name: /Weekly update, Tried again/ }))
      .toBeVisible();
    expect(
      notSent
        .getByRole("row")
        .elements()
        .some((row) => /Lunch/.test(row.textContent)),
    ).toBe(false);
    expect(list.getByRole("rowgroup").elements()).toEqual([notSent.element(), done.element()]);
    await expect
      .element(
        list.getByText(
          "amplop keeps up to 50 messages here, dropping the oldest done ones first. What you send from Gmail itself is in Sent, not here.",
        ),
      )
      .toBeVisible();
  });

  it("shows a section's heading again when Home brings its first row back", async () => {
    // Given
    // 20: more rows than the window shows, so End scrolls the heading away.
    const messages = Array.from({ length: 20 }, (_, n) => ({
      ...refused,
      id: `019a0000-0000-7000-8000-${String(n + 1).padStart(12, "0")}`,
      subject: `Message ${n}`,
    }));
    serve({ messages });
    await show();
    const list = page.getByRole("grid", { name: "Messages sent from amplop" });
    const first = list.getByRole("row", { name: /Message 0,/ });
    await expect.element(first).toBeVisible();
    first.element().focus();
    // The first section's heading fills the room above its first row.
    const room = () => boxOf(first).top - boxOf(list).top;
    const heading = room();
    await userEvent.keyboard("{End}");
    await expect.element(list.getByRole("row", { name: /Message 19,/ })).toHaveFocus();

    // When
    await userEvent.keyboard("{Home}");

    // Then
    await expect.element(first).toHaveFocus();
    await expect.poll(room).toBe(heading);
  });

  it("leaves out a section with no messages, heading and all", async () => {
    serve({ messages: [sent, tried] });
    await show();

    const list = page.getByRole("grid", { name: "Messages sent from amplop" });
    // A section's own element has no box: the list places its rows.
    await expect.element(list.getByRole("rowgroup", { name: "Done" })).toBeInTheDocument();
    expect(list.getByRole("rowgroup", { name: "Not sent yet" }).elements()).toHaveLength(0);
    expect(list.getByText("Not sent yet").elements()).toHaveLength(0);
  });

  it("gives a section's heading more room at a larger text size", async () => {
    serve({ messages: [refused] });
    const list = page.getByRole("grid", { name: "Messages sent from amplop" });
    const row = list.getByRole("row", { name: /Q4 deck, Not sent/ });
    // The first section's heading fills the room above its first row.
    const room = () =>
      row.element().getBoundingClientRect().top - list.element().getBoundingClientRect().top;
    await show();
    await expect.element(row).toBeVisible();
    const usual = room();
    await cleanup();
    doubleTextSize();
    await show();
    await expect.element(row).toBeVisible();

    expect(room()).toBeGreaterThan(usual);
  });

  it("grows its rows with a text size changed while it is open", async () => {
    serve({ messages: [refused] });
    await show();
    const row = page.getByRole("row", { name: /Q4 deck, Not sent/ });
    await expect.element(row).toBeVisible();
    const usual = row.element().getBoundingClientRect().height;

    doubleTextSize();
    await expect.poll(() => row.element().getBoundingClientRect().height).toBeGreaterThan(usual);
  });

  it("moves a message to Done once it is sent, keeping it open", async () => {
    const sending: OutgoingMessage = {
      ...sent,
      status: "sending",
      sentAt: null,
      outstanding: true,
    };
    const clock = fakeClock();
    serve({ messages: [sending], later: [[sending], [sent]] });
    await show();
    const list = page.getByRole("grid", { name: "Messages sent from amplop" });
    await userEvent.click(
      list.getByRole("rowgroup", { name: "Not sent yet" }).getByRole("row", { name: /Lunch/ }),
    );
    // Open, its status read again, before the Outbox's next poll.
    const status = page.getByRole("region", { name: "Status" });
    await expect.element(status.getByText("Sending to ana@example.com...")).toBeVisible();
    await clock.advance(sendPollMs);

    await expect
      .element(
        list.getByRole("rowgroup", { name: "Done" }).getByRole("row", { name: /Lunch, Sent/ }),
      )
      .toBeVisible();
    expect(list.getByRole("rowgroup", { name: "Not sent yet" }).elements()).toHaveLength(0);
    await expect.element(status.getByText("Sent to ana@example.com")).toBeVisible();
  });

  it("keeps keyboard focus on a row as it moves to Done", async () => {
    const sending: OutgoingMessage = {
      ...sent,
      status: "sending",
      sentAt: null,
      outstanding: true,
    };
    const clock = fakeClock();
    serve({
      messages: [sending, tried],
      later: [
        [sending, tried],
        [sending, tried],
        [sent, tried],
      ],
    });
    const router = await show();
    const list = page.getByRole("grid", { name: "Messages sent from amplop" });
    await expect
      .element(
        list.getByRole("rowgroup", { name: "Not sent yet" }).getByRole("row", { name: /Lunch/ }),
      )
      .toBeVisible();
    list.getByRole("row", { name: /Lunch/ }).element().focus();
    const client = router.options.context.queryClient;
    // poll moves the clock one send poll on, to the Outbox's read number
    // read, and waits for its answer: the next poll would otherwise join
    // the read still running.
    const poll = async (read: number) => {
      await clock.advance(sendPollMs);
      expect(api.reads).toBe(read);
      await expect.poll(() => client.isFetching()).toBe(0);
    };
    // The third poll's read says it was sent.
    await poll(2);
    await poll(3);
    await poll(4);

    await expect
      .element(
        list.getByRole("rowgroup", { name: "Done" }).getByRole("row", { name: /Lunch, Sent/ }),
      )
      .toHaveFocus();
  });

  it("shows a message's status in place as it opens, and raises it only once it changes", async () => {
    const sending: OutgoingMessage = {
      ...sent,
      status: "sending",
      sentAt: null,
      outstanding: true,
    };
    const clock = fakeClock();
    serve({ messages: [sending], later: [[sending], [sent]] });
    await show();
    await userEvent.click(page.getByRole("row", { name: /Lunch/ }));

    const status = page.getByRole("region", { name: "Status" });
    await expect.element(status.getByText("Sending to ana@example.com...")).toBeVisible();
    // The computed name outlasts the entrance itself.
    const shown = status.getByRole("status").element().firstElementChild;
    expect(shown).toHaveStyle("animation-name: none");
    // The Outbox, read again while it sends, says Gmail took it.
    await clock.advance(sendPollMs);
    await expect.element(status.getByText("Sent to ana@example.com")).toBeVisible();
    expect(status.getByRole("status").element().firstElementChild).not.toHaveStyle(
      "animation-name: none",
    );
  });

  it("opens one message in place of another, and Send again's copy in its place", async () => {
    const gaveUp: OutgoingMessage = {
      ...refused,
      id: "019a0000-0000-7000-8000-0000000000a5",
      to: ["eko@example.com"],
      cc: [],
      subject: "Invoice",
      failure: "gave-up",
    };
    const copy: OutgoingMessage = {
      ...sent,
      id: "019a0000-0000-7000-8000-0000000000a6",
      subject: "Invoice",
    };
    serve({ messages: [sent, gaveUp], again: { id: gaveUp.id, copy } });
    const router = await show();

    await userEvent.click(page.getByRole("row", { name: /Lunch/ }));
    await userEvent.click(page.getByRole("row", { name: /Invoice/ }));
    await userEvent.click(
      page.getByRole("region", { name: "Status" }).getByRole("button", { name: "Send again" }),
    );

    await expect.element(page.getByText("Sent to ana@example.com")).toBeVisible();
    expect(router.state.location.pathname).toBe(`/mail/outbox/${copy.id}`);
    await expect.element(page.getByRole("row", { name: /Invoice, Tried again/ })).toBeVisible();
    // Each opened in the place of the one before, so one step back is the list.
    router.history.back();
    await expect.element(page.getByText(noMessageOpen)).toBeVisible();
    expect(router.state.location.pathname).toBe("/mail/outbox");
  });

  it("sends a message that may have gone out only once the member says so", async () => {
    // Given
    const unconfirmed: OutgoingMessage = {
      ...refused,
      id: "019a0000-0000-7000-8000-0000000000a5",
      subject: "Invoice",
      status: "unknown",
      failure: null,
    };
    const copy: OutgoingMessage = {
      ...sent,
      id: "019a0000-0000-7000-8000-0000000000a6",
      subject: "Invoice",
    };
    serve({ messages: [unconfirmed], again: { id: unconfirmed.id, copy } });
    let server: Server | undefined;
    const router = await show(`/mail/outbox/${unconfirmed.id}`, fullSize.width, (served) => {
      server = served;
    });
    const status = page.getByRole("region", { name: "Status" });
    await userEvent.click(status.getByRole("button", { name: "Send again" }));
    const question = page.getByRole("alertdialog", { name: "Send this message again?" });
    await expect.element(question).toBeVisible();
    expect(server?.requests.filter(({ method }) => method === "POST")).toHaveLength(0);

    // When
    await userEvent.click(question.getByRole("button", { name: "Send again" }));

    // Then
    await expect.element(page.getByText("Sent to ana@example.com")).toBeVisible();
    expect(router.state.location.pathname).toBe(`/mail/outbox/${copy.id}`);
  });

  it("goes back to the list from the last of two messages opened at once", async () => {
    // Given
    serve();
    const router = await show();
    const first = page.getByRole("row", { name: /Lunch/ });
    const second = page.getByRole("row", { name: /Q4 deck/ });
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
    await expect.poll(() => router.state.location.pathname).toBe("/mail/outbox");
  });

  it("dismisses a message: Done holds it as Dismissed, its ways on stay, focus goes to its status", async () => {
    const dismissible: OutgoingMessage = { ...refused, allowedActions: ["send-again", "dismiss"] };
    serve({ messages: [sent, dismissible], dismiss: { id: dismissible.id } });
    await show();
    const list = page.getByRole("grid", { name: "Messages sent from amplop" });
    await userEvent.click(list.getByRole("row", { name: /Q4 deck/ }));
    const status = page.getByRole("region", { name: "Status" });

    await userEvent.click(status.getByRole("button", { name: "Dismiss" }));

    await expect
      .element(
        list
          .getByRole("rowgroup", { name: "Done" })
          .getByRole("row", { name: /Q4 deck, Dismissed/ }),
      )
      .toBeVisible();
    await expect.element(list.getByText("· It wasn't sent.")).toBeVisible();
    expect(list.getByRole("rowgroup", { name: "Not sent yet" }).elements()).toHaveLength(0);
    await expect.element(status).toHaveFocus();
    await expect.element(status.getByText("Dismissed", { exact: true })).toBeVisible();
    await expect
      .element(status.getByText(/You dismissed it, so the Outbox no longer counts it\.$/))
      .toBeVisible();
    // It can still be edited and sent; it can't be dismissed twice.
    await expect.element(status.getByRole("button", { name: "Edit and send" })).toBeVisible();
    await expect.element(status.getByRole("button", { name: "Dismiss" })).not.toBeInTheDocument();
  });

  // A proxy's 502 saved nothing, and a repeat returns the first copy.
  it("repeats Send again by itself after a proxy's busy answer", async () => {
    const gaveUp: OutgoingMessage = {
      ...refused,
      id: "019a0000-0000-7000-8000-0000000000a5",
      to: ["eko@example.com"],
      cc: [],
      subject: "Invoice",
      failure: "gave-up",
    };
    const copy: OutgoingMessage = {
      ...sent,
      id: "019a0000-0000-7000-8000-0000000000a6",
      subject: "Invoice",
    };
    const clock = fakeClock();
    serve({ messages: [sent, gaveUp], again: { id: gaveUp.id, copy }, busy: 1 });
    const router = await show();
    await userEvent.click(page.getByRole("row", { name: /Invoice/ }));

    await userEvent.click(
      page.getByRole("region", { name: "Status" }).getByRole("button", { name: "Send again" }),
    );
    await waitOutBusy(router.options.context.queryClient, clock);

    await expect.element(page.getByText("Sent to ana@example.com")).toBeVisible();
  });

  // A proxy's 502 saved nothing, and a repeat returns the message unchanged.
  it("repeats Dismiss by itself after a proxy's busy answer", async () => {
    const dismissible: OutgoingMessage = { ...refused, allowedActions: ["send-again", "dismiss"] };
    const clock = fakeClock();
    serve({ messages: [sent, dismissible], dismiss: { id: dismissible.id }, busy: 1 });
    const router = await show();
    await userEvent.click(page.getByRole("row", { name: /Q4 deck/ }));
    const status = page.getByRole("region", { name: "Status" });

    await userEvent.click(status.getByRole("button", { name: "Dismiss" }));
    await waitOutBusy(router.options.context.queryClient, clock);

    await expect.element(status.getByText("Dismissed", { exact: true })).toBeVisible();
  });

  it("offers Dismiss only where the API lists it", async () => {
    serve({ messages: [sent, refused] });
    await show();

    await userEvent.click(page.getByRole("row", { name: /Q4 deck/ }));

    const status = page.getByRole("region", { name: "Status" });
    await expect.element(status.getByRole("button", { name: "Edit and send" })).toBeVisible();
    await expect.element(status.getByRole("button", { name: "Dismiss" })).not.toBeInTheDocument();
  });

  it("says why Dismiss was refused", async () => {
    const dismissible: OutgoingMessage = { ...refused, allowedActions: ["send-again", "dismiss"] };
    serve({ messages: [dismissible], dismiss: { id: dismissible.id, refused: true } });
    await show();
    await userEvent.click(page.getByRole("row", { name: /Q4 deck/ }));

    await userEvent.click(
      page.getByRole("region", { name: "Status" }).getByRole("button", { name: "Dismiss" }),
    );

    await expect
      .element(page.getByRole("alert"))
      .toHaveTextContent("This message can't be dismissed: its status has changed.");
  });

  describe.each([
    { button: "Send again", path: "/api/v0/outgoing-messages/{id}/send-again" },
    { button: "Dismiss", path: "/api/v0/outgoing-messages/{id}/dismiss" },
  ] as const)("$button, when it fails,", ({ button, path }) => {
    it.each([
      {
        what: "a code for a fault",
        answer: () => problem(500, "/api/v0/problems/internal-error"),
        codes: 1,
      },
      {
        what: "no code for a refusal, which says itself what to do",
        answer: () => problem(429, "/api/v0/problems/too-many-requests", { retryAfter: 600 }),
        codes: 0,
      },
    ])("shows $what", async ({ answer, codes }) => {
      // Given
      const message: OutgoingMessage = {
        ...refused,
        failure: "gave-up",
        allowedActions: ["send-again", "dismiss"],
      };
      serve({ messages: [message] });
      await show(undefined, undefined, (server) =>
        server.on("POST", path, () => {
          const failed = answer();
          failed.headers.set("X-Request-ID", "req-7");
          return failed;
        }),
      );
      await userEvent.click(page.getByRole("row", { name: /Q4 deck/ }));
      const status = page.getByRole("region", { name: "Status" });

      // When
      await userEvent.click(status.getByRole("button", { name: button }));

      // Then
      await expect.element(status.getByRole("alert")).toBeVisible();
      expect(status.getByText(/^Code for reporting this problem/).elements()).toHaveLength(codes);
    });
  });

  it("gives focus to the status when a refused Dismiss takes its button away", async () => {
    // Given
    const dismissible: OutgoingMessage = { ...refused, allowedActions: ["send-again", "dismiss"] };
    const dismiss = { id: dismissible.id, refused: true };
    serve({ messages: [dismissible], dismiss });
    await show();
    await userEvent.click(page.getByRole("row", { name: /Q4 deck/ }));
    const status = page.getByRole("region", { name: "Status" });
    const button = status.getByRole("button", { name: "Dismiss" });
    await expect.element(button).toBeVisible();
    // The message changed meanwhile, e.g. in another tab.
    serve({ messages: [refused], dismiss });

    // When
    button.element().focus();
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(button).not.toBeInTheDocument();
    await expect.element(status).toHaveFocus();
  });

  it("says nothing of a lost Dismiss answer once the reread shows it dismissed", async () => {
    const dismissible: OutgoingMessage = { ...refused, allowedActions: ["send-again", "dismiss"] };
    serve({ messages: [dismissible], dismiss: { id: dismissible.id, lost: true } });
    await show();
    await userEvent.click(page.getByRole("row", { name: /Q4 deck/ }));
    const status = page.getByRole("region", { name: "Status" });

    await userEvent.click(status.getByRole("button", { name: "Dismiss" }));

    await expect.element(status.getByText("Dismissed", { exact: true })).toBeVisible();
    await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
  });

  it("says Dismiss is working, and leaves focus where the member moved it meanwhile", async () => {
    const dismissible: OutgoingMessage = { ...refused, allowedActions: ["send-again", "dismiss"] };
    const gate: { open?: () => void } = {};
    const hold = new Promise<void>((resolve) => (gate.open = resolve));
    serve({ messages: [sent, dismissible], dismiss: { id: dismissible.id, hold } });
    await show();
    const row = page.getByRole("row", { name: /Q4 deck/ });
    await userEvent.click(row);
    const status = page.getByRole("region", { name: "Status" });

    await userEvent.click(status.getByRole("button", { name: "Dismiss" }));
    await expect.element(status.getByRole("button", { name: "Dismissing..." })).toBeInTheDocument();
    // Back to Edit and send while Dismiss waits.
    await userEvent.keyboard("{Shift>}{Tab}{/Shift}");
    const edit = status.getByRole("button", { name: "Edit and send" });
    await expect.element(edit).toHaveFocus();
    gate.open?.();

    await expect.element(status.getByText("Dismissed", { exact: true })).toBeVisible();
    await expect.element(edit).toHaveFocus();
  });

  it("says a reread failed above an empty Outbox too", async () => {
    serve({ messages: [], outbox: internalError, failFrom: 1 });
    const router = await show();
    await expect.element(page.getByText("Nothing sent from amplop yet")).toBeVisible();

    await router.options.context.queryClient.invalidateQueries({
      queryKey: getListOutgoingMessagesQueryKey(),
    });
    await expect.element(page.getByText(/^Could not reload your messages/)).toBeVisible();
    await expect.element(page.getByText("Nothing sent from amplop yet")).toBeVisible();
  });

  it("says when nothing was sent from amplop yet", async () => {
    serve({ messages: [] });
    await show();
    await expect.element(page.getByText("Nothing sent from amplop yet")).toBeVisible();
  });

  it("says when the list can't be read, with Try again", async () => {
    serve({ outbox: internalError });
    await show();
    await expect.element(page.getByText(/^Could not load your messages\./)).toBeVisible();
    serve();
    await userEvent.click(page.getByRole("button", { name: "Try again" }));
    await expect.element(page.getByRole("row", { name: /Lunch/ })).toBeVisible();
  });

  it("focuses the page's title once Try again finds no messages", async () => {
    // Given
    serve({ outbox: internalError });
    await show();
    const retry = page.getByRole("button", { name: "Try again" });
    await expect.element(retry).toBeVisible();
    serve({ messages: [] });

    // When
    retry.element().focus();
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(retry).not.toBeInTheDocument();
    await expect.element(page.getByRole("heading", { name: "Outbox", level: 1 })).toHaveFocus();
  });

  it("focuses the list once Try again has refreshed it", async () => {
    // Given
    serve({ outbox: internalError, failFrom: 1 });
    const router = await show();
    await expect.element(page.getByRole("row", { name: /Q4 deck/ })).toBeVisible();
    await router.options.context.queryClient.invalidateQueries({
      queryKey: getListOutgoingMessagesQueryKey(),
    });
    const retry = page.getByRole("button", { name: "Try again" });
    await expect.element(retry).toBeVisible();
    serve();

    // When
    retry.element().focus();
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(retry).not.toBeInTheDocument();
    await expect.element(page.getByRole("row", { name: /Q4 deck/ })).toHaveFocus();
  });

  describe.each([phoneSize.width, fullSize.width])("a message open at %i px", (width) => {
    it("has its title and focus at once", async () => {
      // Given
      serve();
      const text = whenOpen(() => data(refused));
      api.one = text.answer;
      const router = await show("/mail/outbox", width);
      // The code of the message's page, which the router would show its own
      // "Loading..." for.
      await router.loadRouteChunk(router.routesById["/_app/_mail/mail/outbox/$id"]);
      const row = page.getByRole("row", { name: /Q4 deck/ });
      await expect.element(row).toBeVisible();
      row.element().focus();
      const focused = focusMoves();

      // When
      await userEvent.keyboard("{Enter}");

      // Then
      const title = titled("Q4 deck");
      await expect.element(title).toHaveFocus();
      await expect.element(page.getByText("Loading message...")).toBeInTheDocument();
      await expect.element(page.getByRole("button", { name: "Edit and send" })).toBeDisabled();
      expect(focused).toEqual([title.element()]);
      text.open();
    });

    it("keeps its title and focus as its text comes", async () => {
      // Given
      serve();
      const text = whenOpen(() => data(refused));
      api.one = text.answer;
      await show("/mail/outbox", width);
      await enterRow("Q4 deck");
      await expect.element(titled("Q4 deck")).toHaveFocus();
      const focused = focusMoves();

      // When
      text.open();

      // Then
      await expect.element(page.getByRole("button", { name: "Edit and send" })).toBeEnabled();
      await expect.element(page.getByText("The numbers changed.")).toBeVisible();
      await expect.element(titled("Q4 deck")).toHaveFocus();
      expect(focused).toEqual([]);
    });

    it("keeps its title when its text can't be read, focused again once Try again has read it", async () => {
      // Given
      serve();
      api.one = () => internalProblem(internalError);
      await show("/mail/outbox", width);
      await enterRow("Q4 deck");
      const again = page.getByRole("button", { name: "Try again" });
      await expect.element(again).toBeVisible();
      await expect.element(titled("Q4 deck")).toHaveFocus();
      api.one = undefined;

      // When
      again.element().focus();
      await userEvent.keyboard("{Enter}");

      // Then
      await expect.element(page.getByText("The numbers changed.")).toBeVisible();
      await expect.element(titled("Q4 deck")).toHaveFocus();
    });

    it("says that Try again reads its text", async () => {
      // Given
      serve();
      api.one = () => internalProblem(internalError);
      await show("/mail/outbox", width);
      await enterRow("Q4 deck");
      const again = page.getByRole("button", { name: "Try again" });
      await expect.element(again).toBeVisible();
      const text = whenOpen(() => data(refused));
      api.one = text.answer;

      // When
      again.element().focus();
      await userEvent.keyboard("{Enter}");

      // Then
      await expect.element(page.getByRole("button", { name: "Trying again..." })).toHaveFocus();
      text.open();
    });

    it("gives way to a focused title that says it is gone", async () => {
      // Given
      serve();
      const text = whenOpen(gone);
      api.one = text.answer;
      await show("/mail/outbox", width);
      await enterRow("Q4 deck");
      await expect.element(titled("Q4 deck")).toHaveFocus();

      // When
      text.open();

      // Then
      await expect.element(titled(messageGoneTitle)).toHaveFocus();
    });

    it("says under a focused title why it can't be read when the list doesn't hold it", async () => {
      // Given
      serve({ messages: [] });
      api.one = () => internalProblem(internalError);
      await show(`/mail/outbox/${refused.id}`, width);
      await expect.element(titled(messageFailedTitle)).toHaveFocus();
      api.one = () => data(refused);

      // When
      page.getByRole("button", { name: "Try again" }).element().focus();
      await userEvent.keyboard("{Enter}");

      // Then
      await expect.element(titled("Q4 deck")).toHaveFocus();
    });

    it("only loads while its own read can still bring it, though the list can't be read", async () => {
      // Given
      serve({ outbox: internalError });
      const text = whenOpen(() => data(refused));
      api.one = text.answer;

      // When
      await show(`/mail/outbox/${refused.id}`, width);

      // Then
      await expect.element(page.getByText(/^Could not load your messages\./)).toBeInTheDocument();
      await expect.element(page.getByText("Loading...", { exact: true })).toBeInTheDocument();
      await expect.element(titled(messageFailedTitle)).not.toBeInTheDocument();
      text.open();
    });

    it("has its title and focus once its own read brings it, though the list can't be read", async () => {
      // Given
      serve({ outbox: internalError });
      const text = whenOpen(() => data(refused));
      api.one = text.answer;
      await show(`/mail/outbox/${refused.id}`, width);
      await expect.element(page.getByText(/^Could not load your messages\./)).toBeInTheDocument();

      // When
      text.open();

      // Then
      await expect.element(titled("Q4 deck")).toHaveFocus();
    });

    it("only loads while the list can still bring it, though its own read failed", async () => {
      // Given
      serve();
      const list = whenOpen(() => data({ messages: [refused] }));
      api.list = list.answer;
      api.one = () => internalProblem(internalError);

      // When
      const router = await show(`/mail/outbox/${refused.id}`, width);

      // Then
      const { queryClient } = router.options.context;
      const own = getGetOutgoingMessageQueryKey(refused.id);
      await expect.poll(() => queryClient.getQueryState(own)?.status).toBe("error");
      await expect.element(page.getByText("Loading...", { exact: true })).toBeInTheDocument();
      await expect.element(titled(messageFailedTitle)).not.toBeInTheDocument();
      list.open();
    });

    it("has its title and focus once the list brings it, though its own read failed", async () => {
      // Given
      serve();
      const list = whenOpen(() => data({ messages: [refused] }));
      api.list = list.answer;
      api.one = () => internalProblem(internalError);
      await show(`/mail/outbox/${refused.id}`, width);
      await expect.element(page.getByText("Loading...", { exact: true })).toBeInTheDocument();

      // When
      list.open();

      // Then
      await expect.element(titled("Q4 deck")).toHaveFocus();
    });

    it("says that Try again reads it and the list again", async () => {
      // Given
      const { list, tryAgain } = await openFailed(width);

      // When
      await tryAgain();

      // Then
      await expect
        .element(page.getByRole("button", { name: "Trying again..." }).last())
        .toHaveFocus();
      list.open();
    });

    it("comes from the list that Try again reads again", async () => {
      // Given
      const { list, tryAgain } = await openFailed(width);
      await tryAgain();
      await expect
        .element(page.getByRole("button", { name: "Trying again..." }).last())
        .toHaveFocus();

      // When
      list.open();

      // Then
      await expect.element(titled("Q4 deck")).toHaveFocus();
    });

    it("gives way to a focused title that says it is gone also once its text was read", async () => {
      // Given
      serve();
      const router = await show("/mail/outbox", width);
      await enterRow("Q4 deck");
      await expect.element(page.getByText("The numbers changed.")).toBeVisible();
      api.one = gone;
      api.list = () => data({ messages: [] });

      // When
      await router.options.context.queryClient.invalidateQueries({
        queryKey: getListOutgoingMessagesQueryKey(),
      });

      // Then
      await expect.element(titled(messageGoneTitle)).toHaveFocus();
    });

    it("gives focus to Loading... as the list drops it before its text comes", async () => {
      // Given
      serve();
      const text = whenOpen(() => data(refused));
      api.one = text.answer;
      const router = await show("/mail/outbox", width);
      await enterRow("Q4 deck");
      await expect.element(titled("Q4 deck")).toHaveFocus();
      api.list = () => data({ messages: [] });

      // When
      await router.options.context.queryClient.invalidateQueries({
        queryKey: getListOutgoingMessagesQueryKey(),
      });

      // Then
      await expect.element(page.getByText("Loading...", { exact: true })).toHaveFocus();
      text.open();
    });

    it("has focus again once its text comes after the list dropped it", async () => {
      // Given
      serve();
      const text = whenOpen(() => data(refused));
      api.one = text.answer;
      const router = await show("/mail/outbox", width);
      await enterRow("Q4 deck");
      await expect.element(titled("Q4 deck")).toHaveFocus();
      api.list = () => data({ messages: [] });
      await router.options.context.queryClient.invalidateQueries({
        queryKey: getListOutgoingMessagesQueryKey(),
      });
      await expect.element(page.getByText("Loading...", { exact: true })).toHaveFocus();

      // When
      text.open();

      // Then
      await expect.element(titled("Q4 deck")).toHaveFocus();
    });

    it("gives focus to the title of the copy Send again saved, before any read of it", async () => {
      // Given
      const copy: OutgoingMessage = {
        ...sent,
        id: "019a0000-0000-7000-8000-0000000000a6",
        subject: "Q4 deck",
      };
      const gaveUp: OutgoingMessage = { ...refused, failure: "gave-up" };
      serve({ messages: [gaveUp], again: { id: gaveUp.id, copy } });
      await show("/mail/outbox", width);
      await enterRow("Q4 deck");
      const again = page.getByRole("button", { name: "Send again" });
      await expect.element(again).toBeVisible();
      const never = whenOpen(gone).answer;
      api.list = never;
      api.one = never;

      // When
      again.element().focus();
      await userEvent.keyboard("{Enter}");

      // Then
      await expect.element(page.getByText("Sent to ana@example.com")).toBeVisible();
      await expect.element(titled("Q4 deck")).toHaveFocus();
    });
  });

  it("offers Send again and Dismiss before the message's text is there", async () => {
    // Given
    const gaveUp: OutgoingMessage = {
      ...refused,
      failure: "gave-up",
      allowedActions: ["send-again", "dismiss"],
    };
    serve({ messages: [gaveUp] });
    api.one = whenOpen(gone).answer;
    await show();

    // When
    await enterRow("Q4 deck");

    // Then
    await expect.element(page.getByText("Loading message...")).toBeInTheDocument();
    await expect.element(page.getByRole("button", { name: "Send again" })).toBeEnabled();
    await expect.element(page.getByRole("button", { name: "Dismiss" })).toBeEnabled();
  });

  it("hides Loading... at first for a message the list doesn't hold", async () => {
    // Given
    serve({ messages: [] });
    let reads = 0;
    const text = whenOpen(() => data(refused));
    api.one = () => {
      reads++;
      return text.answer();
    };

    // When
    await show(`/mail/outbox/${refused.id}`);

    // Then
    await expect.poll(() => reads).toBe(1);
    const loading = page.getByText("Loading...", { exact: true });
    await expect.element(loading).toBeInTheDocument();
    const [hide] = loading.element().getAnimations();
    expect(Number(hide?.effect?.getTiming().delay)).toBeGreaterThan(0);
  });

  it("offers the Outbox for an address that is no message's", async () => {
    // Given
    serve();
    await show("/mail/outbox/not-a-message", phoneSize.width);

    // When
    await userEvent.click(page.getByRole("link", { name: "Open Outbox" }));

    // Then
    await expect.element(page.getByRole("row", { name: /Q4 deck/ })).toBeVisible();
  });

  it("says a message's status may be old once its own reread fails", async () => {
    // Given: a message the list doesn't hold, so its own read is polled.
    const clock = fakeClock();
    serve({ messages: [] });
    api.one = () => data({ ...refused, status: "sending", failure: null });
    await show(`/mail/outbox/${refused.id}`);
    await expect.element(titled("Q4 deck")).toBeVisible();
    await clock.advance(0);

    // When
    api.one = () => internalProblem(internalError);
    await clock.advance(sendPollMs);

    // Then
    await expect.element(page.getByText(new RegExp(messageStatusStale))).toBeVisible();
  });

  it("says a message's status may be old once the list's reread fails, its text unread too", async () => {
    // Given
    const clock = fakeClock();
    serve({ messages: [{ ...refused, status: "sending", failure: null }] });
    api.one = () => internalProblem(internalError);
    await show();
    await enterRow("Q4 deck");
    await expect.element(page.getByText(/Could not load this message/)).toBeVisible();
    await expect.element(page.getByText(new RegExp(messageStatusStale))).not.toBeInTheDocument();

    // When
    api.list = () => internalProblem(internalError);
    await clock.advance(sendPollMs);

    // Then
    await expect.element(page.getByText(new RegExp(messageStatusStale))).toBeVisible();
    await expect.element(page.getByText(/Could not load this message/)).toBeVisible();
  });

  it.each([
    ["the message comes", () => data(refused), "Q4 deck"],
    ["the message is found gone", gone, messageGoneTitle],
  ])("leaves the caret in a message being written as %s", async (_, answer, title) => {
    // Given
    serve({ messages: [] });
    const text = whenOpen(answer);
    api.one = text.answer;
    await show(`/mail/outbox/${refused.id}`);
    await userEvent.click(page.getByRole("button", { name: "Compose" }));
    const subject = page.getByRole("textbox", { name: "Subject" });
    await userEvent.click(subject);

    // When
    text.open();

    // Then
    await expect.element(titled(title)).toBeVisible();
    await expect.element(subject).toHaveFocus();
  });

  describe("on a phone", () => {
    it("opens a message in place of the list, and Back returns to it", async () => {
      serve();
      const router = await show("/mail/outbox", phoneSize.width);
      await userEvent.click(page.getByRole("row", { name: /Q4 deck/ }));

      await expect.element(page.getByRole("heading", { name: "Q4 deck", level: 2 })).toBeVisible();
      await expect.element(page.getByRole("grid")).not.toBeInTheDocument();
      await userEvent.click(page.getByRole("button", { name: "Back to list" }));

      await expect.element(page.getByRole("row", { name: /Q4 deck/ })).toBeVisible();
      // Back went back through history: the row added the message's entry.
      expect(router.history.canGoBack()).toBe(false);
    });

    it("keeps Back while a message loads, and once it can't be read", async () => {
      // Given
      serve({ messages: [sent] });
      const text = whenOpen(() => internalProblem(internalError));
      api.one = text.answer;
      const router = await show(`/mail/outbox/${refused.id}`, phoneSize.width);
      const back = page.getByRole("button", { name: "Back to list" });
      await expect.element(page.getByText("Loading...", { exact: true })).toBeInTheDocument();
      await expect.element(back).toBeVisible();
      text.open();
      await expect.element(titled(messageFailedTitle)).toBeVisible();

      // When
      await userEvent.click(back);

      // Then
      await expect.element(page.getByRole("row", { name: /Lunch/ })).toBeVisible();
      expect(router.state.location.pathname).toBe("/mail/outbox");
    });

    it("keeps Back for an address that is no message's", async () => {
      serve();
      await show("/mail/outbox/not-a-message", phoneSize.width);

      await expect.element(titled(messageGoneTitle)).toBeVisible();
      await userEvent.click(page.getByRole("button", { name: "Back to list" }));
      await expect.element(page.getByRole("row", { name: /Q4 deck/ })).toBeVisible();
    });

    it("goes to the Outbox from a message opened from elsewhere", async () => {
      serve();
      const router = await show(`/mail/outbox/${refused.id}`, phoneSize.width);
      await userEvent.click(page.getByRole("button", { name: "Back to list" }));

      await expect.element(page.getByRole("row", { name: /Q4 deck/ })).toBeVisible();
      expect(router.state.location.pathname).toBe("/mail/outbox");
    });
  });
});
