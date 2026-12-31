import { expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { AlertDialog, AlertDialogTitle } from "@/components/ui/alert-dialog";
import { holdClosing } from "./hold-closing";
import { waitBudgetMs } from "./wait-budget";

it("keeps a closing dialog in the page until it is let go", async () => {
  // Given
  await render(
    <AlertDialog defaultOpen>
      <AlertDialogTitle>Close registration?</AlertDialogTitle>
    </AlertDialog>,
  );
  const dialog = page.getByRole("alertdialog", { name: "Close registration?" });
  await expect.element(dialog).toBeVisible();
  const letGo = holdClosing();
  await userEvent.keyboard("{Escape}");
  await expect.poll(() => dialog.element().closest("[data-exiting]")).not.toBeNull();

  // When: the fades' own clock moves on, by as long as expect.poll waits.
  const fades = [...document.querySelectorAll("[data-exiting]")].flatMap((layer) =>
    layer.getAnimations(),
  );
  for (const fade of fades) fade.currentTime = waitBudgetMs;

  // Then
  expect(fades.length).toBeGreaterThan(0);
  expect(fades.map((fade) => fade.playState)).toEqual(fades.map(() => "running"));
  await expect.element(dialog).toBeInTheDocument();
  letGo();
  await expect.element(dialog).not.toBeInTheDocument();
});
