import { describe, expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { drawerSize, fullSize, narrowestWidth, phoneSize, railSize } from "@/test/viewport";
import { useLayout } from "./use-layout";

function Layout() {
  return <output>{useLayout()}</output>;
}

describe("useLayout", () => {
  it.each([
    [1280, "full"],
    [1279, "rail"],
    [1024, "rail"],
    [1023, "drawer"],
    [780, "drawer"],
    [779, "phone"],
    [fullSize.width, "full"],
    [railSize.width, "rail"],
    [drawerSize.width, "drawer"],
    [phoneSize.width, "phone"],
    [narrowestWidth, "phone"],
  ])("names a %i px window %s", async (width, layout) => {
    await page.viewport(width, railSize.height);
    await render(<Layout />);
    await expect.element(page.getByRole("status")).toHaveTextContent(layout);
  });

  it("follows the window as it resizes", async () => {
    await page.viewport(fullSize.width, fullSize.height);
    await render(<Layout />);
    await expect.element(page.getByRole("status")).toHaveTextContent("full");
    await page.viewport(phoneSize.width, phoneSize.height);
    await expect.element(page.getByRole("status")).toHaveTextContent("phone");
  });
});
