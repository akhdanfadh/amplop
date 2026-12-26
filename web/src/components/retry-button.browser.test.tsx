import { describe, expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { boxOfWords } from "@/test/box-of-words";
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

describe("RetryButton", () => {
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
