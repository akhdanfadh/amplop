import { http } from "msw";
import type {
  OutgoingMessage,
  OutgoingMessageSummary,
  ResponseOutgoingMessage,
  ResponseOutgoingMessages,
} from "@/api/generated/model";
import { NewOutgoingMessage } from "@/api/generated/model/newOutgoingMessage.zod";
import { NewReply } from "@/api/generated/model/newReply.zod";
import { api, invalid, json, messageNotFound, notFound, problem, readBody, type Answer } from "./respond";
import { owner } from "./seed";
import { accountOf, accounts, addMessage, findMessage, type Account, type Message } from "./store";

// The Outgoing Messages operations: a message sent or replied from
// amplop waits, sends, and lands in its account's Sent, all in this tab.
// Nothing leaves the browser.

// How long a message waits, then sends, as amplop's background job and
// Gmail would take.
const waitingMs = 1_000;
const sendingMs = 1_500;

// Outgoing is one message sent from amplop, with what it becomes in the
// mail once Gmail takes it.
type Outgoing = {
  message: OutgoingMessage;
  key: string;
  request: string;
  // The conversation it lands in: the answered one's for a reply from the
  // same account, else a new one.
  conversationId: string;
  answers: string | null;
  delivered: boolean;
};

const outbox: Outgoing[] = [];

// settle moves each message on to the status its age gives it, and files
// a sent one in the mail: in its account's Sent, and in the inbox of any
// of the member's accounts it was sent to. Every read calls it first, so
// lists and counts show what the time says.
export function settle(now = Date.now()): void {
  for (const entry of outbox) {
    const age = now - Date.parse(entry.message.createdAt);
    const m = entry.message;
    if (m.status === "sent") continue;
    if (age < waitingMs) continue;
    if (age < waitingMs + sendingMs) {
      m.status = "sending";
      continue;
    }
    const sentAt = Date.parse(m.createdAt) + waitingMs + sendingMs;
    Object.assign(m, {
      status: "sent",
      outstanding: false,
      sentAt: new Date(sentAt).toISOString(),
    });
    deliver(entry, sentAt);
  }
}

// deliver files a sent message in the mail at sentAt.
function deliver(entry: Outgoing, sentAt: number): void {
  if (entry.delivered) return;
  entry.delivered = true;
  const m = entry.message;
  const from = accountOf(m.connectedAccountId)!;
  const recipients = new Set([...m.to, ...m.cc, ...m.bcc].map((a) => a.toLowerCase()));
  const base = {
    date: sentAt,
    from: [{ name: owner, address: m.from }],
    to: m.to.map(asAddress),
    cc: m.cc.map(asAddress),
    subject: m.subject,
    text: m.body,
    bodyPartId: "0",
    parts: [],
    spam: false,
    trash: false,
    starred: false,
  };
  // Gmail files a message sent to its own account once, in Sent and the
  // inbox together.
  const toSelf = recipients.has(from.email.toLowerCase());
  addMessage({
    ...base,
    id: crypto.randomUUID(),
    conversationId: entry.conversationId,
    accountId: from.id,
    answers: entry.answers,
    inbox: toSelf,
    sent: true,
    unread: toSelf,
    labels: new Set(),
  });
  for (const other of accounts) {
    if (other.id === from.id || !recipients.has(other.email.toLowerCase())) continue;
    addMessage({
      ...base,
      id: crypto.randomUUID(),
      conversationId: crypto.randomUUID(),
      accountId: other.id,
      answers: null,
      inbox: true,
      sent: false,
      unread: true,
      labels: new Set(),
    } satisfies Message);
  }
}

// asAddress returns an address as the mail lists it: with Alex's name for
// one of the member's own addresses, and no name for anyone else's.
function asAddress(address: string): { name: string; address: string } {
  const own = accounts.some((a) => a.email.toLowerCase() === address.toLowerCase());
  return { name: own ? owner : "", address };
}

// summary returns a message without its body, as the Outbox lists it.
// oxlint-disable-next-line eslint/no-unused-vars -- the body is what it leaves out.
function summary({ body, ...rest }: OutgoingMessage): OutgoingMessageSummary {
  return rest;
}

// The Idempotency-Key header without its quotes.
function keyOf(request: Request): string {
  return (request.headers.get("Idempotency-Key") ?? "").replace(/^"|"$/g, "");
}

// save answers Send Message and Reply to Message: it saves the message
// as waiting, or returns the one saved under the same key and request.
function save(
  request: Request,
  sending: {
    account: Account;
    to: string[];
    cc: string[];
    bcc: string[];
    subject: string;
    body: string;
  },
  thread: { conversationId: string; answers: string | null; reply: boolean },
  requestText: string,
): Answer {
  const key = keyOf(request);
  const earlier = outbox.find((entry) => entry.key === key);
  if (earlier) {
    if (earlier.request !== requestText) {
      return problem(
        422,
        "/api/v0/problems/idempotency-key-reused",
        "Idempotency key reused",
        "This Idempotency-Key was used for another request. Use a new key for a new message.",
      );
    }
    return json<ResponseOutgoingMessage>({ data: earlier.message }, 201);
  }
  if (sending.to.length + sending.cc.length + sending.bcc.length === 0) {
    return invalid([{ location: "body.to", message: "Add at least one recipient." }]);
  }
  const message: OutgoingMessage = {
    allowedActions: [],
    bcc: sending.bcc,
    body: sending.body,
    cc: sending.cc,
    connectedAccountId: sending.account.id,
    createdAt: new Date().toISOString(),
    dismissedAt: null,
    failure: null,
    from: sending.account.email,
    id: crypto.randomUUID(),
    outstanding: true,
    reply: thread.reply,
    sentAgainAs: null,
    sentAt: null,
    status: "waiting",
    subject: sending.subject,
    to: sending.to,
  };
  outbox.push({ message, key, request: requestText, delivered: false, ...thread });
  return json<ResponseOutgoingMessage>({ data: message }, 201);
}

const noAccount = () =>
  invalid([
    { location: "body.connectedAccountId", message: "Choose one of your connected accounts." },
  ]);

const gone = () =>
  notFound(
    "/api/v0/problems/outgoing-message-not-found",
    "Message not found",
    "The message does not exist.",
  );

export const outgoingHandlers = [
  http.get(`${api}/outgoing-messages`, () => {
    settle();
    // The outstanding first, then the rest, each newest first.
    const listed = [...outbox]
      // oxlint-disable-next-line unicorn/no-array-sort -- a new array; tsconfig's lib has no toSorted.
      .sort(
        (a, b) =>
          Number(b.message.outstanding) - Number(a.message.outstanding) ||
          b.message.createdAt.localeCompare(a.message.createdAt),
      )
      .slice(0, 50)
      .map((entry) => summary(entry.message));
    return json<ResponseOutgoingMessages>({ data: { messages: listed } });
  }),

  http.post(`${api}/outgoing-messages`, async ({ request }) => {
    const text = await request.clone().text();
    const body = await readBody(request, NewOutgoingMessage);
    if (!body) return invalid();
    const account = accountOf(body.connectedAccountId);
    if (!account) return noAccount();
    return save(
      request,
      { account, ...body },
      { conversationId: crypto.randomUUID(), answers: null, reply: false },
      text,
    );
  }),

  http.post(`${api}/messages/:id/replies`, async ({ request, params }) => {
    const text = await request.clone().text();
    const found = findMessage(String(params.id));
    if (!found) {
      return messageNotFound();
    }
    const body = await readBody(request, NewReply);
    if (!body) return invalid();
    const account = accountOf(body.connectedAccountId);
    if (!account) return noAccount();
    const answered = found.message.subject.slice(0, 500);
    const subject =
      /^re:/i.test(answered) || answered.length + 4 > 500 ? answered : `Re: ${answered}`;
    // From the account that holds the answered message, the reply joins
    // its thread; from another, it starts a new one there.
    const same = account.id === found.conversation.accountId;
    return save(
      request,
      { account, ...body, subject },
      {
        conversationId: same ? found.conversation.id : crypto.randomUUID(),
        answers: same ? found.message.id : null,
        reply: true,
      },
      text,
    );
  }),

  http.get(`${api}/outgoing-messages/:id`, ({ params }) => {
    settle();
    const entry = outbox.find((e) => e.message.id === params.id);
    if (!entry) return gone();
    return json<ResponseOutgoingMessage>({ data: entry.message });
  }),

  // Nothing fails in the demo, so no message is ever dismissed or sent
  // again; the server's own refusals say so.
  http.post(`${api}/outgoing-messages/:id/dismiss`, ({ params }) => {
    if (!outbox.some((e) => e.message.id === params.id)) return gone();
    return problem(
      409,
      "/api/v0/problems/not-dismissible",
      "Message not dismissible",
      "Only a failed message, or one whose outcome is unknown, can be dismissed.",
    );
  }),

  http.post(`${api}/outgoing-messages/:id/send-again`, ({ params }) => {
    if (!outbox.some((e) => e.message.id === params.id)) return gone();
    return problem(
      409,
      "/api/v0/problems/not-sendable-again",
      "Message not sendable again",
      "Only a failed message, or one whose outcome is unknown, can be sent again.",
    );
  }),
];
