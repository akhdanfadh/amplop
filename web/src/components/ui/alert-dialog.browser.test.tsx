import { useState } from "react";
import { describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "./alert-dialog";
import { unseenMs } from "@/components/hold-until-seen";
import { dropQuickRepeats } from "@/lib/quick-repeat";
import { fakeClock } from "@/test/clock";
import { cutOffClosing } from "@/test/closing";
import { middleOf } from "@/test/double-click";
import { boxOf } from "@/test/layout";
import { Button } from "./button";

/**
 * Confirm opens an AlertDialog from a button; onConfirm runs on its action.
 */
function Confirm({ onConfirm }: { onConfirm: () => void }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button onPress={() => setOpen(true)}>Disconnect</Button>
      <AlertDialog isOpen={open} onOpenChange={setOpen}>
        <AlertDialogHeader>
          <AlertDialogTitle>Disconnect Studio?</AlertDialogTitle>
          <AlertDialogDescription>Your mail in Gmail stays as it is.</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>Cancel</AlertDialogCancel>
          <AlertDialogAction onPress={onConfirm}>Disconnect Studio</AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialog>
    </>
  );
}

/**
 * settled waits until the dialog's entrance has run, so its action is where
 * it stays.
 */
async function settled(): Promise<void> {
  await expect.poll(() => document.querySelector("[data-entering]")).toBeNull();
}

function Question({ isOpen }: { isOpen: boolean }) {
  return (
    <AlertDialog isOpen={isOpen}>
      <AlertDialogTitle>Disconnect Studio?</AlertDialogTitle>
    </AlertDialog>
  );
}

describe("AlertDialog", () => {
  it("names and describes itself and focuses Cancel", async () => {
    await render(<Confirm onConfirm={() => {}} />);
    await userEvent.click(page.getByRole("button", { name: "Disconnect" }));

    const dialog = page.getByRole("alertdialog", { name: "Disconnect Studio?" });
    await expect.element(dialog).toHaveAccessibleDescription("Your mail in Gmail stays as it is.");
    await expect.element(page.getByRole("button", { name: "Cancel" })).toHaveFocus();
    // A tall dialog scrolls in its overlay, and stops there, not the page.
    const overlay = document.querySelector("[data-slot=alert-dialog-overlay]");
    if (!overlay) throw new Error("no overlay");
    expect(overlay).toHaveStyle("overscroll-behavior-y: contain");
  });

  it("keeps its buttons apart from its question", async () => {
    await render(<Confirm onConfirm={() => {}} />);
    await userEvent.click(page.getByRole("button", { name: "Disconnect" }));
    await expect.element(page.getByRole("alertdialog")).toBeVisible();
    await settled();

    const question = page.getByText("Your mail in Gmail stays as it is.");
    for (const name of ["Disconnect Studio", "Cancel"])
      expect(
        boxOf(page.getByRole("button", { name })).top - boxOf(question).bottom,
      ).toBeGreaterThan(0);
  });

  it("runs the action and returns focus to the opening button", async () => {
    const onConfirm = vi.fn<() => void>();
    await render(<Confirm onConfirm={onConfirm} />);
    const opener = page.getByRole("button", { name: "Disconnect" });
    await userEvent.click(opener);
    await expect.element(page.getByRole("alertdialog")).toBeInTheDocument();
    await userEvent.click(page.getByRole("button", { name: "Disconnect Studio" }));

    expect(onConfirm).toHaveBeenCalledOnce();
    await expect.element(page.getByRole("alertdialog")).not.toBeInTheDocument();
    await expect.element(opener).toHaveFocus();
  });

  it("ignores the second click of a double-click that opened it", async () => {
    // Given: the opener lies under where the dialog draws its action.
    fakeClock();
    const onConfirm = vi.fn<() => void>();
    await render(
      <div className="fixed inset-0 grid *:size-full">
        <Confirm onConfirm={onConfirm} />
      </div>,
    );
    const opener = page.getByRole("button", { name: "Disconnect", exact: true });
    const action = page.getByRole("button", { name: "Disconnect Studio" });
    await userEvent.click(opener);
    await expect.element(action).toBeVisible();
    await settled();
    const position = middleOf(action.element());
    await userEvent.keyboard("{Escape}");
    await expect.element(page.getByRole("alertdialog")).not.toBeInTheDocument();

    // When
    await userEvent.dblClick(opener, { position });

    // Then
    await expect.element(page.getByRole("alertdialog")).toBeVisible();
    await settled();
    expect(onConfirm).not.toHaveBeenCalled();
  });

  it.each([
    { name: "takes no press just before it has shown for a moment", ms: unseenMs - 1, confirms: 0 },
    { name: "takes a press after that", ms: unseenMs, confirms: 1 },
  ])("$name", async ({ ms, confirms }) => {
    // Given
    const clock = fakeClock();
    const onConfirm = vi.fn<() => void>();
    await render(<Confirm onConfirm={onConfirm} />);
    await userEvent.click(page.getByRole("button", { name: "Disconnect" }));
    const action = page.getByRole("button", { name: "Disconnect Studio" });
    await expect.element(action).toBeVisible();
    await settled();
    await clock.advance(ms);

    // When: a member's press, which waits for nothing.
    await userEvent.click(action, { force: true });

    // Then
    expect(onConfirm).toHaveBeenCalledTimes(confirms);
  });

  it("counts its time from the frame that draws it, which a busy page can delay", async () => {
    // Given: no frame is drawn yet.
    const clock = fakeClock();
    const frames: FrameRequestCallback[] = [];
    const onConfirm = vi.fn<() => void>();
    await render(<Confirm onConfirm={onConfirm} />);
    const opener = page.getByRole("button", { name: "Disconnect" }).element();
    vi.stubGlobal("requestAnimationFrame", (draw: FrameRequestCallback) => frames.push(draw));
    if (opener instanceof HTMLElement) opener.click();
    const action = page.getByRole("button", { name: "Disconnect Studio" });
    await expect.element(action).toBeInTheDocument();
    vi.unstubAllGlobals();
    await clock.advance(unseenMs);
    for (const draw of frames) draw(performance.now());

    // When
    await userEvent.click(action, { force: true });

    // Then
    expect(onConfirm).not.toHaveBeenCalled();
  });

  it("takes no press made before then that a busy page hears only after", async () => {
    // Given
    const clock = fakeClock();
    const onConfirm = vi.fn<() => void>();
    await render(<Confirm onConfirm={onConfirm} />);
    await userEvent.click(page.getByRole("button", { name: "Disconnect" }));
    const action = page.getByRole("button", { name: "Disconnect Studio" });
    await expect.element(action).toBeVisible();
    // An event keeps the time it was made.
    const finger = {
      bubbles: true,
      cancelable: true,
      pointerId: 2,
      pointerType: "touch",
      detail: 1,
    };
    const tap = ["pointerdown", "pointerup", "click"].map((type) => new PointerEvent(type, finger));
    await settled();
    await clock.advance(0);
    await clock.advance(unseenMs);

    // When
    for (const event of tap) action.element().dispatchEvent(event);

    // Then
    expect(onConfirm).not.toHaveBeenCalled();
  });

  it("keeps focus on Cancel at a press on its action that comes too soon", async () => {
    // Given
    fakeClock();
    await render(<Confirm onConfirm={() => undefined} />);
    await userEvent.click(page.getByRole("button", { name: "Disconnect" }));
    await expect.element(page.getByRole("button", { name: "Cancel" })).toHaveFocus();
    await settled();

    // When
    await userEvent.click(page.getByRole("button", { name: "Disconnect Studio" }), { force: true });

    // Then
    await expect.element(page.getByRole("button", { name: "Cancel" })).toHaveFocus();
  });

  it("takes no press at first when it opens again either", async () => {
    // Given
    const clock = fakeClock();
    const onConfirm = vi.fn<() => void>();
    await render(<Confirm onConfirm={onConfirm} />);
    const opener = page.getByRole("button", { name: "Disconnect", exact: true });
    await userEvent.click(opener);
    await expect.element(page.getByRole("alertdialog")).toBeVisible();
    await settled();
    await clock.advance(unseenMs);
    await userEvent.keyboard("{Escape}");
    await expect.element(page.getByRole("alertdialog")).not.toBeInTheDocument();
    await userEvent.click(opener);
    const action = page.getByRole("button", { name: "Disconnect Studio" });
    await expect.element(action).toBeVisible();
    await settled();

    // When
    await userEvent.click(action, { force: true });

    // Then
    expect(onConfirm).not.toHaveBeenCalled();
  });

  it("stays open after a double click on its button when a press outside closes it", async () => {
    // Given
    onTestFinished(dropQuickRepeats());
    await render(
      <AlertDialogTrigger>
        <Button className="fixed right-0">Disconnect</Button>
        <AlertDialog isDismissable>
          <AlertDialogTitle>Disconnect Studio?</AlertDialogTitle>
        </AlertDialog>
      </AlertDialogTrigger>,
    );
    const button = page.getByRole("button", { name: "Disconnect" }).element();

    // When
    await userEvent.dblClick(button);

    // Then
    expect(button.getAttribute("aria-expanded")).toBe("true");
  });

  it("leaves closing to the caller when asked", async () => {
    const onConfirm = vi.fn<() => void>();
    function Held() {
      const [open, setOpen] = useState(true);
      return (
        <AlertDialog isOpen={open} onOpenChange={setOpen}>
          <AlertDialogHeader>
            <AlertDialogTitle>Disconnect Studio?</AlertDialogTitle>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction closes="by-caller" onPress={onConfirm}>
              Disconnect Studio
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialog>
      );
    }
    await render(<Held />);
    await userEvent.keyboard("{Tab}{Enter}");

    expect(onConfirm).toHaveBeenCalledOnce();
    // Still open, and not on its way out: the caller closes it, e.g. once
    // the change it confirms is saved. A dialog that closes is marked as
    // exiting, or gone, by the time the press returns.
    expect(page.getByRole("alertdialog").query()).not.toBeNull();
    expect(document.querySelector("[data-exiting]")).toBeNull();
  });

  it("leaves the page when its closing animation is cut off", async () => {
    // Given
    const { rerender } = await render(<Question isOpen />);
    const dialog = page.getByRole("alertdialog", { name: "Disconnect Studio?" });
    await expect.element(dialog).toBeVisible();
    await rerender(<Question isOpen={false} />);

    // When
    cutOffClosing();

    // Then
    await expect.element(dialog).not.toBeInTheDocument();
  });

  it("is fully drawn as soon as its opening animation ends", async () => {
    // When
    await render(<Question isOpen />);

    // Then: with a transition WebKit would draw it late. Chromium draws both
    // the same, so the style stands for it.
    await expect.element(page.getByRole("alertdialog")).toBeVisible();
    for (const part of ["alert-dialog-overlay", "alert-dialog-content"])
      expect(document.querySelector(`[data-slot=${part}]`)).toHaveStyle(
        "transition-property: none",
      );
  });
});
