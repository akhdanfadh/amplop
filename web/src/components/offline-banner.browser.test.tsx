import { onlineManager } from "@tanstack/react-query";
import { describe, expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { OfflineBanner } from "./offline-banner";

describe("OfflineBanner", () => {
  it("shows as the connection drops, and goes once it is back", async () => {
    // Given
    await render(<OfflineBanner />);
    const banner = page.getByRole("region", { name: "Offline" });
    await expect.element(banner).not.toBeInTheDocument();

    // When
    onlineManager.setOnline(false);

    // Then
    await expect.element(banner).toBeVisible();
    onlineManager.setOnline(true);
    await expect.element(banner).not.toBeInTheDocument();
  });
});
