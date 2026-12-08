/**
 * waitBudgetMs is how long a browser test's retrying wait waits:
 * expect.poll (vite.config.ts), waitFor and repeatUntil. An
 * expect.element waits for the test's remaining time instead.
 *
 * DESIGN: the budget only ends a hang, so it is generous: a slow machine
 * is not failed for being slow. It stays under the 15 s a browser test
 * gets by default (Vitest's testTimeout), so a failed wait that starts
 * early in the test reports what it waited for instead of the test timing
 * out. Vitest's own 1 s was too short for a list test to load two pages
 * on GitHub's runner.
 */
export const waitBudgetMs = 10_000;
