import { retryAfterTime } from "./retry-after";
import type { ApiError } from "./transport";
import { saysUpdating } from "./updating";
import { clockTime } from "@/lib/datetime";

// ===============================================
// Request messages
// ===============================================

// HTTP statuses (RFC 9110) that change what the user is told.

const unprocessable = 422;
const tooManyRequests = 429;
const firstServerError = 500;
const badGateway = 502;
const firstSuccess = 200;
const lastSuccess = 299;
const firstClientError = 400;
const writeMethods = new Set(["POST", "PUT", "PATCH", "DELETE"]);

// The app's words for a failed request.

const cannotReach = "Can't reach amplop.";
const tookTooLong = "amplop took too long to answer.";
const checkValues = "Check what you entered and try again.";
const serverFailed = "Something went wrong on amplop's side. Try again.";
const failed = "Something went wrong. Try again.";
/**
 * Tells the member to try again, so a write that is not safe to repeat passes
 * its own advice to failureMessage.
 */
const uncertainWrite = "This might not have worked. Try again.";
const tooMany = "Too many attempts.";
const tryLater = "Try again later.";

const millisecondsPerMinute = 60_000;
/**
 * A weekday names one day only within the next six.
 */
const longestNamedWait = 6 * 24 * 60 * millisecondsPerMinute;
/**
 * British English, as clockTime's.
 */
const weekday = new Intl.DateTimeFormat("en-GB", { weekday: "long" });

/**
 * uncertainOutcome reports whether err leaves it unknown whether its write
 * took effect: a write that got no status, a 5xx, or a success whose result
 * could not be read. Reads and received rejections, a 503 `updating` among
 * them, are never uncertain; an error without a method counts as a write.
 */
export function uncertainOutcome(err: ApiError): boolean {
  // amplop did not handle the request (root AGENTS.md, "API contract").
  if (saysUpdating(err)) return false;
  // An unknown method might be a write, so it counts as one.
  if (err.method !== undefined && !writeMethods.has(err.method)) return false;
  // Neither a missing response, a 5xx, nor an unreadable success shows the
  // write was rolled back.
  return (
    err.kind === "response" ||
    err.status === undefined ||
    err.status >= firstServerError ||
    reportedSuccess(err.status)
  );
}

/**
 * faultReference returns the code to report err, a failed write, with: only
 * for a fault, since a refusal says itself what to do. It returns undefined
 * for a read, which shows its own requestId (ReadError).
 */
export function faultReference(err: ApiError): string | undefined {
  return uncertainOutcome(err) ? err.requestId : undefined;
}

/**
 * Failure is why a write failed, as RequestError and ConfirmDialog show it:
 * its messages, and the code to report a fault with. No messages is no failure.
 */
export type Failure = { errors: readonly { message: string }[]; requestId?: string };

/**
 * writeFailure returns what to show for err, the error of a write that sends
 * no form, e.g. a mutation's, in the words words gives it; without err, no
 * failure. A form has useFormRequest.
 */
export function writeFailure(err: ApiError | null, words: (err: ApiError) => string): Failure {
  if (!err) return { errors: [] };
  return { errors: [{ message: words(err) }], requestId: faultReference(err) };
}

/**
 * problemExplanation returns the received problem's detail, else its title,
 * trimmed and ended as a sentence, so what follows it does not run on; or
 * undefined when neither has text.
 */
export function problemExplanation(err: ApiError): string | undefined {
  return sentence(err.problem?.detail?.trim() || err.problem?.title?.trim() || undefined);
}

/**
 * noAnswerCause says why err's request got no answer from amplop: it took
 * too long, or could not be reached. It returns undefined when a refusal, a
 * failure of amplop's own, or an unreadable success arrived. A 2xx whose body
 * was cut off or came too slowly counts as no answer, since a read then has
 * nothing to show; uncertainMessage leaves that case out for a write.
 */
function noAnswerCause(err: ApiError): string | undefined {
  const { kind, status } = err;
  // A 502 comes from a proxy that could not reach Go.
  if (status === badGateway) return cannotReach;
  // The status is the answer, even when its body never came.
  if (status !== undefined && status >= firstClientError) return undefined;
  if (kind === "timeout") return tookTooLong;
  return kind === "network" ? cannotReach : undefined;
}

/**
 * uncertainMessage returns why the outcome of err's write is unknown, when
 * that is known, followed by advice, the member's next step: the received
 * problem's explanation, else why no answer came.
 */
function uncertainMessage(err: ApiError, advice: string): string {
  // After a 2xx amplop did answer, so neither cause is true of it.
  const cause =
    problemExplanation(err) ?? (reportedSuccess(err.status) ? undefined : noAnswerCause(err));
  return cause ? `${cause} ${advice}` : advice;
}

/**
 * reportedSuccess reports whether status is a 2xx.
 */
function reportedSuccess(status: number | undefined): boolean {
  return status !== undefined && status >= firstSuccess && status <= lastSuccess;
}

/**
 * userMessage returns safe text for err. A write whose outcome is unknown
 * says it might not have worked and to try again. A 429 also says when to try
 * again.
 */
export function userMessage(err: ApiError): string {
  const { status } = err;

  if (uncertainOutcome(err)) return uncertainMessage(err, uncertainWrite);
  const explanation = problemExplanation(err);
  if (status === tooManyRequests) return `${explanation ?? tooMany} ${retryAdvice(err)}`;
  if (explanation) return explanation;

  if (status === unprocessable) return checkValues;
  const cause = noAnswerCause(err);
  if (cause) return `${cause} Try again.`;
  if (status !== undefined && status >= firstServerError) return serverFailed;
  return failed;
}

/**
 * failureMessage words err as userMessage does, but for a write whose
 * outcome is unknown it says advice, the feature's own words, e.g. "Your
 * password might not have been changed. Try again.", after the cause
 * (uncertainMessage). prefix, e.g. "Couldn't open registration.", goes before
 * a known failure's reason only: an unknown outcome might not have failed.
 */
export function failureMessage(err: ApiError, advice: string, prefix?: string): string {
  if (uncertainOutcome(err)) return uncertainMessage(err, advice);
  return prefix ? `${prefix} ${userMessage(err)}` : userMessage(err);
}

/**
 * retryAdvice says when err's request can be tried again, from its
 * Retry-After header, as a local clock time rounded up to the minute: with
 * the weekday when that is not the day the response arrived. A time already
 * past counts from when the response arrived. Without a usable header, or
 * for a wait over six days, it says "later".
 *
 * DESIGN: a clock time stays true while the message stays on screen, which a
 * duration such as "in 3 minutes" does not; the weekday, unlike "tomorrow",
 * stays true past midnight. It is worked out from when the response arrived,
 * so every render shows the same text.
 */
function retryAdvice(err: ApiError): string {
  if (err.receivedAt === undefined) return tryLater;
  const time = retryAfterTime(err.retryAfter, err.receivedAt);
  // Received data can hold any wait; one too long for a weekday, or for a
  // Date, says "later" instead of an ambiguous or invalid time.
  if (time === undefined || !(time - err.receivedAt <= longestNamedWait)) return tryLater;
  // A past HTTP date would otherwise name a day already gone.
  const earliest = Math.max(time, err.receivedAt);
  // Rounding down would invite a retry the server still refuses.
  const at = new Date(Math.ceil(earliest / millisecondsPerMinute) * millisecondsPerMinute);
  const clock = clockTime.format(at);
  // Some locales end the time with a full stop, e.g. "2:32 p.m.".
  if (sameDay(at, new Date(err.receivedAt))) return sentence(`Try again after ${clock}`);
  return `Try again after ${clock} on ${weekday.format(at)}.`;
}

/**
 * sameDay reports whether a and b fall on the same local calendar day.
 */
function sameDay(a: Date, b: Date): boolean {
  return (
    a.getFullYear() === b.getFullYear() &&
    a.getMonth() === b.getMonth() &&
    a.getDate() === b.getDate()
  );
}

/**
 * sentence returns text ending in a full stop, adding one when it has no
 * final punctuation, e.g. after a problem title; undefined stays undefined.
 */
function sentence(text: string): string;
function sentence(text: string | undefined): string | undefined;
function sentence(text: string | undefined): string | undefined {
  if (text === undefined || /[.!?]$/.test(text)) return text;
  return `${text}.`;
}

// ===============================================
// Field error mapping
// ===============================================

const bodyPrefix = "body.";
const rejected = "This value wasn't accepted.";

type InputMessage = { message: string };
export type FormErrors = {
  fields: Record<string, InputMessage[]>;
  unmatched: InputMessage[];
};

/**
 * Match only rendered fields; errors for other inputs stay visible in the summary.
 * An item of a list a form renders as one field, e.g. body.to[3] for a
 * field "to", marks that field.
 */
export function formErrors(err: ApiError, fieldNames: readonly string[]): FormErrors {
  const fields = new Map<string, InputMessage[]>();
  const unmatched: InputMessage[] = [];

  for (const { location, message } of err.problem?.errors ?? []) {
    const input = { message: message.trim() || rejected };
    const path = location.startsWith(bodyPrefix) ? location.slice(bodyPrefix.length) : undefined;
    const name = path === undefined ? undefined : renderedField(path, fieldNames);
    if (!name) {
      unmatched.push(input);
      continue;
    }

    const messages = fields.get(name) ?? [];
    messages.push(input);
    fields.set(name, messages);
  }

  return { fields: Object.fromEntries(fields), unmatched };
}

/**
 * renderedField returns the field in fieldNames that path names: path
 * itself, or the list holding the item at path. It returns undefined when
 * no rendered field holds path.
 */
function renderedField(path: string, fieldNames: readonly string[]): string | undefined {
  if (fieldNames.includes(path)) return path;
  return fieldNames.find((name) => path.startsWith(`${name}[`));
}

/**
 * formSummary returns the messages for the summary under a form's button
 * after a failed request: message, the request's own text, then the input
 * errors in errors that match no rendered field. It returns none when every
 * input error matched a field.
 */
export function formSummary(message: string, errors: FormErrors): InputMessage[] {
  // The fields then hold the whole refusal and focus moves to the first; a
  // request reference is for reporting a fault, which a refused value is not.
  if (Object.keys(errors.fields).length > 0 && errors.unmatched.length === 0) return [];
  return [{ message }, ...errors.unmatched];
}
