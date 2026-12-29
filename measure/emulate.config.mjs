// The measuring run's Google: a second account for each member, which
// amplop syncs while the load runs. compose.yaml puts it in place of
// google-emulator/emulate.config.mjs, which says what the fields are for.

// A full sync copies 240 list entries a minute and then fetches 80 texts a
// minute (fetchUnitsPerMinute in
// backend/internal/mail/provider/google/messages.go), so this many keep an
// account busy for over 16 minutes. A run (run.sh) takes 12, and its set-up
// some seconds of what is left.
const messagesEach = 1000;
const accounts = 5; // as many as the seeding tool's sizes have members

// amplop copies the last 90 days (Window in backend/internal/mail/mailsync),
// so the mail is dated back from the emulator's start: one message an hour,
// 42 days.
const hour = 60 * 60 * 1000;
const now = Date.now();

const syllables = "ba de fi go ku la me ni po ru sa te vi wo zu xi".split(" ");
// The words of the mail. The 100 commonest make up about half of its text, as
// in real mail: the search index keeps pairs of neighbouring words, so a text
// whose words hardly repeat takes several times the room and longer to index.
const vocabulary = Array.from({ length: 8000 }, (_, i) =>
  [...(i + 16).toString(16)].map((digit) => syllables[parseInt(digit, 16)]).join(""),
);
// C++'s minstd_rand, for numbers that look random and are the same each time.
const next = (state) => (state * 48271) % 2147483647;
// words returns count made-up words, the same for the same n.
function words(n, count) {
  let state = next((n + 1) * 7919);
  const share = () => (state = next(state)) / 2147483647;
  // The sixth power makes the first words of the vocabulary the commonest.
  return Array.from({ length: count }, () => vocabulary[Math.floor(vocabulary.length * share() ** 6)]).join(" ");
}
// length returns how many words the text of message n has: 20 to 419, as many
// as the seeding tool's made-up texts (backend/internal/seed/madeup.go).
const length = (n) => 20 + ((n * 7919) % 400);

const address = (account) => `second${account}@amplop.example`;
const every = (count, make) => Array.from({ length: count }, (_, i) => make(i));

export default {
  google: {
    strict_scopes: true,
    users: every(accounts, (i) => ({
      email: address(i + 1),
      name: `Second ${i + 1}`,
      uid: `20000000000000000000${i + 1}`,
    })),
    oauth_clients: [
      {
        client_id: process.env.AMPLOP_GOOGLE_CLIENT_ID,
        client_secret: process.env.AMPLOP_GOOGLE_CLIENT_SECRET,
        name: "amplop (measurement)",
        redirect_uris: [new URL("/api/v0/connected-accounts/google/callback", process.env.AMPLOP_PUBLIC_URL).href],
      },
    ],
    messages: every(accounts, (account) =>
      every(messagesEach, (i) => {
        const n = account * messagesEach + i;
        return {
          id: `second-${n}`,
          user_email: address(account + 1),
          to: address(account + 1),
          from: `Sender ${i % 40} <sender${i % 40}@people.example>`,
          subject: words(n, 6),
          body_text: words(n, length(n)),
          body_html: `<p>${words(n, length(n))}</p>`,
          label_ids: ["INBOX", "UNREAD"],
          date: new Date(now - i * hour).toISOString(),
        };
      }),
    ).flat(),
  },
};
