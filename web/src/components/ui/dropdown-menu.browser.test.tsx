import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { Button } from "./button";
import {
  DropdownMenu,
  DropdownMenuItem,
  DropdownMenuShortcut,
  DropdownMenuTrigger,
} from "./dropdown-menu";

describe("DropdownMenu", () => {
  it.each(["none", "single", "multiple"] as const)(
    "rings the item keyboard focus is on, choosing %s",
    async (selectionMode) => {
      await render(
        <DropdownMenuTrigger>
          <Button>More</Button>
          <DropdownMenu aria-label="More" selectionMode={selectionMode}>
            <DropdownMenuItem id="spam">Report spam</DropdownMenuItem>
            <DropdownMenuItem id="gmail">Open in Gmail</DropdownMenuItem>
          </DropdownMenu>
        </DropdownMenuTrigger>,
      );
      page.getByRole("button", { name: "More" }).element().focus();

      await userEvent.keyboard("{ArrowDown}");

      const item = page.getByRole("menu").getByText("Report spam");
      await expect.element(item).toHaveFocus();
      expect(getComputedStyle(item.element()).outlineStyle).toBe("solid");
    },
  );

  it("stops scrolling at its end, so the page behind stays still", async () => {
    // Given: more than the window holds.
    const labels = Array.from({ length: 100 }, (_, index) => `Label ${index}`);
    await render(
      <DropdownMenuTrigger>
        <Button>More</Button>
        <DropdownMenu aria-label="More">
          {labels.map((label) => (
            <DropdownMenuItem key={label} id={label}>
              {label}
            </DropdownMenuItem>
          ))}
        </DropdownMenu>
      </DropdownMenuTrigger>,
    );

    // When
    await userEvent.click(page.getByRole("button", { name: "More" }));

    // Then
    const menu = page.getByRole("menu").element();
    expect(menu.scrollHeight).toBeGreaterThan(menu.clientHeight);
    expect(getComputedStyle(menu).overscrollBehaviorY).toBe("contain");
  });

  // DESIGN.md "Type": no letter-spaced labels.
  it("shows an item's shortcut in normal letter spacing", async () => {
    // When
    await render(<DropdownMenuShortcut>Shift+3</DropdownMenuShortcut>);

    // Then
    expect(getComputedStyle(page.getByText("Shift+3").element()).letterSpacing).toBe("normal");
  });

  // DESIGN.md "Colour": destructive-tint-hover is both a destructive button
  // under the pointer and a destructive menu item in focus.
  it("colours a destructive item in focus as a destructive button under the pointer", async () => {
    // Given
    await render(
      <>
        <Button variant="destructive">Discard</Button>
        <DropdownMenuTrigger>
          <Button>More</Button>
          <DropdownMenu aria-label="More">
            <DropdownMenuItem variant="destructive">Delete...</DropdownMenuItem>
          </DropdownMenu>
        </DropdownMenuTrigger>
      </>,
    );
    const button = page.getByRole("button", { name: "Discard" });
    await userEvent.hover(button);
    await expect.poll(() => button.element().matches(":hover")).toBe(true);
    // The fill changes over a transition, so its end is read.
    for (const change of button.element().getAnimations()) change.finish();
    const { backgroundColor, color } = getComputedStyle(button.element());

    // When
    page.getByRole("button", { name: "More" }).element().focus();
    await userEvent.keyboard("{ArrowDown}");

    // Then
    const item = page.getByRole("menuitem", { name: "Delete..." });
    await expect.element(item).toHaveFocus();
    expect(getComputedStyle(item.element())).toMatchObject({ backgroundColor, color });
  });
});
