import { describe, expect, it, onTestFinished } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { dropQuickRepeats } from "@/lib/quick-repeat";
import { dblClickPlaceOf } from "@/test/double-click";
import { glidesAfter } from "@/test/glides";
import { Button } from "./button";
import {
  Popover,
  PopoverDescription,
  PopoverHeader,
  PopoverTitle,
  PopoverTrigger,
} from "./popover";

describe("Popover", () => {
  it("heads its content with a title, keeping its own name", async () => {
    await render(
      <PopoverTrigger>
        <Button>Account</Button>
        <Popover aria-label="Account menu">
          <PopoverHeader>
            <PopoverTitle>ana@example.com</PopoverTitle>
            <PopoverDescription>Signed in</PopoverDescription>
          </PopoverHeader>
        </Popover>
      </PopoverTrigger>,
    );
    await userEvent.click(page.getByRole("button", { name: "Account" }));

    const dialog = page.getByRole("dialog", { name: "Account menu" });
    await expect.element(dialog).toBeVisible();
    await expect.element(dialog.getByRole("heading", { name: "ana@example.com" })).toBeVisible();
    await expect.element(dialog.getByText("Signed in")).toBeVisible();
  });

  it("stops scrolling at its end, so the page behind stays still", async () => {
    // Given: more than the window holds.
    await render(
      <PopoverTrigger>
        <Button>Account</Button>
        <Popover aria-label="Account menu">
          <div style={{ height: "200vh" }}>ana@example.com</div>
        </Popover>
      </PopoverTrigger>,
    );

    // When
    await userEvent.click(page.getByRole("button", { name: "Account" }));

    // Then
    const popover = page.getByRole("dialog").element().parentElement;
    if (!popover) throw new Error("no popover");
    expect(popover.scrollHeight).toBeGreaterThan(popover.clientHeight);
    expect(popover).toHaveStyle("overflow-y: auto");
    expect(popover).toHaveStyle("overscroll-behavior-y: contain");
  });

  it("stays open after a double click on its button", async () => {
    // Given
    onTestFinished(dropQuickRepeats());
    await render(
      <PopoverTrigger>
        <Button>Account</Button>
        <Popover aria-label="Account menu">ana@example.com</Popover>
      </PopoverTrigger>,
    );
    const button = page.getByRole("button", { name: "Account" }).element();

    // When
    await userEvent.dblClick(button);

    // Then
    expect(button.getAttribute("aria-expanded")).toBe("true");
  });

  it("stays closed after a double click that closes it", async () => {
    // Given
    onTestFinished(dropQuickRepeats());
    await render(
      <PopoverTrigger>
        <Button>Account</Button>
        <Popover aria-label="Account menu">ana@example.com</Popover>
      </PopoverTrigger>,
    );
    const button = page.getByRole("button", { name: "Account" }).element();
    await userEvent.click(button);

    // When
    await dblClickPlaceOf(button);

    // Then
    expect(button.getAttribute("aria-expanded")).toBe("false");
  });

  it("moves with its button at once when the window changes", async () => {
    // Given
    await render(
      <div className="fixed right-60">
        <PopoverTrigger>
          <Button>Account</Button>
          <Popover aria-label="Account menu">ana@example.com</Popover>
        </PopoverTrigger>
      </div>,
    );
    const button = page.getByRole("button", { name: "Account" }).element();
    await userEvent.click(button);

    // When
    const glides = await glidesAfter(button, page.getByRole("dialog").element());

    // Then
    expect(glides).toEqual([]);
  });
});
