import { describe, expect, it } from "vite-plus/test";
import { conversation } from "@/test/mail-api";
import { toConversation } from "./mail-data";
import type { ConversationRow } from "@/api/generated/model";
import {
  actionsFor,
  changersOf,
  targetsOf,
  countChanges,
  guess,
  guessChanges,
  leavesList,
  placesOf,
  requestOf,
  type Action,
  type Request,
} from "./rules";

/**
 * act returns action as a request; a guess reads no IDs.
 */
const act = (action: Action): Request => ({ action, ids: [] });

describe("guessChanges", () => {
  it("is false when the conversation already is as the action leaves it", () => {
    const starred = toConversation(conversation(1, { starred: true }));
    expect(guessChanges(starred, act("star"))).toBe(false);
    expect(guessChanges(starred, act("unstar"))).toBe(true);
  });

  it("counts a trashed conversation's labels", () => {
    const labelled = toConversation(
      conversation(1, { trash: true, inbox: false, allMail: false, labelIds: ["work"] }),
    );
    expect(guessChanges(labelled, act("trash"))).toBe(true);
    expect(guessChanges({ ...labelled, labelIds: [] }, act("trash"))).toBe(false);
  });

  it("leaves Sent with Trash, as the server's rows show it", () => {
    const sent = toConversation(conversation(1, { inbox: false, sent: true }));
    expect(guessChanges(sent, act("trash"))).toBe(true);
    expect(guessChanges({ ...sent, sent: false, allMail: false, trash: true }, act("trash"))).toBe(
      false,
    );
  });

  it("returns an untrashed conversation to the inbox, as the server does", () => {
    const trashed = toConversation(conversation(1, { trash: true, inbox: false, allMail: false }));
    expect(guessChanges(trashed, act("untrash"))).toBe(true);
    expect(
      guessChanges({ ...trashed, trash: false, allMail: true, inbox: true }, act("untrash")),
    ).toBe(false);
    expect(guessChanges({ ...trashed, trash: false, allMail: true }, act("untrash"))).toBe(true);
  });

  it("is false for spam only in Spam, true for one in a label", () => {
    const onlySpam = toConversation(conversation(1, { spam: true, inbox: false, allMail: false }));
    expect(guessChanges(onlySpam, act("spam"))).toBe(false);
    expect(guessChanges({ ...onlySpam, labelIds: ["work"] }, act("spam"))).toBe(true);
    expect(guessChanges(onlySpam, act("unspam"))).toBe(true);
  });
});

describe("guess", () => {
  it("returns the conversation with the action's flags, the rest as it was", () => {
    const row = toConversation(conversation(1, { unread: true, labelIds: ["work"] }));
    expect(guess(row, act("archive"))).toEqual({ ...row, inbox: false });
    expect(guess(row, act("spam"))).toEqual({
      ...row,
      spam: true,
      inbox: false,
      allMail: false,
      sent: false,
      labelIds: [],
    });
    expect(row.inbox).toBe(true);
  });
});

describe("placesOf", () => {
  it.each([
    ["an Inbox conversation", {}, ["inbox", "all"]],
    ["a starred one", { starred: true }, ["inbox", "starred", "all"]],
    [
      "one starred only in Trash, out of Starred as All mail",
      { starred: true, inbox: false, allMail: false, trash: true },
      ["trash"],
    ],
    ["an archived one in Sent", { inbox: false, sent: true }, ["sent", "all"]],
    [
      "one in Spam with a label",
      { inbox: false, allMail: false, spam: true, labelIds: ["work"] },
      ["spam", "work"],
    ],
  ])("lists the places of %s", (_, changes, places) => {
    expect(placesOf(toConversation(conversation(1, changes)))).toEqual(places);
  });
});

describe("countChanges", () => {
  const unread = toConversation(conversation(1, { unread: true, labelIds: ["work"] }));

  it("takes one from each place a read conversation is in", () => {
    expect(countChanges(unread, guess(unread, act("read")))).toEqual([
      { accountId: 1, place: "inbox", by: -1 },
      { accountId: 1, place: "all", by: -1 },
      { accountId: 1, place: "work", by: -1 },
    ]);
  });

  it("moves an unread conversation's count from the places it leaves to those it joins", () => {
    expect(countChanges(unread, guess(unread, act("trash")))).toEqual([
      { accountId: 1, place: "trash", by: 1 },
      { accountId: 1, place: "inbox", by: -1 },
      { accountId: 1, place: "all", by: -1 },
      { accountId: 1, place: "work", by: -1 },
    ]);
    expect(countChanges(unread, guess(unread, act("star")))).toEqual([
      { accountId: 1, place: "starred", by: 1 },
    ]);
  });

  it("changes nothing for a read conversation", () => {
    const read = { ...unread, unread: false };
    expect(countChanges(read, guess(read, act("trash")))).toEqual([]);
  });
});

describe("guess of a change", () => {
  const archived = toConversation(conversation(1, { inbox: false, labelIds: ["work"] }));
  const trashed = guess(archived, act("trash"));

  it("puts a deleted conversation back where it was, by the action's undo", () => {
    const undo: Request = { changes: [{ ids: [archived.id], add: ["work"], remove: ["trash"] }] };
    expect(guess(trashed, undo)).toEqual({ ...archived, sent: trashed.sent });
  });

  it("changes only the conversations a change names", () => {
    const other: Request = { changes: [{ ids: ["another"], add: ["inbox"] }] };
    expect(guess(archived, other)).toBe(archived);
  });

  it("sets and clears marks", () => {
    const marked: Request = { changes: [{ ids: [archived.id], starred: true, unread: true }] };
    expect(guess(archived, marked)).toEqual({ ...archived, starred: true, unread: true });
    expect(guessChanges(archived, marked)).toBe(true);
  });
});

/**
 * rowWith returns a conversation with changes.
 */
function rowWith(changes: Partial<ConversationRow>) {
  return toConversation(conversation(1, changes));
}

/**
 * The test conversations' account, which takes actions.
 */
const changers = new Set([1]);

describe("actionsFor", () => {
  const cases: [string, Partial<ConversationRow>, string, Action[]][] = [
    ["an Inbox conversation", {}, "inbox", ["archive", "trash", "spam", "unread", "star"]],
    [
      "an unread, starred one",
      { unread: true, starred: true },
      "inbox",
      ["archive", "trash", "spam", "read", "unstar"],
    ],
    [
      "an archived one, in a label",
      { inbox: false, labelIds: ["work"] },
      "work",
      ["unarchive", "trash", "spam", "unread", "star"],
    ],
    [
      "one only in Spam, in Starred",
      { inbox: false, allMail: false, spam: true },
      "starred",
      ["unspam", "trash", "unread", "star"],
    ],
    [
      "one in the Inbox, in the Spam list",
      { spam: true },
      "spam",
      ["unspam", "trash", "unread", "star"],
    ],
    [
      "one only in Trash",
      { inbox: false, allMail: false, trash: true },
      "all",
      ["untrash", "unread", "star"],
    ],
    [
      "one in the Inbox, in the Trash list",
      { trash: true },
      "trash",
      ["untrash", "unread", "star"],
    ],
  ];
  it.each(cases)("offers %s its state's actions", (_, changes, list, actions) => {
    expect(actionsFor([rowWith(changes)], list, changers)).toEqual(actions);
  });

  it("offers mixed conversations every action any of them offers, in order", () => {
    const rows = [
      rowWith({ unread: true }),
      toConversation(conversation(2, { inbox: false, starred: true })),
    ];
    expect(actionsFor(rows, "all", changers)).toEqual([
      "archive",
      "unarchive",
      "trash",
      "spam",
      "read",
      "unread",
      "star",
      "unstar",
    ]);
  });

  it("offers nothing for no conversations", () => {
    expect(actionsFor([], "inbox", changers)).toEqual([]);
  });

  it("offers nothing for a conversation whose account takes no actions", () => {
    expect(actionsFor([rowWith({})], "inbox", new Set())).toEqual([]);
  });

  it("offers only what the conversations of accounts that take actions offer", () => {
    const other = toConversation(conversation(2, { accountId: 2, unread: true }));
    expect(actionsFor([rowWith({}), other], "inbox", changers)).toEqual([
      "archive",
      "trash",
      "spam",
      "unread",
      "star",
    ]);
  });
});

describe("changersOf", () => {
  it("returns the accounts whose allowedActions list change-mail", () => {
    expect(
      changersOf([
        { id: 1, allowedActions: ["sync", "send", "change-mail", "reconnect"] },
        { id: 2, allowedActions: ["sync", "reconnect", "rename", "disconnect"] },
      ]),
    ).toEqual(new Set([1]));
  });

  it("returns none until the accounts are read", () => {
    expect(changersOf(undefined)).toEqual(new Set());
  });
});

describe("targetsOf", () => {
  const unread = rowWith({ unread: true });
  const archived = toConversation(conversation(2, { inbox: false }));

  it("returns the conversations an action changes, in their order", () => {
    expect(targetsOf([unread, archived], "archive", "all", changers)).toEqual([unread]);
    expect(targetsOf([unread, archived], "unread", "all", changers)).toEqual([archived]);
    expect(targetsOf([unread, archived], "trash", "all", changers)).toEqual([unread, archived]);
  });

  it("leaves out the conversations of accounts that take no actions", () => {
    const other = toConversation(conversation(3, { accountId: 2 }));
    expect(targetsOf([unread, other], "trash", "all", changers)).toEqual([unread]);
  });
});

describe("leavesList", () => {
  const inbox = toConversation(conversation(1, { labelIds: ["work"] }));

  it("is true when the action takes it out of the list's place", () => {
    expect(leavesList(inbox, "archive", ["inbox"], undefined)).toBe(true);
    expect(leavesList(inbox, "trash", ["work"], 1)).toBe(true);
  });

  it("is false when it stays in the list, e.g. archived in a label", () => {
    expect(leavesList(inbox, "archive", ["work"], undefined)).toBe(false);
    expect(leavesList(inbox, "star", ["inbox"], undefined)).toBe(false);
  });

  it("is false while another of a search's places keeps it", () => {
    expect(leavesList(inbox, "archive", ["inbox", "work"], undefined)).toBe(false);
    expect(leavesList(inbox, "trash", ["inbox", "work"], undefined)).toBe(true);
  });

  it("is always true for Mark unread", () => {
    expect(leavesList(inbox, "unread", ["inbox"], undefined)).toBe(true);
  });

  it("follows a change: a move leaves the place it names, a label added keeps it", () => {
    const move = { changes: [{ ids: [inbox.id], add: ["home"], remove: ["work"] }] };
    expect(leavesList(inbox, move, ["work"], undefined)).toBe(true);
    expect(leavesList(inbox, move, ["inbox"], undefined)).toBe(false);
    const label = { changes: [{ ids: [inbox.id], add: ["home"] }] };
    expect(leavesList(inbox, label, ["work"], undefined)).toBe(false);
  });

  it("is false for a change that names other conversations", () => {
    const move = { changes: [{ ids: ["other"], remove: ["work"] }] };
    expect(leavesList(inbox, move, ["work"], undefined)).toBe(false);
  });
});

describe("guess of a change", () => {
  it("lists no labels on a row it leaves wholly in Spam or Trash, as the server's rows", () => {
    const row = toConversation(conversation(1, { labelIds: ["work"] }));
    const trashed = guess(row, {
      changes: [{ ids: [row.id], add: ["trash", "home"], remove: ["inbox"] }],
    });
    expect(trashed).toMatchObject({ trash: true, allMail: false, labelIds: [] });
    const out = guess(
      { ...row, inbox: false, trash: true, allMail: false, labelIds: [] },
      {
        changes: [{ ids: [row.id], add: ["home"], remove: ["trash"] }],
      },
    );
    expect(out).toMatchObject({ trash: false, allMail: true, labelIds: ["home"] });
  });
});

describe("requestOf", () => {
  it("cuts changes to the conversations asked for, leaving out changes that name none", () => {
    const changes = [
      { ids: ["a", "b"], add: ["work"] },
      { ids: ["c"], remove: ["inbox"] },
    ];
    expect(requestOf({ changes }, ["b"])).toEqual({ changes: [{ ids: ["b"], add: ["work"] }] });
    expect(requestOf("archive", ["a"])).toEqual({ action: "archive", ids: ["a"] });
  });
});
