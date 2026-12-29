import { useState } from "react";
import { flushSync } from "react-dom";
import { describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { dropQuickRepeats } from "@/lib/quick-repeat";
import { cutOffClosing } from "@/test/closing";
import { Button } from "./button";
import { Dialog, DialogTitle, DialogTrigger } from "./dialog";

function NewLabel({ isOpen }: { isOpen: boolean }) {
  return (
    <Dialog isOpen={isOpen}>
      <DialogTitle>New label</DialogTitle>
    </Dialog>
  );
}

/**
 * Hasty is a dialog whose button closes it, opens it, and closes it again,
 * all before the browser draws.
 */
function Hasty() {
  const [open, setOpen] = useState(true);
  const closeTwice = () => {
    for (const next of [false, true, false]) flushSync(() => setOpen(next));
  };
  return (
    <Dialog isOpen={open}>
      <DialogTitle>New label</DialogTitle>
      <Button onPress={closeTwice}>Create</Button>
    </Dialog>
  );
}

describe("Dialog", () => {
  it("stays open after a double click on its button when a press outside closes it", async () => {
    // Given
    onTestFinished(dropQuickRepeats());
    await render(
      <DialogTrigger>
        <Button className="fixed right-0">New label</Button>
        <Dialog isDismissable>
          <DialogTitle>New label</DialogTitle>
        </Dialog>
      </DialogTrigger>,
    );
    const button = page.getByRole("button", { name: "New label" }).element();

    // When
    await userEvent.dblClick(button);

    // Then
    expect(button.getAttribute("aria-expanded")).toBe("true");
  });

  it("leaves the page when its closing animation is cut off", async () => {
    // Given
    const { rerender } = await render(<NewLabel isOpen />);
    const dialog = page.getByRole("dialog", { name: "New label" });
    await expect.element(dialog).toBeVisible();
    await rerender(<NewLabel isOpen={false} />);

    // When
    cutOffClosing();

    // Then
    await expect.element(dialog).not.toBeInTheDocument();
  });

  it("plays its closing animation to the end when it closes, opens, and closes at once", async () => {
    // Given: a dialog that has opened, so the only animation left to end is
    // the closing one.
    await render(<Hasty />);
    const dialog = page.getByRole("dialog", { name: "New label" });
    await expect.element(dialog).toBeVisible();
    await expect.poll(() => document.querySelector("[data-entering]")).toBeNull();
    const ended = vi.fn<() => void>();
    document.querySelector("[data-slot=dialog-overlay]")!.addEventListener("animationend", ended);

    // When
    await userEvent.click(dialog.getByRole("button", { name: "Create" }));

    // Then: a dialog taken out early never ends its animation.
    await expect.element(dialog).not.toBeInTheDocument();
    expect(ended).toHaveBeenCalled();
  });

  it("is fully drawn as soon as its opening animation ends", async () => {
    // When
    await render(<NewLabel isOpen />);

    // Then: with a transition WebKit would draw it late. Chromium draws both
    // the same, so the style stands for it.
    await expect.element(page.getByRole("dialog")).toBeVisible();
    for (const part of ["dialog-overlay", "dialog-content"])
      expect(document.querySelector(`[data-slot=${part}]`)).toHaveStyle(
        "transition-property: none",
      );
  });
});
