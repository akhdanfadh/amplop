import { HttpResponse, type JsonBodyType } from "msw";
import type { InputError, Problem, ProblemType } from "@/api/generated/model";

// The API's address, as the generated client calls it.
export const api = "/api/v0";

// Answer is the type of every JSON answer here, so a handler's answers,
// a problem among them, share one type.
export type Answer = HttpResponse<JsonBodyType>;

// json returns body as a JSON response. T is the operation's response
// type from the generated client, which every call must give: a body
// that does not fit it then fails the type check.
export function json<T extends JsonBodyType = never>(body: NoInfer<T>, status = 200): Answer {
  return HttpResponse.json<T>(body, { status });
}

// problem returns an amplop problem response (RFC 9457) of type, as the
// server words it.
export function problem(
  status: number,
  type: ProblemType,
  title: string,
  detail: string,
  errors?: InputError[],
): Answer {
  const body: Problem = { type, status, title, detail, ...(errors ? { errors } : {}) };
  // MSW keeps a Content-Type it is given.
  return HttpResponse.json<Problem>(body, {
    status,
    headers: { "Content-Type": "application/problem+json" },
  });
}

// invalid returns the 422 the server sends for rejected inputs, with each
// field's message at its location, e.g. body.name.
export function invalid(errors?: InputError[]): Answer {
  return problem(
    422,
    "/api/v0/problems/validation-error",
    "Invalid request",
    "Correct the rejected request inputs.",
    errors,
  );
}

// readOnly is the demo's answer to a write it does not keep, e.g. a
// settings save: a 403, which the app shows as the failure's reason.
// DESIGN: 403 and not 401, which the app reads as an ended session.
export function readOnly(
  detail = "The demo shows settings but doesn't save them.",
): Answer {
  return problem(403, "/api/v0/problems/forbidden", "Not in the demo", detail);
}

// notFound returns the 404 of a resource the member has no such one of.
export function notFound(type: ProblemType, title: string, detail: string): Answer {
  return problem(404, type, title, detail);
}

// labelNotFound returns the 404 of a label the member has not.
export const labelNotFound = () =>
  notFound(
    "/api/v0/problems/label-not-found",
    "Label not found",
    "The label does not exist. It may have been deleted.",
  );

// accountNotFound returns the 404 of a connected account the member has not.
export const accountNotFound = () =>
  notFound(
    "/api/v0/problems/connected-account-not-found",
    "Account not found",
    "The connected account does not exist.",
  );

// messageNotFound returns the 404 of a message the member has not.
export const messageNotFound = () =>
  notFound(
    "/api/v0/problems/message-not-found",
    "Message not found",
    "The message does not exist. It may have been deleted.",
  );

// readBody returns the request's JSON body checked by schema, a generated
// zod schema, or undefined when it does not fit.
export async function readBody<T>(
  request: Request,
  schema: { safeParse(data: unknown): { success: true; data: T } | { success: false } },
): Promise<T | undefined> {
  let data: unknown;
  try {
    data = await request.json();
  } catch {
    return undefined;
  }
  const parsed = schema.safeParse(data);
  return parsed.success ? parsed.data : undefined;
}

// readFile returns the bytes and Content-Type of name, a file in files/,
// or undefined, with a [demo] warning, when the host's answer is not
// one: not ok, or of a type that wanted refuses. A missing file gets the
// app's shell, from the host's fallback for a path no file has.
export async function readFile(
  name: string,
  wanted: (type: string) => boolean,
): Promise<{ bytes: ArrayBuffer; type: string } | undefined> {
  const file = await fetch(`${import.meta.env.BASE_URL}files/${name}`);
  const type = file.headers.get("Content-Type") ?? "";
  if (!file.ok || !wanted(type)) {
    console.warn("[demo] no such file in files/:", name);
    return undefined;
  }
  return { bytes: await file.arrayBuffer(), type };
}
