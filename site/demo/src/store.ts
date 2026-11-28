import type {
  ConversationChange,
  ConversationRow,
  MailAddress,
  PlaceCount,
} from "@/api/generated/model";
import { accounts as seedAccounts, conversations as seedConversations, owner } from "./seed";
import type { SeedFile, SeedMessage } from "./seed";

// The fake's mail, in memory: what amplop's database and the accounts'
// Gmail would hold together. It is built from seed.ts when the page loads,
// so a reload starts it again.
//
// DESIGN: a message keeps Gmail's own flags (inbox, spam, trash, sent,
// unread, starred, labels); a conversation's row and places are worked
// out from them as the contract describes, e.g. a message in Spam or
// Trash counts only there.

export type Account = {
  id: number;
  email: string;
  name: string;
  color: number;
  createdAt: string;
};

export type Label = { id: string; accountId: number; name: string; parent: string | null };

// Part is a file a message carries, at its place in the message.
type Part = SeedFile & { partId: string };

export type Message = {
  id: string;
  conversationId: string;
  accountId: number;
  date: number;
  from: MailAddress[];
  to: MailAddress[];
  cc: MailAddress[];
  subject: string;
  text?: string;
  html?: string;
  bodyPartId: string;
  // Images the HTML shows by cid:, then downloads.
  parts: Part[];
  answers: string | null;
  inbox: boolean;
  spam: boolean;
  trash: boolean;
  sent: boolean;
  unread: boolean;
  starred: boolean;
  labels: Set<string>;
};

export type Conversation = { id: string; accountId: number; messages: Message[] };

// A view: a place every account has.
const views = ["inbox", "starred", "sent", "all", "spam", "trash"] as const;
type View = (typeof views)[number];

// When the page loaded: the seed's dates count back from it.
const loadedAt = Date.now();
const hourMs = 3_600_000;

let serial = 0;

// seedId returns a fixed UUID for the seed's nth thing of a kind, so ids
// read alike on every load. They start with kind and 0000000, so none is
// a seed conversation's own id, e.g. the one the landing page links.
function seedId(kind: string): string {
  serial++;
  return `${kind}0000000-0000-4000-8000-${serial.toString(16).padStart(12, "0")}`;
}

export const accounts: Account[] = seedAccounts.map((account, i) => ({
  id: i + 1,
  email: account.email,
  name: account.name,
  color: account.color,
  createdAt: new Date(loadedAt - (400 - i * 30) * 24 * hourMs).toISOString(),
}));

export const labels = new Map<string, Label>();
export const conversations = new Map<string, Conversation>();

// accountOf returns the account with id, if the member has it.
export function accountOf(id: number): Account | undefined {
  return accounts.find((account) => account.id === id);
}

// address parses "Name <address>" or "me", the account's own address.
function address(text: string, account: Account): MailAddress {
  if (text === "me") return { name: owner, address: account.email };
  const match = /^(.*?)\s*<([^>]+)>$/.exec(text);
  return match ? { name: match[1], address: match[2] } : { name: "", address: text };
}

// fullName returns a label's name with its parents', as Gmail names it.
export function fullName(label: Label): string {
  const parent = label.parent ? labels.get(label.parent) : undefined;
  return parent ? `${fullName(parent)}/${label.name}` : label.name;
}

// labelByName returns account's label with full name, if it has one.
function labelByName(accountId: number, name: string): Label | undefined {
  return [...labels.values()].find((l) => l.accountId === accountId && fullName(l) === name);
}

// partsOf numbers a message's files after its body, as a multipart
// message's parts are: the body 0.0, the files 0.1 on; a message without
// files has its body at 0.
function partsOf(files: SeedFile[]): { bodyPartId: string; parts: Part[] } {
  if (files.length === 0) return { bodyPartId: "0", parts: [] };
  // Images shown by cid: come first, as a related part would hold them.
  const ordered = [...files.filter((f) => f.cid), ...files.filter((f) => !f.cid)];
  const parts: Part[] = [];
  for (const [i, f] of ordered.entries()) parts.push({ ...f, partId: `0.${i + 1}` });
  return { bodyPartId: "0.0", parts };
}

// load fills the labels and conversations from seed.ts.
function load(): void {
  for (const [i, seed] of seedAccounts.entries()) {
    const account = accounts[i];
    for (const name of seed.labels) {
      const slash = name.lastIndexOf("/");
      const parent = slash < 0 ? null : (labelByName(account.id, name.slice(0, slash))?.id ?? null);
      const id = seedId("a");
      labels.set(id, { id, accountId: account.id, name: name.slice(slash + 1), parent });
    }
  }
  for (const seed of seedConversations) {
    const account = accounts[seedAccounts.findIndex((a) => a.key === seed.account)];
    const id = seed.id ?? seedId("c");
    const labelIds = (seed.labels ?? []).map((name) => {
      const label = labelByName(account.id, name);
      if (!label) throw new Error(`Seed label ${name} is not one of ${account.name}'s.`);
      return label.id;
    });
    const where = seed.where ?? "inbox";
    const messages: Message[] = [];
    for (const [n, m] of seed.messages.entries()) {
      messages.push(seedMessage(m, n, { account, conversationId: id, subject: seed.subject }));
    }
    for (const message of messages) {
      message.inbox = where === "inbox" && !message.sent;
      message.spam = where === "spam";
      message.trash = where === "trash";
      for (const labelId of labelIds) message.labels.add(labelId);
      const before = messages[messages.indexOf(message) - 1];
      message.answers = before ? before.id : null;
    }
    conversations.set(id, { id, accountId: account.id, messages });
  }
}

// seedMessage returns the nth message of a seed conversation in account,
// with its flags still unset: load sets them from where the conversation
// is.
function seedMessage(
  m: SeedMessage,
  n: number,
  {
    account,
    conversationId,
    subject,
  }: { account: Account; conversationId: string; subject: string },
): Message {
  const from = address(m.from, account);
  const { bodyPartId, parts } = partsOf(m.files ?? []);
  return {
    id: seedId("d"),
    conversationId,
    accountId: account.id,
    date: loadedAt - m.hoursAgo * hourMs,
    from: [from],
    to: (m.to ?? ["me"]).map((text) => address(text, account)),
    cc: (m.cc ?? []).map((text) => address(text, account)),
    subject: m.subject ?? (n === 0 ? subject : `Re: ${subject}`),
    text: m.text,
    html: m.html,
    bodyPartId,
    parts,
    answers: null,
    inbox: false,
    spam: false,
    trash: false,
    sent: m.from === "me",
    unread: m.unread ?? false,
    starred: m.starred ?? false,
    labels: new Set(),
  };
}

load();

// ===============================================
// Reading
// ===============================================

// The name a style attribute takes while its body is a parsed document.
const styleAside = "data-demo-style";

// readHtml returns html, one of the seed's message bodies, as a document,
// its style attributes renamed (styleAside); writeHtml names them back.
// NOTE: WebKit checks the inline CSS of a document DOMParser makes
// against the page's Content-Security-Policy, which allows none, as the
// one amplop's server sends allows none, and logs every refusal. The
// seed's bodies style only by attribute, never with <style>.
export function readHtml(html: string): Document {
  return new DOMParser().parseFromString(html.replace(/(\s)style(\s*=)/gi, `$1${styleAside}$2`), "text/html");
}

// writeHtml returns doc, from readHtml, as a whole HTML page, its style
// attributes named back.
export function writeHtml(doc: Document): string {
  return `<!DOCTYPE html>${doc.documentElement.outerHTML}`.replaceAll(` ${styleAside}="`, ' style="');
}

// plainText returns a message's body as text: its text, or its HTML's.
export function plainText(message: Message): string {
  if (message.text !== undefined) return message.text;
  const doc = readHtml(message.html ?? "");
  for (const block of doc.querySelectorAll("p, div, li, tr, h1, h2, h3, br")) block.append("\n");
  for (const cell of doc.querySelectorAll("td, th")) cell.append(" ");
  return doc.body.textContent ?? "";
}

// excerpt returns a message's preview, as Gmail makes it: its body's
// start on one line.
export function excerpt(message: Message): string {
  return plainText(message).replace(/\s+/g, " ").trim().slice(0, 200);
}

// live reports whether a message is in neither Spam nor Trash.
function live(message: Message): boolean {
  return !message.spam && !message.trash;
}

// shown returns the messages a conversation shows, oldest first: those in
// neither Spam nor Trash, or when it has none, all of them.
export function shown(conversation: Conversation): Message[] {
  const kept = conversation.messages.filter(live);
  return kept.length > 0 ? kept : conversation.messages;
}

// labelOrder sorts label ids by full name, as rows list them.
export function labelOrder(ids: Iterable<string>): string[] {
  return (
    [...ids]
      .filter((id) => labels.has(id))
      // oxlint-disable-next-line unicorn/no-array-sort -- a new array; tsconfig's lib has no toSorted.
      .sort((a, b) => fullName(labels.get(a)!).localeCompare(fullName(labels.get(b)!)))
  );
}

// row returns a conversation as List Conversations shows it.
export function row(conversation: Conversation): ConversationRow {
  const messages = shown(conversation);
  const kept = conversation.messages.filter(live);
  const newest = messages[messages.length - 1];
  const participants: MailAddress[] = [];
  for (const message of messages) {
    for (const from of message.from) {
      const seen = participants.some((p) => p.address.toLowerCase() === from.address.toLowerCase());
      if (!seen && participants.length < 10) participants.push(from);
    }
  }
  return {
    accountId: conversation.accountId,
    allMail: kept.length > 0,
    date: new Date(newest.date).toISOString(),
    id: conversation.id,
    inbox: kept.some((m) => m.inbox),
    // Only messages in neither Spam nor Trash put it in their labels.
    labelIds: labelOrder(new Set(kept.flatMap((m) => [...m.labels]))),
    latestFrom: newest.from,
    messageCount: messages.length,
    participants,
    preview: excerpt(newest),
    sent: kept.some((m) => m.sent),
    spam: conversation.messages.some((m) => m.spam),
    starred: messages.some((m) => m.starred),
    subject: messages[0].subject,
    trash: conversation.messages.some((m) => m.trash),
    unread: messages.some((m) => m.unread),
  };
}

// isView reports whether place names a view rather than a label.
export function isView(place: string): place is View {
  return (views as readonly string[]).includes(place);
}

// inPlace reports whether a conversation is in place, a view or a label id.
export function inPlace(conversation: Conversation, place: string): boolean {
  const r = row(conversation);
  switch (place) {
    case "inbox":
      return r.inbox;
    case "starred":
      return r.allMail && r.starred;
    case "sent":
      return r.sent;
    case "all":
      return r.allMail;
    case "spam":
      return r.spam;
    case "trash":
      return r.trash;
    default:
      return conversation.messages.some((m) => live(m) && m.labels.has(place));
  }
}

// messageInPlace reports whether search finds a message through place:
// spam and trash through their own messages, any other place through its
// conversation's messages in neither.
export function messageInPlace(message: Message, place: string): boolean {
  if (place === "spam") return message.spam;
  if (place === "trash") return message.trash;
  if (!live(message)) return false;
  const conversation = conversations.get(message.conversationId)!;
  return inPlace(conversation, place);
}

// byNewest sorts rows as every list does: newest first, then by id
// descending.
export function byNewest(a: ConversationRow, b: ConversationRow): number {
  return Date.parse(b.date) - Date.parse(a.date) || (a.id < b.id ? 1 : a.id > b.id ? -1 : 0);
}

// places returns every place of each account with its unread count, as
// List Places answers: the accounts oldest first, each with its views,
// then its labels by name.
export function places(): PlaceCount[] {
  const all = [...conversations.values()];
  const unread = (accountId: number, place: string) =>
    all.filter((c) => c.accountId === accountId && inPlace(c, place) && row(c).unread).length;
  const listed: PlaceCount[] = [];
  for (const account of accounts) {
    for (const place of views) {
      listed.push({
        accountId: account.id,
        name: null,
        parent: null,
        place,
        unread: unread(account.id, place),
      });
    }
    const own = [...labels.values()].filter((label) => label.accountId === account.id);
    // oxlint-disable-next-line unicorn/no-array-sort -- a new array; tsconfig's lib has no toSorted.
    for (const label of own.sort((a, b) => fullName(a).localeCompare(fullName(b)))) {
      listed.push({
        accountId: account.id,
        name: label.name,
        parent: label.parent,
        place: label.id,
        unread: unread(account.id, label.id),
      });
    }
  }
  return listed;
}

// ===============================================
// Changing
// ===============================================

// newestOf returns the message star and unread act on: a conversation's
// newest shown one, for star the newest it did not send when it has one.
function newestOf(conversation: Conversation, received: boolean): Message {
  const messages = shown(conversation);
  const fromOthers = received ? messages.filter((m) => !m.sent) : [];
  const pick = fromOthers.length > 0 ? fromOthers : messages;
  return pick[pick.length - 1];
}

// The actions of Apply Conversation Action.
type Action =
  | "read"
  | "unread"
  | "archive"
  | "unarchive"
  | "trash"
  | "untrash"
  | "star"
  | "unstar"
  | "spam"
  | "unspam";

// act applies action to a conversation as Gmail would.
export function act(conversation: Conversation, action: Action): void {
  const all = conversation.messages;
  switch (action) {
    case "read":
      for (const m of all) m.unread = false;
      return;
    case "unread":
      newestOf(conversation, false).unread = true;
      return;
    case "archive":
      for (const m of all) m.inbox = false;
      return;
    case "unarchive":
      for (const m of shown(conversation)) m.inbox = true;
      return;
    // As amplop's server has Gmail do it: Trash takes the conversation out
    // of the Inbox and Spam, and Move to Inbox from Trash puts it in the
    // Inbox, as Gmail's own web app does. Its labels stay throughout.
    case "trash":
      for (const m of all) Object.assign(m, { trash: true, spam: false, inbox: false });
      return;
    case "untrash":
      for (const m of all) Object.assign(m, { trash: false, inbox: true });
      return;
    case "star":
      newestOf(conversation, true).starred = true;
      return;
    case "unstar":
      for (const m of all) m.starred = false;
      return;
    case "spam":
      for (const m of all) Object.assign(m, { spam: true, trash: false, inbox: false });
      return;
    case "unspam":
      for (const m of all) Object.assign(m, { spam: false, inbox: true });
      return;
  }
}

// change applies one change of Change Conversations to a conversation.
export function change(conversation: Conversation, c: ConversationChange): void {
  const all = conversation.messages;
  for (const place of c.add ?? []) {
    for (const m of all) {
      if (place === "inbox") m.inbox = true;
      else if (place === "spam") Object.assign(m, { spam: true, trash: false });
      else if (place === "trash") Object.assign(m, { trash: true, spam: false });
      else m.labels.add(place);
    }
  }
  for (const place of c.remove ?? []) {
    for (const m of all) {
      if (place === "inbox") m.inbox = false;
      else if (place === "spam") m.spam = false;
      else if (place === "trash") m.trash = false;
      else m.labels.delete(place);
    }
  }
  if (c.starred === true) newestOf(conversation, true).starred = true;
  if (c.starred === false) for (const m of all) m.starred = false;
  if (c.unread === true) newestOf(conversation, false).unread = true;
  if (c.unread === false) for (const m of all) m.unread = false;
}

// State is what undoOf compares of a conversation: its row, and the
// labels its messages have, in Spam or Trash too.
export type State = { row: ConversationRow; labelIds: string[] };

// stateOf returns a conversation's State now.
export function stateOf(conversation: Conversation): State {
  const labelIds = labelOrder(new Set(conversation.messages.flatMap((m) => [...m.labels])));
  return { row: row(conversation), labelIds };
}

// Reach is what an action or a change may change of a conversation, as
// amplop's server reads it: its places, its star, its unread mark. Its
// undo puts back only that.
export type Reach = { places: boolean; star: boolean; unread: boolean };

// reachOfAction returns what action may change: a move, the places; a
// mark, that mark.
export function reachOfAction(action: Action): Reach {
  return {
    places: !["star", "unstar", "read", "unread"].includes(action),
    star: action === "star" || action === "unstar",
    unread: action === "read" || action === "unread",
  };
}

// reachOfChange returns what c may change: its places when it names any,
// and each mark it sets or clears.
export function reachOfChange(c: ConversationChange): Reach {
  return {
    places: (c.add ?? []).length > 0 || (c.remove ?? []).length > 0,
    star: c.starred !== undefined,
    unread: c.unread !== undefined,
  };
}

// undoOf returns the change that puts a conversation back from after to
// before within reach, or undefined when nothing there changed: its
// views and marks as its rows show them, and its labels as its messages
// have them.
//
// DESIGN: amplop's server compares the rows' labels, which a row in
// Spam or Trash leaves out, so its undo of Move to Inbox from Trash also
// takes the labels off. The demo keeps them, as Gmail's Trash does.
export function undoOf(
  { row: before, labelIds: labelsBefore }: State,
  { row: after, labelIds: labelsAfter }: State,
  reach: Reach,
): Omit<ConversationChange, "ids"> | undefined {
  const undo: Omit<ConversationChange, "ids"> = {};
  if (reach.places) {
    const add: string[] = [];
    const remove: string[] = [];
    // As the server's: only some messages were in Trash or Spam, and the
    // change put all of them there. The undo reaches every message, so it
    // takes them all out rather than leave the conversation hidden.
    const was = (place: "inbox" | "spam" | "trash") =>
      before[place] && (place === "inbox" || !before.allMail || after.allMail);
    for (const place of ["inbox", "spam", "trash"] as const) {
      if (was(place) && !after[place]) add.push(place);
      if (!was(place) && after[place]) remove.push(place);
    }
    add.push(...labelsBefore.filter((id) => !labelsAfter.includes(id)));
    remove.push(...labelsAfter.filter((id) => !labelsBefore.includes(id)));
    if (add.length > 0) undo.add = add;
    if (remove.length > 0) undo.remove = remove;
  }
  // A mark only when the change reached it: a move can change the row's
  // marks without changing a message's, as the row reads its marks from
  // the messages it shows.
  if (reach.star && before.starred !== after.starred) undo.starred = before.starred;
  if (reach.unread && before.unread !== after.unread) undo.unread = before.unread;
  return Object.keys(undo).length > 0 ? undo : undefined;
}

// addMessage files a new message in its conversation, making the
// conversation when it is new.
export function addMessage(message: Message): void {
  let conversation = conversations.get(message.conversationId);
  if (!conversation) {
    conversation = { id: message.conversationId, accountId: message.accountId, messages: [] };
    conversations.set(conversation.id, conversation);
  }
  conversation.messages.push(message);
  conversation.messages.sort((a, b) => a.date - b.date);
}

// findMessage returns the message with id and its conversation, if any.
export function findMessage(
  id: string,
): { message: Message; conversation: Conversation } | undefined {
  for (const conversation of conversations.values()) {
    const message = conversation.messages.find((m) => m.id === id);
    if (message) return { message, conversation };
  }
  return undefined;
}
