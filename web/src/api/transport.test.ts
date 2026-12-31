import { describe, expect, it, vi, type MockInstance } from "vite-plus/test";
import { fakeClock } from "@/test/clock";
import {
  getFinishTOTPEnrollmentUrl,
  getGetMaintenanceUrl,
  getGetReadyUrl,
  requestPasswordResetLink,
} from "./generated/amplop";
import { ResponseHealthStatus } from "./generated/model";
import { userMessage } from "./problem";
import { ApiError, cookieReplacingPaths, onUnauthorized, readyPath, transport } from "./transport";
import { data, noCopy, problem as refusedWith, updating } from "@/test/server";
import { settled } from "@/test/settled";
import { askMaintenanceMs, currentReadiness, shownAfterMs } from "./updating";

const url = "/api/v0/health";
const init = { schema: ResponseHealthStatus };
const deleteMethod = "DELETE";
const httpStatus = {
  ok: 200,
  created: 201,
  noContent: 204,
  unauthorized: 401,
  forbidden: 403,
  conflict: 409,
  unprocessable: 422,
  badGateway: 502,
  unavailable: 503,
};

/**
 * Makes the next fetch answer with this body, status, and content type.
 */
function answer(body: BodyInit | null, status: number, type: string, statusText = ""): void {
  vi.stubGlobal(
    "fetch",
    async () => new Response(body, { status, statusText, headers: { "Content-Type": type } }),
  );
}

/**
 * Silences and records the transport's report of a contract mismatch.
 */
function watchLog(): MockInstance<typeof console.error> {
  return vi.spyOn(console, "error").mockImplementation(() => {});
}

/**
 * Sends the request and returns what it threw.
 */
async function failure(): Promise<ApiError> {
  const err: unknown = await transport(url, init).catch((e: unknown) => e);
  if (!(err instanceof ApiError)) throw new Error(`not an ApiError: ${String(err)}`);
  return err;
}

describe("transport", () => {
  it("returns a body that matches the schema", async () => {
    answer(JSON.stringify({ data: { status: "ok" } }), 200, "application/json");

    await expect(transport(url, init)).resolves.toEqual({ data: { status: "ok" } });
  });

  it("labels a request with no response a network failure", async () => {
    vi.stubGlobal("fetch", async () => {
      throw new TypeError("Failed to fetch");
    });

    const err = await failure();
    expect(err.kind).toBe("network");
    expect(err.problem).toBeUndefined();
    expect(err.status).toBeUndefined();
    expect(err.receivedAt).toBeUndefined();
  });

  it("labels Go's Problem Details with their status", async () => {
    const problem = { status: 409, title: "Conflict", detail: "name is taken" };
    answer(JSON.stringify(problem), 409, "application/problem+json");

    const err = await failure();
    expect(err.kind).toBe("http");
    expect(err.status).toBe(409);
    expect(err.problem).toEqual(problem);
  });

  it("labels the proxy's plain-text 502 with its status", async () => {
    answer("Bad Gateway", 502, "text/plain");

    const err = await failure();
    expect(err.kind).toBe("http");
    expect(err.status).toBe(502);
    expect(err.problem).toBeUndefined();
  });

  it("labels a body that breaks the contract a response failure", async () => {
    const log = watchLog();
    answer("<html></html>", 200, "text/html");

    const err = await failure();
    expect(err.kind).toBe("response");
    expect(err.status).toBe(200);
    expect(err.problem).toBeUndefined();
    expect(log).toHaveBeenCalledOnce();
  });

  it("requires the exact problem media type", async () => {
    const problem = { type: "/problems/taken", status: 409, title: "Conflict" };
    answer(JSON.stringify(problem), 409, "application/problem+json-extra", "Conflict");

    const err = await failure();
    expect(err.kind).toBe("http");
    expect(err.status).toBe(409);
    expect(err.problem).toBeUndefined();
  });

  it("labels JSON of the wrong shape a response failure", async () => {
    const log = watchLog();
    answer(JSON.stringify({ openapi: "3.1.0" }), 200, "application/json");

    const err = await failure();
    expect(err.kind).toBe("response");
    expect(log).toHaveBeenCalledOnce();
  });

  it("drops fields the schema does not know", async () => {
    answer(JSON.stringify({ data: { status: "ok", uptime: 42 } }), 200, "application/json");

    await expect(transport(url, init)).resolves.toEqual({ data: { status: "ok" } });
  });

  it("rethrows a request the caller cancelled as is", async () => {
    const cancelled = new DOMException("The operation was aborted.", "AbortError");
    vi.stubGlobal("fetch", async () => {
      throw cancelled;
    });
    const caller = new AbortController();
    caller.abort();

    await expect(transport(url, { ...init, signal: caller.signal })).rejects.toBe(cancelled);
  });

  it("returns no data for a schema-less 204 operation", async () => {
    answer(null, httpStatus.noContent, "");

    await expect(transport(url, { method: deleteMethod })).resolves.toBeUndefined();
  });

  it("does not read a body for a 204 operation", async () => {
    const response = new Response(null, { status: httpStatus.noContent });
    const read = vi.spyOn(response, "text");
    vi.stubGlobal("fetch", async () => response);

    await expect(transport(url, { method: deleteMethod })).resolves.toBeUndefined();
    expect(read).not.toHaveBeenCalled();
  });

  it("rejects 204 when the operation promises JSON data", async () => {
    const log = watchLog();
    answer(null, httpStatus.noContent, "");

    const err = await failure();

    expect(err.kind).toBe("response");
    expect(err.status).toBe(httpStatus.noContent);
    expect(log).toHaveBeenCalledOnce();
  });

  it.each([
    { status: httpStatus.ok, body: "" },
    { status: httpStatus.ok, body: JSON.stringify({ data: { status: "ok" } }) },
    { status: httpStatus.created, body: "" },
  ])(
    "rejects status $status with body '$body' for a bodyless operation",
    async ({ status, body }) => {
      const log = watchLog();
      vi.stubGlobal(
        "fetch",
        async () =>
          new Response(body, {
            status,
            headers: { "X-Request-ID": "unexpected-response-reference" },
          }),
      );

      await expect(transport(url, { method: deleteMethod })).rejects.toMatchObject({
        kind: "response",
        status,
        method: deleteMethod,
        requestId: "unexpected-response-reference",
      });
      expect(log).toHaveBeenCalledOnce();
    },
  );

  it("preserves HTTP errors for a bodyless operation", async () => {
    const problem = { type: "/api/v0/problems/unauthenticated", detail: "Sign in to continue." };
    vi.stubGlobal(
      "fetch",
      async () =>
        new Response(JSON.stringify(problem), {
          status: httpStatus.unauthorized,
          headers: {
            "Content-Type": "application/problem+json",
            "X-Request-ID": "sign-out-reference",
          },
        }),
    );

    await expect(transport(url, { method: deleteMethod })).rejects.toMatchObject({
      kind: "http",
      status: httpStatus.unauthorized,
      method: deleteMethod,
      problem,
      requestId: "sign-out-reference",
    });
  });
});

describe("onUnauthorized", () => {
  it("hears amplop's own 401, before its caller sees the failure, and nothing else", async () => {
    const unauthenticated = JSON.stringify({ type: "/api/v0/problems/unauthenticated" });
    const heard: string[] = [];
    const stop = onUnauthorized(() => heard.push("401"));
    try {
      answer("", httpStatus.conflict, "text/plain");
      await failure();
      // A proxy in front of amplop, or a wrong password.
      answer("", httpStatus.unauthorized, "text/plain");
      await failure();
      answer(
        JSON.stringify({ type: "/api/v0/problems/invalid-credentials" }),
        httpStatus.unauthorized,
        "application/problem+json",
      );
      await failure();
      expect(heard).toEqual([]);

      answer(unauthenticated, httpStatus.unauthorized, "application/problem+json");
      const err = await transport(url, init).catch((e: unknown) => {
        heard.push("caller");
        return e;
      });
      expect(err).toBeInstanceOf(ApiError);
      expect(heard).toEqual(["401", "caller"]);
    } finally {
      stop();
    }

    answer(unauthenticated, httpStatus.unauthorized, "application/problem+json");
    await failure();
    expect(heard).toEqual(["401", "caller"]);
  });
});

describe("received error facts", () => {
  it("says a generated write that loses its response might not have worked", async () => {
    vi.stubGlobal("fetch", async () => {
      throw new TypeError("Connection lost");
    });

    const err: unknown = await requestPasswordResetLink({ email: "ana@example.com" }).catch(
      (error: unknown) => error,
    );

    if (!(err instanceof ApiError)) throw new Error("Expected an API failure");
    expect(err.method).toBe("POST");
    expect(userMessage(err)).toBe("Can't reach amplop. This might not have worked. Try again.");
  });

  it("keeps a generated write's status and reference with an unreadable success", async () => {
    watchLog();
    vi.stubGlobal(
      "fetch",
      async () =>
        new Response("{", {
          status: httpStatus.created,
          headers: { "X-Request-ID": "write-reference" },
        }),
    );

    const err: unknown = await requestPasswordResetLink({ email: "ana@example.com" }).catch(
      (error: unknown) => error,
    );

    if (!(err instanceof ApiError)) throw new Error("Expected an API failure");
    expect(err.status).toBe(httpStatus.created);
    expect(err.requestId).toBe("write-reference");
    expect(userMessage(err)).toBe("This might not have worked. Try again.");
  });

  it("keeps actual status separate from the received problem and request ID", async () => {
    const problem = {
      type: "/api/v0/problems/name-conflict",
      title: "Name conflict",
      detail: "Choose another name.",
      status: httpStatus.conflict,
    };
    vi.stubGlobal(
      "fetch",
      async () =>
        new Response(JSON.stringify(problem), {
          status: httpStatus.unavailable,
          headers: {
            "Content-Type": "application/problem+json; charset=utf-8",
            "X-Request-ID": "request-reference",
            "Retry-After": "3",
          },
        }),
    );
    const before = Date.now();
    const error = await failure();
    expect(error.kind).toBe("http");
    expect(error.status).toBe(httpStatus.unavailable);
    expect(error.problem).toEqual(problem);
    expect(error.requestId).toBe("request-reference");
    expect(error.retryAfter).toBe("3");
    // Retry advice counts from when the headers arrived.
    expect(error.receivedAt).toBeGreaterThanOrEqual(before);
    expect(error.receivedAt).toBeLessThanOrEqual(Date.now());
  });

  it.each([
    { body: "<html>Private proxy diagnostics</html>", type: "text/html" },
    { body: "{", type: "application/problem+json" },
    { body: "null", type: "application/problem+json" },
    { body: "[]", type: "application/problem+json" },
  ])("keeps unusable error body $body as HTTP facts without a problem", async ({ body, type }) => {
    vi.stubGlobal(
      "fetch",
      async () =>
        new Response(body, {
          status: httpStatus.badGateway,
          headers: { "X-Request-ID": "proxy-reference", "Content-Type": type },
        }),
    );
    const error = await failure();
    expect(error.kind).toBe("http");
    expect(error.status).toBe(httpStatus.badGateway);
    expect(error.problem).toBeUndefined();
    expect(error.requestId).toBe("proxy-reference");
    expect(error.message).not.toContain("Private proxy diagnostics");
  });

  it.each([httpStatus.ok, httpStatus.unprocessable, httpStatus.unavailable])(
    "retains status %s and reference when body reading fails",
    async (status) => {
      vi.stubGlobal(
        "fetch",
        async () =>
          new Response(
            new ReadableStream({
              start(controller) {
                controller.error(new TypeError("connection lost"));
              },
            }),
            {
              status,
              headers: {
                "Content-Type": "application/problem+json",
                "X-Request-ID": "body-reference",
                "Retry-After": "3",
              },
            },
          ),
      );
      const error = await failure();
      expect(error.kind).toBe("network");
      expect(error.status).toBe(status);
      expect(error.requestId).toBe("body-reference");
      expect(error.retryAfter).toBe("3");
      expect(error.problem).toBeUndefined();
    },
  );

  // received-problem.test.ts holds the rules for reading a problem. This one
  // case proves the transport reads a problem by them: a body passed on as it
  // came would keep the three bad members.
  it("ignores incorrectly typed standard members but keeps usable detail", async () => {
    vi.stubGlobal(
      "fetch",
      async () =>
        new Response(
          JSON.stringify({
            status: "503",
            title: [],
            type: "bad reference",
            detail: "Try again later.",
          }),
          {
            status: httpStatus.unavailable,
            headers: { "Content-Type": "application/problem+json" },
          },
        ),
    );
    const error = await failure();
    expect(error.status).toBe(httpStatus.unavailable);
    expect(error.problem).toEqual({ detail: "Try again later." });
  });

  it("does not mistake a caller timeout for deliberate cancellation", async () => {
    const timeout = new DOMException("Time budget exceeded", "TimeoutError");
    const caller = new AbortController();
    caller.abort(timeout);
    vi.stubGlobal("fetch", async () => {
      throw timeout;
    });
    await expect(transport(url, { ...init, signal: caller.signal })).rejects.toMatchObject({
      kind: "timeout",
    });
  });

  it("keeps deliberate cancellation during body reading outside ApiError", async () => {
    const cancelled = new DOMException("Obsolete request", "AbortError");
    const caller = new AbortController();
    vi.stubGlobal(
      "fetch",
      async () =>
        new Response(
          new ReadableStream({
            start(controller) {
              caller.abort();
              controller.error(cancelled);
            },
          }),
          { status: httpStatus.ok },
        ),
    );
    await expect(transport(url, { ...init, signal: caller.signal })).rejects.toBe(cancelled);
  });
});

/**
 * serveUpdating stands in for a copy of amplop that is updating until the test
 * sets ready, and answers with onceReady from then on. It numbers its answers
 * in X-Request-ID. sent holds the address of every request.
 */
function serveUpdating(onceReady: (address: string) => Response | Promise<Response> = noContent) {
  const copy = { ready: false, sent: [] as string[] };
  vi.stubGlobal("fetch", async (address: string) => {
    copy.sent.push(address);
    const requestId = `request-${copy.sent.length}`;
    let res = updating();
    if (copy.ready) {
      res = address === readyPath ? data({ status: "ready" }) : await onceReady(address);
    }
    res.headers.set("X-Request-ID", requestId);
    return res;
  });
  return copy;
}

const healthy = () => Response.json({ data: { status: "ok" } });
const noContent = () => new Response(null, { status: 204 });
const labels = "/api/v0/labels";

describe("the readiness check", () => {
  it("is asked at the contract's address", () => {
    // Given
    const inContract = getGetReadyUrl();

    // Then
    expect(readyPath).toBe(inContract);
  });

  it("is given up after 5 s with no answer, and asked again", async () => {
    // Given a copy that says it is updating, and then answers no question.
    const clock = fakeClock();
    let asked = 0;
    vi.stubGlobal("fetch", async (address: string, { signal }: RequestInit) => {
      if (address !== readyPath) return updating();
      asked++;
      return new Promise<Response>((_, reject) =>
        signal?.addEventListener("abort", () => reject(signal.reason)),
      );
    });
    void transport(url, init);

    // When the first question, asked after 1 s, has waited its 5 s, and the
    // second one its 1 s.
    await clock.advance(6_999);
    expect(asked).toBe(1);
    await clock.advance(1);

    // Then
    expect(asked).toBe(2);
  });
});

/**
 * serveTwoCopies stands in for two copies of amplop behind a proxy that hands
 * the question to the one that is ready and all else to the one that updates,
 * until the test sets ready. sent holds the address of every request but the
 * questions.
 */
function serveTwoCopies() {
  const copies = { ready: false, sent: [] as string[] };
  vi.stubGlobal("fetch", async (address: string) => {
    if (address === readyPath) return data({ status: "ready" });
    copies.sent.push(address);
    return copies.ready ? healthy() : updating();
  });
  return copies;
}

describe("a read while amplop updates", () => {
  it("waits, with nothing but the question sent, and is answered once amplop is ready", async () => {
    // Given
    const clock = fakeClock();
    const copy = serveUpdating(healthy);
    const first = settled(transport(url, init));
    await clock.advance(0);

    // When a second read comes, and the update takes ten minutes.
    const second = settled(transport("/api/v0/health?again", init));
    await clock.advance(10 * 60_000);

    // Then
    expect([first.as, second.as]).toEqual(["pending", "pending"]);
    expect(copy.sent.filter((address) => address !== readyPath)).toEqual([url]);
    copy.ready = true;
    await clock.advance(1_000);
    expect([first.as, second.as]).toEqual(["done", "done"]);
  });

  it("stays held through a proxy's 502 between two tries of the update", async () => {
    // Given
    const clock = fakeClock();
    let state: "updating" | "gone" | "ready" = "updating";
    vi.stubGlobal("fetch", async () => {
      if (state === "ready") return healthy();
      return state === "gone" ? noCopy() : updating();
    });
    const read = settled(transport(url, init));
    await clock.advance(1_000);

    // When
    state = "gone";
    await clock.advance(30_000);

    // Then
    expect(read.as).toBe("pending");
    state = "ready";
    await clock.advance(1_000);
    expect(read.as).toBe("done");
  });

  it("goes only after a request that began to replace the session cookie meanwhile", async () => {
    // Given a held read, then the write that replaces the cookie, held too.
    const clock = fakeClock();
    const finish = cookieReplacingPaths[0];
    let answerFinish: (() => void) | undefined;
    const copy = serveUpdating((address) =>
      address === finish
        ? new Promise((resolve) => (answerFinish = () => resolve(noContent())))
        : healthy(),
    );
    const read = settled(transport(url, init));
    await clock.advance(100);
    const write = settled(transport(finish, { method: "POST" }));

    // When amplop is ready, the write's answer still to come.
    copy.ready = true;
    copy.sent.length = 0;
    await clock.advance(1_000);

    // Then the read would carry the cookie being replaced.
    expect(copy.sent).toEqual([readyPath, finish]);
    answerFinish?.();
    await clock.advance(0);
    expect(copy.sent).toEqual([readyPath, finish, url]);
    expect([write.as, read.as]).toEqual(["done", "done"]);
  });

  it("stays held when the update begins again before that request has gone", async () => {
    // Given a held read, then the write that replaces the cookie, held too, and
    // a question that reaches a copy that is ready just before it stops.
    const clock = fakeClock();
    const finish = cookieReplacingPaths[0];
    const sent: string[] = [];
    let state: "updating" | "ready" | "gone" = "updating";
    vi.stubGlobal("fetch", async (address: string) => {
      if (address !== readyPath) sent.push(address);
      if (state === "gone") return noCopy();
      if (state === "updating") return updating();
      if (address === readyPath) state = "updating";
      return data({ status: "ready" });
    });
    const read = settled(transport(url, init));
    await clock.advance(100);
    const write = settled(transport(finish, { method: "POST" }));
    state = "ready";
    sent.length = 0;

    // When the write is refused as the update shows, and no copy answers then.
    await clock.advance(1_500);
    state = "gone";
    await clock.advance(10_000);

    // Then
    expect(currentReadiness()).toBe("shown");
    expect(write.as).toBeInstanceOf(ApiError);
    expect(sent).toEqual([finish]);
    expect(read.as).toBe("pending");
  });

  it("ends with its caller's reason as the caller gives up", async () => {
    // Given
    const clock = fakeClock();
    serveUpdating();
    const caller = new AbortController();
    const read = settled(transport(url, { ...init, signal: caller.signal }));
    await clock.advance(3_000);
    expect(read.as).toBe("pending");

    // When
    const reason = new Error("left the page");
    caller.abort(reason);
    await clock.advance(0);

    // Then
    expect(read.as).toBe(reason);
  });

  it("waits on while copies of amplop disagree, until the one it reaches is ready", async () => {
    // Given
    const clock = fakeClock();
    const copies = serveTwoCopies();
    const read = settled(transport(url, init));
    await clock.advance(60_000);
    expect(read.as).toBe("pending");

    // When
    copies.ready = true;
    await clock.advance(5_000);

    // Then
    expect(read.as).toBe("done");
  });

  it("is refused once the update shows when its caller waits no longer", async () => {
    // Given
    const clock = fakeClock();
    serveUpdating();

    // When
    const read = settled(transport(url, { ...init, patience: "until-shown" }));
    await clock.advance(shownAfterMs - 1);
    expect(read.as).toBe("pending");
    await clock.advance(1);

    // Then
    expect(read.as).toMatchObject({ status: 503, method: "GET" });
  });
});

/**
 * serveKeptOut answers a member whom maintenance keeps out, whose question
 * whether it has ended gets each of answers in turn, the last one from then on.
 * The member is let in from the question on after which only the last answer is
 * left, so a read that goes on too early is answered.
 */
function serveKeptOut(...answers: (() => Response)[]): void {
  let out = true;
  vi.stubGlobal("fetch", async (address: string) => {
    if (address === getGetMaintenanceUrl()) {
      const next = answers.length > 1 ? answers.shift() : answers[0];
      out = answers.length > 1;
      return next?.();
    }
    return out ? refusedWith(httpStatus.forbidden, "/api/v0/problems/session-on-hold") : healthy();
  });
}

describe("a read while maintenance keeps the member out", () => {
  it("waits through a question that fails", async () => {
    // Given
    const clock = fakeClock();
    serveKeptOut(noCopy, () => data({ underMaintenance: false }));
    const read = settled(transport(url, init));

    // When
    await clock.advance(askMaintenanceMs);

    // Then
    expect(read.as).toBe("pending");
  });

  it("goes on once amplop says that maintenance has ended, also after a question that failed", async () => {
    // Given
    const clock = fakeClock();
    serveKeptOut(noCopy, () => data({ underMaintenance: false }));
    const read = settled(transport(url, init));
    await clock.advance(askMaintenanceMs);

    // When
    await clock.advance(askMaintenanceMs);

    // Then
    expect(read.as).toBe("done");
  });

  it("goes only after a request that began to replace the session cookie meanwhile", async () => {
    // Given a held read, then the end of maintenance, which the tab has not
    // heard of, and the write that replaces the cookie, its answer still to come.
    const clock = fakeClock();
    const finish = cookieReplacingPaths[0];
    const sent: string[] = [];
    let out = true;
    let answerFinish: (() => void) | undefined;
    vi.stubGlobal("fetch", async (address: string) => {
      if (address === getGetMaintenanceUrl()) return data({ underMaintenance: out });
      sent.push(address);
      if (address === finish)
        return new Promise((resolve) => (answerFinish = () => resolve(noContent())));
      return out
        ? refusedWith(httpStatus.forbidden, "/api/v0/problems/session-on-hold")
        : healthy();
    });
    const read = settled(transport(url, init));
    await clock.advance(0);
    out = false;
    const write = settled(transport(finish, { method: "POST" }));
    sent.length = 0;

    // When the tab hears of the end, and then the write's answer comes.
    await clock.advance(askMaintenanceMs);
    const atTheEnd = { state: currentReadiness(), sent: [...sent] };
    answerFinish?.();
    await clock.advance(0);

    // Then: sent at the end, the read would have carried the old cookie.
    expect(atTheEnd).toEqual({ state: "ready", sent: [finish] });
    expect(sent).toEqual([finish, url]);
    expect([write.as, read.as]).toEqual(["done", "done"]);
  });

  it("ends with its caller's reason as the caller gives up", async () => {
    // Given
    const clock = fakeClock();
    serveKeptOut(() => data({ underMaintenance: true }));
    const caller = new AbortController();
    const read = settled(transport(url, { ...init, signal: caller.signal }));
    await clock.advance(0);
    const reason = new Error("left the page");

    // When
    caller.abort(reason);
    await clock.advance(0);

    // Then
    expect(read.as).toBe(reason);
  });

  it("is not what a visitor's form refused for maintenance starts", async () => {
    // Given
    vi.stubGlobal("fetch", async () =>
      refusedWith(httpStatus.forbidden, "/api/v0/problems/under-maintenance"),
    );

    // When
    const err = await failure();

    // Then
    expect(err.status).toBe(httpStatus.forbidden);
    expect(currentReadiness()).toBe("ready");
  });
});

describe("a write while amplop updates", () => {
  it("is refused after about 2 seconds also while copies of amplop disagree", async () => {
    // Given
    const clock = fakeClock();
    const { sent } = serveTwoCopies();

    // When
    const write = settled(transport(labels, { method: "POST" }));
    await clock.advance(shownAfterMs - 1);
    expect(write.as).toBe("pending");
    await clock.advance(1);

    // Then, and nothing goes out later.
    expect(write.as).toMatchObject({ method: "POST", status: 503 });
    const tries = sent.length;
    await clock.advance(60_000);
    expect(sent).toHaveLength(tries);
  });

  it("is sent again by itself when amplop is ready before the update shows", async () => {
    // Given a restart with nothing to update.
    const clock = fakeClock();
    const copy = serveUpdating();
    const write = settled(transport(labels, { method: "POST" }));
    await clock.advance(200);

    // When
    copy.ready = true;
    await clock.advance(800);

    // Then
    expect(write.as).toBe("done");
    expect(copy.sent).toEqual([labels, readyPath, labels]);
  });

  it("is refused with amplop's own answer to it once the update shows", async () => {
    // Given
    const clock = fakeClock();
    serveUpdating();

    // When
    const write = settled(transport(labels, { method: "POST" }));
    await clock.advance(shownAfterMs);

    // Then
    expect(write.as).toMatchObject({ method: "POST", status: 503, requestId: "request-1" });
  });

  it("is refused unsent while the update shows, with no request code", async () => {
    // Given
    const clock = fakeClock();
    const copy = serveUpdating();
    void transport(url, init);
    await clock.advance(shownAfterMs);
    copy.sent.length = 0;

    // When
    const write = settled(transport(labels, { method: "POST" }));
    await clock.advance(0);

    // Then
    expect(copy.sent).toEqual([]);
    expect(write.as).toMatchObject({
      method: "POST",
      status: 503,
      retryAfter: "1",
      problem: { type: "/api/v0/problems/updating" },
      requestId: undefined,
    });
  });
});

describe("a request that replaces the session cookie", () => {
  it("is the contract's address for finishing two-factor setup", () => {
    expect(cookieReplacingPaths).toEqual([getFinishTOTPEnrollmentUrl()]);
  });

  it("holds every other request until it settles, so none carries the old cookie", async () => {
    const sent: string[] = [];
    let finish: ((res: Response) => void) | undefined;
    vi.stubGlobal("fetch", async (input: string) => {
      sent.push(input);
      if (input !== getFinishTOTPEnrollmentUrl()) return Response.json({ data: { status: "ok" } });
      return new Promise<Response>((resolve) => {
        finish = resolve;
      });
    });

    const replacing = transport(getFinishTOTPEnrollmentUrl(), { method: "POST" }).catch(
      () => undefined,
    );
    const read = transport(url, init);
    await vi.waitFor(() => expect(sent).toEqual([getFinishTOTPEnrollmentUrl()]));

    finish?.(new Response(null, { status: httpStatus.noContent }));
    await replacing;
    await expect(read).resolves.toEqual({ data: { status: "ok" } });
    expect(sent).toEqual([getFinishTOTPEnrollmentUrl(), url]);
  });

  it("holds them after a failure too, then lets them go", async () => {
    const sent: string[] = [];
    vi.stubGlobal("fetch", async (input: string) => {
      sent.push(input);
      if (input === getFinishTOTPEnrollmentUrl()) throw new TypeError("Failed to fetch");
      return Response.json({ data: { status: "ok" } });
    });

    const replacing = transport(getFinishTOTPEnrollmentUrl(), { method: "POST" });
    const read = transport(url, init);

    await expect(replacing).rejects.toBeInstanceOf(ApiError);
    await expect(read).resolves.toEqual({ data: { status: "ok" } });
    expect(sent).toEqual([getFinishTOTPEnrollmentUrl(), url]);
  });
});
