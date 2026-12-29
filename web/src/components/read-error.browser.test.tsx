import { describe, expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import type { Retrying } from "@/api/read-failure";
import { ApiError } from "@/api/transport";
import { boxOf, boxOfWords } from "@/test/layout";
import { doubleTextSize } from "@/test/text-size";
import { fullSize, narrowestWidth, railSize } from "@/test/viewport";
import { ReadError } from "./read-error";

const waits = "Tries again when you're back online.";

/**
 * Failed is a ReadError in a page's column, which in a narrow window is
 * narrower than the window by the page's edges, with text below it.
 */
function Failed({ retrying }: { retrying: Retrying }) {
  return (
    <div className="px-4 text-sm">
      <ReadError
        message="Couldn't load the Outbox."
        failure={{
          error: new ApiError("network", { method: "GET" }),
          retrying,
          retry: () => {},
        }}
      />
      <p>Sent today</p>
    </div>
  );
}

/**
 * boxOfButton returns the box of the page's one button.
 */
const boxOfButton = () => page.getByRole("button").element().getBoundingClientRect();

describe("ReadError", () => {
  it("is an alert in a page, which a screen reader reads at once", async () => {
    await render(<Failed retrying={false} />);
    await expect
      .element(page.getByRole("alert").getByText("Couldn't load the Outbox."))
      .toBeVisible();
  });

  it.each([
    { how: "runs", retrying: "running", says: "Trying again...", width: fullSize.width },
    { how: "waits", retrying: "paused", says: waits, width: fullSize.width },
    { how: "runs", retrying: "running", says: "Trying again...", width: narrowestWidth },
    { how: "waits", retrying: "paused", says: waits, width: narrowestWidth },
  ] as const)(
    "moves nothing below it as Try again $how, in a $width px window",
    async ({ retrying, says, width }) => {
      // Given
      await page.viewport(width, railSize.height);
      // Where the button's words then take more lines than at rest.
      if (width === narrowestWidth) doubleTextSize();
      const { rerender } = await render(<Failed retrying={false} />);
      await expect.element(page.getByRole("button", { name: "Try again" })).toBeVisible();
      const below = page.getByText("Sent today");
      const { top } = boxOf(below);

      // When
      await rerender(<Failed retrying={retrying} />);

      // Then
      await expect.element(page.getByRole("button", { name: says })).toBeVisible();
      expect(boxOf(below).top).toBe(top);
      expect(boxOfButton().right).toBeLessThanOrEqual(width);
    },
  );

  it("starts what Try again says while it waits under the message", async () => {
    // When
    await render(<Failed retrying="paused" />);

    // Then: but for the button's border, which no longer shows.
    const button = page.getByRole("button", { name: waits });
    await expect.element(button).toBeVisible();
    const border = Number.parseFloat(getComputedStyle(button.element()).borderLeftWidth);
    const message = boxOfWords("Couldn't load the Outbox.");
    expect(boxOfWords(waits).left - border).toBeCloseTo(message.left, 0);
  });

  it("centres what Try again says while it waits in its box", async () => {
    // Given
    await page.viewport(fullSize.width, fullSize.height);

    // When
    await render(<Failed retrying="paused" />);

    // Then
    await expect.element(page.getByRole("button", { name: waits })).toBeVisible();
    const words = boxOfWords(waits);
    const button = boxOfButton();
    expect(words.left).toBeGreaterThan(button.left);
    expect(button.right - words.right).toBeCloseTo(words.left - button.left, 0);
    expect(words).toLineUpWith(button, "middle");
  });
});
