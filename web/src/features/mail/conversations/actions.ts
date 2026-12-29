import type { QueryClient } from "@tanstack/react-query";
import {
  applyConversationAction,
  changeConversations,
  getGetConversationQueryKey,
  getListConnectedAccountsQueryKey,
  getListPlacesQueryKey,
} from "@/api/generated/amplop";
import type { ConversationActionResultOutput } from "@/api/generated/model/conversationActionResult.zod";
import type { ResponsePlacesOutput } from "@/api/generated/model/responsePlaces.zod";
import { onAccountDataClear, onBeforeSignOut } from "@/api/account-data";
import { ApiError } from "@/api/transport";
import { createGuesses, type Guesses } from "./guesses";
import {
  currentMail,
  storeRows,
  toConversation,
  type Conversations,
  type PlaceCounts,
} from "./mail-data";
import { idsOf, type Request } from "./rules";

/**
 * ActionResult is the API's answer to an action or changes: the
 * conversations it changed, as the provider left them, the ones it
 * refused, with why, and the changes that undo it.
 */
export type ActionResult = ConversationActionResultOutput;

/**
 * ActionMail is what an action changes: one member's conversations and
 * place counts, and the query client their reads go through.
 */
export type ActionMail = {
  client: QueryClient;
  conversations: Conversations;
  placeCounts: PlaceCounts;
};

/**
 * isCurrent reports whether mail is still its client's mail: false once
 * the member's session ended (clearAccountData), after which the client
 * may hold the next member's mail.
 */
export function isCurrent(mail: ActionMail): boolean {
  const now = currentMail(mail.client);
  return now?.conversations === mail.conversations && now.placeCounts === mail.placeCounts;
}

/**
 * MailEnded is the error of a change never sent, because its mail ended
 * (isCurrent) before its turn.
 */
export class MailEnded extends Error {
  constructor() {
    super("The member's mail ended before the change was sent.");
    this.name = "MailEnded";
  }
}

/**
 * Withdrawn is the error of a change never sent, because its signal took it
 * back before its turn.
 */
export class Withdrawn extends Error {
  constructor() {
    super("The change was taken back before it was sent.");
    this.name = "Withdrawn";
  }
}

/**
 * NotSent is the error of a change never sent, because one before it got no
 * answer in time. Its cause is that one's ApiError.
 */
export class NotSent extends Error {
  constructor(cause: ApiError) {
    super("The change was not sent, as the one before it got no answer in time.", { cause });
    this.name = "NotSent";
  }
}

/**
 * Change is one request of a mail action that is not answered yet.
 */
type Change = {
  request: Request;
  signal: AbortSignal | undefined;
  /**
   * On its way now, so it can't be taken back: handed to transport, which may
   * still hold it while amplop updates (send).
   */
  sent: boolean;
  /**
   * What runAction returned, which resolve and reject settle.
   */
  answer: Promise<ActionResult>;
  resolve: (result: ActionResult) => void;
  reject: (err: unknown) => void;
};

/**
 * Queue is one member's changes, in the order pressed.
 *
 * DESIGN: one list is the order, what can be taken back, and what the guesses
 * are drawn from. TanStack Query's own queue (a mutation's scope) would be a
 * second record of the order beside it: the guesses need the list anyway
 * (createGuesses).
 */
type Queue = {
  mail: ActionMail;
  /**
   * The first is on its way.
   */
  changes: Change[];
  guesses: Guesses;
  sending: boolean;
};

/**
 * Each member's queue, by their client, until their mail ends.
 */
const queues = new WeakMap<QueryClient, Queue>();

/**
 * runAction applies request, an action or changes, to its conversations in
 * mail: every list and unread count shows it at once, and it is sent once
 * every change of the member's before it is settled. It returns the answer,
 * whose refused rows are back as they were, and throws, every row back, the
 * request's own error when it failed. A change not sent yet throws Withdrawn
 * as signal aborts, MailEnded as its mail ends, and NotSent as one before it
 * gets no answer in time. An abort after it was sent does nothing.
 *
 * DESIGN: one at a time, so a quick star and unstar end as the member left
 * them, and each answer's unread counts, which are the whole of List Places,
 * are newer than those stored before. A refusal stops nothing behind it. But a
 * request with no answer takes all of requestTimeoutMs to fail, so what waited
 * behind it fails with it, rather than each in its turn.
 */
export function runAction(
  mail: ActionMail,
  request: Request,
  signal?: AbortSignal,
): Promise<ActionResult> {
  if (!isCurrent(mail)) return Promise.reject(new MailEnded());
  // An aborted signal never tells of it again.
  if (signal?.aborted) return Promise.reject(new Withdrawn());

  const queue = queueOf(mail);
  let settle!: Pick<Change, "resolve" | "reject">;
  const answer = new Promise<ActionResult>((resolve, reject) => {
    settle = { resolve, reject };
  });
  const change: Change = { request, signal, sent: false, answer, ...settle };
  queue.changes.push(change);
  draw(queue);
  signal?.addEventListener("abort", () => withdraw(queue, signal), { once: true });
  if (!queue.sending) void sendAll(queue);
  return answer;
}

/**
 * queueOf returns the queue of mail's client, made as its first change comes.
 */
function queueOf(mail: ActionMail): Queue {
  let queue = queues.get(mail.client);
  if (!queue) {
    queue = { mail, changes: [], guesses: createGuesses(mail), sending: false };
    queues.set(mail.client, queue);
  }
  return queue;
}

/**
 * draw shows the guesses of queue's changes in the lists and the unread
 * counts.
 */
function draw(queue: Queue): void {
  if (queue.changes.length === 0) queue.guesses.clear();
  else queue.guesses.show(queue.changes.map((change) => change.request));
}

/**
 * sendAll sends queue's changes one at a time, in order, until none is left.
 * Once one settles, an open conversation's messages are read again, for their
 * own flags. Closing the tab asks first, in the browser's own words, while one
 * is not sent yet, as it would be lost without a word.
 */
async function sendAll(queue: Queue): Promise<void> {
  const { mail } = queue;
  queue.sending = true;
  const askFirst = (event: BeforeUnloadEvent) => {
    if (queue.changes.some((change) => !change.sent)) event.preventDefault();
  };
  window.addEventListener("beforeunload", askFirst);
  while (queue.changes.length > 0) {
    const [change] = queue.changes;
    change.sent = true;
    try {
      // oxlint-disable-next-line eslint/no-await-in-loop -- one change at a time, in order.
      const result = await send(mail, change.request);
      take(queue, change);
      change.resolve(result);
    } catch (err) {
      // 1. The change and its guess go, as after an answer.
      take(queue, change);
      // 2. Its own failure is said, before those behind it: it has the reason.
      change.reject(err);
      // 3. Those behind it fail, when it got no answer in time.
      if (ranOut(err)) giveUp(queue, () => new NotSent(err));
    }
    if (!isCurrent(mail)) continue;
    // Only a conversation open in the reading pane is read now.
    for (const id of idsOf(change.request))
      void mail.client.invalidateQueries({ queryKey: getGetConversationQueryKey(id) });
  }
  window.removeEventListener("beforeunload", askFirst);
  queue.sending = false;
}

/**
 * ranOut reports whether err is a request's that got no answer in time. One
 * whose connection was cut normally fails at once, so those behind it are
 * still tried.
 */
function ranOut(err: unknown): err is ApiError {
  return err instanceof ApiError && err.kind === "timeout";
}

/**
 * take takes change out of queue, and its guess off the page.
 */
function take(queue: Queue, change: Change): void {
  queue.changes = queue.changes.filter((other) => other !== change);
  draw(queue);
}

/**
 * withdraw takes back every change of signal's that is not sent yet, all in one
 * draw: a bulk action waits as many changes.
 */
function withdraw(queue: Queue, signal: AbortSignal): void {
  const back = queue.changes.filter((change) => change.signal === signal && !change.sent);
  queue.changes = queue.changes.filter((change) => !back.includes(change));
  draw(queue);
  for (const change of back) change.reject(new Withdrawn());
}

/**
 * giveUp empties queue, and fails each change not sent yet with an error of
 * why. One on its way settles by its own answer.
 */
function giveUp(queue: Queue, why: () => Error): void {
  const { changes } = queue;
  queue.changes = [];
  draw(queue);
  for (const change of changes) if (!change.sent) change.reject(why());
}

// One member's changes end with their session, and their guesses with them:
// TanStack DB keeps a pending transaction, the member's rows in it, for as long
// as the page lives.
// The module lives as long as the page, so it never stops listening.
void onAccountDataClear((client) => {
  const queue = queues.get(client);
  if (!queue) return;
  queues.delete(client);
  giveUp(queue, () => new MailEnded());
});

// A Sign out waits for the changes before the last to settle, for as long as
// useSignOut lets it, so that the last is on its way, as it would end those not
// sent. It never waits for the last: the member may close the tab, which asks
// only while one is not sent. Nor does it wait for one pressed after it, which
// can be dropped.
//
// An Undo pressed while its action is still on its way joins the queue only once
// that action is answered (undo in perform.ts). Until then no Sign out waits for
// it, and the closing tab doesn't ask, so it can be lost
// (https://github.com/akhdanfadh/amplop/issues/51).
void onBeforeSignOut((client) =>
  Promise.allSettled((queues.get(client)?.changes ?? []).slice(0, -1).map(({ answer }) => answer)),
);

/**
 * send asks the API for request, stores the rows it changed and the
 * unread counts it answered with, and returns its answer. A conversation
 * refused as needs-reconnect reads the accounts again, so one that broke since
 * they were read takes no more actions (its allowedActions lose change-mail)
 * and the sidebar offers Reconnect. An answer that comes after mail ended
 * stores nothing. A request handed to transport can still go out after that,
 * since transport holds a write for about 2 seconds while amplop starts or
 * updates.
 *
 * DESIGN: the session can end during any wait, and the query client then
 * holds the next member's reads under the same keys, so it checks that
 * mail is current (isCurrent) after every wait, before it touches a
 * collection or the query cache.
 */
async function send(mail: ActionMail, request: Request): Promise<ActionResult> {
  const { client } = mail;
  const result = (
    "action" in request
      ? await applyConversationAction(request)
      : await changeConversations({ changes: request.changes })
  ).data;
  if (!isCurrent(mail)) return result;
  if (result.refused.some((r) => r.reason === "needs-reconnect")) {
    void client.invalidateQueries({ queryKey: getListConnectedAccountsQueryKey() });
  }
  // NOTE: a list's read in flight never lands over these rows: TanStack DB
  // keeps a direct write over a read that started before it.
  if (result.conversations.length > 0) {
    await storeRows(mail, result.conversations.map(toConversation));
    if (!isCurrent(mail)) return result;
  }
  // 1. Drop the counts' reads in flight, which the query cache would let
  // land over the answer's counts, showing them as before the action until
  // the next refresh. A first read carries on: a page waits for it.
  await client.cancelQueries({
    queryKey: getListPlacesQueryKey(),
    predicate: (query) => query.state.data !== undefined,
  });
  if (!isCurrent(mail)) return result;
  // 2. Store the answer's counts. One whose counting failed has none, and they
  // are read again. No change waits for that read: until it lands, the sidebar
  // shows the counts from before the action.
  if (result.places) {
    const places: ResponsePlacesOutput = { data: { places: result.places } };
    client.setQueryData(getListPlacesQueryKey(), places);
  } else {
    void client.refetchQueries({ queryKey: getListPlacesQueryKey(), type: "active" });
  }
  return result;
}
