import { describe, expect, it, onTestFinished } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { dropQuickRepeats } from "@/lib/quick-repeat";
import { Button } from "./button";
import { Dialog, DialogTitle, DialogTrigger } from "./dialog";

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
});
