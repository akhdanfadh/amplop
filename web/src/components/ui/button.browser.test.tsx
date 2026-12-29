import { describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import { cdp, page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { PlusIcon } from "lucide-react";
import { Button, buttonVariants } from "./button";
import { Popover, PopoverTrigger } from "./popover";
import { boxOfWords } from "@/test/layout";
import { themeColor } from "@/test/theme-color";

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
function Waiting({ isPending = false, paused }: { isPending?: boolean; paused?: string }) {
  const fitted = paused === undefined ? undefined : { says: paused, fits: "button" as const };
  return (
    <>
      <Button isPending={isPending} paused={fitted} working="Trying again...">
        Try again
      </Button>
      <Button isPending={isPending} paused={fitted} working="Signing out...">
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
      <Button isPending working={null} onPress={onPress}>
        Send again
      </Button>,
    );
    await userEvent.keyboard("{Enter}");

    await expect.element(button).toHaveFocus();
    expect(onPress).not.toHaveBeenCalled();
  });

  it("says what runs beside a spinner while pending, and grows for it but never shrinks", async () => {
    // Given
    const { rerender } = await render(<Waiting />);
    await expect.element(page.getByRole("button", { name: "Try again" })).toBeVisible();
    const [short, long] = buttonWidths();

    // At rest it holds its words alone.
    expect(document.querySelector("button svg")).toBeNull();

    // When
    await rerender(<Waiting isPending />);

    // Then
    await expect.element(page.getByRole("button", { name: "Trying again..." })).toBeVisible();
    await expect.element(page.getByRole("button", { name: "Signing out..." })).toBeVisible();
    const spinner = page.getByRole("button").first().element().querySelector("svg");
    if (!spinner) throw new Error("no spinner");
    await expect.element(spinner).toBeVisible();
    const [grown, kept] = buttonWidths();
    expect(grown).toBeGreaterThan(short);
    expect(kept).toBe(long);
    // On one line, as there is room for one.
    const { lineHeight, columnGap } = getComputedStyle(page.getByRole("button").first().element());
    expect(boxOfWords("Trying again...").height).toBeLessThanOrEqual(Number.parseFloat(lineHeight));
    // The button's own gap, as between an icon and its words.
    const apart = boxOfWords("Trying again...").left - sidesOf(spinner).right;
    expect(apart).toBeCloseTo(Number.parseFloat(columnGap), 0);
  });

  it("keeps the hidden spinner of a pause still with reduced motion too", async () => {
    // Given
    const session = cdp();
    onTestFinished(async () => {
      await session.send("Emulation.setEmulatedMedia", { features: [] });
    });
    await session.send("Emulation.setEmulatedMedia", {
      features: [{ name: "prefers-reduced-motion", value: "reduce" }],
    });
    expect(matchMedia("(prefers-reduced-motion: reduce)").matches).toBe(true);

    // When
    await render(<Waiting isPending paused="Waits." />);

    // Then
    const button = page.getByRole("button", { name: "Waits." }).first();
    await expect.element(button).toBeVisible();
    const spinner = button.element().querySelector("svg");
    if (!spinner) throw new Error("no spinner");
    expect(spinner.getAnimations()).toHaveLength(0);
  });

  it("waits only with words for what runs, or with null for none", () => {
    // When
    const buttons = [
      <Button key="words" isPending working="Sending...">
        Send
      </Button>,
      <Button key="none" isPending working={null} aria-label="Check for new mail" />,
      // @ts-expect-error -- no words to wait with.
      <Button key="forgotten" isPending>
        Send
      </Button>,
    ];

    // Then: the types refuse the last one.
    expect(buttons).toHaveLength(3);
  });

  it("says plainly that what runs is paused, as large as while it ran", async () => {
    // Given
    const { rerender } = await render(<Waiting isPending />);
    const trying = page.getByRole("button", { name: "Trying again..." });
    await expect.element(trying).toBeVisible();
    const spinner = trying.element().querySelector("svg");
    if (!spinner) throw new Error("no spinner");
    expect(spinner.getAnimations()).toHaveLength(1);
    const running = trying.element().getBoundingClientRect();

    // When
    await rerender(<Waiting isPending paused="Tries again when you're back online." />);

    // Then
    await expect.element(spinner).not.toBeVisible();
    expect(spinner.getAnimations()).toHaveLength(0);
    const paused = page.getByRole("button", { name: "Tries again when you're back online." });
    await expect.element(paused.first()).toBeVisible();
    await expect.element(trying).not.toBeInTheDocument();
    const box = paused.first().element().getBoundingClientRect();
    expect(box.width).toBe(running.width);
    expect(box.height).toBe(running.height);
    // Its words, on two lines here that start level, stand in the middle of
    // its height.
    const said = paused
      .first()
      .getByText(/^Tries/)
      .element();
    const range = document.createRange();
    range.selectNodeContents(said);
    const lines = [...range.getClientRects()].map((line) => line.left);
    expect(lines).toHaveLength(2);
    expect(lines[1]).toBe(lines[0]);
    const words = said.getBoundingClientRect();
    expect(words).toBeInside(box);
    expect(words).toLineUpWith(box, "middle");
  });

  it("says nothing of a pause at rest", async () => {
    // When
    await render(<Waiting paused="Tries again when you're back online." />);

    // Then
    await expect.element(page.getByRole("button", { name: "Try again" })).toBeVisible();
  });

  it("looks like muted text, not like a button, while what runs is paused", async () => {
    // Given
    await render(
      <>
        <p className="text-sm text-muted-foreground">Nothing was lost.</p>
        <Button
          variant="outline"
          isPending
          paused={{ says: "Tries again when you're back online.", fits: "button" }}
          working="Trying again..."
        >
          Try again
        </Button>
      </>,
    );
    const button = page.getByRole("button");
    await expect.element(button).toBeVisible();

    // When: under the pointer an outlined button takes a fill, which fades in.
    await userEvent.hover(button);
    await expect.poll(() => button.element().matches(":hover")).toBe(true);
    await expect.poll(() => button.element().getAnimations()).toEqual([]);

    // Then
    expect(button).toHaveStyle("background-color: transparent");
    expect(button).toHaveStyle("border-color: transparent");
    expect(button).toHaveStyle("cursor: default");
    const [text, words] = ["Nothing was lost.", "Tries again when you're back online."].map(
      (said) => {
        const { color, fontWeight } = getComputedStyle(page.getByText(said).element());
        return { color, fontWeight };
      },
    );
    expect(words).toEqual(text);
  });

  it("wraps what it says while pending rather than leave a narrow row", async () => {
    // Given
    const says = "Opening Google...";

    // When
    const { container } = await render(
      <div className="flex" style={{ width: "8rem" }}>
        <Button isPending working={says}>
          Sign out
        </Button>
      </div>,
    );

    // Then
    const button = page.getByRole("button", { name: says });
    await expect.element(button).toBeVisible();
    expect(button).toBeInside(container.firstElementChild!);
    expect(boxOfWords(says)).toBeInside(button);
  });

  it("puts the spinner above a word that has no room beside it", async () => {
    // Given: a box that fits the word in the button's padding, and no spinner.
    const says = "Dismissing...";
    const { rerender } = await render(<Button>{says}</Button>);
    const button = page.getByRole("button", { name: says });
    await expect.element(button).toBeVisible();
    const { width } = button.element().getBoundingClientRect();

    // When
    await rerender(
      <div className="flex" style={{ width }}>
        <Button isPending working={says}>
          Dismiss
        </Button>
      </div>,
    );

    // Then
    const spinner = button.element().querySelector("svg");
    if (!spinner) throw new Error("no spinner");
    await expect.element(spinner).toBeVisible();
    const { left, right } = button.element().getBoundingClientRect();
    const { paddingLeft } = getComputedStyle(button.element());
    const word = boxOfWords(says);
    expect(word.left - left).toBeGreaterThanOrEqual(Number.parseFloat(paddingLeft));
    expect(right - word.right).toBeGreaterThanOrEqual(Number.parseFloat(paddingLeft));
    expect(middleOf(spinner.getBoundingClientRect())).toBeCloseTo((left + right) / 2, 0);
    // Its row stands above, though it turns.
    const turning = spinner.getBoundingClientRect();
    expect((turning.top + turning.bottom) / 2 + spinner.clientHeight / 2).toBeLessThanOrEqual(
      word.top,
    );
  });

  it("keeps the spinner beside words that wrap there", async () => {
    // Given
    const says = "Sending verification link...";

    // When
    await render(
      <div className="flex" style={{ width: "10rem" }}>
        <Button isPending working={says}>
          Send
        </Button>
      </div>,
    );

    // Then
    const button = page.getByRole("button", { name: says }).element();
    const spinner = button.querySelector("svg");
    if (!spinner) throw new Error("no spinner");
    await expect.element(spinner).toBeVisible();
    const words = boxOfWords(says);
    // More than one line of them.
    expect(words.height).toBeGreaterThan(Number.parseFloat(getComputedStyle(button).lineHeight));
    expect(sidesOf(spinner).right).toBeLessThanOrEqual(words.left);
    expect(spinner).toLineUpWith(words, "middle");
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
        <Button isPending={false} working="Wait...">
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
    expect(icon).toLineUpWith(given, "middle");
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
    await expect.element(button).toHaveStyle("outline-style: none");

    await userEvent.click(page.getByRole("textbox", { name: "Name" }));
    await userEvent.keyboard("{Tab}");
    await expect.element(button).toHaveStyle("outline-style: solid");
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

    await expect.element(button).not.toHaveStyle("scale: none");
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
    await expect.element(button).toHaveStyle("scale: none");
  });
});

// DESIGN.md "Colour": an outlined button's border is the theme's input.
it.each([
  { variant: "outline", border: "the input's", token: "input" },
  { variant: "default", border: "no", token: undefined },
] as const)(
  "a link drawn as a button of variant $variant has $border colour on its border, as the button has",
  async ({ variant, token }) => {
    // When
    await render(
      <>
        <a href="/settings" className={buttonVariants({ variant })}>
          Settings
        </a>
        <Button variant={variant}>Save</Button>
      </>,
    );

    // Then
    const link = page.getByRole("link").element();
    const { borderColor, borderWidth } = getComputedStyle(link);
    const button = getComputedStyle(page.getByRole("button").element());
    expect([borderColor, borderWidth]).toEqual([button.borderColor, button.borderWidth]);
    expect(borderColor).toBe(token ? themeColor(token) : "rgba(0, 0, 0, 0)");
  },
);
