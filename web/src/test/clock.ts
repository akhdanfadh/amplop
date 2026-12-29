import { onTestFinished, vi } from "vite-plus/test";
import { fakedTimers } from "./faked-timers";

/**
 * Clock moves the running test's fake clock. advance moves it by ms,
 * running every timer that comes due on the way, in order, and returns
 * once the page has drawn what they changed: a plain `expect` may follow
 * it. A read a timer began has reached the fake server by then, but its
 * answer may land a moment later, so what the answer shows is checked
 * with a retrying assertion.
 */
export type Clock = { advance: (ms: number) => Promise<void> };

/**
 * fakeClock makes the page's timers and its date fake for the rest of the
 * running test, in a browser test or a unit test, and returns the Clock
 * that moves them. Time then stands still until the test moves it, so a
 * test waits out none of the app's timers: it moves the clock by the
 * app's own constant, e.g. `await clock.advance(sendPollMs)`. The date
 * starts at the real one; `vi.setSystemTime` sets another. The setup
 * puts the real clock back after each test (setup.ts).
 *
 * DESIGN: it fakes setTimeout, setInterval, their clear functions, and
 * Date, together, for every caller: code that sets a timer often reads
 * the date too, e.g. TanStack Query's staleTime compares dates while its
 * refetchInterval is a setInterval and its retry delay a setTimeout. It
 * leaves the frame clock (requestAnimationFrame), CSS animations, e.g. a
 * toast's countdown, performance.now, and microtasks real: React, React
 * Aria's virtualized lists and transitions draw on those, and under
 * Vitest's default set a frame never comes until the test moves the clock.
 *
 * What a test author must know, each checked on Vitest 5.1 by a test
 * that read Date.now() around the call (clock.browser.test.tsx holds
 * the first two):
 *
 *   - Only advance moves the clock. A retrying wait (`expect.element`,
 *     `expect.poll`, waitFor and repeatUntil) and an action on an
 *     element run on the real clock and never move this one, so a check
 *     that a timer fired holds only after advance by the app's own
 *     constant, and a check that something has not happened yet needs no
 *     margin.
 *   - A timer due now still runs while a wait waits. A zero-delay timer
 *     is no timer of this clock: it runs on the real one, as in a
 *     browser, e.g. TanStack Query's `setTimeout(0)`, which hands each
 *     result to its components. advance waits for one round of them, so a
 *     plain `expect` after a read needs `await clock.advance(0)` first; a
 *     longer chain finishes while a retrying assertion waits.
 *   - Call it before the test renders: a timer the app set on the real
 *     clock stays real.
 *   - A poll that comes due while its read is still running joins that
 *     read (TanStack Query starts no second one). Between two polls,
 *     wait for the first one's answer.
 *   - advance gives the page a turn after each timer it runs, so a long
 *     move across a short interval is slow: 16 s across a 100 ms poll
 *     took 0.6 s of real time.
 *   - The transport gives up on a request after 15 s of this clock
 *     (requestTimeoutMs), so an answer a test holds across a longer
 *     advance fails as a timeout. A fake server's handler that waits with
 *     setTimeout waits on this clock too.
 */
export function fakeClock(): Clock {
  if (vi.advanceTimersByTime !== realAdvance) throw new Error("fakeClock() is called once a test.");
  // A failing afterEach before setup.ts's would otherwise leave the next
  // test on this clock.
  onTestFinished(realClock);
  const native = {
    set: globalThis.setTimeout.bind(globalThis),
    clear: globalThis.clearTimeout.bind(globalThis),
  };
  vi.useFakeTimers({ toFake: [...fakedTimers] });
  const fake = globalThis.setTimeout;
  const pending = new Set<ReturnType<typeof setTimeout>>();
  // A zero-delay timer is no wait, so it stays the browser's own: it runs
  // as soon as the page is free, in a browser's order, cleared, thrown
  // and reported as a real one is. A delay under 1 ms is 0 to a browser.
  // Vitest's default shouldClearNativeTimers lets clearTimeout clear it.
  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- it takes every call form setTimeout does and passes it on.
  globalThis.setTimeout = ((handler: TimerHandler, ms?: number, ...args: unknown[]) => {
    if (Number(ms) >= 1 || typeof handler !== "function") return fake(handler, ms, ...args);
    const id = native.set(() => {
      pending.delete(id);
      handler(...args);
    }, 0);
    pending.add(id);
    return id;
  }) as typeof setTimeout;
  dropZeroDelays = () => {
    for (const id of pending) native.clear(id);
    pending.clear();
  };
  // NOTE: Vitest's waits and actions move fake time by calling
  // vi.advanceTimersByTime, which its source does but its docs do not
  // promise: from expect.poll, vi.waitFor, the element lookup, and while
  // a browser command runs. Here it runs only the timers due now, so a
  // wait never lets a timer fire late. realClock puts it back. If an
  // upgrade moves time another way, clock.browser.test.tsx fails.
  vi.advanceTimersByTime = () => {
    realAdvance.call(vi, 0);
    return vi;
  };
  return {
    advance: async (ms) => {
      await vi.advanceTimersByTimeAsync(ms);
      // One round of the zero-delay timers the window's timers set.
      await new Promise((resolve) => native.set(resolve, 0));
      // React can draw what a timer changed a frame later. A unit test
      // has no page.
      if (typeof requestAnimationFrame === "function")
        await new Promise((resolve) => requestAnimationFrame(resolve));
    },
  };
}

/**
 * seconds moves clock by count seconds, one at a time: a timer that an answer
 * sets, e.g. the next question while amplop updates, comes due in its second,
 * where one long move would pass it before the answer landed.
 */
export async function seconds(clock: Clock, count: number): Promise<void> {
  for (let second = 0; second < count; second++) {
    // oxlint-disable-next-line no-await-in-loop -- one second at a time.
    await clock.advance(1_000);
  }
}

/**
 * dropZeroDelays clears the zero-delay timers the running test's fake
 * clock left pending, so none runs in the next test.
 */
let dropZeroDelays = () => {};

/**
 * realClock puts back what fakeClock changed: the real timers and date,
 * and Vitest's own vi.advanceTimersByTime. It clears the zero-delay timers
 * still pending.
 */
export function realClock(): void {
  vi.useRealTimers();
  dropZeroDelays();
  dropZeroDelays = () => {};
  vi.advanceTimersByTime = realAdvance;
}

/**
 * realAdvance is Vitest's own vi.advanceTimersByTime, which fakeClock
 * replaces.
 */
const realAdvance = vi.advanceTimersByTime;
