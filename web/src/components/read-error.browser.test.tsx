import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { ApiError } from "@/api/transport";
import { ReadError } from "./read-error";

/**
 * failed is a failed read, retrying or not.
 */
const failed = (retrying: boolean) => (
  <ReadError
    message="Couldn't load the outbox."
    error={undefined}
    retrying={retrying}
    onRetry={() => {}}
  />
);

describe("ReadError", () => {
  it("is an alert in a page, which a screen reader reads at once", async () => {
    await render(
      <ReadError
        message="Couldn't load the outbox."
        error={new ApiError("network", { method: "GET" })}
        retrying={false}
        onRetry={() => {}}
      />,
    );
    await expect
      .element(page.getByRole("alert").getByText("Couldn't load the outbox."))
      .toBeVisible();
  });

  it("keeps focus on Try again while it retries, and says so", async () => {
    // Given
    const { rerender } = await render(failed(false));
    await userEvent.keyboard("{Tab}");
    await expect.element(page.getByRole("button", { name: "Try again" })).toHaveFocus();

    // When
    await rerender(failed(true));

    // Then
    await expect.element(page.getByRole("button", { name: "Trying again..." })).toHaveFocus();
  });
});
