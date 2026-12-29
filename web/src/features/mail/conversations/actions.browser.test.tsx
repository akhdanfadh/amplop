import { QueryObserver, type QueryKey } from "@tanstack/react-query";
import { createLiveQueryCollection, eq } from "@tanstack/react-db";
import { describe, expect, it, onTestFinished } from "vite-plus/test";
import {
  getGetConversationQueryKey,
  getGetConversationQueryOptions,
  getListConnectedAccountsQueryKey,
  getListPlacesQueryKey,
  getListPlacesQueryOptions,
} from "@/api/generated/amplop";
import type { PlaceCount } from "@/api/generated/model";
import { clearAccountData } from "@/api/account-data";
import { cachedRead } from "@/api/cached-read";
import { conversation, listedAccount, mailApi, type MailApi } from "@/test/mail-api";
import { testQueryClient } from "@/test/query-client";
import { fakeClock, seconds } from "@/test/clock";
import { copyThatUpdates, data, held, holdReads, lose } from "@/test/server";
import { runAction, type ActionMail } from "./actions";
import { mailData, placeKey, refreshNewest, toConversation } from "./mail-data";
import { perform } from "./perform";
import { inboxList, receive } from "./test/open-mail";
import { twoFrames, waitFor } from "@/test/wait";

const inbox: PlaceCount = { accountId: 1, name: null, parent: null, place: "inbox", unread: 1 };

/**
 * openInbox serves api and returns the mail of a client with an open
 * Inbox list and the places read, as a mail page has them.
 */
async function openInbox(api: MailApi): Promise<ActionMail> {
  api.server.install();
  const client = testQueryClient();
  const { conversations, placeCounts } = mailData(client);
  const mail = { client, conversations, placeCounts };
  const list = inboxList(mail);
  list.subscribeChanges(() => {});
  placeCounts.subscribeChanges(() => {});
  await Promise.all([list.preload(), placeCounts.preload()]);
  return mail;
}

/**
 * holdNextAction keeps the next action from api's server until release, which
 * can have it fail, and reports whether it was reached.
 */
function holdNextAction(api: MailApi, outcome: "answer" | "fail" = "answer") {
  const gate = held();
  let reached = false;
  api.server.once("POST", "/api/v0/conversations/actions", async (_, earlier) => {
    reached = true;
    await gate.promise;
    if (outcome === "fail") api.failAction = 500;
    return earlier();
  });
  return { release: gate.resolve, reached: () => reached };
}

/**
 * recordInboxReads returns each read of the Inbox that api's server gets from
 * then on: "newest" for its first page, "older" for one further down. The
 * server holds its answer to read number hold, as it is then, until release.
 */
function recordInboxReads(api: MailApi, hold?: number) {
  const gate = held();
  const reads: string[] = [];
  api.server.on("GET", "/api/v0/conversations", async ({ url }, earlier) => {
    if (url.searchParams.get("place") !== "inbox") return earlier();
    const number = reads.push(url.searchParams.has("before") ? "older" : "newest");
    const answer = await earlier();
    if (number === hold) await gate.promise;
    return answer;
  });
  return { reads, release: gate.resolve };
}

/**
 * readAhead has mail read conversation id, as the pointer resting on its row
 * does, and api's server hold the answer, as it is then. openPane opens the
 * conversation, as the reading pane does, while that read is on its way, has it
 * answered after first, if given, and returns once the conversation shows.
 */
async function readAhead(api: MailApi, mail: ActionMail, id: string) {
  const gate = held();
  const path = "/api/v0/conversations/{id}";
  api.server.once("GET", path, async (_, earlier) => {
    const answer = await earlier();
    await gate.promise;
    return answer;
  });
  void mail.client.query(getGetConversationQueryOptions(id)).catch(() => undefined);
  await expect.poll(() => api.requests).toContain(path.replace("{id}", id));
  return {
    openPane: async (first?: Promise<unknown>) => {
      const pane = createLiveQueryCollection((q) =>
        q.from({ c: mail.conversations }).where(({ c }) => eq(c.id, id)),
      );
      pane.subscribeChanges(() => {});
      const opened = pane.preload();
      await first;
      gate.resolve();
      await opened;
      await expect.poll(() => mail.client.isFetching()).toBe(0);
    },
  };
}

// These tests run runAction as a module, with no page: each arranges an
// order of answers and reads, then reads the collections a page draws
// from and the requests the server got.
describe("runAction", () => {
  it("sends an action on one conversation though the one before it, on another, failed", async () => {
    // Given
    const rows = [conversation(2), conversation(1)];
    const api = mailApi(rows, [listedAccount(1, "ana@example.com")]);
    const mail = await openInbox(api);
    const gate = holdNextAction(api, "fail");
    const first = runAction(mail, { action: "archive", ids: [rows[0].id] });
    const second = runAction(mail, { action: "star", ids: [rows[1].id] });

    // When
    gate.release();

    // Then
    await expect(first).rejects.toMatchObject({ status: 500 });
    await second;
    expect(mail.conversations.get(rows[0].id)?.inbox).toBe(true);
    expect(mail.conversations.get(rows[1].id)?.starred).toBe(true);
  });

  it("sends a Move to pressed while a slow Archive of the conversation fails", async () => {
    // Given
    const work = "00000000-0000-4000-8000-0000000000a1";
    const row = conversation(1);
    const api = mailApi([row], [listedAccount(1, "ana@example.com")]);
    const mail = await openInbox(api);
    const gate = holdNextAction(api, "fail");
    const archived = runAction(mail, { action: "archive", ids: [row.id] });

    // When
    const moved = runAction(mail, {
      changes: [{ ids: [row.id], add: [work], remove: ["inbox"] }],
    });
    gate.release();

    // Then
    await expect(archived).rejects.toMatchObject({ status: 500 });
    await moved;
    expect(api.conversations[0]).toMatchObject({ inbox: false, labelIds: [work] });
    expect(mail.conversations.get(row.id)).toMatchObject({ inbox: false, labelIds: [work] });
  });

  it("keeps the answer over a list's refresh that read the conversation before it", async () => {
    const row = conversation(1, { unread: true });
    const api = mailApi([row], [listedAccount(1, "ana@example.com")]);
    const mail = await openInbox(api);
    // The refresh reads the conversation unread, and answers once let go.
    const refresh = held();
    api.server.on("GET", "/api/v0/conversations", async () => {
      await refresh.promise;
      return data({ conversations: [{ ...row, unread: true }] });
    });
    const refreshed = refreshNewest(mail.client);

    await runAction(mail, { action: "read", ids: [row.id] });
    refresh.resolve();
    await refreshed;

    expect(mail.conversations.get(row.id)?.unread).toBe(false);
  });

  it("keeps a star on the list's last row, which the list was reading again before the answer", async () => {
    // Given: newer mail in the last row, which the refresh finds; the list then
    // reads its page once more, with the row not starred.
    const row = conversation(1);
    const api = mailApi([row, conversation(2)], [listedAccount(1, "ana@example.com")]);
    const mail = await openInbox(api);
    receive(api, row.id);
    const { reads, release } = recordInboxReads(api, 2);
    void refreshNewest(mail.client);
    await expect.poll(() => reads).toEqual(["newest", "newest"]);
    await runAction(mail, { action: "star", ids: [row.id] });

    // When
    release();

    // Then: also once the list has read on from its last row.
    await expect.poll(() => reads).toContain("older");
    await expect.poll(() => mail.client.isFetching()).toBe(0);
    expect(mail.conversations.get(row.id)?.starred).toBe(true);
  });

  it("brings back no conversation the provider lost, which the list read again before the answer", async () => {
    // Given: newer mail in the first row has the list read on to the last one,
    // while an action on that waits for its answer.
    const [row, newer] = [conversation(1), conversation(2)];
    const api = mailApi([row, newer], [listedAccount(1, "ana@example.com")]);
    const mail = await openInbox(api);
    api.refuse[row.id] = "not-found";
    const gate = holdNextAction(api);
    const pressed = perform({ mail, conversations: [toConversation(row)], act: "star" });
    receive(api, newer.id);
    const { reads } = recordInboxReads(api);
    void refreshNewest(mail.client);
    await expect.poll(() => reads).toContain("older");
    await expect.poll(() => mail.client.isFetching()).toBe(0);
    api.conversations = api.conversations.filter((c) => c.id !== row.id);
    const before = reads.length;

    // When
    gate.release();
    await pressed;

    // Then: also once the list has read on from its last row.
    await expect.poll(() => reads.slice(before)).toContain("older");
    await expect.poll(() => mail.client.isFetching()).toBe(0);
    expect(mail.conversations.has(row.id)).toBe(false);
  });

  it("brings back no conversation the provider lost as it opens on a read from before the answer", async () => {
    // Given
    const row = conversation(1);
    const api = mailApi([row, conversation(2)], [listedAccount(1, "ana@example.com")]);
    const mail = await openInbox(api);
    const { openPane } = await readAhead(api, mail, row.id);
    api.refuse[row.id] = "not-found";
    api.conversations = api.conversations.filter((c) => c.id !== row.id);
    await perform({ mail, conversations: [toConversation(row)], act: "star" });

    // When
    await openPane();

    // Then
    expect(mail.conversations.has(row.id)).toBe(false);
  });

  it("brings back no conversation the provider lost, opened before the answer and gone from its list since", async () => {
    // Given
    const row = conversation(1);
    const api = mailApi([row, conversation(2)], [listedAccount(1, "ana@example.com")]);
    const mail = await openInbox(api);
    const { openPane } = await readAhead(api, mail, row.id);
    api.refuse[row.id] = "not-found";
    const gate = holdNextAction(api);
    const pressed = perform({ mail, conversations: [toConversation(row)], act: "star" });
    const opened = openPane(pressed);
    api.conversations = api.conversations.filter((c) => c.id !== row.id);
    void refreshNewest(mail.client);
    // Confirmed rows: the star that waits still shows its own.
    await expect.poll(() => mail.conversations.base.has(row.id)).toBe(false);

    // When
    gate.release();
    await opened;

    // Then
    expect(mail.conversations.has(row.id)).toBe(false);
  });

  it("shows an open conversation as the next refresh finds it, once it opened on a read from before a star", async () => {
    // Given: archived and unstarred elsewhere since, so no list reads its row.
    const row = conversation(1);
    const api = mailApi([row, conversation(2)], [listedAccount(1, "ana@example.com")]);
    const mail = await openInbox(api);
    const { openPane } = await readAhead(api, mail, row.id);
    await runAction(mail, { action: "star", ids: [row.id] });
    await openPane();
    expect(mail.conversations.get(row.id)?.starred).toBe(true);
    api.conversations = [conversation(1, { inbox: false }), conversation(2)];

    // When
    await refreshNewest(mail.client);

    // Then
    await expect.poll(() => mail.conversations.get(row.id)?.starred).toBe(false);
  });

  it("answers a later change by its own request, though an earlier one on the row failed", async () => {
    const [work, home] = [
      "00000000-0000-4000-8000-0000000000c1",
      "00000000-0000-4000-8000-0000000000c2",
    ];
    const row = conversation(1, { labelIds: [work, home] });
    const api = mailApi([row], [listedAccount(1, "ana@example.com")]);
    const mail = await openInbox(api);
    api.failAction = 500;

    // Two label chips' × pressed at once: the second waits for the first.
    const first = runAction(mail, { changes: [{ ids: [row.id], remove: [work] }] });
    const second = runAction(mail, { changes: [{ ids: [row.id], remove: [home] }] });

    await expect(first).rejects.toMatchObject({ status: 500 });
    const answer = await second;
    expect(answer.refused).toEqual([]);
    expect(api.changes).toHaveLength(2);
    expect(mail.conversations.get(row.id)?.labelIds).toEqual([work]);
  });

  it("keeps the answer's counts", async () => {
    const row = conversation(1, { unread: true });
    const api = mailApi([row], [listedAccount(1, "ana@example.com")]);
    api.places = [inbox];
    api.placesAfter = [{ ...inbox, unread: 0 }];
    const mail = await openInbox(api);

    const done = runAction(mail, { action: "read", ids: [row.id] });
    // At once, before the API answers.
    expect(mail.placeCounts.get(placeKey(1, "inbox"))?.unread).toBe(0);
    await done;

    expect(mail.placeCounts.get(placeKey(1, "inbox"))?.unread).toBe(0);
    // An action keeps the counts the API answers with (send's doc), so only
    // the page's first read asked for them.
    expect(api.requests.filter((path) => path === "/api/v0/places")).toHaveLength(1);
  });

  it("keeps the answer's counts over a read of them in flight", async () => {
    const row = conversation(1, { unread: true });
    const api = mailApi([row], [listedAccount(1, "ana@example.com")]);
    api.places = [inbox];
    api.placesAfter = [{ ...inbox, unread: 0 }];
    const mail = await openInbox(api);
    // The read gives the count before the action, and answers once let go.
    const counts = held();
    api.server.on("GET", "/api/v0/places", async () => {
      await counts.promise;
      return data({ places: [inbox] });
    });
    const read = mail.client.refetchQueries({ queryKey: getListPlacesQueryKey() });

    await runAction(mail, { action: "read", ids: [row.id] });
    counts.resolve();
    await read;

    expect(mail.placeCounts.get(placeKey(1, "inbox"))?.unread).toBe(0);
  });

  it("lets the first read of the counts carry on, which a page waits for, as it is answered", async () => {
    // Given: a list alone, and a page that opens once it has the counts.
    const row = conversation(1, { unread: true });
    const api = mailApi([row], [listedAccount(1, "ana@example.com")]);
    api.places = [inbox];
    api.placesAfter = [{ ...inbox, unread: 0 }];
    api.server.install();
    const client = testQueryClient();
    const mail = { client, ...mailData(client) };
    const list = inboxList(mail);
    list.subscribeChanges(() => {});
    await list.preload();
    const counts = holdReads(api.server, "/api/v0/places");
    const loaded = cachedRead(client, getListPlacesQueryOptions());
    await expect.poll(() => api.requests).toContain("/api/v0/places");

    // When
    await runAction(mail, { action: "read", ids: [row.id] });

    // Then
    counts.resolve();
    await expect(loaded).resolves.toMatchObject({ data: { places: [{ place: "inbox" }] } });
  });

  it("reads an open conversation again after a change on it that failed, as amplop may have it", async () => {
    // Given: a star that amplop has, whose answer is lost.
    const row = conversation(1);
    const api = mailApi([row], [listedAccount(1, "ana@example.com")]);
    const mail = await openInbox(api);
    const pane = new QueryObserver(mail.client, getGetConversationQueryOptions(row.id));
    onTestFinished(pane.subscribe(() => {}));
    const starred = () => pane.getCurrentResult().data?.data.conversation.starred;
    await expect.poll(starred).toBe(false);
    api.server.once("POST", "/api/v0/conversations/actions", async (_, act) => {
      await act();
      return lose();
    });

    // When
    const lost = runAction(mail, { action: "star", ids: [row.id] });

    // Then
    await expect(lost).rejects.toMatchObject({ kind: "network" });
    await expect.poll(starred).toBe(true);
  });

  it("reads the counts again when the answer has none", async () => {
    const row = conversation(1, { unread: true });
    const api = mailApi([row], [listedAccount(1, "ana@example.com")]);
    api.places = [inbox];
    const mail = await openInbox(api);
    // The server's count once the action is written.
    api.places = [{ ...inbox, unread: 0 }];

    await runAction(mail, { action: "read", ids: [row.id] });

    await expect.poll(() => mail.placeCounts.get(placeKey(1, "inbox"))?.unread).toBe(0);
    // The page's first read, then the one that stands in for the answer's
    // counts (send's doc).
    expect(api.requests.filter((path) => path === "/api/v0/places")).toHaveLength(2);
  });

  it("sends the next action only once the one before it is answered, and keeps each answer's counts", async () => {
    // Given
    const rows = [conversation(2, { unread: true }), conversation(1, { unread: true })];
    const api = mailApi(rows, [listedAccount(1, "ana@example.com")]);
    api.places = [{ ...inbox, unread: 2 }];
    // Each answer's counts as the server has them once it has applied it.
    Object.defineProperty(api, "placesAfter", {
      get: () => [{ ...inbox, unread: api.conversations.filter((c) => c.unread).length }],
    });
    const mail = await openInbox(api);
    const gate = holdNextAction(api);

    // When
    const first = runAction(mail, { action: "read", ids: [rows[0].id] });
    const second = runAction(mail, { action: "star", ids: [rows[1].id] });
    await waitFor(() => expect(gate.reached()).toBe(true));
    await twoFrames();

    // Then
    expect(api.actions).toEqual([]);
    gate.release();
    await first;
    expect(mail.placeCounts.get(placeKey(1, "inbox"))?.unread).toBe(1);
    await second;
    expect(api.actions.map((asked) => asked.action)).toEqual(["read", "star"]);
    expect(mail.placeCounts.get(placeKey(1, "inbox"))?.unread).toBe(1);
    expect(api.requests.filter((path) => path === "/api/v0/places")).toHaveLength(1);
  });

  it("refuses an action that waits behind one, rather than send it after amplop's update", async () => {
    // Given an action answered with no counts just before amplop updates, so
    // it reads them again, and the next one on its conversation waits.
    const clock = fakeClock();
    const row = conversation(1, { unread: true });
    const api = mailApi([row], [listedAccount(1, "ana@example.com")]);
    const mail = await openInbox(api);
    const copy = copyThatUpdates();
    api.server.once("POST", "/api/v0/conversations/actions", async (_, earlier) => {
      const answer = await earlier();
      copy.state = "updating";
      return answer;
    });
    const first = runAction(mail, { action: "read", ids: [row.id] });
    const second = runAction(mail, { action: "star", ids: [row.id] });
    const refusal = second.catch((err: unknown) => err);

    // When
    await seconds(clock, 3);

    // Then
    await first;
    await expect(refusal).resolves.toMatchObject({ status: 503 });
    copy.state = "ready";
    await seconds(clock, 3);
    expect(api.actions.map((asked) => asked.action)).toEqual(["read"]);
  });

  it("puts a conversation back where it was by the answer's undo, though Move to Inbox would not", async () => {
    // Archived, so not in the Inbox list: an All mail list holds it. A
    // label's id is a UUID, as a change names it (ChangePlace).
    const work = "00000000-0000-4000-8000-0000000000a1";
    const row = conversation(1, { inbox: false, labelIds: [work] });
    const api = mailApi([row], [listedAccount(1, "ana@example.com")]);
    const mail = await openInbox(api);
    await mail.conversations.utils.writeUpsert(toConversation(row));

    const deleted = await runAction(mail, { action: "trash", ids: [row.id] });
    expect(mail.conversations.get(row.id)?.trash).toBe(true);
    const undone = runAction(mail, { changes: deleted.undo });
    // At once, before the API answers.
    expect(mail.conversations.get(row.id)).toMatchObject({
      trash: false,
      inbox: false,
      labelIds: [work],
    });
    await undone;

    expect(api.actions.at(-1)).toEqual({ action: "changes", ids: [row.id] });
    expect(mail.conversations.get(row.id)).toMatchObject({
      trash: false,
      inbox: false,
      allMail: true,
      labelIds: [work],
    });
  });

  it("sends nothing for mail whose session has ended", async () => {
    // Given
    const row = conversation(1);
    const api = mailApi([row], [listedAccount(1, "ana@example.com")]);
    const mail = await openInbox(api);
    clearAccountData(mail.client);

    // When
    const late = runAction(mail, { action: "star", ids: [row.id] });

    // Then
    await expect(late).rejects.toMatchObject({ name: "MailEnded" });
    expect(api.actions).toEqual([]);
  });

  it("has none of the next member's reads made again by an answer after the session ended", async () => {
    // Given: an answer that would have the accounts and the conversation read
    // again.
    const row = conversation(1);
    const api = mailApi([row], [listedAccount(1, "ana@example.com")]);
    const mail = await openInbox(api);
    api.refuse[row.id] = "needs-reconnect";
    const gate = holdNextAction(api);
    const starred = runAction(mail, { action: "star", ids: [row.id] });
    await expect.poll(gate.reached).toBe(true);
    clearAccountData(mail.client);
    const theirs: QueryKey[] = [
      getListConnectedAccountsQueryKey(),
      getGetConversationQueryKey(row.id),
    ];
    for (const key of theirs) mail.client.setQueryData(key, "theirs");

    // When
    gate.release();
    await starred;
    await twoFrames();

    // Then: a cache's state, as no screen tells whose answer had it read again.
    const outdated = theirs.map((key) => mail.client.getQueryState(key)?.isInvalidated);
    expect(outdated).toEqual([false, false]);
  });

  it("stores no counts for the next member when the session ends as an older read of them is dropped", async () => {
    // Given: the session ends in the moment that read stops.
    const row = conversation(1, { unread: true });
    const api = mailApi([row], [listedAccount(1, "ana@example.com")]);
    api.places = [inbox];
    api.placesAfter = [{ ...inbox, unread: 0 }];
    const mail = await openInbox(api);
    const { client } = mail;
    const key = getListPlacesQueryKey();
    const theirs = { data: { places: [{ ...inbox, accountId: 2, unread: 5 }] } };
    const counts = holdReads(api.server, "/api/v0/places");
    void client.refetchQueries({ queryKey: key });
    await expect.poll(() => client.isFetching({ queryKey: key })).toBe(1);
    const stop = client.getQueryCache().subscribe(() => {
      if (client.isFetching({ queryKey: key }) > 0) return;
      stop();
      clearAccountData(client);
      client.setQueryData(key, theirs);
    });

    // When
    await runAction(mail, { action: "read", ids: [row.id] });

    // Then: the account data's rule, which no screen shows.
    expect(client.getQueryData(key)).toEqual(theirs);
    counts.resolve();
  });

  it("ends none of the next member's reads when the session ends as the answer's rows are stored", async () => {
    // Given: a session that ends once those rows are in the query cache, and a
    // next member whose counts are read again.
    const row = conversation(1);
    const api = mailApi([row], [listedAccount(1, "ana@example.com")]);
    const mail = await openInbox(api);
    const { client } = mail;
    const theirs = { ...inbox, accountId: 2, unread: 4 };
    const newer = { places: [{ ...theirs, unread: 5 }] };
    const counts = held();
    api.server.on("GET", "/api/v0/places", async () => {
      await counts.promise;
      return data(newer);
    });
    let answered = false;
    api.server.once("POST", "/api/v0/conversations/actions", async (_, act) => {
      const answer = await act();
      answered = true;
      return answer;
    });
    let read: Promise<unknown> | undefined;
    const stop = client.getQueryCache().subscribe(({ type, query }) => {
      if (!answered || type !== "updated" || query.queryKey[0] !== "mail") return;
      stop();
      queueMicrotask(() => {
        clearAccountData(client);
        client.setQueryData(getListPlacesQueryKey(), { data: { places: [theirs] } });
        read = client.query({ ...getListPlacesQueryOptions(), staleTime: 0 });
      });
    });

    // When
    await runAction(mail, { action: "star", ids: [row.id] });

    // Then: the account data's rule, which no screen shows.
    counts.resolve();
    expect(await read).toEqual({ data: newer });
  });

  it("stores nothing of an action answered after the session ended, and sends none still waiting", async () => {
    const row = conversation(1);
    const api = mailApi([row], [listedAccount(1, "ana@example.com")]);
    const label: PlaceCount = {
      accountId: 1,
      name: "Private",
      parent: null,
      place: "label-1",
      unread: 3,
    };
    api.places = [inbox];
    api.placesAfter = [inbox, label];
    api.refuse = { [row.id]: "needs-reconnect" };
    const mail = await openInbox(api);
    // The first action's answer waits to be let go.
    const answerFirst = held();
    let applied = false;
    api.server.once("POST", "/api/v0/conversations/actions", async (_asked, earlier) => {
      const answer = await earlier();
      applied = true;
      await answerFirst.promise;
      return answer;
    });
    const first = runAction(mail, { action: "star", ids: [row.id] });
    await waitFor(() => expect(applied).toBe(true));
    // Waits for the first's answer.
    const second = runAction(mail, { action: "unstar", ids: [row.id] });

    // When the member signs out and the next signs in on the same client.
    clearAccountData(mail.client);
    const next: PlaceCount = { ...inbox, accountId: 2, unread: 5 };
    api.places = [next];
    const { placeCounts } = mailData(mail.client);
    placeCounts.subscribeChanges(() => {});
    await placeCounts.preload();
    answerFirst.resolve();
    await Promise.allSettled([first, second]);

    // The account data's rule, which no screen shows: the next member's
    // cache holds nothing the first one's late answer brought.
    expect(mail.client.getQueryData(getListPlacesQueryKey())).toEqual({
      data: { places: [next] },
    });
    expect([...placeCounts.keys()]).toEqual([placeKey(2, "inbox")]);
    expect(api.actions).toEqual([{ action: "star", ids: [row.id] }]);
  });
});
