import { http } from "msw";
import MiniSearch, { type SearchResult } from "minisearch";
import type {
  FoundConversation,
  ResponseConversationSearchPage,
  TextMatch,
} from "@/api/generated/model";
import { conversationSearchPageTotalMax } from "@/api/generated/model/conversationSearchPage.zod";
import {
  searchConversationsParamsLimitDefault,
  searchConversationsParamsQMax,
} from "@/api/generated/model/searchConversationsParams.zod";
import { settle } from "./outgoing";
import { accountNotFound, api, invalid, json, labelNotFound } from "./respond";
import {
  accountOf,
  conversations,
  isView,
  labels,
  messageInPlace,
  plainText,
  row,
  type Message,
} from "./store";

// Search Conversations: MiniSearch finds the words in the messages, as
// amplop's search index would, and the contract's filters keep those
// they allow. Each conversation shows once, through its best message.

// Only the first words count (the contract's q).
const mostWords = 10;

// How much body text a match's preview shows around it.
const previewChars = 160;

type Doc = { id: string; subject: string; from: string; to: string; body: string };

// Query is q read as the contract describes it: words that must match,
// "quoted words" that must match as a phrase, and -words to leave out.
type Query = { words: string[]; phrases: string[]; without: string[] };

// Words as MiniSearch splits them, by letters and digits.
const wordPattern = /[\p{L}\p{N}]+/gu;

// parseQuery reads q into its words, phrases, and words to leave out,
// lowercased and split as the index splits them.
function parseQuery(q: string): Query {
  const query: Query = { words: [], phrases: [], without: [] };
  for (const [, phrase, word] of q.matchAll(/"([^"]*)"?|(\S+)/g)) {
    if (phrase !== undefined) {
      const words = phrase.toLowerCase().match(wordPattern) ?? [];
      if (words.length > 0) query.phrases.push(words.join(" "));
      query.words.push(...words);
    } else if (word.startsWith("-") && word.length > 1) {
      query.without.push(...(word.slice(1).toLowerCase().match(wordPattern) ?? []));
    } else {
      query.words.push(...(word.toLowerCase().match(wordPattern) ?? []));
    }
  }
  query.words = query.words.slice(0, mostWords);
  return query;
}

// addresses returns a list of addresses as searchable text.
const addresses = (list: { name: string; address: string }[]) =>
  list.map((a) => `${a.name} ${a.address}`).join(" ");

// docOf returns the text of a message that search finds words in, by
// field: the index's, and the phrase and -word checks'.
function docOf(m: Message): Doc {
  return {
    id: m.id,
    subject: m.subject,
    from: addresses(m.from),
    to: addresses([...m.to, ...m.cc]),
    body: plainText(m),
  };
}

// index returns a MiniSearch index of every message now. The mail is
// small, so each search builds it again rather than tracking changes.
function index(): { search: MiniSearch<Doc>; byId: Map<string, Message> } {
  const search = new MiniSearch<Doc>({
    fields: ["subject", "from", "to", "body"],
    storeFields: [],
    searchOptions: { boost: { subject: 2, from: 1.5 } },
  });
  const byId = new Map<string, Message>();
  for (const conversation of conversations.values()) {
    for (const m of conversation.messages) {
      byId.set(m.id, m);
      search.add(docOf(m));
    }
  }
  return { search, byId };
}

// tolerance returns how many typos a query word may have: none for a
// number, which matches only exactly, one or two for a longer word.
function tolerance(term: string): number | false {
  if (/^\p{N}+$/u.test(term)) return false;
  if (term.length >= 6) return 2;
  return term.length >= 3 ? 1 : false;
}

// matchesOf returns where terms, whole words as the index holds them,
// are in text, in order and none overlapping.
function matchesOf(text: string, terms: string[]): TextMatch[] {
  const found: TextMatch[] = [];
  for (const word of text.matchAll(wordPattern)) {
    if (terms.includes(word[0].toLowerCase())) {
      found.push({ start: word.index, length: word[0].length });
    }
  }
  return found;
}

// preview returns a message's body around its first match of terms, cut
// with an ellipsis, and where the terms are in it; or the provider's
// excerpt and no matches when its body has none.
function preview(m: Message, terms: string[]): { preview: string; previewMatches: TextMatch[] } {
  const text = plainText(m).replace(/\s+/g, " ").trim();
  const first = matchesOf(text, terms)[0];
  if (!first) return { preview: text.slice(0, 200), previewMatches: [] };
  let start = Math.max(0, first.start - previewChars / 3);
  // Start at a word.
  if (start > 0) start = text.indexOf(" ", start) + 1;
  const end = Math.min(text.length, start + previewChars);
  const cut = (start > 0 ? "…" : "") + text.slice(start, end) + (end < text.length ? "…" : "");
  return { preview: cut, previewMatches: matchesOf(cut, terms) };
}

// keeps reports whether a message passes every filter of url.
function keeps(m: Message, url: URL): boolean {
  const params = url.searchParams;
  const account = params.get("account");
  if (account !== null && m.accountId !== Number(account)) return false;
  const places = params.getAll("place");
  if (!(places.length > 0 ? places : ["all"]).some((p) => messageInPlace(m, p))) return false;
  const from = params.getAll("from").map((a) => a.toLowerCase());
  if (from.length > 0 && !m.from.some((a) => from.includes(a.address.toLowerCase()))) return false;
  const since = params.get("since");
  if (since !== null && m.date < Date.parse(since)) return false;
  const before = params.get("before");
  if (before !== null && m.date >= Date.parse(before)) return false;
  if (params.get("has") === "attachment" && !m.parts.some((p) => !p.cid)) return false;
  return true;
}

export const searchHandlers = [
  http.get(`${api}/conversations/search`, ({ request }) => {
    settle();
    const url = new URL(request.url);
    const params = url.searchParams;
    const q = params.get("q");
    if (q !== null && (q.length > searchConversationsParamsQMax || !/\S/.test(q))) return invalid();
    const account = params.get("account");
    if (account !== null && !accountOf(Number(account))) {
      return accountNotFound();
    }
    if (params.getAll("place").some((p) => !isView(p) && !labels.has(p))) {
      return labelNotFound();
    }

    const { search, byId } = index();
    const query = parseQuery(q ?? "");
    // Each message found, best first, with the indexed words it matched.
    let hits: { message: Message; terms: string[] }[];
    if (query.words.length > 0) {
      const results: SearchResult[] = search.search(query.words.join(" "), {
        combineWith: "AND",
        fuzzy: (term) => tolerance(term),
        // The last word also matches as the start of a longer one.
        prefix: (_term, i, terms) => i === terms.length - 1,
      });
      hits = results.map((r) => ({ message: byId.get(String(r.id))!, terms: r.terms }));
    } else {
      hits = [...byId.values()]
        // oxlint-disable-next-line unicorn/no-array-sort -- a new array; tsconfig's lib has no toSorted.
        .sort((a, b) => b.date - a.date)
        .map((message) => ({ message, terms: [] }));
    }
    hits = hits.filter(({ message }) => {
      if (!keeps(message, url)) return false;
      const { subject, from, to, body } = docOf(message);
      const words = [subject, from, to, body].join(" ").toLowerCase();
      const spaced = (words.match(wordPattern) ?? []).join(" ");
      if (query.phrases.some((phrase) => !` ${spaced} `.includes(` ${phrase} `))) return false;
      return !query.without.some((w) => ` ${spaced} `.includes(` ${w} `));
    });

    // Each conversation once, through its best message.
    const found: FoundConversation[] = [];
    const seen = new Set<string>();
    for (const { message, terms } of hits) {
      if (seen.has(message.conversationId)) continue;
      seen.add(message.conversationId);
      found.push({
        conversation: row(conversations.get(message.conversationId)!),
        match: {
          date: new Date(message.date).toISOString(),
          from: message.from,
          messageId: message.id,
          subject: message.subject,
          subjectMatches: matchesOf(message.subject, terms),
          ...preview(message, terms),
        },
      });
    }
    const page = Number(params.get("page") ?? 1);
    const limit = Number(params.get("limit") ?? searchConversationsParamsLimitDefault);
    return json<ResponseConversationSearchPage>({
      data: {
        results: found.slice((page - 1) * limit, page * limit),
        total: Math.min(found.length, conversationSearchPageTotalMax),
      },
    });
  }),
];
