import { expect, vi } from "vite-plus/test";
import { userEvent, type Locator } from "vite-plus/test/browser/context";
import { waitBudgetMs } from "./wait-budget";

/**
 * waitFor runs check again until it stops throwing, within the browser
 * tests' wait budget (waitBudgetMs). It resolves once check passes and
 * rejects with check's last error when the budget runs out.
 *
 * DESIGN: check is synchronous. An expect.element inside a retried check
 * waits for the test's remaining time, so the check would never run
 * twice.
 */
export function waitFor(check: () => void): Promise<void> {
  return vi.waitFor(check, { timeout: waitBudgetMs });
}

/**
 * repeatUntil runs act, then reached, again until neither throws, within
 * the browser tests' wait budget, e.g. a key press until it has moved
 * focus where reached expects it. It resolves once reached passes and
 * rejects when the budget runs out: with the last error, or with a
 * timeout when act never settles.
 */
export function repeatUntil(act: () => Promise<void>, reached: () => void): Promise<void> {
  return vi.waitFor(
    async () => {
      await act();
      reached();
    },
    { timeout: waitBudgetMs },
  );
}

/**
 * twoFrames resolves once the page has drawn two more frames. An
 * IntersectionObserver might be told only later, in a task of its own, on a busy
 * machine.
 */
export function twoFrames(): Promise<void> {
  return new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(() => done())));
}

/**
 * focusBack presses Shift+Tab until target has focus, e.g. to read its
 * tooltip: focus from the keyboard opens one at once, a hover only after
 * its delay.
 */
export function focusBack(target: Locator): Promise<void> {
  return repeatUntil(
    () => userEvent.keyboard("{Shift>}{Tab}{/Shift}"),
    () => expect(document.activeElement).toBe(target.element()),
  );
}
