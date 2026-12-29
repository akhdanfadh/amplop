import { describe, expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { stubRouter } from "@/test/stub-router";
import { UpdatingPage } from "./updating-page";

// Its words at each stage are tested where it shows, in
// src/updating.browser.test.tsx.

describe("UpdatingPage", () => {
  it("shows the logo as no link, so a press cannot leave the address asked for", async () => {
    // When
    await stubRouter(<UpdatingPage stage="shown" />);

    // Then
    await expect.element(page.getByRole("heading", { level: 1 })).toBeVisible();
    await expect.element(page.getByText("amplop", { exact: true })).toBeInTheDocument();
    expect(page.getByRole("link").elements()).toHaveLength(0);
  });

  it("names the tab, over the title of the page it stands in front of", async () => {
    // Given the page's own title, which stays in the head under the root's
    // cover.
    await render(<title>Inbox - amplop</title>);
    expect(document.title).toBe("Inbox - amplop");

    // When
    await stubRouter(<UpdatingPage stage="shown" />);

    // Then
    await expect.element(page.getByRole("heading", { level: 1 })).toBeVisible();
    expect(document.title).toBe("amplop is starting or updating - amplop");
    expect(document.head.querySelectorAll("title").length).toBeGreaterThan(1);
  });
});
