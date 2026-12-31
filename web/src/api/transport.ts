import type { ZodError, ZodType } from "zod";
import type { ProblemType } from "@/api/generated/model";
import { ResponseReadyStatus } from "@/api/generated/model/responseReadyStatus.zod";
import { ResponseMaintenanceState } from "@/api/generated/model/responseMaintenanceState.zod";
import { ReceivedProblem } from "./received-problem";
import {
  heardKeptOut,
  heardUpdating,
  saysKeptOut,
  saysUpdating,
  shownAfterMs,
  waitUntilOpen,
  waitUntilReady,
} from "./updating";

const problemType = "application/problem+json";
const requestIdHeader = "X-Request-ID";
const retryAfterHeader = "Retry-After";
const noContentStatus = 204;
/**
 * Leave room for delivery around the backend's ten-second work limit.
 */
const requestTimeoutMs = 15_000;
/**
 * How long one readiness question waits: the next one is better than a long
 * wait for this one.
 */
const questionTimeoutMs = 5_000;

/**
 * The addresses of requests that replace this browser's session cookie:
 * finishing two-factor setup ends every session and issues a new one.
 * transport.test.ts holds each to the contract's address.
 */
export const cookieReplacingPaths: readonly string[] = ["/api/v0/totp/enrollment/finish"];

/**
 * The address of the readiness check, the one request that goes while amplop
 * is updating. transport.test.ts holds it to the contract's address.
 */
export const readyPath = "/api/v0/ready";

/**
 * The address of the question whether amplop is under maintenance.
 */
const maintenancePath = "/api/v0/maintenance";

/**
 * What transport takes beside the URL: fetch's options, the success body's
 * schema, and how long to wait while amplop is updating, or maintenance keeps
 * the member out. By default a read waits until ready, or maintenance's end, and
 * a write until an update shows, and never for maintenance; a caller can only
 * shorten a read's wait.
 */
type Init = RequestInit & { schema?: ZodType; patience?: "until-shown" };

/**
 * The settling of the cookie-replacing request now running, if any.
 */
let replacing: Promise<void> | undefined;

const unauthenticatedType: ProblemType = "/api/v0/problems/unauthenticated";

/**
 * Who hears of every 401 of amplop's own (onUnauthorized).
 */
const unauthorizedListeners = new Set<() => void>();

/**
 * onUnauthorized has heard run whenever a request gets a 401 of amplop's own
 * (saysSessionEnded), before its caller sees the failure, and returns the
 * function that stops it.
 *
 * DESIGN: a signed-in operation answers 401 only when no session is left
 * (the root AGENTS.md, "API contract"), so this is where the app learns
 * that a session ended, for every request alike.
 */
export function onUnauthorized(heard: () => void): () => void {
  unauthorizedListeners.add(heard);
  return () => unauthorizedListeners.delete(heard);
}

// ===============================================
// Request failures
// ===============================================

export type ApiErrorKind =
  // Sending or reading failed.
  | "network"
  // Our waiting limit, or one supplied by the caller, expired.
  | "timeout"
  // A complete error response arrived.
  | "http"
  // A complete successful reply did not match its expected body.
  | "response";

/**
 * The method identifies writes even without a response. An unreadable body
 * can still provide a status and request ID, even when no problem could be read.
 */
type ErrorFacts = {
  method?: string;
  status?: number;
  problem?: ReceivedProblem;
  requestId?: string;
  retryAfter?: string;
  receivedAt?: number;
};

/**
 * Keep the actual status separate from the problem's advisory status.
 * A proxy may send HTML, leaving us with a status but no problem.
 */
export class ApiError extends Error {
  readonly kind: ApiErrorKind;
  readonly method?: string;
  readonly status?: number;
  readonly problem?: ReceivedProblem;
  readonly requestId?: string;
  readonly retryAfter?: string;
  /**
   * When the response headers arrived, in milliseconds since the epoch.
   */
  readonly receivedAt?: number;

  constructor(kind: ApiErrorKind, facts: ErrorFacts = {}) {
    super(facts.problem?.detail || facts.problem?.title || "Request failed.");
    this.name = "ApiError";
    this.kind = kind;
    this.method = facts.method;
    this.status = facts.status;
    this.problem = facts.problem;
    this.requestId = facts.requestId;
    this.retryAfter = facts.retryAfter;
    this.receivedAt = facts.receivedAt;
  }
}

/**
 * saysSessionEnded reports whether err is amplop's own 401, told by its
 * problem type, which comes with no other status: this browser has no session.
 *
 * DESIGN: only amplop can say that its session ended. A login page or a proxy
 * in front of it can answer 401 too, while the session is alive, and a lost
 * Sign out would then look done.
 */
export function saysSessionEnded(err: ApiError): boolean {
  return err.problem?.type === unauthenticatedType;
}

/**
 * Orval supplies a generated body type, but request failures use ApiError.
 */
export type ErrorType<_Body> = ApiError;

// ===============================================
// HTTP transport
// ===============================================

/**
 * transport checks JSON responses against their generated success schema.
 */
export function transport<T>(url: string, init: Init & { schema: ZodType<T> }): Promise<T>;
/**
 * transport accepts a schema-less 204 response for bodyless operations.
 */
export function transport<T extends void>(
  url: string,
  init: Init & { schema?: undefined },
): Promise<T>;
export async function transport(url: string, init: Init): Promise<unknown> {
  if (!replacesCookie(url)) return sendOnceReady(url, init);
  // One that replaces the session cookie holds every other request until it
  // settles (sendOnceReady).
  const before = replacing;
  const sent = before ? before.then(() => sendOnceReady(url, init)) : sendOnceReady(url, init);
  const settled = sent.then(
    () => undefined,
    () => undefined,
  );
  replacing = settled;
  void settled.then(() => {
    if (replacing === settled) replacing = undefined;
  });
  return sent;
}

/**
 * replacesCookie reports whether url is one of cookieReplacingPaths.
 */
function replacesCookie(url: string): boolean {
  return cookieReplacingPaths.includes(url.split("?", 1)[0] ?? url);
}

/**
 * sendOnceReady sends the request once amplop is ready, and again when
 * amplop answers that it did not handle it since it is updating, or, for a read,
 * since maintenance keeps the member out.
 *
 * DESIGN: one that waits "until-shown" also counts from its own first refusal,
 * and throws the first one that comes shownAfterMs later or more: it looks at
 * the time only as it is refused, so a question that nobody answers makes the
 * wait longer. Behind a proxy with several copies the question can reach one
 * that is ready each time, and the request one that updates: the state then
 * never shows, and a write would go round for minutes, with nothing said.
 */
async function sendOnceReady(url: string, init: Init): Promise<unknown> {
  const { patience: asked, ...rest } = init;
  const method = init.method ?? "GET";
  const patience = asked ?? (method === "GET" ? "until-ready" : "until-shown");
  // amplop's refusal of this request, if it got one: its own to throw.
  let refused: ApiError | undefined;
  let refusedAt: number | undefined;
  const refusal = (last: ApiError) => refused ?? unsent(last, method);
  for (;;) {
    // oxlint-disable-next-line no-await-in-loop -- one try at a time.
    await waitUntilReady(patience, init.signal ?? undefined, refusal);
    // While a request replaces the session cookie, every other request waits
    // for it to settle, so none carries the cookie it replaces: the server
    // would answer 401, and a page would sign out a member whose session lives
    // on, e.g. one who left the two-factor page mid-request. Looked at before
    // each try, since one may have come while this request waited, for an update
    // or for maintenance's end. It may have met a copy that updates again, so
    // the state is then asked anew.
    if (replacing && !replacesCookie(url)) {
      // oxlint-disable-next-line no-await-in-loop -- one try at a time.
      await replacing;
      continue;
    }
    try {
      // oxlint-disable-next-line no-await-in-loop -- one try at a time.
      return await send(url, rest);
    } catch (err) {
      if (!(err instanceof ApiError)) throw err;
      // Maintenance keeps the member out: a read waits for its end, and a write
      // fails at once.
      if (saysKeptOut(err)) {
        watchMaintenance();
        if (patience === "until-shown") throw err;
        // oxlint-disable-next-line no-await-in-loop -- one try at a time.
        await waitUntilOpen(init.signal ?? undefined);
        continue;
      }
      if (!saysUpdating(err)) throw err;
      refused = err;
      refusedAt ??= Date.now();
      heardUpdating(err, askReady);
      if (patience === "until-shown" && Date.now() - refusedAt >= shownAfterMs) throw err;
    }
  }
}

/**
 * unsent returns the error of a request not sent while amplop updates, from
 * last, amplop's last `updating` answer: the request's own method, and no
 * request ID, since no request was made.
 */
function unsent(last: ApiError, method: string): ApiError {
  const { status, problem, retryAfter } = last;
  return new ApiError("http", { method, status, problem, retryAfter });
}

/**
 * askReady sends the readiness check and returns its failure, if any.
 */
function askReady(): Promise<ApiError | undefined> {
  return send(readyPath, { schema: ResponseReadyStatus }, questionTimeoutMs).then(
    () => undefined,
    // send fails otherwise only for a caller that cancels, and nobody does here.
    (err: ApiError) => err,
  );
}

/**
 * watchMaintenance holds this tab as a member's whom maintenance keeps out: it
 * asks until maintenance ends, and the reads it holds then go on.
 */
export function watchMaintenance(): void {
  heardKeptOut(askMaintenance);
}

/**
 * askMaintenance resolves to whether amplop may still be under maintenance:
 * also when the question fails.
 */
function askMaintenance(): Promise<boolean> {
  return send(maintenancePath, { schema: ResponseMaintenanceState }, questionTimeoutMs).then(
    (answer) => ResponseMaintenanceState.parse(answer).data.underMaintenance,
    () => true,
  );
}

/**
 * send makes one request and checks its answer, as transport describes, and
 * gives up after timeoutMs.
 */
async function send(
  url: string,
  init: RequestInit & { schema?: ZodType },
  timeoutMs = requestTimeoutMs,
): Promise<unknown> {
  // schema is our validation setting, not a fetch option.
  const { schema, ...rest } = init;
  const facts: ErrorFacts = { method: init.method?.toUpperCase() ?? "GET" };

  // One timer covers sending and body reading. Clear it after reading or a
  // failure; the caller can still cancel an obsolete attempt sooner.
  // NOTE: not AbortSignal.timeout, which the tests' fake clock does not move.
  const deadline = new AbortController();
  const signal = init.signal ? AbortSignal.any([init.signal, deadline.signal]) : deadline.signal;
  const timer = setTimeout(() => {
    deadline.abort(new DOMException("Request timed out.", "TimeoutError"));
  }, timeoutMs);

  let res: Response;
  let text: string;
  try {
    // fetch resolves for HTTP errors too; a rejected call has no response facts.
    // oxlint-disable-next-line no-restricted-globals -- the transport is where every request is made.
    res = await fetch(url, { ...rest, signal });

    // Headers arrive before the body finishes. Save them now so a later read
    // failure keeps the actual status and request reference.
    facts.status = res.status;
    facts.requestId = res.headers.get(requestIdHeader) || undefined;
    facts.retryAfter = res.headers.get(retryAfterHeader) ?? undefined;
    facts.receivedAt = Date.now();
    text = res.status === noContentStatus ? "" : await res.text();
  } catch (err) {
    if (isTimeout(signal)) throw new ApiError("timeout", facts);
    if (signal.aborted) throw err;
    throw new ApiError("network", facts);
  } finally {
    clearTimeout(timer);
  }

  let body: unknown;
  try {
    body = JSON.parse(text);
  } catch {
    // The body arrived completely. Invalid JSON keeps the HTTP status; a
    // successful status with this body will fail the success schema below.
    body = undefined;
  }
  // An error status stays an HTTP failure even if its body is HTML or invalid.
  // Parse only the declared problem media type; never invent a problem.
  if (!res.ok) {
    const contentType = res.headers.get("Content-Type")?.split(";", 1)[0]?.trim().toLowerCase();
    if (contentType === problemType) {
      const result = ReceivedProblem.safeParse(body);
      if (result.success) facts.problem = result.data;
    }
    const err = new ApiError("http", facts);
    if (saysSessionEnded(err)) for (const heard of unauthorizedListeners) heard();
    throw err;
  }

  // Orval omits the schema for bodyless operations; accept only 204 there.
  if (!schema || res.status === noContentStatus) {
    if (!schema && res.status === noContentStatus) return undefined;
    logMismatch(
      url,
      schema ? "Expected a response body." : "Expected a 204 response without a body.",
    );
    throw new ApiError("response", facts);
  }

  // A success status alone is not enough: callers need the promised data.
  // An incompatible body is a response failure, not interrupted communication.
  const result = schema.safeParse(body);
  if (result.success) return result.data;
  logMismatch(url, result.error);
  throw new ApiError("response", facts);
}

/**
 * Recognize a deadline from either our timer or the caller's signal.
 */
function isTimeout(signal: AbortSignal): boolean {
  const reason: unknown = signal.reason;
  return (
    signal.aborted &&
    typeof reason === "object" &&
    reason !== null &&
    "name" in reason &&
    reason.name === "TimeoutError"
  );
}

/**
 * Contract mismatches belong in developer diagnostics; screens choose user text.
 */
function logMismatch(url: string, err: ZodError | string): void {
  console.error(`${url}: response does not match the API contract`, err);
}
