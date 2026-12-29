import { describe, expect, it, onTestFinished } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { dropQuickRepeats } from "@/lib/quick-repeat";
import { cutOffClosing } from "@/test/closing";
import { Button } from "./button";
import { SheetContent, SheetTitle, SheetTrigger } from "./sheet";

function Filters({ isOpen }: { isOpen: boolean }) {
  return (
    <SheetContent side="left" isOpen={isOpen}>
      <SheetTitle>Filters</SheetTitle>
    </SheetContent>
  );
}

describe("SheetContent", () => {
  it("opens as the sheet it names, titled and closable", async () => {
    await render(
      <SheetTrigger>
        <Button>Filters</Button>
        <SheetContent side="left">
          <SheetTitle>Filters</SheetTitle>
        </SheetContent>
      </SheetTrigger>,
    );
    await userEvent.click(page.getByRole("button", { name: "Filters" }));

    const sheet = page.getByRole("dialog", { name: "Filters" });
    await expect.element(sheet).toBeVisible();
    await userEvent.click(sheet.getByRole("button", { name: "Close" }));
    await expect.element(sheet).not.toBeInTheDocument();
  });

  it("stays open after a double click on its button", async () => {
    // Given
    onTestFinished(dropQuickRepeats());
    await render(
      <SheetTrigger>
        <Button className="fixed right-0">Filters</Button>
        <SheetContent side="left">
          <SheetTitle>Filters</SheetTitle>
        </SheetContent>
      </SheetTrigger>,
    );
    const button = page.getByRole("button", { name: "Filters" }).element();

    // When
    await userEvent.dblClick(button);

    // Then
    expect(button.getAttribute("aria-expanded")).toBe("true");
  });

  it("leaves the page when its closing animation is cut off", async () => {
    // Given: a sheet that has slid in. One that closes sooner may have
    // nothing to cut off.
    const { rerender } = await render(<Filters isOpen />);
    const sheet = page.getByRole("dialog", { name: "Filters" });
    await expect
      .poll(() => document.querySelector("[data-slot=sheet-content]"))
      .toHaveStyle("opacity: 1");
    await rerender(<Filters isOpen={false} />);

    // When
    cutOffClosing();

    // Then
    await expect.element(sheet).not.toBeInTheDocument();
  });
});
