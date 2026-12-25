import { describe, expect, it, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { PlusIcon } from "lucide-react";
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

/**
 * Waiting is a button whose words are longer while it waits, and one whose
 * words are shorter.
 */
function Waiting({ isPending = false }: { isPending?: boolean }) {
  return (
    <>
      <Button isPending={isPending} working="Trying again...">
        Try again
      </Button>
      <Button isPending={isPending} working="Signing out...">
        Sign out of this browser
      </Button>
    </>
  );
}

/**
 * buttonWidths returns how wide each button on the page is.
 */
function buttonWidths(): number[] {
  const buttons = page.getByRole("button").elements();
  return buttons.map((button) => button.getBoundingClientRect().width);
}

/**
 * boxOfWords returns the box of the text alone, without what stands beside
 * it in the same element.
 */
function boxOfWords(text: string): DOMRect {
  const words = page.getByText(text, { exact: true }).element();
  const range = document.createRange();
  range.selectNodeContents(words.lastChild ?? words);
  return range.getBoundingClientRect();
}

/**
 * middleOf returns where the middle of box is, from the window's left.
 */
function middleOf(box: DOMRect): number {
  return (box.left + box.right) / 2;
}

/**
 * sidesOf returns where spinner is, from the window's left, as if it stood
 * still: turned, it is wider.
 */
function sidesOf(spinner: Element): { left: number; right: number } {
  const middle = middleOf(spinner.getBoundingClientRect());
  return { left: middle - spinner.clientWidth / 2, right: middle + spinner.clientWidth / 2 };
}

/**
 * middleOfButton returns where the middle of the page's button at index is.
 */
function middleOfButton(index: number): number {
  return middleOf(page.getByRole("button").nth(index).element().getBoundingClientRect());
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

  it("says what runs beside a spinner while pending, as wide as at rest", async () => {
    // Given
    const { rerender } = await render(<Waiting />);
    await expect.element(page.getByRole("button", { name: "Try again" })).toBeVisible();
    const spinner = page.getByRole("button").first().element().querySelector("svg");
    if (!spinner) throw new Error("no spinner");
    await expect.element(spinner).not.toBeVisible();
    const atRest = buttonWidths();

    // When
    await rerender(<Waiting isPending />);

    // Then
    await expect.element(page.getByRole("button", { name: "Trying again..." })).toBeVisible();
    await expect.element(page.getByRole("button", { name: "Signing out..." })).toBeVisible();
    await expect.element(spinner).toBeVisible();
    expect(buttonWidths()).toEqual(atRest);
    // The button's own gap, as between an icon and its words.
    const { columnGap } = getComputedStyle(page.getByRole("button").first().element());
    const apart = boxOfWords("Trying again...").left - sidesOf(spinner).right;
    expect(apart).toBeCloseTo(Number.parseFloat(columnGap), 0);
  });

  it("centres its words where what it says while pending is longer", async () => {
    // When
    await render(<Waiting />);

    // Then
    await expect.element(page.getByRole("button", { name: "Try again" })).toBeVisible();
    expect(middleOf(boxOfWords("Try again"))).toBeCloseTo(middleOfButton(0), 0);
  });

  it("centres what it says while pending where its words are longer", async () => {
    // When
    await render(<Waiting isPending />);

    // Then
    await expect.element(page.getByRole("button", { name: "Signing out..." })).toBeVisible();
    const spinner = page.getByRole("button").nth(1).element().querySelector("svg");
    if (!spinner) throw new Error("no spinner");
    const { left } = sidesOf(spinner);
    const { right } = boxOfWords("Signing out...");
    expect((left + right) / 2).toBeCloseTo(middleOfButton(1), 0);
  });

  it("keeps an icon beside its words when given what runs", async () => {
    // When
    await render(
      <>
        <Button>
          <PlusIcon />
          Check now
        </Button>
        <Button working="Wait...">
          <PlusIcon />
          Check now
        </Button>
      </>,
    );

    // Then: as large as without it.
    await expect.element(page.getByRole("button").nth(1)).toBeVisible();
    const [plain, given] = page
      .getByRole("button")
      .elements()
      .map((button) => button.getBoundingClientRect());
    expect(given?.height).toBe(plain?.height);
    expect(given?.width).toBeCloseTo(plain?.width ?? 0, 0);
    // Level with its words, which are centred.
    const icon = page.getByRole("button").nth(1).element().querySelector("svg");
    if (!icon || !given) throw new Error("no icon");
    const { top, bottom } = icon.getBoundingClientRect();
    expect((top + bottom) / 2).toBeCloseTo((given.top + given.bottom) / 2, 0);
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
