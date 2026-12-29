import { describe, expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import type { Retrying } from "@/api/read-failure";
import { boxOf, boxOfWords } from "@/test/layout";
import { RetryButton } from "./retry-button";

const waits = "Tries again when you're back online.";

/**
 * startOfWords returns how far inside the page's one button its words
 * start.
 */
function startOfWords(): number {
  const button = page.getByRole("button").element();
  return boxOfWords(waits).left - button.getBoundingClientRect().left;
}

/**
 * Failed is a line of text with a Try again at its end, and text below it.
 */
function Failed({ retrying }: { retrying: Retrying }) {
  return (
    <>
      <div className="flex w-80 items-center gap-3 text-sm">
        <p className="flex-1">Couldn't load older conversations.</p>
        <RetryButton size="sm" besideText retrying={retrying} onRetry={() => {}} />
      </div>
      <p>Lunch on Friday</p>
    </>
  );
}

/**
 * around returns where the text beside and the text below Failed's button
 * stand, as plain numbers: two DOMRects are equal to toEqual whatever they
 * hold.
 */
function around(): unknown[] {
  const texts = [page.getByText(/^Couldn't load/), page.getByText("Lunch on Friday")];
  return texts.map((text) => boxOf(text).toJSON());
}

describe("RetryButton", () => {
  it.each([
    { how: "runs", retrying: "running", says: "Trying again..." },
    { how: "waits for the connection", retrying: "paused", says: waits },
  ] as const)("at the end of a line of text moves none of it as it $how", async (row) => {
    // Given
    const { rerender } = await render(<Failed retrying={false} />);
    const button = page.getByRole("button", { name: "Try again" });
    await expect.element(button).toBeVisible();
    const atRest = around();
    const { right } = boxOf(button);

    // When
    await rerender(<Failed retrying={row.retrying} />);

    // Then
    const waiting = page.getByRole("button", { name: row.says });
    await expect.element(waiting).toBeVisible();
    expect(around()).toEqual(atRest);
    // It stands at the end at rest too, not where its room starts.
    expect(boxOf(waiting).right).toBeCloseTo(right, 0);
  });

  it("leaves no room under it at its small size", async () => {
    // When
    await render(
      <>
        <div className="flex">
          <RetryButton size="sm" besideText retrying={false} onRetry={() => {}} />
        </div>
        <p>Lunch on Friday</p>
      </>,
    );

    // Then
    const button = page.getByRole("button", { name: "Try again" });
    await expect.element(button).toBeVisible();
    const next = boxOf(page.getByText("Lunch on Friday")).top;
    expect(next).toBeCloseTo(boxOf(button).bottom, 0);
  });

  it("says on one line that it waits, in a column that stretches nothing", async () => {
    // When
    await render(
      <div className="flex w-80 flex-col items-start">
        <RetryButton ownLine retrying="paused" onRetry={() => {}} />
      </div>,
    );

    // Then
    const button = page.getByRole("button", { name: waits });
    await expect.element(button).toBeVisible();
    const line = Number.parseFloat(getComputedStyle(button.element()).lineHeight);
    expect(boxOfWords(waits).height).toBeLessThanOrEqual(line);
  });

  it("starts what it says while it waits as far in at its small size", async () => {
    // Given
    const { rerender } = await render(<RetryButton ownLine retrying="paused" onRetry={() => {}} />);
    await expect.element(page.getByRole("button", { name: waits })).toBeVisible();
    const usual = startOfWords();

    // When
    await rerender(<RetryButton size="sm" ownLine retrying="paused" onRetry={() => {}} />);

    // Then
    expect(startOfWords()).toBeCloseTo(usual, 0);
  });
});
