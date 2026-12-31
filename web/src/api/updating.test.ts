import { focusManager, onlineManager } from "@tanstack/react-query";
import { describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import { fakeClock } from "@/test/clock";
import { settled } from "@/test/settled";
import { ApiError } from "./transport";
import {
  currentReadiness,
  askMaintenanceMs,
  heardKeptOut,
  heardUpdating,
  leaveMaintenance,
  onReady,
  orShown,
  saysUpdating,
  shownAfterMs,
  stopAsking,
  waitUntilReady,
} from "./updating";

const updatingType = "/api/v0/problems/updating";
const stoppingType = "/api/v0/problems/stopping";
const minuteMs = 60_000;
/**
 * longAfterMs in updating.ts: when an update takes long, or is silent.
 */
const longMs = 5 * minuteMs;

/**
 * refusal returns amplop's `updating` answer, as transport reads it.
 */
function refusal(retryAfter = "1", detail = "Updating."): ApiError {
  return new ApiError("http", {
    status: 503,
    retryAfter,
    problem: { type: updatingType, detail },
  });
}

/**
 * answer returns a failed answer with status, and a problem only with type.
 */
function answer(status: number, type?: string, retryAfter?: string): ApiError {
  return new ApiError("http", { status, retryAfter, problem: type ? { type } : undefined });
}

/**
 * asks returns a question that failure answers, or amplop's "ready" for
 * "ready".
 */
function asks(failure: ApiError | "ready" = refusal()) {
  return vi.fn<() => Promise<ApiError | undefined>>(async () =>
    failure === "ready" ? undefined : failure,
  );
}

/**
 * itself refuses a request with amplop's last answer as it came.
 */
const itself = (last: ApiError) => last;

describe("saysUpdating", () => {
  it.each([
    ["amplop's updating", refusal(), true],
    ["amplop's stopping", answer(503, stoppingType), false],
    ["a proxy's 503", answer(503), false],
    ["the type with another status", answer(500, updatingType), false],
    ["no failure", null, false],
  ])("%s is told apart", (_, err, says) => {
    // Given the failure err, or none.

    // When
    const said = saysUpdating(err);

    // Then
    expect(said).toBe(says);
  });
});

describe("the update's stages", () => {
  it("shows at the first refused question from 2 s on, so a restart shows nothing", async () => {
    // Given
    const clock = fakeClock();
    heardUpdating(refusal(), asks());

    // When
    await clock.advance(shownAfterMs - 1);
    expect(currentReadiness()).toBe("waiting");
    await clock.advance(1);

    // Then
    expect(currentReadiness()).toBe("shown");
  });

  it("shows at 3 s also while a question is still open", async () => {
    // Given
    const clock = fakeClock();
    heardUpdating(refusal(), () => new Promise(() => {}));

    // When
    await clock.advance(2_999);
    expect(currentReadiness()).toBe("waiting");
    await clock.advance(1);

    // Then
    expect(currentReadiness()).toBe("shown");
  });

  it("takes long from 5 minutes on", async () => {
    // Given
    const clock = fakeClock();
    heardUpdating(refusal(), asks());

    // When
    await clock.advance(longMs - 1);
    expect(currentReadiness()).toBe("shown");
    await clock.advance(1);

    // Then
    expect(currentReadiness()).toBe("long");
  });

  it("is silent once amplop's last answer is 5 minutes old", async () => {
    // Given amplop's last answer 1 s in, and then only a proxy's.
    const clock = fakeClock();
    const answers = [refusal()];
    heardUpdating(refusal(), async () => answers.shift() ?? answer(502));

    // When
    await clock.advance(longMs);
    expect(currentReadiness()).toBe("long");
    await clock.advance(1_000);

    // Then
    expect(currentReadiness()).toBe("silent");
  });

  it("is no longer silent once amplop answers again", async () => {
    // Given
    const clock = fakeClock();
    let now = answer(502);
    heardUpdating(refusal(), async () => now);
    await clock.advance(longMs);
    expect(currentReadiness()).toBe("silent");

    // When
    now = answer(503, stoppingType);
    await clock.advance(1_000);

    // Then
    expect(currentReadiness()).toBe("long");
  });

  it("stays the same while the browser is offline", async () => {
    // Given
    const clock = fakeClock();
    onTestFinished(() => onlineManager.setOnline(true));
    heardUpdating(refusal(), asks(new ApiError("network")));
    await clock.advance(3_000);

    // When
    onlineManager.setOnline(false);
    await clock.advance(10 * minuteMs);

    // Then
    expect(currentReadiness()).toBe("shown");
  });

  it("counts silence only from the last question asked offline", async () => {
    // Given
    const clock = fakeClock();
    onTestFinished(() => onlineManager.setOnline(true));
    heardUpdating(refusal(), asks(new ApiError("network")));
    onlineManager.setOnline(false);
    await clock.advance(10 * minuteMs);

    // When
    onlineManager.setOnline(true);
    await clock.advance(longMs - 1_000);
    expect(currentReadiness()).toBe("long");
    await clock.advance(1_000);

    // Then
    expect(currentReadiness()).toBe("silent");
  });
});

describe("the question whether amplop is ready", () => {
  it.each([
    ["at least 1 s after a Retry-After of 0", "0", 1_000],
    ["after 1 s without a Retry-After", "", 1_000],
    ["at amplop's Retry-After", "7", 7_000],
    ["at most 60 s after a longer Retry-After", "3600", 60_000],
  ])("is asked %s", async (_, retryAfter, wait) => {
    // Given
    const clock = fakeClock();
    const ask = asks();
    heardUpdating(refusal(retryAfter), ask);

    // When
    await clock.advance(wait - 1);
    expect(ask).not.toHaveBeenCalled();
    await clock.advance(1);

    // Then
    expect(ask).toHaveBeenCalledTimes(1);
  });

  it("is one for the tab, however many requests are refused", async () => {
    // Given
    const clock = fakeClock();
    const ask = asks();
    heardUpdating(refusal(), ask);

    // When
    heardUpdating(refusal(), ask);
    await clock.advance(1_000);

    // Then
    expect(ask).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["amplop's updating names", refusal("7"), 7_000],
    ["amplop's stopping names", answer(503, stoppingType, "7"), 7_000],
    ["a proxy's own 503 does not count for", answer(503, undefined, "60"), 1_000],
    ["a proxy's 429 does not count for", answer(429, undefined, "60"), 1_000],
  ])("comes again after the wait %s", async (_, failure, wait) => {
    // Given the first question, asked and answered.
    const clock = fakeClock();
    const ask = asks(failure);
    heardUpdating(refusal(), ask);
    await clock.advance(1_000);

    // When
    await clock.advance(wait - 1);
    expect(ask).toHaveBeenCalledTimes(1);
    await clock.advance(1);

    // Then
    expect(ask).toHaveBeenCalledTimes(2);
  });

  it.each([
    ["updating", refusal()],
    ["stopping", answer(503, stoppingType)],
    ["a 500", answer(500)],
    ["a proxy's 403", answer(403)],
    ["a proxy's own 404", answer(404)],
    ["a proxy's 408", answer(408)],
    ["a proxy's 429", answer(429)],
    ["a proxy's 502", answer(502)],
    ["a proxy's own 503", answer(503)],
    ["a proxy's 504", answer(504)],
    ["Cloudflare's 521", answer(521)],
    ["Cloudflare's 530", answer(530)],
    ["no connection", new ApiError("network")],
    ["no answer in time", new ApiError("timeout")],
    ["a success cut off", new ApiError("network", { status: 200 })],
  ])("goes on after %s", async (_, failure) => {
    // Given
    const clock = fakeClock();
    const ask = asks(failure);
    heardUpdating(refusal(), ask);

    // When
    await clock.advance(2_000);

    // Then
    expect(ask).toHaveBeenCalledTimes(2);
    expect(currentReadiness()).toBe("shown");
  });

  it.each([
    ["ready", "ready" as const],
    ["a success this tab can't read", new ApiError("response", { status: 200 })],
    ["amplop's 404, from a release without the check", answer(404, "/api/v0/problems/not-found")],
  ])("ends the update at %s", async (_, end) => {
    // Given
    const clock = fakeClock();
    const ask = asks(end);
    heardUpdating(refusal(), ask);

    // When
    await clock.advance(minuteMs);

    // Then
    expect(currentReadiness()).toBe("ready");
    expect(ask).toHaveBeenCalledTimes(1);
  });

  it("comes at once as a hidden tab shows, in place of the one waiting", async () => {
    // Given
    const clock = fakeClock();
    onTestFinished(() => focusManager.setFocused(undefined));
    focusManager.setFocused(false);
    const ask = asks(refusal("60"));
    heardUpdating(refusal("60"), ask);
    await clock.advance(1_000);
    expect(ask).not.toHaveBeenCalled();

    // When
    focusManager.setFocused(true);

    // Then
    expect(ask).toHaveBeenCalledTimes(1);
    await clock.advance(59_000);
    expect(ask).toHaveBeenCalledTimes(1);
  });

  it("is not asked twice when the tab shows while it is open", async () => {
    // Given
    const clock = fakeClock();
    onTestFinished(() => focusManager.setFocused(undefined));
    focusManager.setFocused(false);
    const ask = vi.fn<() => Promise<undefined>>(() => new Promise(() => {}));
    heardUpdating(refusal(), ask);
    await clock.advance(1_000);

    // When
    focusManager.setFocused(true);

    // Then
    expect(ask).toHaveBeenCalledTimes(1);
  });

  it("is not asked after the update ended, also as the tab shows", async () => {
    // Given a question that waits for its time.
    const clock = fakeClock();
    onTestFinished(() => focusManager.setFocused(undefined));
    focusManager.setFocused(false);
    const ask = asks();
    heardUpdating(refusal(), ask);

    // When
    stopAsking();

    // Then
    focusManager.setFocused(true);
    await clock.advance(10_000);
    expect(ask).not.toHaveBeenCalled();
  });

  it("ends no later update with a late answer", async () => {
    // Given a question of an update that has ended.
    const clock = fakeClock();
    let reply: ((failure: ApiError | undefined) => void) | undefined;
    heardUpdating(refusal(), () => new Promise((resolve) => (reply = resolve)));
    await clock.advance(1_000);
    stopAsking();
    heardUpdating(refusal(), asks());

    // When
    reply?.(undefined);
    await clock.advance(0);

    // Then
    expect(currentReadiness()).toBe("waiting");
  });
});

describe("onReady", () => {
  it("runs each time an update ends", () => {
    // Given
    const run = vi.fn<() => void>();
    onTestFinished(onReady(run));

    // When
    for (let i = 0; i < 2; i++) {
      heardUpdating(refusal(), asks());
      stopAsking();
    }

    // Then
    expect(run).toHaveBeenCalledTimes(2);
  });

  it("runs no more once stopped", () => {
    // Given
    const run = vi.fn<() => void>();
    onReady(run)();

    // When
    heardUpdating(refusal(), asks());
    stopAsking();

    // Then
    expect(run).not.toHaveBeenCalled();
  });
});

describe("waitUntilReady", () => {
  it("refuses with amplop's last updating answer, not a proxy's later one", async () => {
    // Given
    const clock = fakeClock();
    const last = refusal("1", "The last one.");
    const answers = [last, answer(502)];
    heardUpdating(refusal(), async () => answers.shift());

    // When
    const wait = settled(waitUntilReady("until-shown", undefined, itself));
    await clock.advance(shownAfterMs);

    // Then
    expect(wait.as).toBe(last);
  });

  it("listens no more once it ended, to the update or to its caller", async () => {
    // Given
    const clock = fakeClock();
    heardUpdating(refusal(), asks());
    const { signal } = new AbortController();
    const stopHearing = vi.spyOn(signal, "removeEventListener");
    const passed: ApiError[] = [];
    const wait = waitUntilReady("until-shown", signal, (last) => {
      passed.push(last);
      return last;
    });
    const ended = settled(wait);

    // When the update shows, and later takes long.
    await clock.advance(longMs + minuteMs);

    // Then
    expect(ended.as).toBe(passed[0]);
    expect(passed).toHaveLength(1);
    expect(stopHearing).toHaveBeenCalledTimes(1);
  });

  it("does not begin for a caller that gave up before", async () => {
    // Given
    heardUpdating(refusal(), asks());
    const reason = new Error("left the page");

    // When
    const held = waitUntilReady("until-ready", AbortSignal.abort(reason), itself);

    // Then
    await expect(held).rejects.toBe(reason);
  });
});

describe("orShown", () => {
  it.each([
    ["its result", () => Promise.resolve("read"), { as: "done", value: "read" }],
    ["its failure", () => Promise.reject(new Error("failed")), { as: new Error("failed") }],
  ])("settles with %s before the update shows", async (_, work, end) => {
    // When
    const waited = settled(orShown(work()));
    await orShown(Promise.resolve());

    // Then
    expect(waited).toEqual(end);
  });

  it("lets go of work still running once the update shows", async () => {
    // Given
    const clock = fakeClock();
    heardUpdating(refusal(), asks());

    // When
    const waited = settled(orShown(new Promise(() => {})));
    await clock.advance(shownAfterMs - 1);
    expect(waited.as).toBe("pending");
    await clock.advance(1);

    // Then
    expect(waited).toEqual({ as: "done" });
  });

  it("waits for nothing while the update shows", async () => {
    // Given
    const clock = fakeClock();
    heardUpdating(refusal(), asks());
    await clock.advance(shownAfterMs);

    // When
    const waited = settled(orShown(new Promise(() => {})));
    await clock.advance(0);

    // Then
    expect(waited).toEqual({ as: "done" });
  });

  it("lets go of work still running once maintenance holds the reads", async () => {
    // Given
    fakeClock();
    const waited = settled(orShown(new Promise(() => {})));

    // When
    heardKeptOut(async () => true);
    await Promise.resolve();

    // Then
    await expect.poll(() => waited).toEqual({ as: "done" });
  });

  it("listens no more once its work has ended", async () => {
    // Given
    const stopHearing = vi.spyOn(AbortSignal.prototype, "removeEventListener");
    heardUpdating(refusal(), asks());

    // When
    await orShown(Promise.resolve());

    // Then
    expect(stopHearing).toHaveBeenCalledTimes(1);
  });

  it("catches what work it let go of throws later", async () => {
    // Given
    const clock = fakeClock();
    heardUpdating(refusal(), asks());
    await clock.advance(shownAfterMs);
    let fail: ((err: Error) => void) | undefined;
    const waited = settled(orShown(new Promise((_, reject) => (fail = reject))));
    await clock.advance(0);

    // When
    fail?.(new Error("the reread failed"));
    await clock.advance(0);

    // Then nothing else hears of it: Vitest fails the run on a rejection
    // nothing catches.
    expect(waited).toEqual({ as: "done" });
  });
});

describe("the question whether maintenance has ended", () => {
  it("is asked once, also when the tab shows while it is open", async () => {
    // Given
    const clock = fakeClock();
    onTestFinished(() => focusManager.setFocused(undefined));
    focusManager.setFocused(false);
    const ask = vi.fn<() => Promise<boolean>>(() => new Promise(() => {}));
    heardKeptOut(ask);
    await clock.advance(askMaintenanceMs);

    // When
    focusManager.setFocused(true);
    await clock.advance(askMaintenanceMs);

    // Then
    expect(ask).toHaveBeenCalledTimes(1);
  });

  it("is not asked once an update has taken over", async () => {
    // Given
    const clock = fakeClock();
    const ask = vi.fn<() => Promise<boolean>>(async () => true);
    heardKeptOut(ask);
    heardUpdating(refusal(), asks());

    // When
    await clock.advance(askMaintenanceMs);

    // Then
    expect(ask).not.toHaveBeenCalled();
  });

  it.each([
    { what: "a refusal for maintenance", run: () => heardKeptOut(async () => true) },
    { what: "the member's leaving", run: () => leaveMaintenance() },
  ])("does not end an update: $what", ({ run }) => {
    // Given
    heardUpdating(refusal(), asks());

    // When
    run();

    // Then
    expect(currentReadiness()).toBe("waiting");
  });

  it("ends no update that took over while it was open", async () => {
    // Given
    const clock = fakeClock();
    let answerNo: (() => void) | undefined;
    heardKeptOut(() => new Promise((resolve) => (answerNo = () => resolve(false))));
    await clock.advance(askMaintenanceMs);
    heardUpdating(refusal(), asks());

    // When
    answerNo?.();
    await clock.advance(0);

    // Then
    expect(currentReadiness()).toBe("waiting");
  });
});
