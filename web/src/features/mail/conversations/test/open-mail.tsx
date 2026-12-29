import { createLiveQueryCollection } from "@tanstack/react-db";
import type { MailApi } from "@/test/mail-api";
import type { ActionMail } from "@/features/mail/conversations/actions";
import { placeWhere } from "@/features/mail/conversations/rules";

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
 * receive gives conversation id of api a newer message, unread, a second after
 * its last.
 */
export function receive(api: MailApi, id: string): void {
  api.conversations = api.conversations.map((row) => {
    if (row.id !== id) return row;
    return { ...row, unread: true, date: new Date(Date.parse(row.date) + 1_000).toISOString() };
  });
}
