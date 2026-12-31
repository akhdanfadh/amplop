import { onlineManager } from "@tanstack/react-query";
import { vi } from "vite-plus/test";
import type {
  ConnectedAccounts,
  CurrentSession,
  MaintenanceSettings,
  ProblemType,
  RegistrationAvailability,
  ResponseRegistrationSettings,
  RestoreNotice,
  SystemEmailSettings,
} from "@/api/generated/model";
// Only its type: the contract's paths and methods, so a route for a path
// or method the API does not have is a type error.
import type { contract } from "./contract";

const ok = 200;
const unauthenticated = 401;
const forbidden = 403;
const notFound = 404;
const badGateway = 502;
const unavailable = 503;

type Paths = (typeof contract)["paths"];

/**
 * Path is an API path as the contract writes it, e.g.
 * "/api/v0/connected-accounts/{id}/sync".
 */
export type Path = `/api/v0${keyof Paths}`;

/**
 * Method is a method the contract has at path P, e.g. "POST".
 */
export type Method<P extends Path> = P extends `/api/v0${infer K extends keyof Paths}`
  ? Uppercase<keyof Paths[K] & string>
  : never;

/**
 * ReadPath is each path the contract reads with GET.
 */
type ReadPath = { [P in Path]: "GET" extends Method<P> ? P : never }[Path];

/**
 * OperationWith is each operation whose part of the contract fits Shape, as
 * "POST /api/v0/sessions".
 */
type OperationWith<Shape> = {
  [K in keyof Paths]: {
    [M in keyof Paths[K]]: Paths[K][M] extends Shape
      ? `${Uppercase<M & string>} /api/v0${K}`
      : never;
  }[keyof Paths[K]];
}[keyof Paths];

type SignedInOperation = OperationWith<{ security: { sessionCookie: unknown }[] }>;

/**
 * VisitorOperation is each operation the contract lets a visitor call, those
 * that need no session cookie.
 */
type VisitorOperation = Exclude<OperationWith<unknown>, SignedInOperation>;

/**
 * KeptOutOperation is each signed-in operation whose 403 the contract gives no
 * `session-on-hold`.
 */
type KeptOutOperation = Exclude<
  SignedInOperation,
  OperationWith<{
    responses: {
      "403": {
        content: { "application/problem+json": { examples: { sessionOnHold: unknown } } };
      };
    };
  }>
>;

/**
 * The operations a signed-out server still answers. The type holds the
 * list to the contract: a missing or extra operation is a type error.
 */
const visitorOperations: Record<VisitorOperation, true> = {
  "GET /api/v0/health": true,
  "GET /api/v0/maintenance": true,
  "GET /api/v0/ready": true,
  "GET /api/v0/registration": true,
  "GET /api/v0/setup": true,
  "POST /api/v0/email-verifications/redeem": true,
  "POST /api/v0/password-reset/links": true,
  "POST /api/v0/password-reset/links/redeem": true,
  "POST /api/v0/registration/links": true,
  "POST /api/v0/registration/links/redeem": true,
  "POST /api/v0/sessions": true,
  "POST /api/v0/sessions/totp": true,
  "POST /api/v0/setup": true,
};

/**
 * A signed-in member's session, as the session read answers it.
 */
export const memberSession: CurrentSession = {
  email: "ana@example.com",
  emailVerified: true,
  role: "member",
  underMaintenance: false,
  maintenanceReason: null,
  keptOut: false,
};

/**
 * A signed-in administrator's session.
 */
export const adminSession: CurrentSession = { ...memberSession, role: "admin" };

/**
 * The session of a member whom a maintenance started by hand keeps out.
 */
export const keptOutSession: CurrentSession = {
  ...memberSession,
  underMaintenance: true,
  maintenanceReason: "by-hand",
  keptOut: true,
};

/**
 * What a server still answers a session that maintenance keeps out: the two
 * that such a session may call, and Google's redirect, which answers every
 * browser by itself. The type holds the list to the contract, as
 * visitorOperations'.
 */
const keptOutOperations: Record<KeptOutOperation, true> = {
  "DELETE /api/v0/sessions/current": true,
  "GET /api/v0/connected-accounts/google/callback": true,
  "GET /api/v0/sessions/current": true,
};

/**
 * What amplop answers such a session's every other request
 * (keptOutProblem, backend/internal/identity/identityapi/session_access.go).
 */
export const onHoldDetail =
  "Only administrators can use amplop during maintenance. Try again afterwards.";

/**
 * System email settings that are saved and passed a test, so an
 * administrator's frame shows no banner about it.
 */
export const testedSystemEmail: SystemEmailSettings = {
  host: "smtp.example.com",
  port: 465,
  security: "tls",
  username: "amplop@example.com",
  hasPassword: true,
  fromAddress: "amplop@example.com",
  fromName: "amplop",
  testedAt: "2026-11-12T09:38:00Z",
  savedAt: "2026-11-12T09:38:00Z",
  savedByEmail: "ana@example.com",
  changeShownUntil: null,
};

/**
 * Registration as an administrator reads it, closed, with system email that
 * passed its test, so it can be opened.
 */
export const registrationClosed: ResponseRegistrationSettings["data"] = {
  allowedActions: ["open", "close"],
  status: "closed",
  systemEmailTested: true,
};

/**
 * What can be done to a restore's maintenance: end it, since system email has
 * passed a test since the restore, or choose what the end does with members'
 * passwords, which stop working unless they are kept.
 */
export const restoredMaintenance: MaintenanceSettings = {
  allowedActions: ["end", "choose-passwords"],
  keepPasswords: false,
  systemEmailTestedSinceRestore: true,
};

/**
 * The notice of a restore, as an account of the restored data has it until it
 * dismisses it.
 */
export const restoreNotice: RestoreNotice = {
  restoredAt: "2026-11-02T08:14:00Z",
  dataAsOf: "2026-11-01T22:41:00Z",
  dismissedAt: null,
};

/**
 * A member's accounts list with no account, while syncing runs.
 */
const noAccounts: ConnectedAccounts = { accounts: [], syncStopped: false };

/**
 * Registration as a visitor reads it, closed.
 */
const closed: RegistrationAvailability = { open: false };

/**
 * Asked is one request the server got: its method, its path with the
 * search, e.g. "/api/v0/conversations?place=inbox", its URL, the values of
 * its route's {parameters} by name, its JSON body parsed (undefined
 * without one), and its headers.
 */
export type Asked = {
  method: string;
  path: string;
  url: URL;
  params: Record<string, string>;
  body: unknown;
  headers: Headers;
};

/**
 * Handler answers one request, asked. earlier answers it as the route
 * this one replaced does, e.g. after a wait or for the requests the
 * handler leaves alone. To hold the answer it awaits the promise of
 * held(), which the test resolves.
 */
export type Handler = (
  asked: Asked,
  earlier: () => Promise<Response>,
) => Response | Promise<Response>;

/**
 * Server is a fake amplop API behind fetch. on answers method at path
 * with handler from then on, and once only the next such request; path is
 * the contract's, and its {parameters} match one segment each. Of two
 * routes that match a request, the one with fewer parameters answers, and
 * of two alike the later one, so a test can replace a route. A once
 * route that passes the request on to earlier still counts as used. session is
 * the member's session, which the session read answers; set it to
 * undefined to end it, and every operation that needs one answers a 401. One
 * that maintenance keeps out, e.g. keptOutSession, gets the 403 of a session on
 * hold instead, but for keptOutOperations.
 * requests holds every request in order, and unknown those no route
 * knew, which got a 404 and fail the test (expectAllAnswered). fetch is
 * what install puts in fetch's place.
 */
export type Server = {
  on: <P extends Path>(method: Method<P>, path: P, handler: Handler) => void;
  once: <P extends Path>(method: Method<P>, path: P, handler: Handler) => void;
  session: CurrentSession | undefined;
  requests: Asked[];
  unknown: Asked[];
  fetch: (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>;
  install: () => Server;
};

type Route = { method: string; pattern: RegExp; names: string[]; handler: Handler; once: boolean };

/**
 * The servers installed since the last expectAllAnswered.
 */
let installed: Server[] = [];

/**
 * fakeServer returns a Server that answers as a quiet amplop does, one
 * with nothing to report: setup is done, the session read answers
 * session, or a 401 without one, the member has no connected account and
 * syncing runs, system email is saved and tested, registration is closed,
 * amplop is under maintenance only when session says so, and it is ready.
 * Those are the reads the app's frame, sign-in, the page that asks for a reset
 * link, and a failed message body make on their own, so a test adds only its
 * page's routes; its own route for any of them replaces the quiet answer.
 */
export function fakeServer(session?: CurrentSession): Server {
  const routes: Route[] = [];
  const add = (method: string, path: string, handler: Handler, once: boolean) => {
    routes.push({ method, ...patternOf(path), handler, once });
  };
  const server: Server = {
    on: (method, path, handler) => add(method, path, handler, false),
    once: (method, path, handler) => add(method, path, handler, true),
    session,
    requests: [],
    unknown: [],
    fetch: async (input, init) => {
      // As a browser's: a cancelled request is never sent. A read that held for
      // the end of maintenance would else be refused again after its test, and
      // start the state in the next one.
      init?.signal?.throwIfAborted();
      const request = input instanceof Request ? input : undefined;
      const { method, url } = targetOf(input, init);
      const text = typeof init?.body === "string" ? init.body : await request?.clone().text();
      const asked: Asked = {
        method,
        path: url.pathname + url.search,
        url,
        params: {},
        body: json(text),
        headers: new Headers(init?.headers ?? request?.headers),
      };
      server.requests.push(asked);

      // A route with parameters is never a visitor's, so the path as asked is
      // enough to tell.
      const operation = `${asked.method} ${url.pathname}`;
      if (!(operation in visitorOperations)) {
        if (!server.session) return problem(unauthenticated, "/api/v0/problems/unauthenticated");
        if (server.session.keptOut && !(operation in keptOutOperations))
          return problem(forbidden, "/api/v0/problems/session-on-hold", {
            title: "Session on hold",
            detail: onHoldDetail,
          });
      }
      // The routes that match, the one to answer first: fewest
      // parameters, then latest.
      const matching = routes
        .map((route, index) => ({ route, index }))
        .filter(({ route }) => route.method === asked.method && route.pattern.test(url.pathname))
        // oxlint-disable-next-line unicorn/no-array-sort -- a copy; tsconfig's lib has no toSorted.
        .sort((a, b) => a.route.names.length - b.route.names.length || b.index - a.index)
        .map(({ route }) => route);
      const answer = async (nth: number): Promise<Response> => {
        if (nth >= matching.length) {
          server.unknown.push(asked);
          return problem(notFound, "/api/v0/problems/not-found");
        }
        const route = matching[nth];
        if (route.once) routes.splice(routes.indexOf(route), 1);
        const values = route.pattern.exec(url.pathname) ?? [];
        asked.params = Object.fromEntries(
          route.names.map((name, i) => [name, decodeURIComponent(values[i + 1])]),
        );
        return route.handler(asked, () => answer(nth + 1));
      };
      return answer(0);
    },
    install: () => {
      vi.stubGlobal("fetch", vi.fn(server.fetch));
      installed.push(server);
      return server;
    },
  };
  // The root asks whether amplop still needs its first administrator.
  server.on("GET", "/api/v0/setup", () => data({ status: "done" }));
  server.on("GET", "/api/v0/sessions/current", () => data(server.session));
  // The signed-in frame's sync banner.
  server.on("GET", "/api/v0/connected-accounts", () => data(noAccounts));
  // An administrator's banners about system email.
  server.on("GET", "/api/v0/system-email", () => data({ settings: testedSystemEmail }));
  // Sign-in asks whether to offer registration.
  server.on("GET", "/api/v0/registration", () => data(closed));
  // Sign-in, the page that asks for a reset link, and a kept-out member's tab
  // ask whether amplop is under maintenance.
  server.on("GET", "/api/v0/maintenance", () =>
    data({ underMaintenance: server.session?.underMaintenance ?? false }),
  );
  // A message body that failed asks whether amplop is updating.
  server.on("GET", "/api/v0/ready", () => data({ status: "ready" }));
  return server;
}

/**
 * patternOf returns what matches the paths a request for path can have, each
 * of its {parameters} as one segment, and the parameters' names in order.
 */
function patternOf(path: string): { pattern: RegExp; names: string[] } {
  const names: string[] = [];
  const pattern = path.replaceAll(/\{(\w+)\}/g, (_, name: string) => {
    names.push(name);
    return "([^/]+)";
  });
  return { pattern: new RegExp(`^${pattern}$`), names };
}

/**
 * targetOf returns the method and the whole URL that fetch, called with input
 * and init, asks for.
 */
function targetOf(input: RequestInfo | URL, init?: RequestInit): { method: string; url: URL } {
  const request = input instanceof Request ? input : undefined;
  const href = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
  return {
    method: (init?.method ?? request?.method ?? "GET").toUpperCase(),
    // The app asks by path alone, e.g. "/api/v0/places". Node has no page
    // whose address would complete it, so any origin does there.
    url: new URL(href, globalThis.location?.href ?? "http://amplop.test"),
  };
}

/**
 * expectAllAnswered throws an Error naming each request that no route of
 * a server installed since its last call knew, e.g. "Requests without an
 * answer: GET /api/v0/places", and forgets those servers. The setup of
 * every test calls it after each test, so a page's read that the fake
 * lacks fails its test; a test about a failed read gives the read a
 * route that answers the failure.
 */
export function expectAllAnswered(): void {
  const unknown = installed.flatMap((server) =>
    server.unknown.map((asked) => `${asked.method} ${asked.path}`),
  );
  installed = [];
  if (unknown.length > 0) {
    throw new Error(
      `Requests without an answer: ${unknown.join(", ")}. Give each a route that answers as the server would.`,
    );
  }
}

/**
 * json returns text parsed as JSON, or undefined when it is none.
 */
function json(text: string | undefined): unknown {
  try {
    return text === undefined ? undefined : JSON.parse(text);
  } catch {
    return undefined;
  }
}

/**
 * data returns the API's answer holding value, { data: value }, with
 * status, 200 when left out.
 */
export function data(value: unknown, status = ok): Response {
  return Response.json({ data: value }, { status });
}

/**
 * problem returns a Problem Details answer with status and type, as the
 * API sends its errors. more overrides or adds members, e.g. detail or a
 * 422's errors; retryAfter, in whole seconds, is sent as Retry-After.
 */
export function problem(
  status: number,
  type: ProblemType | "about:blank" = "about:blank",
  { retryAfter, ...more }: { retryAfter?: number } & Record<string, unknown> = {},
): Response {
  return Response.json(
    { type, status, title: "Failed", detail: "It failed.", ...more },
    {
      status,
      headers: {
        "Content-Type": "application/problem+json",
        ...(retryAfter !== undefined && { "Retry-After": String(retryAfter) }),
      },
    },
  );
}

/**
 * held returns a promise for a handler to await, which holds its answer
 * until the test calls resolve.
 *
 * NOTE: this stands in for Promise.withResolvers, a type error under
 * tsconfig's lib, ES2022. The lib also types the app's code, which must
 * not call what older browsers lack, so it stays.
 */
export function held(): { promise: Promise<void>; resolve: () => void } {
  const settle: { resolve?: () => void } = {};
  const promise = new Promise<void>((resolve) => {
    settle.resolve = resolve;
  });
  return { promise, resolve: () => settle.resolve?.() };
}

/**
 * holdReads keeps the answer to each read of one of paths from server until the
 * test calls resolve; server then answers as before.
 */
export function holdReads(server: Server, ...paths: ReadPath[]): { resolve: () => void } {
  const answers = held();
  for (const path of paths)
    server.on("GET", path, async (_, earlier) => {
      await answers.promise;
      return earlier();
    });
  return answers;
}

/**
 * inFront puts answer in front of the server installed by then: it answers
 * every request from now on. Its amplop passes the request on to that server;
 * its asksFor reports whether the request is one of method at path, as the
 * server's own routes tell.
 */
function inFront(
  answer: (
    amplop: () => Promise<Response>,
    asksFor: (method: string, path: Path) => boolean,
  ) => Response | Promise<Response>,
): void {
  const server = globalThis.fetch;
  vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
    const asked = targetOf(input, init);
    return answer(
      () => server(input, init),
      (method, path) => asked.method === method && patternOf(path).pattern.test(asked.url.pathname),
    );
  });
}

/**
 * atGateway has something in front of amplop, e.g. a proxy, answer the next
 * request of method at path with answer, which may call lose. path is the
 * contract's, as in Server.on. It also answers while nobody is signed in, when
 * the fake server gives a 401 before any route. It stands in front of the
 * server installed by then.
 */
export function atGateway<P extends Path>(
  method: Method<P>,
  path: P,
  answer: () => Response,
): void {
  let answered = false;
  inFront((amplop, asksFor) => {
    if (answered || !asksFor(method, path)) return amplop();
    answered = true;
    return answer();
  });
}

/**
 * keepSilent leaves each read of path without an answer from now on until the
 * test calls resolve, also while nobody is signed in; the server then answers
 * as things are by then. It stands in front of the server installed by then.
 */
export function keepSilent(path: ReadPath): { resolve: () => void } {
  const answers = held();
  inFront(async (amplop, asksFor) => {
    if (asksFor("GET", path)) await answers.promise;
    return amplop();
  });
  return answers;
}

/**
 * codeEveryAnswer gives each answer from now on requestId as its request code,
 * as amplop does, also the 401 the fake server gives before any route. It
 * stands in front of the server installed by then.
 */
export function codeEveryAnswer(requestId: string): void {
  inFront(async (amplop) => {
    const answer = await amplop();
    answer.headers.set("X-Request-ID", requestId);
    return answer;
  });
}

/**
 * What amplop answers a request it did not handle because it is starting or
 * updating (updatingProblem, backend/internal/infra/httpapi/updating.go).
 */
export const updatingDetail =
  "amplop is starting or updating. Nothing was changed. Try again in a moment.";

/**
 * updating returns amplop's 503 `updating`, with the wait it asks for.
 */
export function updating(): Response {
  return problem(unavailable, "/api/v0/problems/updating", {
    title: "Updating",
    detail: updatingDetail,
    retryAfter: 1,
  });
}

/**
 * noCopy returns a proxy's own 502, with no copy of amplop behind it.
 */
export function noCopy(): Response {
  return new Response("<html>Bad gateway</html>", {
    status: badGateway,
    headers: { "Content-Type": "text/html" },
  });
}

/**
 * Copy is a copy of amplop behind a proxy. Its state, which the test sets,
 * says what it answers: "ready" as the server does, "updating" with its 503,
 * and "gone", between two tries of an update that fails, with the proxy's 502.
 */
export type Copy = { state: "ready" | "updating" | "gone" };

/**
 * copyThatUpdates puts a copy, in state, in front of the server installed by
 * then, and returns it. What it refuses never reaches the server's requests.
 */
export function copyThatUpdates(state: Copy["state"] = "ready"): Copy {
  const copy: Copy = { state };
  inFront((amplop) => {
    if (copy.state === "updating") return updating();
    return copy.state === "gone" ? noCopy() : amplop();
  });
  return copy;
}

/**
 * Connection is the browser's connection to the server installed by then. drop
 * loses every request from then on and has the browser report it, as in a
 * tunnel; restore brings it back.
 */
export type Connection = { drop: () => void; restore: () => void };

/**
 * connection returns the page's Connection, up until the test drops it.
 */
export function connection(): Connection {
  let up = true;
  inFront((amplop) => (up ? amplop() : lose()));
  const set = (now: boolean) => {
    up = now;
    onlineManager.setOnline(now);
  };
  return { drop: () => set(false), restore: () => set(true) };
}

/**
 * gatewayLogin is a proxy's own 401: a login page, and no problem.
 */
export function gatewayLogin(): Response {
  return new Response("<html>Log in</html>", {
    status: unauthenticated,
    headers: { "Content-Type": "text/html" },
  });
}

/**
 * lose loses the answer, for a handler to call after it acted: fetch
 * rejects as it does when the connection drops.
 */
export function lose(): never {
  throw new TypeError("Failed to fetch");
}
