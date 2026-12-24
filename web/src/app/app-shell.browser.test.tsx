import { describe, expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { fakeServer } from "@/test/server";
import { stubRouter } from "@/test/stub-router";
import { AppShell } from "./app-shell";

describe("AppShell", () => {
  it("leaves a double click alone once it is gone", async () => {
    // Given
    fakeServer().install();
    const { screen } = await stubRouter(<h1>Inbox</h1>, {
      layout: (shown) => <AppShell>{shown}</AppShell>,
    });
    await expect.element(page.getByRole("heading", { name: "Inbox" })).toBeVisible();
    await screen.unmount();

    // When
    const second = new MouseEvent("click", { bubbles: true, cancelable: true, detail: 2 });
    document.body.dispatchEvent(second);

    // Then
    expect(second.defaultPrevented).toBe(false);
  });
});
