import { createRef, useEffect, useRef, useState, type ReactElement, type ReactNode } from "react";
import { describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import { cdp, page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { CircleAlertIcon } from "lucide-react";
import { RouterProvider } from "react-aria-components";
import { clearAccountData } from "@/api/account-data";
import { useFocusHome } from "@/lib/focus-home";
import { edgeFade } from "@/test/edge-fade";
import { focusMoves } from "@/test/focus-moves";
import { boxOf, boxOfWords } from "@/test/layout";
import { testQueryClient } from "@/test/query-client";
import { doubleTextSize } from "@/test/text-size";
import { withFinger } from "@/test/touch";
import { drawerSize, fullSize, narrowestWidth, phoneSize, railSize } from "@/test/viewport";
import { Button } from "./button";
import { Sheet, SheetTitle } from "./sheet";
import {
  closeAbout,
  closeToasts,
  errorIcon,
  showError,
  showNotice,
  shownAbout,
  ToastBody,
  type ToastAction,
  type ToastDetail,
  Toaster,
} from "./toast";

/**
 * Counts the toasts on screen now, without waiting.
 */
function toasts(): number {
  return page.getByRole("alertdialog").elements().length;
}

/**
 * toastNamed finds the toast whose title is name.
 */
function toastNamed(name: string) {
  return page.getByRole("alertdialog", { name });
}

/**
 * textBox returns where element's text is, inside its padding, or past its
 * edge where it runs over.
 */
function textBox(element: Element): DOMRect {
  const text = document.createRange();
  text.selectNodeContents(element);
  return text.getBoundingClientRect();
}

/**
 * hebrew is a subject too long for a toast's one line, which starts at its
 * right end.
 */
const hebrew = "פגישה על אירוע האביב ".repeat(9).trim();

/**
 * startsRight reports whether the line element cuts shows its first words,
 * at its right end, and loses its last ones at its left.
 */
function startsRight(element: Element): boolean {
  const [text, box] = [textBox(element), boxOf(element)];
  return Math.abs(text.right - box.right) < 1 && text.left < box.left;
}

/**
 * middleOf returns how far down the window the middle of element is.
 */
function middleOf(element: Element): number {
  const { top, bottom } = boxOf(element);
  return (top + bottom) / 2;
}

/**
 * iconIn returns the first icon in element, which has no name: it is
 * decoration.
 */
function iconIn(element: Element): Element {
  const icon = element.querySelector("svg");
  if (!icon) throw new Error("no icon");
  return icon;
}

/**
 * spaceUnder returns the height between a toast's button named button and
 * the toast's lower edge.
 */
function spaceUnder(button: string, toast: string): number {
  const box = page.getByRole("button", { name: button }).element();
  return boxOf(toastNamed(toast).element()).bottom - boxOf(box).bottom;
}

/**
 * landsOn reports whether a press y px down the window, near step's left
 * edge, lands on step.
 */
function landsOn(step: Element, y: number): boolean {
  return step.contains(document.elementFromPoint(boxOf(step).left + 20, y));
}

/**
 * takes reports whether a press lands on step at the top, the middle, and
 * the foot of height px around its middle.
 */
function takes(step: Element, height: number): boolean[] {
  const middle = middleOf(step);
  return [middle - height / 2 + 1, middle, middle + height / 2 - 1].map((y) => landsOn(step, y));
}

/**
 * pressHeight returns how many px up and down step's middle a press lands on
 * it.
 */
function pressHeight(step: Element): number {
  const middle = middleOf(step);
  return Array.from({ length: 80 }, (_, n) => middle - 40 + n).filter((y) => landsOn(step, y))
    .length;
}

/**
 * showDetailed shows an error with two conversations under Details.
 */
async function showDetailed(): Promise<void> {
  showError("Couldn't archive 2 conversations", "1 conversation is no longer in Gmail.", {
    details: [
      {
        heading: "No longer in Gmail",
        items: [
          { key: "a", text: "Plans", note: "ana@example.com" },
          { key: "b", text: "Venue", note: "me@example.com" },
        ],
      },
    ],
  });
  await expect.element(page.getByRole("alertdialog")).toBeVisible();
}

/**
 * detailsButton returns the button that opens a toast's details.
 */
function detailsButton(): HTMLElement {
  const button = page.getByRole("button", { name: "Details" }).element();
  if (!(button instanceof HTMLElement)) throw new Error("no Details");
  return button;
}

/**
 * countdowns returns the animation of the line that counts a toast's time,
 * none where it has no time. Its state says whether the time waits, and
 * finish() ends it: the fake clock moves no CSS animation.
 */
function countdowns(name: string): Animation[] {
  return toastNamed(name)
    .element()
    .getAnimations({ subtree: true })
    .filter((a) => a instanceof CSSAnimation && a.animationName === "drain");
}

/**
 * countdown returns the animation that counts a toast's time.
 */
function countdown(name: string): Animation {
  const [animation] = countdowns(name);
  if (!animation) throw new Error(`${name} has no countdown`);
  return animation;
}

/**
 * time returns whether a toast's time is running or paused.
 */
function time(name: string): AnimationPlayState {
  return countdown(name).playState;
}

/**
 * region returns the toasts' region, which React Aria names by their count.
 */
function region() {
  return page.getByRole("region", { name: /notification/ });
}

/**
 * underToasts returns the height between the toasts and the window's lower
 * edge, the region scrolled to its end.
 */
function underToasts(): number {
  region().element().scrollTop = 1e6;
  const last = page.getByRole("alertdialog").last().element();
  return window.innerHeight - last.getBoundingClientRect().bottom;
}

/**
 * Host has a button that opens a drawer, beside the toast region.
 */
function Host() {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button onPress={() => setOpen(true)}>Open drawer</Button>
      <Sheet isOpen={open} onOpenChange={setOpen} side="left">
        <SheetTitle>Mail</SheetTitle>
      </Sheet>
      <Toaster />
    </>
  );
}

describe("Toaster", () => {
  it("is reached by F6, its region taking focus", async () => {
    await render(
      <>
        <Button>Archive</Button>
        <Toaster />
      </>,
    );
    await userEvent.click(page.getByRole("button", { name: "Archive" }));
    showError("Couldn't archive the conversation");
    await expect.element(page.getByText("Couldn't archive the conversation")).toBeVisible();
    await userEvent.keyboard("{F6}");

    await expect.element(region()).toHaveFocus();
    // The ring shows where focus went: the region itself.
    expect(region()).toHaveStyle("outline-style: solid");
    const { outlineOffset, outlineWidth } = getComputedStyle(region().element());
    // Whole, though the region stands on the window's edges.
    const past = Number.parseFloat(outlineOffset) + Number.parseFloat(outlineWidth);
    expect(boxOf(region().element()).right + past).toBeLessThanOrEqual(window.innerWidth);
    expect(boxOf(region().element()).bottom + past).toBeLessThanOrEqual(window.innerHeight);
  });

  it("stands above the Undo bar while it shows", async () => {
    await render(<Toaster />);
    showError("Couldn't archive the conversation");
    await expect.element(page.getByRole("alertdialog")).toBeVisible();
    const overEdge = underToasts();
    expect(overEdge).toBeGreaterThan(0);
    // As UndoBar sets it.
    document.documentElement.style.setProperty("--undo-space", "100px");
    try {
      // As far above the bar as above the window's edge without one.
      await expect.poll(underToasts).toBe(overEdge + 100);
    } finally {
      document.documentElement.style.removeProperty("--undo-space");
    }
  });

  // As UndoBar sets the one, and styles.css the other for a minimised
  // compose window.
  it.each([
    ["the Undo bar", "--undo-space"],
    ["a minimised message", "--toast-lift"],
  ])("keeps many toasts within the window above %s, each Close in reach", async (_, space) => {
    await page.viewport(phoneSize.width, 500);
    await render(<Toaster />);
    for (const n of [1, 2, 3, 4, 5, 6, 7, 8]) {
      showError(`Failure ${n}`, "Check your connection, then try again in a moment.");
    }
    await expect.element(page.getByText("Failure 8")).toBeVisible();
    const overEdge = underToasts();
    expect(overEdge).toBeGreaterThan(0);
    document.documentElement.style.setProperty(space, "100px");
    try {
      // As far above the bar as above the window's edge without one.
      await expect.poll(underToasts).toBe(overEdge + 100);
      expect(region().element().getBoundingClientRect().top).toBeGreaterThanOrEqual(0);
      for (const close of page.getByRole("button", { name: "Close" }).elements()) {
        close.scrollIntoView({ block: "nearest" });
        expect(close).not.toBeCovered();
      }
    } finally {
      document.documentElement.style.removeProperty(space);
    }
  });

  it("keeps an error toast until it is closed", async () => {
    await render(<Toaster />);
    showError("Couldn't archive the conversation", "Check your connection, then try again.");
    await expect.element(page.getByText("Couldn't archive the conversation")).toBeVisible();
    // No countdown, the one thing that closes a toast by itself.
    expect(countdowns("Couldn't archive the conversation")).toEqual([]);

    await userEvent.click(page.getByRole("button", { name: "Close" }));
    expect(toasts()).toBe(0);
  });

  it("shows an error that is already showing only once", async () => {
    await render(<Toaster />);
    // A repeated failure, e.g. each action while offline.
    showError("Couldn't archive the conversation", "Check your connection, then try again.");
    showError("Couldn't archive the conversation", "Check your connection, then try again.");
    // The same title for another cause is another error.
    showError("Couldn't archive the conversation", "amplop isn't answering.");
    showError("Couldn't sign out");
    await expect.element(page.getByText("Couldn't sign out")).toBeVisible();
    expect(toasts()).toBe(3);

    // Once closed, it can show again.
    await userEvent.click(page.getByRole("button", { name: "Close" }).last());
    showError("Couldn't archive the conversation", "Check your connection, then try again.");
    await expect.poll(toasts).toBe(3);
  });

  it("shows the same words about other things once, closing only when all of it changed", async () => {
    await render(<Toaster />);
    const failed = "Couldn't archive 2 conversations";
    const why = "Gmail didn't answer for 2 conversations. Try again.";
    showError(failed, why, { about: ["a", "b"] });
    showError(failed, why, { about: ["c", "d"] });
    await expect.element(page.getByText(failed)).toBeVisible();
    expect(toasts()).toBe(1);

    // A newer action changed a and b, not c and d: the failure still stands.
    closeAbout(["a", "b"]);
    await new Promise((done) => requestAnimationFrame(done));
    expect(toasts()).toBe(1);
    closeAbout(["c", "d"]);

    await expect.poll(toasts).toBe(0);
  });

  it("says which keys the toasts still showing are about", async () => {
    await render(<Toaster />);
    showError("Couldn't archive the conversation", undefined, { about: ["c1 place inbox"] });
    showError("Couldn't star the conversation", undefined, { about: ["c2 star"] });
    await expect.poll(toasts).toBe(2);
    expect(shownAbout()).toEqual(new Set(["c1 place inbox", "c2 star"]));

    closeAbout(["c2 star"]);

    await expect.poll(toasts).toBe(1);
    expect(shownAbout()).toEqual(new Set(["c1 place inbox"]));
  });

  it("closes for its exact keys only, the caller saying which a change covers", async () => {
    await render(<Toaster />);
    showError("Couldn't undo", undefined, { about: ["c1 place inbox"] });
    await expect.element(page.getByText("Couldn't undo")).toBeVisible();

    closeAbout(["c1 place"]);
    await new Promise((done) => requestAnimationFrame(done));
    expect(toasts()).toBe(1);
    closeAbout(["c1 place inbox"]);

    await expect.poll(toasts).toBe(0);
  });

  it("keeps Details out of the alert, its lists named by their reasons", async () => {
    await render(<Toaster />);
    showError("Couldn't archive 2 conversations", "1 conversation is no longer in Gmail.", {
      details: [{ heading: "No longer in Gmail", items: [{ key: "a", text: "Plans" }] }],
    });
    const alert = page.getByRole("alert");
    await expect.element(alert).toBeVisible();
    expect(alert.element().textContent).toContain("Couldn't archive 2 conversations");
    expect(alert.element().textContent).not.toContain("Details");

    await userEvent.click(page.getByRole("button", { name: "Details" }));

    await expect.element(page.getByRole("list", { name: "No longer in Gmail" })).toBeVisible();
  });

  it.each(["mouse", "finger"])(
    "keeps the icon and Close on the title's line above details, for a %s",
    async (by) => {
      // Given
      if (by === "finger") await withFinger();
      await render(<Toaster />);

      // When
      await showDetailed();

      // Then
      const toast = page.getByRole("alertdialog").element();
      const title = page.getByText("Couldn't archive 2 conversations");
      expect(iconIn(toast)).toLineUpWith(title, "middle");
      expect(page.getByRole("button", { name: "Close" })).toLineUpWith(title, "middle");
    },
  );

  it.each([
    ["mouse", "an icon"],
    ["mouse", "no icon"],
    ["finger", "an icon"],
    ["finger", "no icon"],
  ])(
    "stands Close, and an icon, as far from the side as from the top, for a %s, with %s",
    async (by, has) => {
      // Given
      if (by === "finger") await withFinger();
      await render(<Toaster />);

      // When
      if (has === "an icon") {
        await showDetailed();
        await userEvent.click(page.getByRole("button", { name: "Details" }));
      } else showNotice(() => <ToastBody title="Archived" />);

      // Then: the comment in Card, as far from the side as from the top.
      await expect.element(page.getByRole("alertdialog")).toBeVisible();
      const toast = boxOf(page.getByRole("alertdialog").element());
      const x = boxOf(iconIn(page.getByRole("button", { name: "Close" }).element()));
      expect(toast.right - x.right).toBeCloseTo(x.top - toast.top, 0);
      if (has === "no icon") return;
      const icon = boxOf(iconIn(page.getByRole("alertdialog").element()));
      expect(icon.left - toast.left).toBeCloseTo(icon.top - toast.top, 0);
      // The line over the details still goes from edge to edge.
      const details = page.getByRole("group", { name: "Details" });
      expect(details).toLineUpWith(toast, "left");
      expect(details).toLineUpWith(toast, "right");
    },
  );

  it.each(["mouse", "finger"])(
    "shows the whole focus ring of Close above details, with a %s too",
    async (by) => {
      // Given
      if (by === "finger") await withFinger();
      await render(<Toaster />);
      await showDetailed();
      const close = page.getByRole("button", { name: "Close" });

      // When: the toasts' region, the toast, Details, then Close.
      await userEvent.keyboard("{F6}{Tab}{Tab}{Tab}");

      // Then
      await expect.element(close).toHaveFocus();
      expect(close).toHaveStyle("outline-style: solid");
      const { outlineOffset, outlineWidth } = getComputedStyle(close.element());
      const past = Number.parseFloat(outlineOffset) + Number.parseFloat(outlineWidth);
      const toast = boxOf(page.getByRole("alertdialog").element());
      expect(boxOf(close.element()).top - past).toBeGreaterThanOrEqual(toast.top);
      expect(boxOf(close.element()).right + past).toBeLessThanOrEqual(toast.right);
    },
  );

  it("sets Details below the words, with more to press for a finger than a mouse", async () => {
    // Given
    await render(<Toaster />);
    await showDetailed();
    const words = page.getByText("1 conversation is no longer in Gmail.");
    const show = page.getByRole("button", { name: "Details" });
    await expect.element(show).toBeBelow(words);
    const forMouse = pressHeight(show.element());

    // When
    await withFinger();

    // Then: DESIGN.md "Control height".
    await expect.poll(() => pressHeight(show.element())).toBeGreaterThan(forMouse);
    await expect.element(show).toBeBelow(words);
  });

  it("cuts a long subject in its details, never the account after it", async () => {
    // Given
    await page.viewport(phoneSize.width, phoneSize.height);
    await render(<Toaster />);
    showError("Couldn't archive 2 conversations", undefined, {
      details: [
        { items: [{ key: "a", text: "Venue for spring ".repeat(9), note: "ana@example.com" }] },
      ],
    });

    // When
    await userEvent.click(page.getByRole("button", { name: "Details" }));

    // Then
    const shown = page.getByText("· ana@example.com");
    await expect.element(shown).toBeVisible();
    const account = shown.element();
    const item = account.closest("li");
    if (!item) throw new Error("no item");
    expect(account).toBeInside(item);
    await expect.element(account).not.toBeCutOff();
    // One line.
    const line = Number.parseFloat(getComputedStyle(item).lineHeight);
    expect(boxOf(item).height).toBeLessThan(2 * line);
  });

  it("reads a Hebrew subject in its details from its right end", async () => {
    // Given
    await render(<Toaster />);
    showError("Couldn't archive 2 conversations", undefined, {
      details: [{ items: [{ key: "a", text: hebrew, note: "ana@example.com" }] }],
    });

    // When
    await userEvent.click(page.getByRole("button", { name: "Details" }));

    // Then
    const subject = page.getByText(hebrew);
    await expect.element(subject).toBeVisible();
    expect(startsRight(subject.element())).toBe(true);
  });

  it("says a reason in its details once to a screen reader, as its list's name", async () => {
    // Given
    await render(<Toaster />);
    await showDetailed();

    // When
    await userEvent.click(page.getByRole("button", { name: "Details" }));

    // Then
    const details = page.getByRole("group", { name: "Details" });
    await expect.element(details.getByRole("list", { name: "No longer in Gmail" })).toBeVisible();
    await expect.element(details.getByText("No longer in Gmail")).toBeVisible();
    expect(details.getByRole("paragraph").elements()).toEqual([]);
  });

  it("leaves a subject in its details room beside a long account", async () => {
    // Given
    await page.viewport(phoneSize.width, phoneSize.height);
    await render(<Toaster />);
    const account = `${"accounts.payable.".repeat(4)}studio@example.com`;
    showError("Couldn't archive 2 conversations", undefined, {
      details: [{ items: [{ key: "a", text: "Venue for spring ".repeat(9), note: account }] }],
    });

    // When
    await userEvent.click(page.getByRole("button", { name: "Details" }));

    // Then
    const note = page.getByText(`· ${account}`);
    await expect.element(note).toBeVisible();
    const item = note.element().closest("li");
    const subject = item?.firstElementChild;
    if (!item || !subject) throw new Error("no item");
    // A third of the line, less the space between them.
    expect(boxOf(subject).width).toBeGreaterThan(boxOf(item).width / 4);
    expect(subject).toBeLeftOf(note);
    expect(note).toBeInside(item);
  });

  it.each([
    ["in a narrow window", narrowestWidth],
    ["with large text", phoneSize.width],
  ])("puts an account under its subject %s", async (text, width) => {
    // Given
    await page.viewport(width, railSize.height);
    if (text === "with large text") doubleTextSize();
    await render(<Toaster />);
    const long = `${"accounts.payable.".repeat(4)}studio@example.com`;
    showError("Couldn't archive 3 conversations", undefined, {
      details: [
        {
          heading: "Studio needs reconnecting (2)",
          items: [
            // One long word, as German has them: nothing else to break at.
            { key: "a", text: "Versicherungsgesellschaft".repeat(9), note: long },
            { key: "b", text: "Plans", note: "me@example.com" },
          ],
        },
        { heading: "No longer in Gmail (1)", items: [{ key: "c", text: "Lunch" }] },
      ],
    });

    // When
    await userEvent.click(page.getByRole("button", { name: "Details" }));

    // Then
    const account = page.getByText(`· ${long}`);
    await expect.element(account).toBeVisible();
    const item = account.element().closest("li");
    const subject = item?.firstElementChild;
    if (!item || !subject) throw new Error("no item");
    const line = Number.parseFloat(getComputedStyle(item).lineHeight);
    // As many lines for the subject as it may have, one for its account, each
    // as wide as they go.
    const lines = Number(getComputedStyle(subject).webkitLineClamp);
    expect(boxOf(subject).height).toBeCloseTo(lines * line);
    expect(boxOf(subject).width).toBe(boxOf(item).width);
    expect(boxOf(account.element()).top).toBeCloseTo(boxOf(subject).bottom);
    expect(boxOf(account.element()).height).toBeCloseTo(line);
    expect(boxOf(account.element()).width).toBe(boxOf(item).width);
    // The dot that parts the two on one line is gone.
    await expect.element(page.getByText("·", { exact: true }).first()).not.toBeVisible();
    // Apart enough to tell the pairs from each other, and the groups more.
    const next = boxOf(page.getByText("Plans").element());
    const group = boxOf(page.getByText("No longer in Gmail (1)").element());
    const last = boxOf(page.getByText("· me@example.com").element());
    const apart = next.top - boxOf(item).bottom;
    expect(apart).toBeGreaterThan(line / 3);
    expect(group.top - last.bottom).toBeGreaterThan(apart);
  });

  it("scrolls long details inside the toast, its title and Close staying, by the keyboard too", async () => {
    // Given
    await render(<Toaster />);
    const items = Array.from({ length: 60 }, (_, n) => ({ key: `${n}`, text: `Subject ${n}` }));
    showError("Couldn't archive 60 conversations", undefined, { details: [{ items }] });
    await userEvent.click(page.getByRole("button", { name: "Details" }));
    const last = page.getByText("Subject 59");
    await expect.element(last).toBeInTheDocument();
    const toast = toastNamed("Couldn't archive 60 conversations");
    expect(last).not.toBeInside(toast);
    const title = page.getByText("Couldn't archive 60 conversations");
    const at = boxOf(title.element()).top;

    // When: from Details to the list, then to its end.
    await userEvent.keyboard("{Tab}{End}");

    // Then: a Tab stop of the list's own, since Safari gives a scrolling box
    // none.
    expect(document.activeElement).toHaveProperty("tabIndex", 0);
    await expect.element(last).toBeInside(toast);
    expect(boxOf(title.element()).top).toBe(at);
    await expect.element(page.getByRole("button", { name: "Close" })).toBeInViewport({ ratio: 1 });
  });

  it("fades long details at each edge that hides more of them", async () => {
    // Given
    await render(<Toaster />);
    const items = Array.from({ length: 60 }, (_, n) => ({ key: `${n}`, text: `Subject ${n}` }));
    showError("Couldn't archive 60 conversations", undefined, { details: [{ items }] });
    const details = page.getByRole("button", { name: "Details" });
    await userEvent.click(details);
    await userEvent.keyboard("{Tab}");
    await expect.element(details).not.toHaveFocus();
    const list = document.activeElement;
    if (!list) throw new Error("nothing has focus");
    await expect.poll(() => edgeFade(list).bottom).toBeGreaterThan(0);
    expect(edgeFade(list).top).toBe(0);

    // When
    list.scrollTo(0, list.scrollHeight);

    // Then
    await expect.poll(() => edgeFade(list).top).toBeGreaterThan(0);
    expect(edgeFade(list).bottom).toBe(0);
  });

  it("keeps no fade on details that all fit after a scroll to their end", async () => {
    // Given: a window whose quarter is too low for the details.
    await page.viewport(fullSize.width, 400);
    await render(<Toaster />);
    const items = Array.from({ length: 8 }, (_, n) => ({ key: `${n}`, text: `Subject ${n}` }));
    showError("Couldn't archive 8 conversations", undefined, { details: [{ items }] });
    await userEvent.click(page.getByRole("button", { name: "Details" }));
    const list = page.getByRole("group", { name: "Details" }).element().querySelector("[tabindex]");
    if (!list) throw new Error("the details have no list");
    list.scrollTo(0, list.scrollHeight);
    await expect.poll(() => edgeFade(list).top).toBeGreaterThan(0);

    // When: the window grows in one jump, e.g. to full screen.
    await page.viewport(fullSize.width, 1200);

    // Then
    await expect.poll(() => list.scrollHeight).toBe(list.clientHeight);
    await expect.poll(() => edgeFade(list)).toEqual({ top: 0, bottom: 0 });
  });

  it.each([
    ["a tall window", 1200],
    ["a phone on its side", phoneSize.width],
  ])("scrolls long details in a toast that stays in the window, in %s", async (_, windowHeight) => {
    // Given: a phone on its side is as wide as it is tall upright.
    await page.viewport(phoneSize.height, windowHeight);
    await render(<Toaster />);
    const items = Array.from({ length: 60 }, (__, n) => ({ key: `${n}`, text: `Subject ${n}` }));
    showError("Couldn't archive 60 conversations", undefined, { details: [{ items }] });

    // When
    await userEvent.click(page.getByRole("button", { name: "Details" }));

    // Then: the box inside Details that scrolls.
    const details = page.getByRole("group", { name: "Details" });
    await expect.element(details).toBeVisible();
    const list = details.element().querySelector("[tabindex]");
    if (!list) throw new Error("no list");
    await expect.poll(() => list.scrollHeight > list.clientHeight).toBe(true);
    await expect.element(page.getByRole("alertdialog")).toBeInViewport({ ratio: 1 });
  });

  it("shows only the details left where two headings are the same", async () => {
    // Given: two accounts may share a name.
    const warned = vi.spyOn(console, "error").mockImplementation(() => undefined);
    const heading = "Studio needs reconnecting (1)";
    await render(<Toaster />);
    showNotice(() => (
      <Shrinking
        details={[
          { heading, items: [{ key: "a", text: "Plans" }] },
          { heading, items: [{ key: "b", text: "Venue" }] },
        ]}
      />
    ));
    await userEvent.click(page.getByRole("button", { name: "Details" }));
    await expect.element(page.getByText("Plans")).toBeVisible();

    // When
    answer.dispatchEvent(new Event("come"));

    // Then
    await expect.element(page.getByText("Plans")).not.toBeInTheDocument();
    await expect.element(page.getByText("Venue")).toBeVisible();
    expect(page.getByText(heading).elements()).toHaveLength(1);
    expect(warned).not.toHaveBeenCalled();
  });

  it("shows the focus ring round its details when the keyboard reaches them", async () => {
    // Given
    await render(<Toaster />);
    await showDetailed();
    await userEvent.click(page.getByRole("button", { name: "Details" }));
    const details = page.getByRole("group", { name: "Details" });
    await expect.element(details).toBeVisible();
    expect(details).toHaveStyle("outline-style: none");

    // When
    await userEvent.keyboard("{Tab}");

    // Then
    await expect.element(details).toContainFocus();
    expect(details).toHaveStyle("outline-style: solid");
    const { outlineOffset } = getComputedStyle(details.element());
    // Inside its edge, which is the toast's and would cut it.
    expect(Number.parseFloat(outlineOffset)).toBeLessThan(0);
  });

  it("lines up its words, its steps, and its details beside an icon", async () => {
    // Given
    await render(<Toaster />);
    const why = "Gmail didn't answer for 2 conversations. Check your connection, then try again.";
    showNotice(() => (
      <ToastBody
        icon={errorIcon}
        title="Couldn't archive 2 conversations"
        description={why}
        actions={[{ name: "Try again", onPress() {} }]}
        details={[{ items: [{ key: "a", text: "Plans" }] }]}
      />
    ));

    // When
    await userEvent.click(page.getByRole("button", { name: "Details" }));

    // Then: the comment in ToastBody, one column beside an icon.
    await expect.element(page.getByText("Plans")).toBeVisible();
    const words = boxOf(page.getByText(why).element());
    const item = page.getByRole("group", { name: "Details" }).getByRole("listitem").element();
    expect(item).toLineUpWith(words, "left");
    expect(item).toLineUpWith(words, "right");
    const step = page.getByRole("button", { name: "Try again" }).element();
    expect(textBox(step)).toLineUpWith(words, "left");
  });

  it("leaves no empty space under folded details", async () => {
    // Given
    await render(<Toaster />);
    showNotice(() => (
      <ToastBody
        icon={errorIcon}
        title="With a step"
        actions={[{ name: "Try again", onPress() {} }]}
      />
    ));

    await expect.element(toastNamed("With a step")).toBeVisible();

    // When
    showError("With details", undefined, {
      details: [{ items: [{ key: "a", text: "Plans" }] }],
    });

    // Then
    await expect.element(toastNamed("With details")).toBeVisible();
    expect(spaceUnder("Details", "With details")).toBe(spaceUnder("Try again", "With a step"));
  });

  it("brings details opened under other toasts into view", async () => {
    // Given: more toasts than fit, the one with details last.
    await page.viewport(phoneSize.width, 400);
    await render(<Toaster />);
    const items = Array.from({ length: 60 }, (_, n) => ({ key: `${n}`, text: `Subject ${n}` }));
    showError("With details", undefined, {
      details: [{ heading: "Not archived", items }],
    });
    for (const n of [1, 2, 3, 4, 5, 6, 7]) showError(`Failure ${n}`);
    await expect.element(toastNamed("Failure 7")).toBeVisible();

    // When
    await userEvent.click(page.getByRole("button", { name: "Details" }));

    // Then
    await expect.element(page.getByRole("list", { name: "Not archived" })).toBeVisible();
    await settled();
    await expect
      .poll(() => boxOf(toastNamed("With details").element()).bottom)
      .toBeLessThanOrEqual(window.innerHeight);
  });

  // A stand-in for a member who has zoomed in, whose view starts above the
  // toasts: a body that holds them (its transform) at the end of a long
  // page. In the frame Vitest shows a test in, a zoom gives nothing that
  // could scroll.
  it.each<[string, () => void]>([
    ["a toast arrives", () => showError("Failure")],
    ["details open", () => detailsButton().click()],
  ])("never moves the page as %s", async (_, act) => {
    // Given
    document.body.style.transform = "translate(0)";
    onTestFinished(() => void (document.body.style.transform = ""));
    await render(
      <main style={{ height: 3000 }}>
        <Toaster />
      </main>,
    );
    await showDetailed();
    await settled();
    window.scrollTo(0, 0);
    const { top, height } = boxOf(region().element());
    expect(top).toBeGreaterThan(window.innerHeight);

    // When
    act();

    // Then
    await expect.poll(() => boxOf(region().element()).height).toBeGreaterThan(height);
    await settled();
    expect(window.scrollY).toBe(0);
  });

  it("shows every toast, newest first", async () => {
    await render(<Toaster />);
    for (const n of [1, 2, 3, 4]) showError(`Failure ${n}`);
    await expect.element(page.getByText("Failure 4")).toBeVisible();

    const titles = page
      .getByRole("alertdialog")
      .elements()
      .map((toast) => toast.textContent?.slice(0, 9));
    expect(titles).toEqual(["Failure 4", "Failure 3", "Failure 2", "Failure 1"]);
  });

  it("rings a focused toast on its own surface, where the ring shows", async () => {
    await render(<Toaster />);
    showError("Couldn't archive the conversation");
    await expect.element(page.getByText("Couldn't archive the conversation")).toBeVisible();
    await userEvent.keyboard("{F6}{Tab}");

    const toast = page.getByRole("alertdialog").element();
    expect(document.activeElement).toBe(toast);
    expect(toast).toHaveStyle("outline-style: solid");
    expect(Number.parseFloat(getComputedStyle(toast).outlineOffset)).toBeLessThan(0);
  });

  it("stays above a drawer opened after it, so Close still works", async () => {
    await page.viewport(phoneSize.width, phoneSize.height);
    await render(<Host />);
    // The toast first, then the drawer: later in the page, the drawer's
    // scrim would cover a toast whose layer were no higher.
    showError("Couldn't archive the conversation");
    await expect.element(page.getByText("Couldn't archive the conversation")).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Open drawer" }));
    await expect.element(page.getByRole("dialog", { name: "Mail" })).toBeVisible();

    const close = page.getByRole("alertdialog").getByRole("button", { name: "Close" });
    await expect.element(close).not.toBeCovered();
    await userEvent.click(close);
    expect(toasts()).toBe(0);
    await expect.element(page.getByRole("dialog", { name: "Mail" })).toBeVisible();
  });
});

it("closes every toast, so the next member sees none of the last one's", async () => {
  await render(<Toaster />);
  showError("Couldn't sign out");
  showNotice(() => <ToastBody title="Archived" subject="Venue" />);
  await expect.poll(toasts).toBe(2);

  clearAccountData(testQueryClient());
  await expect.poll(toasts).toBe(0);
});

it("lets no onClose keep the last member's data", async () => {
  // Given
  const reported = vi.spyOn(window, "reportError").mockImplementation(() => undefined);
  const failure = new Error("onClose failed");
  await render(<Toaster />);
  const client = testQueryClient();
  client.setQueryData(["mail"], "Venue");
  localStorage.setItem("amplop-place", "Venue");
  showNotice(() => <ToastBody title="Archived" subject="Venue" />, {
    onClose() {
      throw failure;
    },
  });
  await expect.poll(toasts).toBe(1);

  // When
  clearAccountData(client);

  // Then
  await expect.poll(toasts).toBe(0);
  expect(client.getQueryData(["mail"])).toBeUndefined();
  expect(localStorage.getItem("amplop-place")).toBeNull();
  expect(reported.mock.calls).toEqual([[failure]]);
});

it("closes a toast that an onClose shows as the member's data ends, too", async () => {
  // Given
  let went = 0;
  await render(<Toaster />);
  showNotice(() => <ToastBody title="Archived" />, {
    onClose: () => showError("Couldn't archive the conversation"),
  });
  showNotice(() => <ToastBody title="Starred" />, { onClose: () => (went += 1) });
  await expect.poll(toasts).toBe(2);

  // When
  clearAccountData(testQueryClient());

  // Then
  await expect.poll(toasts).toBe(0);
  expect(went).toBe(1);
});

it.each<[string, () => void]>([
  ["another that shows a third", () => showNotice(() => <ToastBody title="Starred" />)],
  ["one like itself, again and again", showsAnother],
])(
  "closes every toast as the member's data ends, where an onClose shows %s",
  async (_, onClose) => {
    // Given
    await render(<Toaster />);
    showNotice(() => <ToastBody title="Archived" subject="Venue" />, {
      onClose: () =>
        void showNotice(() => <ToastBody title="Archived" subject="Plans" />, { onClose }),
    });
    await expect.poll(toasts).toBe(1);

    // When
    clearAccountData(testQueryClient());

    // Then
    await expect.poll(toasts).toBe(0);
  },
);

/**
 * showsAnother shows a toast that shows another as it goes, without end.
 */
function showsAnother(): void {
  showNotice(() => <ToastBody title="Archived" subject="Lunch" />, { onClose: showsAnother });
}

/**
 * The server's answer to a send that Send follows.
 */
const answer = new EventTarget();

/**
 * Send is a send as a feature follows it, live: sending until answer
 * comes, then sent, with a time, or, with reason, not sent.
 */
function Send({ reason }: { reason?: string }) {
  const [answered, setAnswered] = useState(false);
  useEffect(() => {
    const done = () => setAnswered(true);
    answer.addEventListener("come", done);
    return () => answer.removeEventListener("come", done);
  }, []);
  if (!answered) return <ToastBody title="Sending to ana@example.com..." />;
  if (reason !== undefined)
    return <ToastBody title="Not sent to ana@example.com" description={reason} />;
  return <ToastBody title="Sent to ana@example.com" closesAfter={5000} />;
}

/**
 * Gathered is one toast that takes on another failure as answer comes, and
 * then says why, if given.
 */
function Gathered({ why }: { why?: string }) {
  const [count, setCount] = useState(1);
  useEffect(() => {
    const joined = () => setCount((n) => n + 1);
    answer.addEventListener("come", joined);
    return () => answer.removeEventListener("come", joined);
  }, []);
  return (
    <ToastBody
      title={`Couldn't make ${count} changes`}
      description={count > 1 ? why : undefined}
      news={count}
    />
  );
}

/**
 * Failing is a toast whose own code fails with failure as answer comes.
 */
function Failing({ failure }: { failure: Error }) {
  const [fails, setFails] = useState(false);
  useEffect(() => {
    const done = () => setFails(true);
    answer.addEventListener("come", done);
    return () => answer.removeEventListener("come", done);
  }, []);
  if (fails) throw failure;
  return <ToastBody title="Couldn't make 2 changes" />;
}

/**
 * Shrinking is a toast whose details lose their first group as answer
 * comes.
 */
function Shrinking({ details }: { details: readonly ToastDetail[] }) {
  const [left, setLeft] = useState(details);
  useEffect(() => {
    const done = () => setLeft((was) => was.slice(1));
    answer.addEventListener("come", done);
    return () => answer.removeEventListener("come", done);
  }, []);
  return <ToastBody icon={errorIcon} title="Couldn't make 2 changes" details={left} />;
}

/**
 * Counted is a toast with a time, 7 s, whose words change as answer comes.
 */
function Counted() {
  const [count, setCount] = useState(2);
  useEffect(() => {
    const done = () => setCount(1);
    answer.addEventListener("come", done);
    return () => answer.removeEventListener("come", done);
  }, []);
  return <ToastBody title={`${count} archived`} closesAfter={7000} />;
}

/**
 * Rest is what a Retried still offers once Try again goes.
 */
type Rest = { details?: readonly ToastDetail[]; link?: boolean };

/**
 * Retried is a toast whose Try again goes once it is pressed, or as answer
 * comes.
 */
function Retried({ details, link }: Rest) {
  const [tried, setTried] = useState(false);
  useEffect(() => {
    const done = () => setTried(true);
    answer.addEventListener("come", done);
    return () => answer.removeEventListener("come", done);
  }, []);
  const again: ToastAction = { name: "Try again", stays: true, onPress: () => setTried(true) };
  const accounts: ToastAction = {
    name: "Open Connected accounts",
    href: { to: "/connected-accounts" },
  };
  return (
    <ToastBody
      icon={errorIcon}
      title="Couldn't make 6 changes"
      actions={[...(tried ? [] : [again]), ...(link ? [accounts] : [])]}
      details={details}
    />
  );
}

/**
 * showTwoLong shows a toast with an icon and two steps too long for one
 * line, the longest the app has.
 */
async function showTwoLong(): Promise<void> {
  await render(<Toaster />);
  showNotice(() => (
    <ToastBody
      icon={<CircleAlertIcon className="size-4" />}
      title="Not sent to ana@example.com"
      description="Studio needs reconnecting."
      actions={[
        { name: "Open in Outbox", href: { to: "/mail/outbox" } },
        { name: "Open Connected accounts", href: { to: "/connected-accounts" } },
      ]}
    />
  ));
  await expect.element(toastNamed("Not sent to ana@example.com")).toBeVisible();
}

/**
 * showArchived shows a page with a button, and over it a toast that has a
 * time, 7 s.
 */
async function showArchived(): Promise<void> {
  await render(
    <>
      <main style={{ height: 200 }}>
        <Button>Archive</Button>
      </main>
      <Toaster />
    </>,
  );
  showNotice(() => <ToastBody title="Archived" subject="Venue" closesAfter={7000} />);
  await expect.element(toastNamed("Archived")).toBeVisible();
}

/**
 * moveOnto moves a mouse over the toast named name, as a hand does: a
 * browser's one event as something comes under a mouse that lies still is
 * not a move.
 */
async function moveOnto(name: string): Promise<void> {
  await userEvent.hover(toastNamed(name), { position: { x: 60, y: 8 } });
  await userEvent.hover(toastNamed(name), { position: { x: 64, y: 8 } });
}

/**
 * leaveToasts rests the pointer on the page, away from the toasts.
 */
function leaveToasts(): Promise<void> {
  return userEvent.hover(page.getByRole("button", { name: "Archive" }));
}

/**
 * setTab says to the page what the browser does as a member leaves its tab
 * or comes back to it, until the test ends.
 */
function setTab(visibility: "hidden" | "visible"): void {
  Object.defineProperty(document, "visibilityState", { configurable: true, value: visibility });
  onTestFinished(() => {
    Reflect.deleteProperty(document, "visibilityState");
  });
  document.dispatchEvent(new Event("visibilitychange"));
}

describe("showNotice", () => {
  it("changes where it stands, keeping focus, and starts its time only then", async () => {
    // Given
    await render(<Toaster />);
    showNotice(() => <Send />);
    const sending = toastNamed("Sending to ana@example.com...");
    await expect.element(sending).toBeVisible();
    showError("Couldn't archive the conversation");
    await expect.element(toastNamed("Couldn't archive the conversation")).toBeVisible();
    const card = sending.element();
    expect(countdowns("Sending to ana@example.com...")).toEqual([]);
    sending.getByRole("button", { name: "Close" }).element().focus();

    // When
    answer.dispatchEvent(new Event("come"));

    // Then
    const sent = toastNamed("Sent to ana@example.com");
    await expect.element(sent).toBeVisible();
    expect(sent.element()).toBe(card);
    await expect.element(sent.getByRole("button", { name: "Close" })).toHaveFocus();
    expect(card).toBeBelow(toastNamed("Couldn't archive the conversation"));
    expect(countdowns("Sent to ana@example.com")).toHaveLength(1);
  });

  it("is described by a reason that comes later", async () => {
    // Given
    await render(<Toaster />);
    showNotice(() => <Send reason="Gmail refused the message." />);
    await expect.element(toastNamed("Sending to ana@example.com...")).toBeVisible();

    // When
    answer.dispatchEvent(new Event("come"));

    // Then
    await expect
      .element(toastNamed("Not sent to ana@example.com"))
      .toHaveAccessibleDescription("Gmail refused the message.");
  });

  it.each(["returned", "given"])("closes by what is %s", async (which) => {
    // Given
    const given: (() => void)[] = [];
    await render(<Toaster />);
    const returned = showNotice((close) => {
      given.push(close);
      return <ToastBody title="Archived" />;
    });
    await expect.element(toastNamed("Archived")).toBeVisible();

    // When
    if (which === "returned") returned();
    else given[0]?.();

    // Then
    await expect.element(toastNamed("Archived")).not.toBeInTheDocument();
  });

  it.each<[string, (close: () => void) => unknown]>([
    ["Close", () => userEvent.click(page.getByRole("button", { name: "Close" }))],
    ["its caller", (close) => close()],
    ["the end of its time", () => countdown("Archived").finish()],
    ["the end of the member's data", () => closeToasts()],
  ])("says once that it went, closed by %s", async (_, end) => {
    // Given
    let went = 0;
    await render(<Toaster />);
    const close = showNotice(() => <ToastBody title="Archived" closesAfter={7000} />, {
      onClose: () => (went += 1),
    });
    await expect.element(toastNamed("Archived")).toBeVisible();
    expect(went).toBe(0);

    // When
    await end(close);

    // Then
    await expect.element(toastNamed("Archived")).not.toBeInTheDocument();
    expect(went).toBe(1);
  });

  it.each<[string, (close: () => void) => unknown]>([
    ["Close", () => userEvent.click(page.getByRole("button", { name: "Close" }))],
    ["its caller", (close) => close()],
  ])("may close itself from its onClose, closed by %s", async (_, end) => {
    // Given
    let went = 0;
    await render(<Toaster />);
    const close = showNotice(() => <ToastBody title="Archived" />, {
      onClose() {
        went += 1;
        close();
      },
    });
    await expect.element(toastNamed("Archived")).toBeVisible();

    // When
    await end(close);

    // Then
    await expect.element(toastNamed("Archived")).not.toBeInTheDocument();
    expect(went).toBe(1);
  });

  it("may show another toast from its onClose", async () => {
    // Given
    await render(<Toaster />);
    const close = showNotice(() => <ToastBody title="Couldn't make 2 changes" />, {
      onClose: () => void showNotice(() => <ToastBody title="Couldn't make 1 change" />),
    });
    await expect.element(toastNamed("Couldn't make 2 changes")).toBeVisible();

    // When
    close();

    // Then
    await expect.element(toastNamed("Couldn't make 1 change")).toBeVisible();
    await expect.element(toastNamed("Couldn't make 2 changes")).not.toBeInTheDocument();
  });

  it.each([
    ["is first drawn", false],
    ["draws changed data", true],
  ])("goes alone where its own code fails as it %s", async (_, waits) => {
    // Given
    const reported = vi.spyOn(console, "error").mockImplementation(() => undefined);
    const failure = new Error("bug");
    let went = 0;
    await render(
      <>
        <textarea aria-label="Message" />
        <Toaster />
      </>,
    );
    const message = page.getByRole("textbox", { name: "Message" });
    await userEvent.type(message, "Dear Ana");
    showNotice(() => <ToastBody title="Archived" />);
    await expect.element(toastNamed("Archived")).toBeVisible();
    const onClose = () => (went += 1);
    if (waits) showNotice(() => <Failing failure={failure} />, { onClose });
    await expect.poll(toasts).toBe(waits ? 2 : 1);

    // When
    if (waits) answer.dispatchEvent(new Event("come"));
    else
      showNotice(
        () => {
          throw failure;
        },
        { onClose },
      );

    // Then
    await expect.poll(() => went).toBe(1);
    await expect.poll(toasts).toBe(1);
    await expect.element(toastNamed("Archived")).toBeVisible();
    await expect.element(message).toHaveValue("Dear Ana");
    // As React reports what any boundary catches.
    expect(reported.mock.calls.flat()).toContain(failure);
  });

  it("fades in once as it comes, not again before something joins it", async () => {
    // Given
    const fades = vi.spyOn(Element.prototype, "animate");
    const came: string[] = [];
    const read = (event: AnimationEvent) => {
      if (event.target instanceof Element && event.target.matches("[role=alertdialog]"))
        came.push(event.animationName);
    };
    document.addEventListener("animationstart", read);
    onTestFinished(() => document.removeEventListener("animationstart", read));
    await render(<Toaster />);

    // When
    showNotice(() => <Gathered />);

    // Then: its own CSS fade only.
    await expect.element(toastNamed("Couldn't make 1 changes")).toBeVisible();
    await expect.poll(() => came).toHaveLength(1);
    await settled();
    expect(came).toHaveLength(1);
    expect(fades).not.toHaveBeenCalled();
  });

  it("comes into view as it arrives, the toasts scrolled away from it", async () => {
    // Given: more toasts than fit, scrolled to the oldest.
    await page.viewport(phoneSize.width, 400);
    await render(<Toaster />);
    for (const n of [1, 2, 3, 4, 5, 6, 7, 8]) showError(`Failure ${n}`);
    await expect.element(toastNamed("Failure 8")).toBeVisible();
    region().element().scrollTop = 1e6;
    await expect.poll(() => boxOf(toastNamed("Failure 8").element()).bottom).toBeLessThan(0);

    // When
    showNotice(() => <ToastBody title="Archived" />);

    // Then
    await expect.element(toastNamed("Archived")).toBeInTheDocument();
    await expect.element(toastNamed("Archived")).toBeInside(region());
  });

  // As scrollIntoView's "nearest" does, whose words those are.
  it.each([
    ["below", 0],
    ["above", 1e6],
    ["both sides", 10],
  ])(
    "scrolls no further than it must, for words longer than the window, out of it at %s",
    async (from, scrolled) => {
      // Given
      await page.viewport(phoneSize.width, 140);
      await render(<Toaster />);
      const why = "Check your connection, then try again. ".repeat(8);
      if (from === "below") showNotice(() => <Gathered why={why} />);
      for (const n of [1, 2, 3, 4]) showError(`Failure ${n}`);
      if (from !== "below") showNotice(() => <Gathered why={why} />);
      await expect.element(toastNamed("Couldn't make 1 changes")).toBeInTheDocument();
      await settled();
      const toastsNow = region().element();
      toastsNow.scrollTop = scrolled;

      // When
      answer.dispatchEvent(new Event("come"));

      // Then
      const gathered = toastNamed("Couldn't make 2 changes");
      await expect.element(gathered).toBeInTheDocument();
      await settled();
      const words = gathered.getByRole("alert").element();
      expect(boxOf(words).height).toBeGreaterThan(window.innerHeight);
      const { scrollTop } = toastsNow;
      toastsNow.scrollTop = scrolled;
      words.scrollIntoView({ block: "nearest" });
      expect(scrollTop).toBeCloseTo(toastsNow.scrollTop, 0);
    },
  );

  it("comes back into view and fades in again as something joins it", async () => {
    // Given: more toasts than fit, the first of them scrolled out below.
    await page.viewport(phoneSize.width, 400);
    await render(<Toaster />);
    showNotice(() => <Gathered />);
    for (const n of [1, 2, 3, 4, 5, 6, 7, 8]) showError(`Failure ${n}`);
    await expect.element(toastNamed("Failure 8")).toBeVisible();
    const gathered = page.getByRole("alertdialog").last().element();
    region().element().scrollTop = 0;
    await expect.element(gathered).not.toBeInside(region());

    // When
    answer.dispatchEvent(new Event("come"));

    // Then
    await expect.element(toastNamed("Couldn't make 2 changes")).toBeVisible();
    await expect.element(gathered).toBeInside(region());
    const fades = gathered
      .getAnimations()
      .filter((a) => !(a instanceof CSSAnimation) && !(a instanceof CSSTransition));
    expect(fades).toHaveLength(1);
    const fade = fades[0]?.effect;
    if (!(fade instanceof KeyframeEffect)) throw new Error("no fade");
    // DESIGN.md "Motion": as long as the fade it came with, and one easing.
    const came = Number.parseFloat(getComputedStyle(gathered).animationDuration) * 1000;
    expect(fade.getTiming().duration).toBe(came);
    expect(fade.getTiming().easing).toBe(getComputedStyle(gathered).animationTimingFunction);
    // Its words stay readable.
    expect(Number(fade.getKeyframes()[0]?.opacity)).toBeGreaterThan(0);
  });

  it("moves no toast already there as one arrives", async () => {
    // Given
    await render(<Toaster />);
    showError("Failure 1");
    await expect.element(toastNamed("Failure 1")).toBeVisible();
    const before = boxOf(toastNamed("Failure 1").element()).top;

    // When
    showNotice(() => <ToastBody title="Archived" />);

    // Then
    await expect.element(toastNamed("Archived")).toBeVisible();
    expect(boxOf(toastNamed("Failure 1").element()).top).toBe(before);
  });

  it("cuts a long subject on one line", async () => {
    // Given
    await render(<Toaster />);
    showNotice(() => <ToastBody title="Archived" subject="Venue" />);
    await expect.element(toastNamed("Archived")).toBeVisible();

    // When
    showNotice(() => (
      <ToastBody title="Moved to Trash" subject={"Re: Venue for spring ".repeat(9)} />
    ));

    // Then
    await expect.element(toastNamed("Moved to Trash")).toBeVisible();
    expect(boxOf(toastNamed("Moved to Trash").element()).height).toBe(
      boxOf(toastNamed("Archived").element()).height,
    );
  });

  it("reads a Hebrew subject from its right end", async () => {
    // Given
    await render(<Toaster />);

    // When
    showNotice(() => <ToastBody title="Archived" subject={hebrew} />);

    // Then
    const subject = page.getByText(hebrew);
    await expect.element(subject).toBeVisible();
    expect(startsRight(subject.element())).toBe(true);
  });

  it.each(["mouse", "finger"])("keeps a long title clear of Close, for a %s", async (by) => {
    // Given
    if (by === "finger") await withFinger();
    await render(<Toaster />);
    const title = `Not sent to ${"accounts.payable.".repeat(4)}studio@example.com`;

    // When
    showNotice(() => <ToastBody icon={errorIcon} title={title} />);

    // Then
    await expect.element(toastNamed(title)).toBeVisible();
    const words = textBox(page.getByText(title, { exact: true }).element());
    expect(words).toBeLeftOf(page.getByRole("button", { name: "Close" }));
  });

  it.each(["mouse", "finger"])("wraps a long address clear of Close, for a %s", async (by) => {
    // Given
    if (by === "finger") await withFinger();
    await render(<Toaster />);
    const address = `${"accounts.payable.".repeat(4)}studio@example.com`;

    // When
    showNotice(() => (
      <ToastBody title={`Not sent to ${address}`} description={`Reconnect ${address}.`} />
    ));

    // Then
    await expect.element(toastNamed(`Not sent to ${address}`)).toBeVisible();
    const close = page.getByRole("button", { name: "Close" });
    for (const words of [`Not sent to ${address}`, `Reconnect ${address}.`])
      expect(textBox(page.getByText(words, { exact: true }).element())).toBeLeftOf(close);
  });

  it("leaves presses beside a toast to the page", async () => {
    // Given
    await render(
      <>
        <button type="button" style={{ position: "fixed", inset: 0 }}>
          Page
        </button>
        <Toaster />
      </>,
    );

    // When
    showError("Failure");

    // Then
    await expect.element(toastNamed("Failure")).toBeVisible();
    const { left, right, top, bottom } = boxOf(toastNamed("Failure").element());
    expect(document.elementFromPoint(right + 4, bottom + 4)).toBe(
      page.getByRole("button", { name: "Page" }).element(),
    );
    const inside = document.elementFromPoint(left + 20, top + 6);
    expect(toastNamed("Failure").element().contains(inside)).toBe(true);
  });
});

/**
 * besideToasts returns what a press just right of the toasts hits.
 */
function besideToasts(): Element | null {
  const { right, bottom } = boxOf(region().element());
  return document.elementFromPoint(right - 4, bottom - 24);
}

/**
 * takesBeside reports whether the toasts take a press beside them.
 */
function takesBeside(): boolean {
  return region().element().contains(besideToasts());
}

/**
 * fillWindow shows count toasts of one height in a window that eleven of
 * them fill to the pixel, over a page that is one button, and returns what
 * closes them, the oldest first.
 */
async function fillWindow(count: number): Promise<(() => void)[]> {
  await page.viewport(phoneSize.width, 640);
  await render(
    <>
      <button type="button" style={{ position: "fixed", inset: 0 }}>
        Page
      </button>
      <Toaster />
    </>,
  );
  const closes = Array.from({ length: count }, (_, n) =>
    showNotice(() => <ToastBody title={`Notice ${n + 1}`} />),
  );
  await expect.element(toastNamed(`Notice ${count}`)).toBeVisible();
  await settled();
  return closes;
}

// A phone's browser scrolls only what takes presses, and else the page.
describe("toasts that fill the window", () => {
  it("take the presses beside them while they scroll, so a finger can scroll them", async () => {
    // Given
    await fillWindow(9);
    expect(takesBeside()).toBe(false);

    // When
    for (const n of [10, 11, 12]) showNotice(() => <ToastBody title={`Notice ${n}`} />);

    // Then
    await expect.element(toastNamed("Notice 12")).toBeVisible();
    await expect.poll(takesBeside).toBe(true);
  });

  it("take them also where one says more once they fill it to the pixel", async () => {
    // Given
    await fillWindow(10);
    showNotice(() => <Send reason="Check your connection, then try again." />);
    await expect.element(toastNamed("Sending to ana@example.com...")).toBeVisible();
    await settled();
    const { scrollHeight, clientHeight } = region().element();
    expect([scrollHeight, clientHeight]).toEqual([window.innerHeight, window.innerHeight]);

    // When
    answer.dispatchEvent(new Event("come"));

    // Then
    await expect.element(toastNamed("Not sent to ana@example.com")).toBeVisible();
    await settled();
    expect(takesBeside()).toBe(true);
  });

  it("take them also over an Undo bar whose height is a fraction", async () => {
    // Given: the browser then keeps the toasts a little lower than it says
    // they may be.
    document.documentElement.style.setProperty("--undo-space", "100.3px");
    onTestFinished(() => void document.documentElement.style.removeProperty("--undo-space"));

    // When
    await fillWindow(14);

    // Then
    await expect.poll(takesBeside).toBe(true);
  });

  it("leave them to the page again once they fit", async () => {
    // Given
    const closes = await fillWindow(14);
    expect(takesBeside()).toBe(true);

    // When
    for (const close of closes.slice(0, 6)) close();

    // Then
    await expect.poll(besideToasts).toBe(page.getByRole("button", { name: "Page" }).element());
  });
});

describe("a toast's actions", () => {
  it("does its step and closes the toast", async () => {
    // Given
    let undone = 0;
    await render(<Toaster />);
    showNotice(() => (
      <ToastBody title="Archived" actions={[{ name: "Undo", onPress: () => void (undone += 1) }]} />
    ));

    // When
    await userEvent.click(page.getByRole("button", { name: "Undo" }));

    // Then
    await expect.element(toastNamed("Archived")).not.toBeInTheDocument();
    expect(undone).toBe(1);
  });

  it.each(["pointer", "keyboard"])("opens its page and closes the toast, by %s", async (by) => {
    // Given
    const went: unknown[] = [];
    await render(
      <RouterProvider navigate={(to) => went.push(to)}>
        <Toaster />
      </RouterProvider>,
    );
    showNotice(() => (
      <ToastBody
        title="Sent"
        actions={[{ name: "Open in Outbox", href: { to: "/mail/outbox" } }]}
      />
    ));
    const link = page.getByRole("link", { name: "Open in Outbox" });
    await expect.element(link).toBeVisible();

    // When
    if (by === "pointer") await userEvent.click(link);
    else {
      link.element().focus();
      await userEvent.keyboard("{Enter}");
    }

    // Then
    await expect.element(toastNamed("Sent")).not.toBeInTheDocument();
    expect(went).toEqual([{ to: "/mail/outbox" }]);
  });

  it("says its tip when the keyboard reaches it", async () => {
    // Given
    await render(<Toaster />);
    showNotice(() => (
      <ToastBody
        title="Archived"
        actions={[{ name: "Undo", tip: "Undo (Ctrl+Z)", onPress() {} }]}
      />
    ));
    await expect.element(toastNamed("Archived")).toBeVisible();

    // When: the toasts' region, then the toast, then its first control.
    await userEvent.keyboard("{F6}{Tab}{Tab}");

    // Then
    await expect.element(page.getByRole("button", { name: "Undo" })).toHaveFocus();
    await expect.element(page.getByRole("tooltip")).toHaveTextContent("Undo (Ctrl+Z)");
  });

  it("shows its focus ring inside its own edge, which the toast's would cut", async () => {
    // Given
    await render(<Toaster />);
    showNotice(() => <ToastBody title="Archived" actions={[{ name: "Undo", onPress() {} }]} />);
    await expect.element(toastNamed("Archived")).toBeVisible();

    // When
    await userEvent.keyboard("{F6}{Tab}{Tab}");

    // Then
    const undo = page.getByRole("button", { name: "Undo" });
    await expect.element(undo).toHaveFocus();
    expect(undo).toHaveStyle("outline-style: solid");
    const { outlineOffset } = getComputedStyle(undo.element());
    expect(Number.parseFloat(outlineOffset)).toBeLessThan(0);
  });

  it("sits beside the words, on the title's line, when it is one", async () => {
    // Given
    await render(<Toaster />);

    // When
    showNotice(() => (
      <ToastBody title="Archived" subject="Venue" actions={[{ name: "Undo", onPress() {} }]} />
    ));

    // Then
    await expect.element(toastNamed("Archived")).toBeVisible();
    const undo = page.getByRole("button", { name: "Undo" }).element();
    expect(undo).toLineUpWith(page.getByText("Archived", { exact: true }), "middle");
  });

  // The comment in ToastBody.
  it.each(["mouse", "finger"])("ends beside the words clear of Close, for a %s", async (by) => {
    // Given
    if (by === "finger") await withFinger();
    await render(<Toaster />);

    // When
    showNotice(() => <ToastBody title="Archived" actions={[{ name: "Undo", onPress() {} }]} />);

    // Then
    await expect.element(toastNamed("Archived")).toBeVisible();
    const close = page.getByRole("button", { name: "Close" });
    const undo = page.getByRole("button", { name: "Undo" });
    await expect.element(undo).toBeLeftOf(close);
    await expect.element(undo).toLineUpWith(page.getByText("Archived", { exact: true }), "middle");
  });

  it("sit in one row under the words when they are two", async () => {
    // Given
    await render(<Toaster />);

    // When
    showNotice(() => (
      <ToastBody
        title="Not sent to ana@example.com"
        description="Gmail refused the message."
        actions={[
          { name: "Open in Outbox", href: { to: "/mail/outbox" } },
          { name: "Edit and send", onPress() {} },
        ]}
      />
    ));

    // Then
    await expect.element(toastNamed("Not sent to ana@example.com")).toBeVisible();
    const words = page.getByText("Gmail refused the message.").element();
    const first = page.getByRole("link", { name: "Open in Outbox" });
    const second = page.getByRole("button", { name: "Edit and send" });
    await expect.element(first).toBeBelow(words);
    await expect.element(second).toBeBelow(words);
    await expect.element(second).toLineUpWith(first, "middle");
    expect(textBox(first.element())).toLineUpWith(textBox(words), "left");
  });

  it("sits below a title alone where it does not fit beside it", async () => {
    // Given
    await page.viewport(phoneSize.width, phoneSize.height);
    await render(<Toaster />);

    // When
    showNotice(() => (
      <ToastBody
        title="Sent to ana@example.com"
        actions={[{ name: "Open in Outbox", href: { to: "/mail/outbox" } }]}
      />
    ));

    // Then
    await expect.element(toastNamed("Sent to ana@example.com")).toBeVisible();
    const title = page.getByText("Sent to ana@example.com");
    await expect.element(page.getByRole("link", { name: "Open in Outbox" })).toBeBelow(title);
  });

  it.each(["button", "link"])("leaves the toast open where it stays, a %s", async (kind) => {
    // Given
    let taken = 0;
    await render(
      <RouterProvider navigate={() => (taken += 1)}>
        <Toaster />
      </RouterProvider>,
    );
    showNotice(() => (
      <ToastBody
        title="Couldn't make 6 changes"
        actions={[
          { name: "Try again", stays: true, onPress: () => void (taken += 1) },
          { name: "Open Connected accounts", stays: true, href: { to: "/connected-accounts" } },
        ]}
      />
    ));

    // When
    await userEvent.click(page.getByRole(kind === "link" ? "link" : "button").first());

    // Then
    await expect.poll(() => taken).toBe(1);
    await settled();
    await expect.element(toastNamed("Couldn't make 6 changes")).toBeVisible();
  });

  it.each([
    ["Details", { details: [{ items: [{ key: "a", text: "Plans" }] }], link: true }],
    ["the next step", { link: true }],
    ["Close", {}],
  ])("hands focus to %s as it goes", async (to, { details, link }: Rest) => {
    // Given
    await render(<Toaster />);
    showNotice(() => <Retried details={details} link={link} />);
    const again = page.getByRole("button", { name: "Try again" });
    await expect.element(again).toBeVisible();
    again.element().focus();

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(again).not.toBeInTheDocument();
    const name = to === "the next step" ? "Open Connected accounts" : to;
    await expect
      .element(page.getByRole(link && !details ? "link" : "button", { name }))
      .toHaveFocus();
  });

  it("keeps focus in its toast as it goes, what had focus before still in the page", async () => {
    // Given
    await render(<Mailbox />);
    showNotice(() => <Retried />);
    const again = page.getByRole("button", { name: "Try again" });
    await expect.element(again).toBeVisible();
    page.getByRole("button", { name: "Archive" }).element().focus();
    again.element().focus();

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(again).not.toBeInTheDocument();
    await expect.element(page.getByRole("button", { name: "Close" })).toHaveFocus();
  });

  it("never takes focus through the page as it goes, though the page changes with it", async () => {
    // Given
    function Left(): ReactElement {
      const [come, setCome] = useState(false);
      useEffect(() => {
        const done = () => setCome(true);
        answer.addEventListener("come", done);
        return () => answer.removeEventListener("come", done);
      }, []);
      return <>{!come && <p>6 left</p>}</>;
    }
    await render(
      <>
        <Left />
        <Mailbox />
      </>,
    );
    showNotice(() => <Retried />);
    const again = page.getByRole("button", { name: "Try again" });
    await expect.element(again).toBeVisible();
    const archive = page.getByRole("button", { name: "Archive" });
    archive.element().focus();
    again.element().focus();
    const moves = focusMoves();

    // When
    answer.dispatchEvent(new Event("come"));

    // Then
    await expect.element(page.getByText("6 left")).not.toBeInTheDocument();
    await expect.element(page.getByRole("button", { name: "Close" })).toHaveFocus();
    expect(moves).not.toContain(archive.element());
  });

  it("takes no focus as it goes where it had none", async () => {
    // Given
    await render(
      <>
        <Button>Archive</Button>
        <Toaster />
      </>,
    );
    showNotice(() => <Retried />);
    const again = page.getByRole("button", { name: "Try again" });
    await expect.element(again).toBeVisible();
    page.getByRole("button", { name: "Archive" }).element().focus();

    // When
    answer.dispatchEvent(new Event("come"));

    // Then
    await expect.element(again).not.toBeInTheDocument();
    await expect.element(page.getByRole("button", { name: "Archive" })).toHaveFocus();
  });

  it("waits while what it started runs, keeping focus and taking no second press", async () => {
    // Given
    const answers: (() => void)[] = [];
    await render(<Toaster />);
    showNotice(() => (
      <ToastBody
        title="Couldn't sign out"
        actions={[
          {
            name: "Try again",
            stays: true,
            onPress: () => new Promise<void>((done) => answers.push(done)),
            working: "Trying again...",
          },
        ]}
      />
    ));
    const again = page.getByRole("button", { name: "Try again" });

    // When
    await userEvent.click(again);
    await userEvent.keyboard("{Enter}");

    // Then
    expect(answers).toHaveLength(1);
    await expect.element(page.getByRole("button", { name: "Trying again..." })).toHaveFocus();
    await expect.element(again).not.toBeInTheDocument();
  });

  it("can be pressed again once what it started has ended", async () => {
    // Given
    const answers: (() => void)[] = [];
    await render(<Toaster />);
    showNotice(() => (
      <ToastBody
        title="Couldn't sign out"
        actions={[
          {
            name: "Try again",
            stays: true,
            onPress: () => new Promise<void>((done) => answers.push(done)),
            working: "Trying again...",
          },
        ]}
      />
    ));
    const again = page.getByRole("button", { name: "Try again" });
    await userEvent.click(again);
    answers[0]?.();
    await expect.element(again).toHaveFocus();

    // When
    await userEvent.click(again);

    // Then
    expect(answers).toHaveLength(2);
  });

  it("wait only with words for it, in a toast that stays", () => {
    // Given
    const answered = Promise.resolve();
    const onPress = () => answered;

    // When
    const steps: ToastAction[] = [
      { name: "Try again", onPress, working: "Trying again...", stays: true },
      // @ts-expect-error -- no words to wait with.
      { name: "Try again", onPress, stays: true },
      // @ts-expect-error -- its toast closes as the wait starts.
      { name: "Try again", onPress, working: "Trying again..." },
    ];

    // Then: the types refuse the last two.
    expect(steps).toHaveLength(3);
  });

  it("take no more height for one that can wait than for one that can't", async () => {
    // Given
    await render(<Toaster />);

    // When
    showNotice(() => (
      <ToastBody title="Plain" actions={[{ name: "Dismiss", onPress: () => undefined }]} />
    ));
    showNotice(() => (
      <ToastBody
        title="Waits"
        actions={[
          {
            name: "Try again",
            stays: true,
            onPress: () => new Promise<void>(() => undefined),
            working: "Trying again...",
          },
        ]}
      />
    ));

    // Then
    await expect.element(page.getByRole("button", { name: "Try again" })).toBeVisible();
    expect(boxOf(toastNamed("Waits")).height).toBe(boxOf(toastNamed("Plain")).height);
  });

  it("stay where they are as one says it waits", async () => {
    // Given
    await render(<Toaster />);
    showNotice(() => (
      <ToastBody
        icon={errorIcon}
        title="Couldn't check for new mail"
        actions={[
          {
            name: "Try again",
            stays: true,
            onPress: () => new Promise<void>(() => undefined),
            working: "Trying it all once more...",
          },
          { name: "Dismiss", onPress: () => undefined },
        ]}
      />
    ));
    const next = page.getByRole("button", { name: "Dismiss" });
    await expect.element(next).toBeVisible();
    const { left, top } = boxOf(next.element());
    const again = page.getByRole("button", { name: "Try again" });
    expect(boxOfWords("Try again")).toLineUpWith(
      page.getByText("Couldn't check for new mail"),
      "left",
    );

    // When
    await userEvent.click(again);

    // Then
    await expect
      .element(page.getByRole("button", { name: "Trying it all once more..." }))
      .toBeVisible();
    expect(boxOf(next.element())).toMatchObject({ left, top });
  });

  it.each([
    [phoneSize.width, phoneSize.height, "mouse", "usual"],
    [fullSize.width, fullSize.height, "mouse", "usual"],
    [fullSize.width, fullSize.height, "finger", "usual"],
    // Here one fills its line.
    [phoneSize.width, phoneSize.height, "finger", "large"],
  ])(
    "stand clear of Close, long ones too, at %i by %i px, for a %s, in %s text",
    async (width, height, by, size) => {
      // Given
      if (by === "finger") await withFinger();
      if (size === "large") doubleTextSize();
      await page.viewport(width, height);

      // When
      await showTwoLong();

      // Then
      const close = page.getByRole("button", { name: "Close" });
      for (const link of page.getByRole("link").elements()) expect(link).toBeLeftOf(close);
    },
  );

  it("wraps its name inside its box, from the words' edge, where large text leaves no room", async () => {
    // Given
    await page.viewport(phoneSize.width, phoneSize.height);
    doubleTextSize();

    // When
    await showTwoLong();

    // Then
    const link = page.getByRole("link", { name: "Open Connected accounts" }).element();
    const name = document.createRange();
    name.selectNodeContents(link);
    const words = name.getBoundingClientRect();
    expect(words.height).toBeGreaterThan(
      1.5 * Number.parseFloat(getComputedStyle(link).lineHeight),
    );
    expect(words).toBeInside(link);
    const { left } = boxOf(page.getByText("Studio needs reconnecting.").element());
    // Within 2 px: the button's border does not grow with the text.
    for (const line of name.getClientRects()) expect(Math.abs(line.left - left)).toBeLessThan(2);
  });

  it.each(["mouse", "finger"])("each take a %s on their own words when stacked", async (by) => {
    // Given
    if (by === "finger") await withFinger();

    // When
    await showTwoLong();

    // Then
    const [upper, lower] = page.getByRole("link").elements();
    if (!upper || !lower) throw new Error("no links");
    // Stacked, each on a line of its own (the comment on lowButtonClass).
    // Their boxes share the space between them, so their words are compared.
    expect(textBox(lower).top).toBeGreaterThan(textBox(upper).bottom);
    const line = Number.parseFloat(getComputedStyle(upper).lineHeight);
    for (const link of [upper, lower]) expect(takes(link, line)).toEqual([true, true, true]);
  });

  // DESIGN.md "Control height".
  it("gives a finger more to press than a mouse", async () => {
    // Given
    await render(<Toaster />);
    showNotice(() => (
      <ToastBody title="Archived" subject="Venue" actions={[{ name: "Undo", onPress() {} }]} />
    ));
    await expect.element(toastNamed("Archived")).toBeVisible();
    const undo = page.getByRole("button", { name: "Undo" }).element();
    const forMouse = pressHeight(undo);

    // When
    await withFinger();

    // Then
    await expect.poll(() => pressHeight(undo)).toBeGreaterThan(forMouse);
  });
});

describe("a toast's time", () => {
  it("closes the toast as it ends, as long as the notice says", async () => {
    // Given
    await showArchived();
    expect(countdown("Archived").effect?.getTiming().duration).toBe(7000);

    // When
    countdown("Archived").finish();

    // Then
    await expect.element(toastNamed("Archived")).not.toBeInTheDocument();
  });

  it("shows as a line along the toast's top that shrinks to its left end", async () => {
    // Given
    await showArchived();
    const clock = countdown("Archived");
    clock.pause();
    const line = clock.effect instanceof KeyframeEffect && clock.effect.target;
    if (!line) throw new Error("no line");
    const card = boxOf(toastNamed("Archived").element());

    // When
    const [whole, half, last] = [0, 3500, 6999].map((ms) => {
      clock.currentTime = ms;
      return boxOf(line);
    });

    // Then
    expect(whole).toLineUpWith(card, "top");
    expect(whole?.width).toBeCloseTo(card.width, 0);
    expect(half?.width).toBeCloseTo(card.width / 2, 0);
    expect(half).toLineUpWith(card, "left");
    expect(last?.width).toBeLessThan(1);
  });

  it("goes on as the words change", async () => {
    // Given
    await render(<Toaster />);
    showNotice(() => <Counted />);
    await expect.element(toastNamed("2 archived")).toBeVisible();
    const clock = countdown("2 archived");
    clock.currentTime = 3000;

    // When
    answer.dispatchEvent(new Event("come"));

    // Then
    await expect.element(toastNamed("1 archived")).toBeVisible();
    expect(countdown("1 archived")).toBe(clock);
    expect(clock.currentTime).toBeGreaterThanOrEqual(3000);
  });

  it("runs for a member who asks for less motion too", async () => {
    // Given
    await cdp().send("Emulation.setEmulatedMedia", {
      features: [{ name: "prefers-reduced-motion", value: "reduce" }],
    });
    onTestFinished(async () => {
      await cdp().send("Emulation.setEmulatedMedia", { features: [] });
    });

    // When
    await showArchived();

    // Then
    expect(time("Archived")).toBe("running");
  });

  it("goes on through a theme switch", async () => {
    // Given
    await showArchived();
    const root = document.documentElement;
    onTestFinished(() => {
      delete root.dataset.themeSwitching;
    });

    // When: as applyTheme marks the page while the colours change.
    root.dataset.themeSwitching = "";

    // Then
    expect(countdown("Archived").effect?.getTiming().duration).toBe(7000);
  });

  it("goes on after a click on the toast, once the pointer leaves", async () => {
    // Given
    await showArchived();
    await moveOnto("Archived");
    await userEvent.click(page.getByText("Venue"));
    expect(time("Archived")).toBe("paused");

    // When
    await leaveToasts();

    // Then
    await expect.poll(() => time("Archived")).toBe("running");
  });

  it("goes on after Close on another toast, once the pointer leaves", async () => {
    // Given
    await showArchived();
    showError("Failure");
    await moveOnto("Failure");
    expect(time("Archived")).toBe("paused");
    await userEvent.click(toastNamed("Failure").getByRole("button", { name: "Close" }));
    await expect.element(toastNamed("Failure")).not.toBeInTheDocument();

    // When
    await leaveToasts();

    // Then
    await expect.poll(() => time("Archived")).toBe("running");
  });

  it.each([
    ["the toasts", "{F6}"],
    ["a toast", "{F6}{Tab}"],
    ["a toast's Close", "{F6}{Tab}{Tab}"],
  ])("waits while the keyboard is on %s", async (_, keys) => {
    // Given
    await showArchived();
    expect(time("Archived")).toBe("running");

    // When
    await userEvent.keyboard(keys);

    // Then
    await expect.poll(() => time("Archived")).toBe("paused");
  });

  it("waits while the tab is hidden, and goes on once it shows", async () => {
    // Given
    await showArchived();
    setTab("hidden");
    await expect.poll(() => time("Archived")).toBe("paused");

    // When
    setTab("visible");

    // Then
    await expect.poll(() => time("Archived")).toBe("running");
  });

  it("goes on under a mouse that lies still where the toast comes", async () => {
    // Given
    await render(<Toaster />);
    showError("Failure");
    await expect.element(toastNamed("Failure")).toBeVisible();
    const { left, top } = boxOf(toastNamed("Failure").element());
    closeToasts();
    await expect.element(toastNamed("Failure")).not.toBeInTheDocument();
    await userEvent.hover(document.documentElement, { position: { x: left + 60, y: top + 8 } });

    // When
    showNotice(() => <ToastBody title="Archived" subject="Venue" closesAfter={7000} />);
    await expect.element(toastNamed("Archived")).toBeVisible();
    // The browser's own event, as the page changes under the mouse.
    await userEvent.hover(toastNamed("Archived"), { position: { x: 60, y: 8 } });

    // Then
    expect(toastNamed("Archived").element().matches(":hover")).toBe(true);
    expect(time("Archived")).toBe("running");
  });

  it("goes on under a mouse that left the toasts and lies still where one comes", async () => {
    // Given
    await render(<Toaster />);
    showError("Failure");
    await moveOnto("Failure");
    const { left, top } = boxOf(toastNamed("Failure").element());
    // Where the next one comes, on top.
    await userEvent.hover(document.documentElement, { position: { x: left + 60, y: top - 20 } });

    // When
    showNotice(() => <ToastBody title="Archived" subject="Venue" closesAfter={7000} />);
    await expect.element(toastNamed("Archived")).toBeVisible();
    // The browser's own event, as the page changes under the mouse.
    const at = boxOf(toastNamed("Archived").element());
    await userEvent.hover(toastNamed("Archived"), {
      position: { x: left + 60 - at.left, y: top - 20 - at.top },
    });

    // Then
    expect(toastNamed("Archived").element().matches(":hover")).toBe(true);
    expect(time("Archived")).toBe("running");
  });

  it("waits in one that arrives while the pointer rests on another", async () => {
    // Given
    await render(<Toaster />);
    showError("Failure");
    await moveOnto("Failure");

    // When
    showNotice(() => <ToastBody title="Archived" closesAfter={7000} />);

    // Then
    await expect.element(toastNamed("Archived")).toBeVisible();
    expect(time("Archived")).toBe("paused");
  });
});

/**
 * Page has two things the keyboard can reach: Search at its top, and low
 * at its lower right corner, where the toasts stand.
 */
function Page({ low }: { low: ReactNode }) {
  return (
    <>
      <Button>Search</Button>
      <p>Plans</p>
      <div style={{ position: "fixed", right: 24, bottom: 24 }}>{low}</div>
      <Toaster />
    </>
  );
}

/**
 * Mailbox is a long page with the toasts and an empty part. Its section holds
 * Archive, which goes once pressed, and its heading, the section's focus home,
 * at the window's lower right corner, where the toasts stand.
 */
function Mailbox(): ReactElement {
  const section = useRef<HTMLElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const [archived, setArchived] = useState(false);
  useFocusHome(section, () => heading.current);
  return (
    <>
      <p>Nothing here</p>
      <section ref={section}>
        {!archived && <Button onPress={() => setArchived(true)}>Archive</Button>}
        <h1 ref={heading} tabIndex={-1} style={{ position: "fixed", right: 24, bottom: 24 }}>
          Inbox
        </h1>
      </section>
      <div style={{ height: 3000 }} />
      <Toaster />
    </>
  );
}

/**
 * settled waits until the browser has told the toasts of a new size.
 */
async function settled(): Promise<void> {
  for (let frame = 0; frame < 2; frame += 1)
    // oxlint-disable-next-line no-await-in-loop -- one frame after the other.
    await new Promise((done) => requestAnimationFrame(done));
}

/**
 * atTop reports whether the toasts stand in the upper half of the window.
 */
function atTop(): boolean {
  return middleOf(region().element()) < window.innerHeight / 2;
}

describe("the last toast", () => {
  it("leaves focus alone as it closes by itself after the member let go of it", async () => {
    // Given
    await render(<Mailbox />);
    page.getByRole("button", { name: "Archive" }).element().focus();
    showError("Couldn't archive");
    const close = page.getByRole("button", { name: "Close" });
    await expect.element(close).toBeVisible();
    close.element().focus();
    await userEvent.click(page.getByText("Nothing here"));

    // When
    closeToasts();

    // Then
    await expect.element(close).not.toBeInTheDocument();
    expect(document.activeElement).toBe(document.body);
  });

  it.each<[string, () => Promise<void> | void]>([
    ["Close", () => userEvent.click(page.getByRole("button", { name: "Close" }))],
    ["its step", () => userEvent.click(page.getByRole("button", { name: "Undo" }))],
    [
      "itself",
      async () => {
        await userEvent.click(toastNamed("Archived"));
        closeToasts();
      },
    ],
  ])(
    "gives focus back to the page, unmoved, closed by %s after a press on nothing",
    async (_, close) => {
      // Given
      await render(<Mailbox />);
      showNotice(() => (
        <ToastBody title="Archived" actions={[{ name: "Undo", onPress: () => undefined }]} />
      ));
      await expect.element(toastNamed("Archived")).toBeVisible();
      const button = page.getByRole("button", { name: "Archive" });
      button.element().focus();
      await userEvent.click(page.getByText("Nothing here"));
      await expect.poll(() => document.activeElement).toBe(document.body);
      window.scrollTo(0, window.innerHeight * 2);
      const scrolled = window.scrollY;

      // When
      await close();

      // Then
      await expect.element(toastNamed("Archived")).not.toBeInTheDocument();
      await expect.element(button).toHaveFocus();
      expect(window.scrollY).toBe(scrolled);
    },
  );
});

// WCAG 2.2, 2.4.11: a control the keyboard reaches is not wholly hidden.
describe("toasts over what the keyboard reaches", () => {
  it("stand at the window's top while focus is on what they would hide", async () => {
    // Given
    await render(<Page low={<Button>Reply</Button>} />);
    showError("Failure", "Check your connection, then try again.");
    await expect.element(toastNamed("Failure")).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Search" }));
    expect(atTop()).toBe(false);

    // When
    await userEvent.keyboard("{Tab}");

    // Then
    const reply = page.getByRole("button", { name: "Reply" });
    await expect.element(reply).toHaveFocus();
    await expect.poll(atTop).toBe(true);
    await expect.element(reply).toBeBelow(region());
  });

  it("stand at the window's top once focus goes to a heading they would hide, its button gone", async () => {
    // Given
    await render(<Mailbox />);
    showError("Failure", "Check your connection, then try again.");
    await expect.element(toastNamed("Failure")).toBeVisible();
    await userEvent.keyboard("{Tab}");
    await expect.element(page.getByRole("button", { name: "Archive" })).toHaveFocus();
    expect(atTop()).toBe(false);

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    const heading = page.getByRole("heading", { name: "Inbox" });
    await expect.element(heading).toHaveFocus();
    await expect.poll(atTop).toBe(true);
    await expect.element(heading).toBeBelow(region());
  });

  it("take no more of the window at its top than at its bottom", async () => {
    // Given
    await render(<Page low={<Button>Reply</Button>} />);
    showError("Failure", "Check your connection, then try again.");
    await expect.element(toastNamed("Failure")).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Search" }));
    const { height } = boxOf(region().element());

    // When
    await userEvent.keyboard("{Tab}");

    // Then
    await expect.poll(atTop).toBe(true);
    expect(boxOf(region().element()).height).toBe(height);
  });

  it.each([
    ["the keyboard moves on", () => userEvent.keyboard("{Shift>}{Tab}{/Shift}")],
    ["the mouse takes over", () => userEvent.click(page.getByRole("button", { name: "Search" }))],
    ["the mouse clicks nothing", () => userEvent.click(page.getByRole("paragraph"))],
    [
      "the mouse clicks the control itself",
      () => userEvent.click(page.getByRole("button", { name: "Reply" })),
    ],
  ])("go back once %s", async (_, move) => {
    // Given
    await render(<Page low={<Button>Reply</Button>} />);
    showError("Failure", "Check your connection, then try again.");
    await expect.element(toastNamed("Failure")).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Search" }));
    await userEvent.keyboard("{Tab}");
    await expect.poll(atTop).toBe(true);

    // When
    await move();

    // Then
    await expect.poll(atTop).toBe(false);
  });

  it.each<[string, () => Promise<void>]>([
    ["a click", () => userEvent.click(page.getByTitle("Message"))],
    ["the keyboard", () => userEvent.keyboard("{Shift>}{Tab}{/Shift}")],
  ])("go back once focus goes into a message's frame, by %s", async (_, move) => {
    // Given
    await render(
      <>
        <Button>Search</Button>
        <iframe title="Message" sandbox="allow-same-origin" style={{ height: 300 }} />
        <div style={{ position: "fixed", right: 24, bottom: 24 }}>
          <Button>Reply</Button>
        </div>
        <Toaster />
      </>,
    );
    const message = page.getByTitle("Message").element();
    const inside = message instanceof HTMLIFrameElement && message.contentDocument;
    if (!inside) throw new Error("no frame");
    const link = inside.createElement("a");
    link.href = "https://example.com/";
    link.textContent = "Plans";
    inside.body.append(link);
    showError("Failure", "Check your connection, then try again.");
    await expect.element(toastNamed("Failure")).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Search" }));
    await userEvent.keyboard("{Tab}{Tab}");
    await expect.element(page.getByRole("button", { name: "Reply" })).toHaveFocus();
    await expect.poll(atTop).toBe(true);

    // When
    await move();

    // Then
    await expect.element(page.getByTitle("Message")).toHaveFocus();
    await expect.poll(atTop).toBe(false);
  });

  it("show what joins one of them while the keyboard is on the control", async () => {
    // Given: as many as make them reach the height they may have, the one
    // that grows the last.
    await page.viewport(phoneSize.width, 500);
    await render(<Page low={<Button>Reply</Button>} />);
    await userEvent.click(page.getByRole("button", { name: "Search" }));
    await userEvent.keyboard("{Tab}");
    showNotice(() => (
      <Gathered why="4 of them need Studio reconnected first, in Connected accounts." />
    ));
    for (const n of [1, 2, 3, 4, 5, 6]) showError(`Failure ${n}`);
    await expect.element(toastNamed("Failure 6")).toBeVisible();
    await settled();

    // When
    answer.dispatchEvent(new Event("come"));

    // Then
    const gathered = toastNamed("Couldn't make 2 changes");
    await expect.element(gathered).toBeInTheDocument();
    await settled();
    expect(gathered).toBeInside(region());
  });

  it("stay scrolled where they are as the keyboard goes on to the next control", async () => {
    // Given: more than fit above the controls, scrolled to the oldest.
    await page.viewport(phoneSize.width, 500);
    const both = (
      <>
        <Button>Reply</Button>
        <Button>Forward</Button>
      </>
    );
    await render(<Page low={both} />);
    await userEvent.click(page.getByRole("button", { name: "Search" }));
    await userEvent.keyboard("{Tab}");
    for (const n of [1, 2, 3, 4, 5, 6, 7, 8, 9]) showError(`Failure ${n}`);
    await expect.element(toastNamed("Failure 9")).toBeInTheDocument();
    await settled();
    const toastsNow = region().element();
    toastsNow.scrollTop = 1e6;
    const { scrollTop } = toastsNow;
    expect(scrollTop).toBeGreaterThan(0);

    // When
    await userEvent.keyboard("{Tab}");

    // Then
    await expect.element(page.getByRole("button", { name: "Forward" })).toHaveFocus();
    expect(toastsNow.scrollTop).toBe(scrollTop);
  });

  it("show what joins one of them where that is what leaves them less height", async () => {
    // Given: all of them in view, the control just above them.
    await page.viewport(phoneSize.width, 500);
    const row = createRef<HTMLDivElement>();
    await render(
      <Page
        low={
          <div ref={row} style={{ position: "fixed", right: 24 }}>
            <Button>Row</Button>
          </div>
        }
      />,
    );
    showNotice(() => (
      <Gathered why="4 of them need Studio reconnected first, in Connected accounts." />
    ));
    for (const n of [1, 2, 3]) showError(`Failure ${n}`);
    await expect.element(toastNamed("Failure 3")).toBeVisible();
    await settled();
    if (row.current) row.current.style.bottom = `${boxOf(region().element()).height}px`;
    await userEvent.click(page.getByRole("button", { name: "Search" }));
    await userEvent.keyboard("{Tab}");
    await expect.element(page.getByRole("button", { name: "Row" })).toHaveFocus();
    await settled();
    expect(region().element().scrollHeight).toBe(region().element().clientHeight);

    // When
    answer.dispatchEvent(new Event("come"));

    // Then
    const gathered = toastNamed("Couldn't make 2 changes");
    await expect.element(gathered).toBeInTheDocument();
    await settled();
    expect(region().element().scrollHeight).toBeGreaterThan(region().element().clientHeight);
    expect(gathered).toBeInside(region());
  });

  it("step aside too where one arrives over the control", async () => {
    // Given
    await render(<Page low={<Button>Reply</Button>} />);
    await userEvent.click(page.getByRole("button", { name: "Search" }));
    await userEvent.keyboard("{Tab}");

    // When
    showError("Failure", "Check your connection, then try again.");

    // Then
    await expect.element(toastNamed("Failure")).toBeVisible();
    await expect.poll(atTop).toBe(true);
  });

  // As UndoBar sets the one, and styles.css the other for a minimised
  // compose window.
  it.each([
    ["the Undo bar", "--undo-space"],
    ["a minimised message", "--toast-lift"],
  ])("step aside too where %s lifts them over the control", async (_, space) => {
    // Given: a control just above them.
    const above = (
      <div style={{ position: "fixed", right: 24, bottom: 120 }}>
        <Button>Row</Button>
      </div>
    );
    await render(<Page low={above} />);
    showError("Failure", "Check your connection, then try again.");
    await expect.element(toastNamed("Failure")).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Search" }));
    await userEvent.keyboard("{Tab}");
    await expect.element(page.getByRole("button", { name: "Row" })).toHaveFocus();
    await settled();
    expect(atTop()).toBe(false);

    // When
    document.documentElement.style.setProperty(space, "100px");
    onTestFinished(() => {
      document.documentElement.style.removeProperty(space);
    });

    // Then
    await expect.poll(atTop).toBe(true);
  });

  it("step aside too where another makes them reach up over the control", async () => {
    // Given: a control just above the first.
    const above = (
      <div style={{ position: "fixed", right: 24, bottom: 120 }}>
        <Button>Row</Button>
      </div>
    );
    await render(<Page low={above} />);
    showError("Failure 1", "Check your connection, then try again.");
    await expect.element(toastNamed("Failure 1")).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Search" }));
    await userEvent.keyboard("{Tab}");
    await expect.element(page.getByRole("button", { name: "Row" })).toHaveFocus();
    await settled();
    expect(atTop()).toBe(false);

    // When
    showError("Failure 2", "Check your connection, then try again.");

    // Then
    await expect.element(toastNamed("Failure 2")).toBeVisible();
    await expect.poll(atTop).toBe(true);
  });

  it("stay there, clear of the control, however many arrive", async () => {
    // Given
    await page.viewport(phoneSize.width, 500);
    await render(<Page low={<Button>Reply</Button>} />);
    await userEvent.click(page.getByRole("button", { name: "Search" }));
    await userEvent.keyboard("{Tab}");
    showError("Failure 1");
    await expect.element(toastNamed("Failure 1")).toBeVisible();
    await expect.poll(atTop).toBe(true);

    // When: one more, which still fits, then more than do.
    showError("Failure 2");
    await expect.element(toastNamed("Failure 2")).toBeVisible();
    await settled();
    expect(atTop()).toBe(true);
    for (const n of [3, 4, 5, 6, 7, 8]) showError(`Failure ${n}`);

    // Then
    await expect.element(toastNamed("Failure 8")).toBeVisible();
    const reply = page.getByRole("button", { name: "Reply" }).element();
    await expect.poll(() => boxOf(region().element()).top).toBe(0);
    await expect.element(reply).toBeBelow(region());
  });

  it("stay below a control near the window's top, however many there are", async () => {
    // Given
    await page.viewport(phoneSize.width, 500);
    await render(<Page low={<Button>Reply</Button>} />);
    const search = page.getByRole("button", { name: "Search" });
    await userEvent.click(page.getByRole("button", { name: "Reply" }));
    await userEvent.keyboard("{Shift>}{Tab}{/Shift}");
    await expect.element(search).toHaveFocus();

    // When: more than the window holds.
    for (const n of [1, 2, 3, 4, 5, 6, 7, 8, 9]) showError(`Failure ${n}`);

    // Then
    await expect.element(toastNamed("Failure 9")).toBeVisible();
    const box = () => boxOf(region().element());
    await expect.element(region()).toBeBelow(search);
    expect(box().bottom).toBe(window.innerHeight);
  });

  it.each([
    ["beside them", { left: 24, bottom: 24 }],
    ["above them", { right: 24, bottom: 200 }],
    ["under them, e.g. the Undo bar", { right: 24, bottom: 24 }],
  ])("stay at the bottom for a control %s", async (where, at) => {
    // Given
    if (where.startsWith("under")) {
      // As UndoBar sets it.
      document.documentElement.style.setProperty("--undo-space", "100px");
      onTestFinished(() => {
        document.documentElement.style.removeProperty("--undo-space");
      });
    }
    const control = (
      <div style={{ position: "fixed", ...at }}>
        <Button>Compose</Button>
      </div>
    );
    await render(<Page low={control} />);
    showError("Failure", "Check your connection, then try again.");
    await expect.element(toastNamed("Failure")).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Search" }));

    // When
    await userEvent.keyboard("{Tab}");

    // Then
    await expect.element(page.getByRole("button", { name: "Compose" })).toHaveFocus();
    await settled();
    expect(atTop()).toBe(false);
  });

  it("keep their height over a pane that fills most of the window", async () => {
    // Given
    await page.viewport(phoneSize.width, 500);
    const pane = (
      <button type="button" style={{ position: "fixed", inset: "60px 0 0" }}>
        Pane
      </button>
    );
    await render(<Page low={pane} />);
    await userEvent.click(page.getByRole("button", { name: "Search" }));
    await userEvent.keyboard("{Tab}");
    await expect.element(page.getByRole("button", { name: "Pane" })).toHaveFocus();

    // When: more than the window holds.
    for (const n of [1, 2, 3, 4, 5, 6, 7, 8, 9]) showError(`Failure ${n}`);

    // Then
    await expect.element(toastNamed("Failure 9")).toBeVisible();
    await settled();
    expect(boxOf(region().element()).height).toBe(window.innerHeight);
  });

  it("take their whole height again once the mouse takes over", async () => {
    // Given: more than the room above Reply holds.
    await page.viewport(drawerSize.width, 500);
    await render(<Page low={<Button>Reply</Button>} />);
    await userEvent.click(page.getByRole("button", { name: "Search" }));
    await userEvent.keyboard("{Tab}");
    for (const n of [1, 2, 3, 4, 5, 6, 7, 8, 9]) showError(`Failure ${n}`);
    await expect.element(toastNamed("Failure 9")).toBeVisible();
    await settled();
    expect(boxOf(region().element()).height).toBeLessThan(window.innerHeight);

    // When
    await userEvent.click(page.getByRole("button", { name: "Search" }));

    // Then
    await expect.poll(() => boxOf(region().element()).height).toBe(window.innerHeight);
  });

  it("step aside for a row still below the window, clear of where its list scrolls it", async () => {
    // Given
    await page.viewport(drawerSize.width, 500);
    const row = (
      <div style={{ position: "fixed", right: 24, bottom: -60 }}>
        <Button>Row</Button>
      </div>
    );
    await render(<Page low={row} />);
    for (const n of [1, 2, 3, 4, 5, 6, 7, 8, 9]) showError(`Failure ${n}`);
    await expect.element(toastNamed("Failure 9")).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Search" }));

    // When
    await userEvent.keyboard("{Tab}");

    // Then
    const focused = page.getByRole("button", { name: "Row" });
    await expect.element(focused).toHaveFocus();
    await expect.poll(() => boxOf(region().element()).top).toBe(0);
    expect(boxOf(region().element()).bottom).toBeLessThanOrEqual(
      window.innerHeight - boxOf(focused.element()).height,
    );
  });

  it("stay under the mouse that presses Close on one of them", async () => {
    // Given
    await render(<Page low={<Button>Reply</Button>} />);
    showError("Failure 1");
    showError("Failure 2");
    await expect.element(toastNamed("Failure 2")).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Search" }));
    await userEvent.keyboard("{Tab}");
    await expect.poll(atTop).toBe(true);

    // When
    await userEvent.click(toastNamed("Failure 1").getByRole("button", { name: "Close" }));

    // Then
    await expect.element(toastNamed("Failure 1")).not.toBeInTheDocument();
    await expect.element(toastNamed("Failure 2")).toBeVisible();
  });

  it("stay under the finger that presses Close on one of them", async () => {
    // Given
    await render(<Page low={<Button>Reply</Button>} />);
    showError("Failure");
    await expect.element(toastNamed("Failure")).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Search" }));
    await userEvent.keyboard("{Tab}");
    await expect.poll(atTop).toBe(true);
    const close = page.getByRole("button", { name: "Close" }).element();
    const finger = { bubbles: true, pointerType: "touch", pointerId: 2, isPrimary: true };

    // When: a finger's focus moves only after it is up.
    close.dispatchEvent(new PointerEvent("pointerdown", finger));
    await settled();
    close.dispatchEvent(new PointerEvent("pointerup", finger));

    // Then
    expect(atTop()).toBe(true);
  });

  it("stay as F6 takes the keyboard into them", async () => {
    // Given
    await render(<Page low={<Button>Reply</Button>} />);
    showError("Failure", "Check your connection, then try again.");
    await expect.element(toastNamed("Failure")).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Search" }));
    await userEvent.keyboard("{Tab}");
    await expect.poll(atTop).toBe(true);

    // When
    await userEvent.keyboard("{F6}");

    // Then
    await expect.element(region()).toHaveFocus();
    expect(atTop()).toBe(true);
  });

  it("stay at the bottom after a tap in a text field, which rings too", async () => {
    // Given
    await render(<Page low={<input aria-label="Reply" />} />);
    showError("Failure", "Check your connection, then try again.");
    await expect.element(toastNamed("Failure")).toBeVisible();

    // When: a pointer's focus, as where the field's edge shows.
    await userEvent.click(page.getByRole("button", { name: "Search" }));
    page.getByRole("textbox", { name: "Reply" }).element().focus();

    // Then
    await expect.element(page.getByRole("textbox", { name: "Reply" })).toHaveFocus();
    expect(atTop()).toBe(false);
  });

  it("stay over a control taller than they are, which they cannot hide", async () => {
    // Given
    await render(<Page low={<textarea aria-label="Message" />} />);
    showError("Failure", "Check your connection, then try again.");
    await expect.element(toastNamed("Failure")).toBeVisible();
    const message = page.getByRole("textbox", { name: "Message" });
    const taller = boxOf(region().element()).height + 2;
    message.element().style.setProperty("height", `${taller}px`);
    await userEvent.click(page.getByRole("button", { name: "Search" }));

    // When
    await userEvent.keyboard("{Tab}");

    // Then
    await expect.element(message).toHaveFocus();
    expect(atTop()).toBe(false);
  });
});
