import { getResponse } from "msw";
import { beforeEach, expect, test } from "vite-plus/test";
import { ResponseConversationSearchPage } from "@/api/generated/model/responseConversationSearchPage.zod";
import { searchHandlers } from "./search";
import { addMessage, conversations } from "./store";

// The seed's mail, which would change with the demo, takes no part.
beforeEach(() => conversations.clear());

// save files a message with only a subject, in a conversation of its own.
function save(subject: string) {
  addMessage({
    id: crypto.randomUUID(),
    conversationId: crypto.randomUUID(),
    accountId: 1,
    date: Date.UTC(2026, 10, 1),
    from: [],
    to: [],
    cc: [],
    subject,
    text: "",
    bodyPartId: "0",
    parts: [],
    answers: null,
    inbox: true,
    spam: false,
    trash: false,
    sent: false,
    unread: false,
    starred: false,
    labels: new Set(),
  });
}

// find searches for q and returns each result in order: its subject, then
// each part of it that is marked, joined with |. It fails on an answer that
// does not fit the contract.
async function find(q: string): Promise<string[]> {
  const url = `http://localhost/api/v0/conversations/search?q=${encodeURIComponent(q)}`;
  const response = await getResponse([...searchHandlers], new Request(url), {
    baseUrl: "http://localhost",
  });
  const page = ResponseConversationSearchPage.parse(await response?.json());
  return page.data.results.map(({ match }) => {
    const marked = match.subjectMatches.map((m) =>
      match.subject.slice(m.start, m.start + m.length),
    );
    return [match.subject, ...marked].join("|");
  });
}

// The lengths are those of amplop's own search, which the description of
// Search Conversations gives in the API contract; the length of the word
// typed counts, not of the one in the mail.
test.each([
  // Typos.
  ["4 letters, one missing of 5, finds nothing", ["hotel"], "hotl", []],
  ["5 letters, one changed, finds the word", ["hotel"], "hotal", ["hotel|hotel"]],
  ["8 letters, two typos from a word of 9, finds nothing", ["apartment"], "apertmnt", []],
  ["9 letters, two changed, finds the word", ["apartment"], "apertmant", ["apartment|apartment"]],
  ["a number one digit off finds nothing", ["order 4471829"], "4471828", []],
  ["dollars one digit off find nothing", ["pay $4471829"], "$4471828", []],
  ["euros one digit off find the amount", ["pay €4471829"], "€4471828", ["pay €4471829|€4471829"]],

  // Two letters swapped.
  [
    "5 letters, the last two swapped, finds the word below the one typed",
    ["quite", "quiet with friends"],
    "quiet",
    ["quiet with friends|quiet", "quite|quite"],
  ],
  ["5 letters, the first two swapped, finds nothing", ["hotel"], "ohtel", []],
  [
    "12 letters, two swapped, finds the word below the one typed",
    ["consevration", "conservation"],
    "conservation",
    ["conservation|conservation", "consevration|consevration"],
  ],
  [
    "a doubled letter does not count its word twice",
    ["thursday thursday coffee", "coffee coffee thursday"],
    "coffee thursday",
    [
      "thursday thursday coffee|thursday|thursday|coffee",
      "coffee coffee thursday|coffee|coffee|thursday",
    ],
  ],

  // The start of a word.
  [
    "the start of the last word, two letters swapped, finds the word",
    ["receipt"],
    "recepi",
    ["receipt|receipt"],
  ],
  ["the start of a word before the last finds nothing", ["hotel booking"], "hot booking", []],

  // What a word is.
  [
    "an amount finds only the one with its currency sign",
    ["Total $100 due", "Total 100 due"],
    "$100 due",
    ["Total $100 due|$100|due"],
  ],
  ["an amount without the sign after it finds nothing", ["Total 30€ due"], "30 due", []],
  ["a number finds it after a plus sign", ["Call +6281234"], "6281234", ["Call +6281234|6281234"]],
  ["a Thai word finds and marks itself whole", ["ที่นี่"], "ที่นี่", ["ที่นี่|ที่นี่"]],
  ["a phrase finds no longer word", ["hotel bookings"], '"hotel booking"', []],

  // Accents.
  ["an accent left out finds and marks the word", ["the Café"], "cafe", ["the Café|Café"]],
  // As 5 letters, it would find the word by a typo.
  ["4 letters and an accent typed apart count as 4", ["hotel"], "hotl\u0301", []],
  [
    "a phrase finds words whose accents differ",
    ["Café Jose"],
    '"cafe josé"',
    ["Café Jose|Café|Jose"],
  ],
  ["-word leaves out a word whose accents differ", ["lunch Résume"], "lunch -resumé", []],
  ["Japanese ga finds ga and not ka", ["がくせい", "かくせい"], "がくせい", ["がくせい|がくせい"]],
])("%s", async (_name, subjects, q, want) => {
  // Given
  for (const subject of subjects) save(subject);

  // When
  const found = await find(q);

  // Then
  expect(found).toEqual(want);
});
