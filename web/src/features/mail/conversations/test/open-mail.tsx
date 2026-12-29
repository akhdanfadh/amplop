import { createLiveQueryCollection } from "@tanstack/react-db";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { ConversationActionBody, type ConversationRow } from "@/api/generated/model";
import { Toaster } from "@/components/ui/toast";
import { listedAccount, mailApi, type MailApi } from "@/test/mail-api";
import { testQueryClient } from "@/test/query-client";
import { lose } from "@/test/server";
import { mailData, placeKey, type Conversation } from "@/features/mail/conversations/mail-data";
import type { ActionMail } from "@/features/mail/conversations/actions";
import { placeWhere } from "@/features/mail/conversations/rules";
import { UndoBar } from "@/features/mail/conversations/undo";

/**
 * inboxList returns a live list of mail's Inbox, as a mail page has it.
 */
export function inboxList(mail: ActionMail) {
  return createLiveQueryCollection((q) =>
    q
      .from({ c: mail.conversations })
      .where(({ c }) => placeWhere(c, "inbox", undefined))
      .orderBy(({ c }) => c.dateMs, "desc")
      .limit(50),
  );
}

/**
 * OpenMail is a member's mail with its Inbox list open, over api, beside what
 * the page says of it: the Undo bar and the toasts. row returns conversation i
 * of those it was opened with, as the lists show it, subjects what the Inbox
 * shows, newest first, and unread its count. close stops reading both, as a page
 * without mail does, e.g. Settings.
 */
export type OpenMail = {
  api: MailApi;
  mail: ActionMail;
  list: ReturnType<typeof inboxList>;
  row: (i: number) => Conversation;
  subjects: () => string[];
  unread: () => number | undefined;
  close: () => Promise<void>;
};

/**
 * openMail opens an Inbox of rows, whose unread count the server keeps right.
 */
export async function openMail(rows: ConversationRow[]): Promise<OpenMail> {
  const api = mailApi(rows, [listedAccount(1, "ana@example.com")]);
  const ids = rows.map((row) => row.id);
  const counted = () => [
    {
      accountId: 1,
      place: "inbox",
      name: null,
      parent: null,
      unread: api.conversations.filter((row) => row.unread && row.inbox).length,
    },
  ];
  api.places = counted();
  Object.defineProperty(api, "placesAfter", { get: counted });
  api.server.install();

  const client = testQueryClient();
  const { conversations, placeCounts } = mailData(client);
  const mail = { client, conversations, placeCounts };
  const list = inboxList(mail);
  list.subscribeChanges(() => {});
  const counts = placeCounts.subscribeChanges(() => {});
  await Promise.all([list.preload(), placeCounts.preload()]);
  await render(
    <>
      <UndoBar />
      <Toaster />
    </>,
  );
  return {
    api,
    mail,
    list,
    row: (i) => {
      const row = conversations.get(ids[i]);
      if (!row) throw new Error(`Mail holds no conversation ${i}.`);
      return row;
    },
    subjects: () => [...list.values()].map((row) => row.subject),
    unread: () => placeCounts.get(placeKey(1, "inbox"))?.unread,
    close: async () => {
      counts.unsubscribe();
      await list.cleanup();
    },
  };
}

/**
 * Answer is how amplop takes one action it is sent; act has it applied and
 * answered as the server does.
 */
export type Answer = (act: () => Promise<Response>) => Response | Promise<Response>;

/**
 * silent is the Answer of an amplop that never gives one: fetch rejects once
 * transport's own time limit (requestTimeoutMs) has aborted it.
 */
export const silent: Answer = () =>
  new Promise<void>((done) => setTimeout(done, 15_100)).then(lose);

/**
 * recordAsked has api take the actions it is sent by answers in turn, then as
 * the server does, and returns what it is asked from then on, in order: the
 * action with its conversation's subject, e.g. "star Subject 1", or "changes".
 */
export function recordAsked(api: MailApi, answers: readonly Answer[] = []): string[] {
  const asked: string[] = [];
  const left = [...answers];
  api.server.on("POST", "/api/v0/conversations/actions", ({ body }, act) => {
    const { action, ids } = ConversationActionBody.parse(body ?? {});
    asked.push(`${action} ${api.conversations.find((row) => row.id === ids[0])?.subject}`);
    return left.shift()?.(act) ?? act();
  });
  api.server.on("POST", "/api/v0/conversations/changes", (_, act) => {
    asked.push("changes");
    return left.shift()?.(act) ?? act();
  });
  return asked;
}

/**
 * receive gives conversation id of api a newer message, unread, a second after
 * its last.
 */
export function receive(api: MailApi, id: string): void {
  api.conversations = api.conversations.map((row) => {
    if (row.id !== id) return row;
    return { ...row, unread: true, date: new Date(Date.parse(row.date) + 1_000).toISOString() };
  });
}

export const undoButton = () => page.getByRole("button", { name: "Undo" });
