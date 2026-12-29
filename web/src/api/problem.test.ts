import { describe, expect, it } from "vite-plus/test";
import {
  failureMessage,
  formErrors,
  formSummary,
  problemExplanation,
  uncertainOutcome,
  userMessage,
} from "./problem";
import type { ProblemType } from "./generated/model";
import { ApiError } from "./transport";

const httpStatus = {
  created: 201,
  conflict: 409,
  unprocessable: 422,
  internalServerError: 500,
  badGateway: 502,
  unavailable: 503,
  gatewayTimeout: 504,
};

const serviceBusyType: ProblemType = "/api/v0/problems/service-busy";
const updatingType: ProblemType = "/api/v0/problems/updating";

describe("uncertainOutcome", () => {
  it.each([
    ["no response", new ApiError("network", { method: "POST" })],
    ["no response and no known method", new ApiError("network")],
    ["a timeout before any status", new ApiError("timeout", { method: "PUT" })],
    ["a 5xx", new ApiError("http", { method: "DELETE", status: httpStatus.unavailable })],
    [
      "an unreadable success",
      new ApiError("response", { method: "POST", status: httpStatus.created }),
    ],
    [
      "a success cut off mid-body",
      new ApiError("network", { method: "PATCH", status: httpStatus.created }),
    ],
  ])("is true for a write with %s", (_, err) => {
    expect(uncertainOutcome(err)).toBe(true);
  });

  it.each([
    ["a received rejection", new ApiError("http", { method: "POST", status: httpStatus.conflict })],
    [
      "a rejection whose body timed out",
      new ApiError("timeout", { method: "POST", status: httpStatus.unprocessable }),
    ],
    ["a read with no response", new ApiError("network", { method: "GET" })],
    [
      "a read's 5xx",
      new ApiError("http", { method: "GET", status: httpStatus.internalServerError }),
    ],
    [
      "a write amplop did not handle because it is updating",
      new ApiError("http", {
        method: "POST",
        status: httpStatus.unavailable,
        problem: { type: updatingType },
      }),
    ],
  ])("is false for %s", (_, err) => {
    expect(uncertainOutcome(err)).toBe(false);
  });
});

describe("problemExplanation", () => {
  it("prefers the detail, trimmed", () => {
    const err = new ApiError("http", {
      problem: { title: "Conflict", detail: " Choose another name. " },
    });

    expect(problemExplanation(err)).toBe("Choose another name.");
  });

  it("falls back to the title, ended as a sentence", () => {
    const err = new ApiError("http", { problem: { title: "Conflict", detail: "  " } });

    expect(problemExplanation(err)).toBe("Conflict.");
  });

  it("is undefined without a problem or any text in it", () => {
    expect(problemExplanation(new ApiError("network"))).toBeUndefined();
    expect(problemExplanation(new ApiError("http", { problem: { title: " " } }))).toBeUndefined();
  });
});

describe("failureMessage", () => {
  const advice = "Your password might not have been changed. Try again.";
  const prefix = "Couldn't change your password.";

  it.each([
    ["without a prefix", undefined, "The link has expired."],
    ["after its prefix", prefix, "Couldn't change your password. The link has expired."],
  ])("says why a refused write failed, %s, without the advice", (_, before, message) => {
    // Given a write the server refused.
    const err = new ApiError("http", {
      method: "POST",
      status: httpStatus.conflict,
      problem: { detail: "The link has expired." },
    });

    // When it is worded.
    const said = failureMessage(err, advice, before);

    // Then the reason is the server's.
    expect(said).toBe(message);
  });

  // One row a branch of the cause, then the facts that take it away.
  it.each([
    ["no answer came", "network", {}, "Can't reach amplop. "],
    [
      "a proxy could not reach amplop",
      "http",
      { status: httpStatus.badGateway },
      "Can't reach amplop. ",
    ],
    ["the answer took too long", "timeout", {}, "amplop took too long to answer. "],
    [
      "the server explained its failure",
      "http",
      { status: httpStatus.unavailable, problem: { detail: "The service is restarting." } },
      "The service is restarting. ",
    ],
    [
      "the server explained its 502",
      "http",
      { status: httpStatus.badGateway, problem: { detail: "The email could not be sent." } },
      "The email could not be sent. ",
    ],
    ["the server failed unexplained", "http", { status: httpStatus.internalServerError }, ""],
    ["a failure's body never came", "timeout", { status: httpStatus.internalServerError }, ""],
    ["a success was unreadable", "response", { status: httpStatus.created }, ""],
    ["a success was cut off", "network", { status: httpStatus.created }, ""],
    ["a success's body took too long", "timeout", { status: httpStatus.created }, ""],
  ] as const)("gives the advice, without the prefix, when %s", (_, kind, facts, cause) => {
    // Given a write whose outcome is unknown.
    const err = new ApiError(kind, { method: "POST", ...facts });

    // When it is worded.
    const said = failureMessage(err, advice, prefix);

    // Then a known cause comes first, and nothing says the write failed.
    expect(said).toBe(`${cause}${advice}`);
  });
});

describe("userMessage", () => {
  it.each(["POST", "PUT", "PATCH", "DELETE"])(
    "asks for another try when a %s outcome is unknown",
    (method) => {
      const err = new ApiError("network", { method });

      expect(userMessage(err)).toBe("Can't reach amplop. This might not have worked. Try again.");
    },
  );

  it.each([
    httpStatus.internalServerError,
    httpStatus.badGateway,
    httpStatus.unavailable,
    httpStatus.gatewayTimeout,
  ])("does not assume a write rolled back after HTTP %s", (status) => {
    const err = new ApiError("http", { method: "POST", status });

    expect(userMessage(err)).toContain("This might not have worked. Try again.");
  });

  // What a failed write says, by how much of its answer arrived. The other
  // causes of an unknown outcome are failureMessage's rows, above.
  it.each([
    [
      "does not say a write failed when waiting for its answer times out",
      new ApiError("timeout", { method: "POST" }),
      "amplop took too long to answer. This might not have worked. Try again.",
    ],
    [
      "keeps a known rejection when reading its explanation times out",
      new ApiError("timeout", { method: "POST", status: httpStatus.unprocessable }),
      "Check what you entered and try again.",
    ],
    [
      "keeps a known write rejection's explanation",
      new ApiError("http", {
        method: "POST",
        status: httpStatus.conflict,
        problem: { detail: "The counter is full." },
      }),
      "The counter is full.",
    ],
    [
      "keeps a write rejection when its body is interrupted",
      new ApiError("network", { method: "POST", status: httpStatus.unprocessable }),
      "Check what you entered and try again.",
    ],
  ])("%s", (_, err, message) => {
    expect(userMessage(err)).toBe(message);
  });

  it.each([
    ["a read", "GET", "The server is busy and could not finish the request in time."],
    [
      "a write",
      "POST",
      "The server is busy and could not finish the request in time. This might not have worked. Try again.",
    ],
  ])("words Go's service-busy 503 for %s", (_, method, message) => {
    // A write may have committed before its request ran out of time.
    const err = new ApiError("http", {
      method,
      status: httpStatus.unavailable,
      retryAfter: "10",
      problem: {
        type: serviceBusyType,
        title: "Service busy",
        detail: "The server is busy and could not finish the request in time.",
      },
    });

    expect(userMessage(err)).toBe(message);
  });

  it.each([
    ["no response", new ApiError("network", { method: "GET" }), "Can't reach amplop. Try again."],
    [
      "a read cut off after its 200",
      new ApiError("network", { method: "GET", status: 200 }),
      "Can't reach amplop. Try again.",
    ],
    [
      "a read whose 200 came with a body that took too long",
      new ApiError("timeout", { method: "GET", status: 200 }),
      "amplop took too long to answer. Try again.",
    ],
    [
      "the proxy's 502",
      new ApiError("http", { method: "GET", status: 502 }),
      "Can't reach amplop. Try again.",
    ],
    [
      "rejected values",
      new ApiError("http", { method: "GET", status: 422 }),
      "Check what you entered and try again.",
    ],
    [
      "a server failure",
      new ApiError("http", { method: "GET", status: 500 }),
      "Something went wrong on amplop's side. Try again.",
    ],
    [
      "a timeout behind a proxy",
      new ApiError("http", { method: "GET", status: 504 }),
      "Something went wrong on amplop's side. Try again.",
    ],
    [
      "a contract mismatch",
      new ApiError("response", { method: "GET" }),
      "Something went wrong. Try again.",
    ],
    [
      "a conflict without an explanation",
      new ApiError("http", { method: "GET", status: 409 }),
      "Something went wrong. Try again.",
    ],
    [
      "a safe detail for an unfamiliar problem",
      new ApiError("http", {
        method: "GET",
        status: 409,
        problem: { type: "/api/v0/problems/other-conflict", detail: "Choose another name." },
      }),
      "Choose another name.",
    ],
    [
      "actual server status despite a different problem status",
      new ApiError("http", { method: "GET", status: 503, problem: { status: 422 } }),
      "Something went wrong on amplop's side. Try again.",
    ],
    [
      "a read that timed out, without calling it an unreachable server",
      new ApiError("timeout", { method: "GET" }),
      "amplop took too long to answer. Try again.",
    ],
    [
      "the safe detail in place of the title",
      new ApiError("http", {
        method: "GET",
        status: 404,
        problem: { title: "Not Found", detail: "route not found" },
      }),
      "route not found.",
    ],
    [
      "the title alone without a detail",
      new ApiError("http", { method: "GET", status: 502, problem: { title: "Bad Gateway" } }),
      "Bad Gateway.",
    ],
    [
      "a blank received explanation in local words",
      new ApiError("http", {
        method: "GET",
        status: 422,
        problem: { title: " ", detail: "\t" },
      }),
      "Check what you entered and try again.",
    ],
  ])("words %s for the user", (_case, err, message) => {
    expect(userMessage(err)).toBe(message);
  });
});

/**
 * A 422 from Go with these errors[] entries.
 */
function unprocessable(errors: { location: string; message: string }[]): ApiError {
  return new ApiError("http", { method: "GET", status: 422, problem: { errors } });
}

/**
 * clock words a local time on a day of November 2026 as the app does: in
 * English, on the test locale's 12- or 24-hour clock.
 */
function clock(day: number, hour: number, minute: number): string {
  const { hourCycle } = new Intl.DateTimeFormat(undefined, { hour: "numeric" }).resolvedOptions();
  return new Intl.DateTimeFormat("en-GB", { hour: "numeric", minute: "2-digit", hourCycle }).format(
    new Date(2026, 10, day, hour, minute),
  );
}

/**
 * weekdayOf words a day of November 2026 as a weekday, in English.
 */
function weekdayOf(date: number): string {
  return new Intl.DateTimeFormat("en-GB", { weekday: "long" }).format(new Date(2026, 10, date));
}

describe("throttled requests", () => {
  const tooManyRequests = 429;
  // 14:30:20 local time on Sunday 1 November 2026.
  const receivedAt = new Date(2026, 10, 1, 14, 30, 20).getTime();
  const throttled = (retryAfter?: string, detail?: string, problem = detail !== undefined) =>
    new ApiError("http", {
      method: "POST",
      status: tooManyRequests,
      retryAfter,
      receivedAt,
      problem: problem ? { detail } : undefined,
    });
  it.each([
    ["0", 14, 31],
    ["40", 14, 31],
    ["41", 14, 32],
    ["180", 14, 34],
    ["5400", 16, 1],
  ])("rounds a wait of %s seconds up to the minute", (retryAfter, hour, minute) => {
    expect(userMessage(throttled(retryAfter, "Too many failed attempts."))).toBe(
      `Too many failed attempts. Try again after ${clock(1, hour, minute)}.`,
    );
  });

  it("names the day when the time is on another day", () => {
    expect(userMessage(throttled("86400", "Too many failed code attempts."))).toBe(
      `Too many failed code attempts. Try again after ${clock(2, 14, 31)} on ${weekdayOf(2)}.`,
    );
  });

  it("crosses midnight to the next day's name", () => {
    const err = new ApiError("http", {
      method: "POST",
      status: tooManyRequests,
      retryAfter: "0",
      receivedAt: new Date(2026, 10, 1, 23, 59, 30).getTime(),
      problem: { detail: "Too many failed attempts." },
    });
    expect(userMessage(err)).toBe(
      `Too many failed attempts. Try again after ${clock(2, 0, 0)} on ${weekdayOf(2)}.`,
    );
  });

  it("counts a past HTTP date from when the response arrived", () => {
    const header = new Date(2026, 9, 31, 14, 0, 0).toUTCString();
    expect(userMessage(throttled(header, "Too many failed attempts."))).toBe(
      `Too many failed attempts. Try again after ${clock(1, 14, 31)}.`,
    );
  });

  it.each(["518401", "99999999999999", "9".repeat(400)])(
    "says later for a wait over six days (%s seconds)",
    (retryAfter) => {
      expect(userMessage(throttled(retryAfter, "Too many failed attempts."))).toBe(
        "Too many failed attempts. Try again later.",
      );
    },
  );

  it("reads an HTTP date as the time itself", () => {
    const header = new Date(2026, 10, 1, 15, 0, 0).toUTCString();
    expect(userMessage(throttled(header, "Too many failed attempts."))).toBe(
      `Too many failed attempts. Try again after ${clock(1, 15, 0)}.`,
    );
  });

  it.each([undefined, "", "soon"])("says later without a usable wait (%s)", (retryAfter) => {
    expect(userMessage(throttled(retryAfter, "Too many failed attempts."))).toBe(
      "Too many failed attempts. Try again later.",
    );
  });

  it("says later when no response time was recorded", () => {
    const err = new ApiError("http", {
      method: "POST",
      status: tooManyRequests,
      retryAfter: "180",
    });
    expect(userMessage(err)).toBe("Too many attempts. Try again later.");
  });

  it("uses local wording when no problem arrived", () => {
    expect(userMessage(throttled("180"))).toBe(
      `Too many attempts. Try again after ${clock(1, 14, 34)}.`,
    );
  });

  it("ends a title-only problem with a full stop", () => {
    const err = new ApiError("http", {
      method: "POST",
      status: tooManyRequests,
      retryAfter: "180",
      receivedAt,
      problem: { title: "Too many code attempts" },
    });
    expect(userMessage(err)).toBe(`Too many code attempts. Try again after ${clock(1, 14, 34)}.`);
  });
});

describe("formErrors", () => {
  it("keeps safe messages on rendered fields and returns unmatched messages for the summary", () => {
    const err = unprocessable([
      { location: "body.note", message: "Use at most 120 characters." },
      { location: "body.amount", message: "Enter a whole number from 1 to 10." },
      { location: "body.owner", message: "Choose an owner." },
      { location: "query.page", message: "Enter a whole number." },
    ]);

    expect(formErrors(err, ["note", "amount"])).toEqual({
      fields: {
        note: [{ message: "Use at most 120 characters." }],
        amount: [{ message: "Enter a whole number from 1 to 10." }],
      },
      unmatched: [{ message: "Choose an owner." }, { message: "Enter a whole number." }],
    });
  });

  it("matches nested paths exactly and preserves several messages per field", () => {
    const err = unprocessable([
      { location: "body.items[3].tags", message: "Choose at least one tag." },
      { location: "body.items[3].tags", message: "Choose no more than four tags." },
      { location: "body.items[3].name", message: "This field is required." },
    ]);

    expect(formErrors(err, ["items[3].tags"])).toEqual({
      fields: {
        "items[3].tags": [
          { message: "Choose at least one tag." },
          { message: "Choose no more than four tags." },
        ],
      },
      unmatched: [{ message: "This field is required." }],
    });
  });

  it("marks a list rendered as one field with its items' errors", () => {
    const err = unprocessable([
      { location: "body.to[3]", message: "Enter a valid value." },
      { location: "body.top[0]", message: "Enter a whole number." },
      { location: "body.to", message: "Add at least one recipient." },
    ]);

    expect(formErrors(err, ["to"])).toEqual({
      fields: {
        to: [{ message: "Enter a valid value." }, { message: "Add at least one recipient." }],
      },
      unmatched: [{ message: "Enter a whole number." }],
    });
  });

  it("keeps whole-body errors in the summary and gives blank messages a fallback", () => {
    const err = unprocessable([
      { location: "body", message: "Correct the submitted input." },
      { location: "body.note", message: " " },
    ]);

    expect(formErrors(err, ["note"])).toEqual({
      fields: { note: [{ message: "This value wasn't accepted." }] },
      unmatched: [{ message: "Correct the submitted input." }],
    });
  });

  it("maps explicit business input errors even on a 409", () => {
    const err = new ApiError("http", {
      status: 409,
      problem: { errors: [{ location: "body.note", message: "Choose another note." }] },
    });

    expect(formErrors(err, ["note"])).toEqual({
      fields: { note: [{ message: "Choose another note." }] },
      unmatched: [],
    });
  });

  it("has no input errors for a temporary request failure", () => {
    const err = new ApiError("http", {
      status: 503,
      problem: { detail: "The service is restarting." },
    });

    expect(formErrors(err, ["note"])).toEqual({ fields: {}, unmatched: [] });
  });
});

describe("formSummary", () => {
  const message = "Check what you entered and try again.";

  it("is empty when every input error shows on a field", () => {
    const err = unprocessable([
      { location: "body.note", message: "Use at most 120 characters." },
      { location: "body.amount", message: "Enter a whole number from 1 to 10." },
    ]);

    expect(formSummary(message, formErrors(err, ["note", "amount"]))).toEqual([]);
  });

  it("follows the message with the input errors no field shows", () => {
    const err = unprocessable([
      { location: "body.note", message: "Use at most 120 characters." },
      { location: "body", message: "Correct the submitted input." },
    ]);

    expect(formSummary(message, formErrors(err, ["note"]))).toEqual([
      { message },
      { message: "Correct the submitted input." },
    ]);
  });

  it("keeps the message when no input error matches a field", () => {
    const err = unprocessable([{ location: "body.owner", message: "Choose an owner." }]);

    expect(formSummary(message, formErrors(err, ["note"]))).toEqual([
      { message },
      { message: "Choose an owner." },
    ]);
  });

  it("is the message alone for a failure without input errors", () => {
    const err = new ApiError("http", {
      status: httpStatus.unavailable,
      problem: { detail: "The service is restarting." },
    });

    expect(formSummary("The service is restarting.", formErrors(err, ["note"]))).toEqual([
      { message: "The service is restarting." },
    ]);
  });
});
