import { describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { dropQuickRepeats } from "@/lib/quick-repeat";
import { dblClickPlaceOf } from "@/test/double-click";
import { glidesAfter } from "@/test/glides";
import { Button } from "./button";
import {
  DropdownMenu,
  DropdownMenuItem,
  DropdownMenuShortcut,
  DropdownMenuTrigger,
} from "./dropdown-menu";

/**
 * Menu is a menu of one item, opened by the button called name.
 */
function Menu({ name }: { name: string }) {
  return (
    <DropdownMenuTrigger>
      <Button>{name}</Button>
      <DropdownMenu aria-label={name}>
        <DropdownMenuItem id="only">Only</DropdownMenuItem>
      </DropdownMenu>
    </DropdownMenuTrigger>
  );
}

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
      expect(item).toHaveStyle("outline-style: solid");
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
    expect(menu).toHaveStyle("overscroll-behavior-y: contain");
  });

  // DESIGN.md "Type": no letter-spaced labels.
  it("shows an item's shortcut in normal letter spacing", async () => {
    // When
    await render(<DropdownMenuShortcut>Shift+3</DropdownMenuShortcut>);

    // Then
    expect(page.getByText("Shift+3")).toHaveStyle("letter-spacing: normal");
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

  it("stays open after a double click on its button", async () => {
    // Given
    onTestFinished(dropQuickRepeats());
    await render(<Menu name="More" />);
    const button = page.getByRole("button", { name: "More" }).element();

    // When
    await userEvent.dblClick(button);

    // Then
    expect(button.getAttribute("aria-expanded")).toBe("true");
  });

  it("stays closed after a double click that closes it", async () => {
    // Given
    onTestFinished(dropQuickRepeats());
    await render(<Menu name="More" />);
    const button = page.getByRole("button", { name: "More" }).element();
    await userEvent.click(button);

    // When
    await dblClickPlaceOf(button);

    // Then
    expect(button.getAttribute("aria-expanded")).toBe("false");
  });

  it("opens again at once after a press opened it and Escape closed it", async () => {
    // Given
    onTestFinished(dropQuickRepeats());
    vi.spyOn(Event.prototype, "timeStamp", "get").mockReturnValue(1000);
    await render(<Menu name="More" />);
    const button = page.getByRole("button", { name: "More" });
    await userEvent.click(button);
    await userEvent.keyboard("{Escape}");
    await expect.element(button).toHaveAttribute("aria-expanded", "false");

    // When
    await userEvent.click(button);

    // Then
    expect(button.element().getAttribute("aria-expanded")).toBe("true");
  });

  it("lets a double click whose first click closed it press another button once", async () => {
    // Given
    onTestFinished(dropQuickRepeats());
    let archived = 0;
    await render(
      <>
        <Menu name="More" />
        <Button onPress={() => archived++}>Archive</Button>
      </>,
    );
    const archive = page.getByRole("button", { name: "Archive" }).element();
    await userEvent.click(page.getByRole("button", { name: "More" }));

    // When
    await dblClickPlaceOf(archive);

    // Then
    expect(archived).toBe(1);
  });

  it("opens by a double click whose first click closed another menu", async () => {
    // Given
    onTestFinished(dropQuickRepeats());
    await render(
      <>
        <Menu name="More" />
        <Menu name="Sort" />
      </>,
    );
    const sort = page.getByRole("button", { name: "Sort" }).element();
    await userEvent.click(page.getByRole("button", { name: "More" }));

    // When
    await dblClickPlaceOf(sort);

    // Then
    expect(sort.getAttribute("aria-expanded")).toBe("true");
  });

  it("moves with its button at once when the window changes", async () => {
    // Given
    await render(
      <div className="fixed right-60">
        <Menu name="More" />
      </div>,
    );
    const button = page.getByRole("button", { name: "More" }).element();
    await userEvent.click(button);

    // When
    const glides = await glidesAfter(button, page.getByRole("menu").element());

    // Then
    expect(glides).toEqual([]);
  });
});
