import { useSyncExternalStore } from "react";
import { focusManager, onlineManager, type QueryClient } from "@tanstack/react-query";
import type { AnyRouter } from "@tanstack/react-router";
import { Store } from "@tanstack/react-store";
import type { ProblemType } from "@/api/generated/model";
import { retryAfterDelay } from "./retry-after";
import type { ApiError } from "./transport";

/**
 * A stage of an update the page says: "shown", "long", or "silent", once
 * amplop's last answer is as old as "long" takes.
 */
export type ShownReadiness = "shown" | "long" | "silent";

/**
 * Whether this tab's amplop is updating: "ready", or since its `updating`
 * answer "waiting" (not shown yet) or a shown stage. "maintenance" is since
 * amplop refused a request because maintenance keeps the member out, or the
 * session read said so (useWatchMaintenance): amplop answers, but only what a
 * kept-out member may ask.
 */
export type Readiness = "ready" | "waiting" | ShownReadiness | "maintenance";

/**
 * How long a request waits while amplop is updating. While maintenance keeps
 * the member out, "until-ready" waits for its end, and "until-shown" not at all.
 */
export type Patience = "until-ready" | "until-shown";

const unavailable = 503;
const forbidden = 403;
const sessionOnHoldType: ProblemType = "/api/v0/problems/session-on-hold";
/**
 * The time between two questions of a tab that waits for maintenance to end,
 * which may last hours. A guess: 30 seconds left a member up to that long
 * before a still page after the end.
 */
export const askMaintenanceMs = 10_000;
const updatingType: ProblemType = "/api/v0/problems/updating";
const stoppingType: ProblemType = "/api/v0/problems/stopping";
/**
 * What amplop answers an address it has no operation for.
 */
const notFoundType: ProblemType = "/api/v0/problems/not-found";
/**
 * When the state shows, and about how long a write waits, longer when a
 * question stays unanswered: long enough that a start with nothing to update
 * ends first, so nothing flashes.
 */
export const shownAfterMs = 2_000;
/**
 * The state shows by then also while a question, or the wait for one, is
 * still open.
 */
const shownAtMostMs = 3_000;
/**
 * A guess, well past Docker's longest wait between two tries of one minute:
 * https://github.com/akhdanfadh/amplop/issues/18 is to measure updates.
 */
const longAfterMs = 5 * 60_000;
const askAgainMs = 1_000;
const askAtMostMs = 60_000;

/**
 * What this tab knows now.
 */
const readiness = new Store<Readiness>("ready");
/**
 * The server's last `updating` answer.
 */
let latest: ApiError | undefined;
/**
 * The next question's timer, which also tells the latest question apart.
 */
let timer: ReturnType<typeof setTimeout> | undefined;
/**
 * Since when amplop's silence counts: its last answer that it is updating or
 * stopping, or the last question sent while the browser was offline.
 */
let heardAt = 0;
/**
 * Shows the state after shownAtMostMs, whatever the question does.
 */
let showTimer: ReturnType<typeof setTimeout> | undefined;
/**
 * Asks the question now that waits for its timer, if one does.
 */
let askNow: (() => void) | undefined;
/**
 * Reads again what failed, with watchReadiness's client and router; unset
 * until it runs.
 */
let readAgain: (() => void) | undefined;
/**
 * Runs once maintenance has ended, watchReadiness's; unset until it runs.
 */
let maintenanceEnded: (() => void) | undefined;

// A hidden tab's timers run late, so a tab that shows asks at once.
focusManager.subscribe((visible) => {
  if (visible) askNow?.();
});
onReady(() => readAgain?.());

/**
 * saysUpdating reports whether err is amplop's 503 for a request it did not
 * handle because it is starting or updating.
 */
export function saysUpdating(err: ApiError | null): boolean {
  return err?.status === unavailable && err.problem?.type === updatingType;
}

/**
 * saysKeptOut reports whether err is amplop's 403 for a request of a session
 * that maintenance keeps out. A visitor's form refused for maintenance has
 * another type, so it says nothing of this tab.
 */
export function saysKeptOut(err: ApiError | null): boolean {
  return err?.status === forbidden && err.problem?.type === sessionOnHoldType;
}

/**
 * isUpdating reports whether state is that of an update, shown or not.
 */
export function isUpdating(state: Readiness): boolean {
  return state !== "ready" && state !== "maintenance";
}

/**
 * currentReadiness returns what this tab knows now; a component uses
 * useReadiness.
 */
export function currentReadiness(): Readiness {
  return readiness.get();
}

/**
 * isShown reports whether the page says that amplop is updating.
 */
export function isShown(state: Readiness): state is ShownReadiness {
  return state === "shown" || state === "long" || state === "silent";
}

/**
 * heardUpdating starts the state and asks "ready" until it ends, at once
 * when a hidden tab shows. ask resolves to the question's failure, or to
 * undefined once amplop answered.
 */
export function heardUpdating(err: ApiError, ask: () => Promise<ApiError | undefined>): void {
  latest = err;
  heardAt = Date.now();
  if (isUpdating(readiness.get())) return;
  // An update takes over from maintenance, whose next refusal brings it back.
  clearTimeout(timer);
  const since = Date.now();
  readiness.setState(() => "waiting");
  // A question nobody answers, or one asked late, decides no stage in time.
  showTimer = setTimeout(() => readiness.setState(() => stateNow(since)), shownAtMostMs);
  askLater(untilNextQuestion(err), ask, (answer) => {
    if (!answer || !notReady(answer)) {
      stopAsking();
      return undefined;
    }
    if (saysUpdating(answer)) latest = answer;
    if (fromAmplop(answer) || !onlineManager.isOnline()) heardAt = Date.now();
    // While the browser is offline the wait is the member's own connection,
    // which no administrator can mend: what the page says stays.
    if (onlineManager.isOnline()) readiness.setState(() => stateNow(since));
    return untilNextQuestion(answer);
  });
}

/**
 * heardKeptOut starts the "maintenance" state and asks until maintenance ends,
 * every askMaintenanceMs and at once when a hidden tab shows. ask resolves to
 * whether amplop may still be under maintenance. It does nothing while another
 * state runs.
 */
export function heardKeptOut(ask: () => Promise<boolean>): void {
  if (readiness.get() !== "ready") return;
  readiness.setState(() => "maintenance");
  askLater(askMaintenanceMs, ask, (still) => {
    if (still) return askMaintenanceMs;
    stopAsking();
    maintenanceEnded?.();
    return undefined;
  });
}

/**
 * askLater asks after waitMs, or at once when a hidden tab shows, and hands the
 * answer to heard, which returns how long to wait before the next question, or
 * undefined to ask no more. An answer that comes once the state has ended, or
 * another took over, is dropped.
 */
function askLater<T>(
  waitMs: number,
  ask: () => Promise<T>,
  heard: (answer: T) => number | undefined,
): void {
  const question = async () => {
    askNow = undefined;
    const answer = await ask();
    if (timer !== current) return;
    const nextMs = heard(answer);
    if (nextMs !== undefined) askLater(nextMs, ask, heard);
  };
  const current = setTimeout(question, waitMs);
  timer = current;
  askNow = () => {
    clearTimeout(current);
    void question();
  };
}

/**
 * leaveMaintenance ends the "maintenance" state for a tab whose member left.
 */
export function leaveMaintenance(): void {
  if (readiness.get() === "maintenance") stopAsking();
}

/**
 * fromAmplop reports whether err is amplop's own word that it is updating or
 * stopping.
 */
function fromAmplop(err: ApiError): boolean {
  return saysUpdating(err) || err.problem?.type === stoppingType;
}

/**
 * untilNextQuestion returns how long to wait before asking again after last.
 */
function untilNextQuestion(last: ApiError): number {
  // Only amplop's own Retry-After counts: a proxy with no server behind it may
  // ask for a minute.
  const asked = fromAmplop(last) ? retryAfterDelay(last.retryAfter) : undefined;
  return Math.min(askAtMostMs, Math.max(askAgainMs, asked ?? 0));
}

/**
 * stateNow returns what the page says of an update heard of since then.
 */
function stateNow(since: number): Readiness {
  const now = Date.now();
  if (now - heardAt >= longAfterMs) return "silent";
  if (now - since >= longAfterMs) return "long";
  return now - since >= shownAfterMs ? "shown" : "waiting";
}

/**
 * notReady reports whether err leaves amplop not ready. Only "ready", which is
 * any 2xx, also one this tab can't read, and amplop's own 404, from a release
 * without the check, end the wait: whatever else comes, or nothing, may be a
 * proxy with no server behind it, whose own 404 names no problem.
 */
function notReady(err: ApiError): boolean {
  return err.kind !== "response" && err.problem?.type !== notFoundType;
}

/**
 * stopAsking ends the state, and lets every held request go.
 */
export function stopAsking(): void {
  clearTimeout(timer);
  clearTimeout(showTimer);
  timer = undefined;
  askNow = undefined;
  readiness.setState(() => "ready");
}

/**
 * waitUntilReady resolves once no update runs. With "until-shown" it rejects
 * once the update shows, with what refuse makes of amplop's last `updating`
 * answer. It rejects with the signal's reason on abort.
 */
export async function waitUntilReady(
  patience: Patience,
  signal: AbortSignal | undefined,
  refuse: (last: ApiError) => ApiError,
): Promise<void> {
  if (!isUpdating(readiness.get())) return;
  const ends = (state: Readiness) =>
    !isUpdating(state) || (patience === "until-shown" && isShown(state));
  const state = await firstState(ends, signal);
  if (isUpdating(state) && latest) throw refuse(latest);
}

/**
 * waitUntilOpen resolves once the state is no longer "maintenance". It rejects
 * with the signal's reason on abort.
 */
export async function waitUntilOpen(signal: AbortSignal | undefined): Promise<void> {
  await firstState((state) => state !== "maintenance", signal);
}

/**
 * isLongWait reports whether a read held in state can be held for long.
 */
export function isLongWait(state: Readiness): boolean {
  return isShown(state) || state === "maintenance";
}

/**
 * orShown settles as work does, or resolves once the page says that amplop is
 * updating, or maintenance holds its reads, whichever comes first. work goes on,
 * and what it throws after that is caught.
 */
export async function orShown(work: PromiseLike<unknown>): Promise<unknown> {
  const done = new AbortController();
  const shown = firstState(isLongWait, done.signal).then(() => undefined);
  try {
    return await Promise.race([work, shown]);
  } finally {
    done.abort();
  }
}

/**
 * firstState resolves to the first state that passes, now or later, or rejects
 * with the signal's reason on abort. Then it listens to neither any more.
 */
async function firstState(
  passes: (state: Readiness) => boolean,
  signal: AbortSignal | undefined,
): Promise<Readiness> {
  signal?.throwIfAborted();
  return new Promise((resolve, reject) => {
    const check = () => {
      const state = readiness.get();
      if (!passes(state)) return;
      stop();
      resolve(state);
    };
    const abort = () => {
      stop();
      reject(signal?.reason);
    };
    const stop = () => {
      subscription.unsubscribe();
      signal?.removeEventListener("abort", abort);
    };
    const subscription = readiness.subscribe(check);
    signal?.addEventListener("abort", abort);
    check();
  });
}

/**
 * onReady runs run each time the state ends, and returns the function that
 * stops it.
 */
export function onReady(run: () => void): () => void {
  const subscription = readiness.subscribe((state) => {
    if (state === "ready") run();
  });
  return () => subscription.unsubscribe();
}

/**
 * useReadiness returns what the tab knows of amplop's update, or of the
 * maintenance that keeps the member out.
 *
 * DESIGN: React's own hook, as usePresence, and for its reason.
 */
export function useReadiness(): Readiness {
  return useSyncExternalStore(
    (tell) => readiness.subscribe(tell).unsubscribe,
    () => readiness.get(),
    // What the build draws the shell for, in Node.
    () => "ready",
  );
}

/**
 * watchReadiness reads again, once amplop is ready, what failed meanwhile:
 * each failed query, and the router's pages when one failed. onMaintenanceEnd
 * runs once maintenance has ended. Only the latest call's router is watched, as
 * watchSessionEnd's.
 */
export function watchReadiness(
  client: QueryClient,
  router: AnyRouter,
  onMaintenanceEnd: () => void,
): void {
  maintenanceEnded = onMaintenanceEnd;
  readAgain = () => {
    void client.invalidateQueries({ predicate: (query) => query.state.status === "error" });
    if (router.state.matches.some((match) => match.status === "error")) void router.invalidate();
  };
}
