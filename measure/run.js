// The load of a measuring run, for k6: five members read and search their
// mail while mail syncs into a second account of each. measure/run.sh runs
// it, and gives it the limits, which are of
// https://github.com/akhdanfadh/amplop/issues/35.
import { check } from "k6";
import exec from "k6/execution";
import http from "k6/http";
import { Counter, Trend } from "k6/metrics";

// amplop's own settings, from compose.yaml.
const site = text("AMPLOP_PUBLIC_URL");
const google = text("AMPLOP_GOOGLE_BASE_URL");
// The emulator listens in amplop's own network, where amplop reaches it on
// the loopback address; from here that is amplop's name.
const emulator = google.replace("127.0.0.1", "amplop");
const sessionCookie = "__Host-amplop-session";

// The seeding tool's facts and its members' password.
const facts = JSON.parse(open("/content/seed.json"));
const password = open("/content/seed-password");
const members = facts.members;

const warmUp = setting("WARM_UP_SECONDS");
const measured = setting("MEASURED_SECONDS");

// The limits run.sh gives, in milliseconds for 95 of 100; 0 holds none.
const readLimit = setting("READ_LIMIT");
const searchLimit = setting("SEARCH_LIMIT");

// text returns the environment's value of name. A missing one stops the run.
function text(name) {
  need(__ENV[name], `${name} is not set`);
  return __ENV[name];
}

// setting returns the number run.sh gives as name. A missing one stops the
// run: as a limit it would hold nothing, and the run would pass.
function setting(name) {
  const value = parseFloat(__ENV[name]);
  need(!Number.isNaN(value), `${name} is not a number`);
  return value;
}

// need stops the run before its load unless ok, and says what failed, with
// amplop's answer if there was one. It never gets text of the mail.
function need(ok, failed, answer) {
  if (!ok) throw new Error(answer ? `${failed}: ${answer.status} ${answer.body}` : failed);
}

// What is measured, each kind of request apart, so that a slow one cannot
// hide behind many fast ones. A request without a limit is only recorded.
const requests = {
  inbox: { name: "The inbox's newest page", limit: readLimit },
  list: { name: "Any place at any date", limit: readLimit },
  conversation: { name: "A message: its conversation", limit: readLimit },
  content: { name: "A message: its content", limit: readLimit },
  body: { name: "A message: its HTML", limit: readLimit },
  search: { name: "A search", limit: searchLimit },
  places: { name: "The unread counts" },
};
const mails = {
  automatic: "Automatic mail",
  people: "Mail between people",
  long: "A conversation of more than 10 messages",
};

const opening = new Trend("opening", true);
// Counts what ran to its end: an iteration that throws only logs.
const done = new Counter("done");

// k6 starts each action on time, however slow the answers are: a server
// that falls behind is not spared (an open model:
// https://grafana.com/docs/k6/latest/using-k6/scenarios/concepts/open-vs-closed/).
const load = { executor: "constant-arrival-rate", rate: members, timeUnit: "1s", preAllocatedVUs: 20, maxVUs: 100 };

const ofRequest = (request) => `http_req_duration{scenario:measured,request:${request}}`;
const ofMail = (mail) => `opening{scenario:measured,mail:${mail}}`;

// held returns the thresholds of a row of the record, whose requests or
// messages have limit, if any. Each row needs one that was sent: with none,
// a limit holds, and the record would say of the load what it did not do.
//
// NOTE: k6 keeps numbers apart only for what a threshold names, so a row
// without a limit needs one too
// (https://grafana.com/docs/k6/latest/using-k6/thresholds/#set-thresholds-for-specific-tags).
// It takes no count of times, but the longest of none is 0.
const held = (limit) => [...(limit ? [`p(95)<${limit}`] : []), "max>0"];

export const options = {
  // The proxy's certificate is of its own authority.
  insecureSkipTLSVerify: true,
  // Else k6 logs a request that got no answer with its address, which for a
  // search holds words of the seeded mail; read catches the error
  // (https://grafana.com/docs/k6/latest/using-k6/k6-options/reference/#throw).
  throw: true,
  setupTimeout: "10m",
  scenarios: {
    warmUp: { ...load, duration: `${warmUp}s` },
    measured: { ...load, startTime: `${warmUp}s`, duration: `${measured}s` },
  },
  thresholds: {
    ...Object.fromEntries(Object.entries(requests).map(([request, { limit }]) => [ofRequest(request), held(limit)])),
    ...Object.fromEntries(Object.keys(mails).map((mail) => [ofMail(mail), held()])),
    checks: ["rate==1"],
    "done{scenario:measured}": [`count>=${members * measured}`],
  },
  summaryTrendStats: ["count", "med", "p(95)", "p(99)", "max"],
};

// headers are what the web app's own request carries: a browser sends them
// by itself.
function headers(session, dest = "empty") {
  return {
    Cookie: `${sessionCookie}=${session}`,
    "Accept-Encoding": "gzip, deflate, br, zstd",
    "Sec-Fetch-Site": "same-origin",
    "Sec-Fetch-Dest": dest,
  };
}

// read sends a GET for path as session's member and returns the answer, or
// throws when none came. It checks once that the answer is the expected one:
// 200, and holds of it is true. The record counts these checks as answers.
function read(session, path, request, { dest, holds = () => true } = {}) {
  let answer = null;
  try {
    answer = http.get(site + path, { headers: headers(session, dest), tags: { request, name: request } });
  } catch {
    // The error holds the request's address, so nothing of it is kept.
  }
  check(answer, { [`${request} is as expected`]: (r) => r !== null && r.status === 200 && holds(r) });
  need(answer, `${request} got no answer`);
  return answer;
}

const pick = (list) => list[Math.floor(Math.random() * list.length)];

// dateAt returns the instant share of the way through the seeded mail's
// years, 1 being their end.
function dateAt(share) {
  const [first, last] = [Date.parse(facts.firstDay), Date.parse(facts.lastDay)];
  return new Date(first + share * (last - first)).toISOString();
}

// setup signs each member in, samples what the load opens and searches for
// from their own mail, since no text of the seeded mail is in the
// repository, and connects their second accounts. Those come last, since
// each syncs for a limited time (emulate.config.mjs).
export function setup() {
  needEmulator();
  const all = facts.addresses.map((email) => {
    const session = signIn(email);
    return { session, ...sample(session, email) };
  });
  all.forEach(({ session }, i) => connect(session, `second${i + 1}@amplop.example`));
  return all;
}

// needEmulator stops the run when nothing answers at the emulator's port, as
// after amplop restarted by itself (compose.yaml, "google-emulator").
function needEmulator() {
  let answer = null;
  try {
    answer = http.get(emulator);
  } catch {
    // The error says no more than that nothing answers.
  }
  need(answer, "the Google emulator does not answer: run docker compose restart google-emulator, then this again");
}

function signIn(email) {
  const answer = http.post(`${site}/api/v0/sessions`, JSON.stringify({ email, password }), {
    headers: { "Content-Type": "application/json", Origin: site },
    // k6's own jar would send the session of the member before, and amplop
    // ends the session a sign-in carries.
    jar: new http.CookieJar(),
  });
  need(answer.status === 201, `${email} could not sign in`, answer);
  return answer.cookies[sessionCookie][0].value;
}

const accountsOf = (session) => read(session, "/api/v0/connected-accounts", "accounts").json("data.accounts");

// connect connects email's Gmail account for session's member as a browser
// does, through the emulator's consent page. Its first sync then starts. An
// earlier run's account is disconnected first, or nothing would be left to
// sync.
function connect(session, email) {
  const write = { headers: { ...headers(session), Origin: site } };
  const earlier = accountsOf(session).find((account) => account.email === email);
  if (earlier) {
    const gone = http.del(`${site}/api/v0/connected-accounts/${earlier.id}`, null, write);
    need(gone.status === 200, `${email} could not be disconnected`, gone);
  }
  const started = http.post(`${site}/api/v0/connected-accounts/google`, null, write);
  need(started.status === 200, `connecting ${email} did not start`, started);
  const page = http.get(started.json("data.url").replace(google, emulator));
  const agreed = page.submitForm({ fields: { email }, params: { redirects: 0 } });
  const landed = http.get(agreed.headers.Location, { redirects: 0, headers: headers(session, "document") });
  const end = String(landed.headers.Location);
  need(end.endsWith("outcome=connected"), `connecting ${email} ended at ${end}`, landed);
}

// sample returns what the load reads of email's seeded account: its
// places, conversations by the kind of their mail, and words to search for,
// from 40 pages of 100 spread evenly over the ten years. At the target size
// that is enough that few messages are opened twice, and few enough to leave
// most lists unread; a smaller stack answers mostly from memory.
function sample(session, email) {
  const { id: account } = accountsOf(session).find((one) => one.email === email);
  const places = read(session, "/api/v0/places", "sample")
    .json("data.places")
    .filter((place) => place.accountId === account)
    .map(({ place }) => place);
  const mail = Object.fromEntries(Object.keys(mails).map((kind) => [kind, new Set()]));
  const words = [];
  const pages = 40;
  for (let page = 0; page < pages; page++) {
    // Sent holds only mail between people, which is rare in All mail.
    const place = page % 2 ? "sent" : "all";
    const path = `/api/v0/conversations?place=${place}&account=${account}&limit=100&before=${dateAt(1 - page / pages)}`;
    const answer = read(session, path, "sample");
    // The record says so. The first list is whole: the proxy leaves an answer
    // as small as one of the oldest mail as it is.
    if (page === 0) need(answer.headers["Content-Encoding"], "the proxy did not compress a list");
    for (const row of answer.json("data.conversations")) {
      const automatic = row.latestFrom.some(({ address }) => address.startsWith("notices@"));
      mail[row.messageCount > 10 ? "long" : automatic ? "automatic" : "people"].add(row.id);
      // Two words of one subject, so every search finds mail. Only whole ones
      // between spaces: the index holds "abc.Order" as one word.
      const [first, second] = row.subject.split(/\s+/).filter((word) => /^[A-Za-z]{4,}$/.test(word));
      if (second) words.push([first, second]);
    }
  }
  for (const [kind, ids] of Object.entries(mail)) {
    need(ids.size > 0, `${email} has no mail to open of the kind "${kind}"`);
  }
  return { places, words, mail: Object.fromEntries(Object.entries(mail).map(([kind, ids]) => [kind, [...ids]])) };
}

// Each second every member does the next action of this order: a list, a
// message, a list, and so on, and a search in every tenth.
export default function (all) {
  const n = exec.scenario.iterationInTest;
  const member = all[n % members];
  const turn = Math.floor(n / members);
  // As the web app does every 30 seconds while a list is open.
  if (turn % 30 === 0) read(member.session, "/api/v0/places", "places");
  if (turn % 10 === 9) search(member, Math.floor(turn / 10));
  else if (turn % 2 === 0) openList(member, turn / 2);
  else openMessage(member, Math.floor(turn / 2));
  done.add(1);
}

// openList opens the newest page of the inbox, which the web app opens
// first, and in every other turn any place at any date. Both show every
// account's mail, as the web app does, so also what syncs meanwhile; a label
// is one account's.
function openList({ session, places }, turn) {
  const newest = "/api/v0/conversations?limit=50&place=";
  if (turn % 2) read(session, `${newest}${pick(places)}&before=${dateAt(Math.random())}`, "list");
  else read(session, `${newest}inbox`, "inbox");
}

// openMessage opens a conversation of member's and its newest message: the
// conversation, then that message's content, then each of its HTML bodies in
// a frame. The web app sends the same, and the last two also for each older
// message that is unread, which the load leaves out. The kinds of mail take
// turns, so the numbers do not rest on how rare the seeded mail makes one.
function openMessage({ session, mail }, turn) {
  const kinds = Object.keys(mails);
  const kind = kinds[turn % kinds.length];
  const start = Date.now();
  const messages = read(session, `/api/v0/conversations/${pick(mail[kind])}`, "conversation").json("data.messages");
  const content = read(session, `/api/v0/messages/${messages[messages.length - 1].id}/content`, "content");
  for (const { type, url } of content.json("data.bodies")) {
    if (type === "html") read(session, url, "body", { dest: "iframe" });
  }
  opening.add(Date.now() - start, { mail: kind });
}

// search searches for one word of a subject and for two in turn.
function search({ session, words }, turn) {
  const query = pick(words).slice(0, 1 + (turn % 2)).join(" ");
  read(session, `/api/v0/conversations/search?q=${encodeURIComponent(query)}`, "search", {
    holds: (found) => found.json("data.results").length > 0,
  });
}

// handleSummary prints the run's part of the record.
export function handleSummary({ metrics }) {
  const row = (name, metric, limit) => {
    const { count, med, max, ...rest } = metrics[metric].values;
    const times = [med, rest["p(95)"], rest["p(99)"], max].map((ms) => (count ? `${ms.toFixed(ms < 10 ? 1 : 0)} ms` : "none"));
    return `| ${[name, ...limit, count, ...times].join(" | ")} |`;
  };
  const limitOf = ([request, { limit }]) => {
    if (!limit) return "none";
    const { ok } = metrics[ofRequest(request)].thresholds[`p(95)<${limit}`];
    return `${limit} ms${ok ? "" : ", **exceeded**"}`;
  };
  const { passes, fails } = metrics.checks.values;
  const lines = [
    "## The load",
    "",
    `${members} members at once, each a request for a list, a message, or a search every second, for ${measured} seconds after a warm-up of ${warmUp}.`,
    "Every tenth is a search, for one word of a subject and for two in turn; the others are lists and messages in turn.",
    "Every other list is the inbox's newest page, the rest any place at any date. The kinds of mail opened take turns too.",
    "Opening a message asks for its conversation, then the content and the HTML of the newest message in it, and of no older one that is unread, as the web app would.",
    "The proxy compressed its answers, as the web app asks for.",
    `${metrics["done{scenario:measured}"].values.count} actions ran whole (a run needs ${members * measured}), and ${fails} of ${passes + fails} answers were not the expected one.`,
    "",
    "## The numbers",
    "",
    "| Request | Limit for 95 of 100 | Sent | Half within | 95 of 100 within | 99 of 100 within | The slowest |",
    "|---|---|---|---|---|---|---|",
    ...Object.entries(requests).map((one) => row(one[1].name, ofRequest(one[0]), [limitOf(one)])),
    "",
    "Opening a message, its requests one after another, by the kind of mail. No limit holds these.",
    "",
    "| Mail | Opened | Half within | 95 of 100 within | 99 of 100 within | The slowest |",
    "|---|---|---|---|---|---|",
    ...Object.entries(mails).map(([mail, name]) => row(name, ofMail(mail), [])),
  ];
  return { stdout: `${lines.join("\n")}\n` };
}
