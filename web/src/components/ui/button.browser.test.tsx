import { describe, expect, it, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { Button } from "./button";
import { Popover, PopoverTrigger } from "./popover";
import { waitFor } from "@/test/wait";

/**
 * looksOf returns the fill and the text colour element has once its
 * transition has ended.
 */
function looksOf(element: Element) {
  for (const change of element.getAnimations()) change.finish();
  const { backgroundColor, color } = getComputedStyle(element);
  return { backgroundColor, color };
}

describe("Button", () => {
  it("keeps focus and ignores presses while pending", async () => {
    const onPress = vi.fn<() => void>();
    const { rerender } = await render(<Button onPress={onPress}>Send again</Button>);
    const button = page.getByRole("button", { name: "Send again" });
    await userEvent.keyboard("{Tab}");
    await rerender(
      <Button isPending onPress={onPress}>
        Send again
      </Button>,
    );
    await userEvent.keyboard("{Enter}");

    await expect.element(button).toHaveFocus();
    expect(onPress).not.toHaveBeenCalled();
  });

  it("shows the focus ring after the keyboard, not after a click", async () => {
    await render(
      <>
        <input aria-label="Name" />
        <Button>Save</Button>
      </>,
    );
    const button = page.getByRole("button", { name: "Save" });
    await userEvent.click(button);
    await expect.element(button).toHaveStyle({ outlineStyle: "none" });

    await userEvent.click(page.getByRole("textbox", { name: "Name" }));
    await userEvent.keyboard("{Tab}");
    // The focus-ring utility in `src/styles.css`: a 2 px outline.
    await expect.element(button).toHaveStyle({ outlineStyle: "solid", outlineWidth: "2px" });
  });

  // DESIGN.md "Colour": a status's text stands on its own tint, and
  // destructive-tint-hover is a destructive button under the pointer.

  it("has a destructive status's text on its tint when destructive", async () => {
    // When
    const { container } = await render(
      <>
        <i style={{ backgroundColor: "var(--destructive-tint)", color: "var(--destructive)" }} />
        <Button variant="destructive">Discard</Button>
      </>,
    );

    // Then
    const [status, button] = [...container.children].map(looksOf);
    expect(button).toEqual(status);
  });

  it("takes the stronger tint under the pointer when destructive", async () => {
    // Given
    const { container } = await render(
      <>
        <i
          style={{ backgroundColor: "var(--destructive-tint-hover)", color: "var(--destructive)" }}
        />
        <Button variant="destructive">Discard</Button>
      </>,
    );
    const button = page.getByRole("button", { name: "Discard" });

    // When
    await userEvent.hover(button);
    await expect.poll(() => button.element().matches(":hover")).toBe(true);

    // Then
    const [status, hovered] = [...container.children].map(looksOf);
    expect(hovered).toEqual(status);
  });

  it("scales while a key holds it pressed", async () => {
    await render(<Button>Save</Button>);
    const button = page.getByRole("button", { name: "Save" });
    await userEvent.keyboard("{Tab}");

    await userEvent.keyboard("{ >}");

    // pressedClass: a pressed button scales to 97%.
    await waitFor(() => expect(getComputedStyle(button.element()).scale).toBe("0.97"));
    await userEvent.keyboard("{/ }");
  });

  it("stands back up while the popover it opened is open", async () => {
    await render(
      <PopoverTrigger>
        <Button variant="outline">Account</Button>
        <Popover aria-label="Account menu">Signed in</Popover>
      </PopoverTrigger>,
    );
    const button = page.getByRole("button", { name: "Account" });
    await userEvent.click(button);
    await expect.element(page.getByRole("dialog", { name: "Account menu" })).toBeVisible();

    await expect.element(button).toHaveAttribute("aria-expanded", "true");
    await waitFor(() => expect(getComputedStyle(button.element()).scale).toBe("none"));
  });
});
