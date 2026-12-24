import { describe, expect, it, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { useRef, useState, type ReactElement } from "react";
import { render } from "vitest-browser-react";
import { shortcutHeld } from "@/test/shortcut";
import { usePageShortcut } from "./use-page-shortcut";

/**
 * Page has a shortcut on B, beside a button, a checkbox, a read-only field,
 * and a field that filters a list, which the member is not in.
 */
function Page({ run }: { run: () => void }): ReactElement {
  usePageShortcut("B", run);
  return (
    <>
      <button type="button">Elsewhere</button>
      <input type="checkbox" aria-label="Pick" />
      <input readOnly aria-label="Sent" />
      <input aria-label="Filter" aria-autocomplete="list" />
    </>
  );
}

/**
 * TypingPage has a shortcut on B that also runs in its two fields, one of
 * them filtering a list.
 */
function TypingPage({ run }: { run: () => void }): ReactElement {
  usePageShortcut("B", run, { whileTyping: true });
  return (
    <>
      <input aria-label="Subject" />
      <input aria-label="Filter" aria-autocomplete="list" />
    </>
  );
}

/**
 * EndingPage has a shortcut on Z that its first run turns off, and that
 * moves focus to a field then, as Undo's does for a member who came to its
 * bar from one. The field stops its key presses, as React Aria's can.
 */
function EndingPage(): ReactElement {
  const [enabled, setEnabled] = useState(true);
  const field = useRef<HTMLInputElement>(null);
  usePageShortcut(
    "Z",
    () => {
      setEnabled(false);
      field.current?.focus();
    },
    { enabled },
  );
  return (
    <>
      <input ref={field} aria-label="Subject" onKeyDown={(event) => event.stopPropagation()} />
      <button type="button">Elsewhere</button>
    </>
  );
}

/**
 * typeTwice types "one", then "two" inside it, in EndingPage's field, which
 * the browser's undo takes back one at a time, and leaves the field.
 */
async function typeTwice(): Promise<void> {
  const field = page.getByRole("textbox", { name: "Subject" });
  await userEvent.click(field);
  await userEvent.keyboard("one{ArrowLeft}two");
  await expect.element(field).toHaveValue("ontwoe");
  await userEvent.click(page.getByRole("button", { name: "Elsewhere" }));
}

/**
 * press sends a keydown of B with init to the button, focused as it would
 * be for a real key, and returns the event.
 */
function press(init: KeyboardEventInit): KeyboardEvent {
  const event = new KeyboardEvent("keydown", {
    bubbles: true,
    cancelable: true,
    key: "b",
    code: "KeyB",
    ...init,
  });
  const button = page.getByRole("button", { name: "Elsewhere" }).element();
  button.focus();
  button.dispatchEvent(event);
  return event;
}

/**
 * The modifier shortcuts hold on the other platforms.
 */
const otherHeld = { ctrlKey: !shortcutHeld.ctrlKey, metaKey: !shortcutHeld.metaKey };

describe("usePageShortcut", () => {
  it("runs in place of the browser's own use of the keys, which others still hear", async () => {
    // Given
    const run = vi.fn<() => void>();
    await render(<Page run={run} />);
    const heard = vi.fn<() => void>();
    window.addEventListener("keydown", heard, { once: true });

    // When
    const event = press(shortcutHeld);

    // Then
    window.removeEventListener("keydown", heard);
    expect(run).toHaveBeenCalledOnce();
    expect(event.defaultPrevented).toBe(true);
    expect(heard).toHaveBeenCalledOnce();
  });

  it.each([
    { keys: "the other platform's modifier", init: otherHeld },
    { keys: "both modifiers", init: { ctrlKey: true, metaKey: true } },
    { keys: "Alt too", init: { ...shortcutHeld, altKey: true } },
    { keys: "a key held since before, e.g. from a field", init: { ...shortcutHeld, repeat: true } },
    { keys: "a key that composes text", init: { ...shortcutHeld, isComposing: true } },
    { keys: "the letter alone", init: {} },
  ])("does nothing with $keys", async ({ init }) => {
    // Given
    const run = vi.fn<() => void>();
    await render(<Page run={run} />);

    // When
    press(init);

    // Then
    expect(run).not.toHaveBeenCalled();
  });

  it("runs once however long the keys are held", async () => {
    // Given
    const run = vi.fn<() => void>();
    await render(<Page run={run} />);

    // When
    await userEvent.keyboard("{ControlOrMeta>}{b>3}{/b}{/ControlOrMeta}");

    // Then
    expect(run).toHaveBeenCalledOnce();
  });

  it("keeps the browser's undo off typed text while the keys stay held", async () => {
    // Given
    await render(<EndingPage />);
    await typeTwice();

    // When
    await userEvent.keyboard("{ControlOrMeta>}{z>4}{/z}{/ControlOrMeta}");

    // Then
    await expect.element(page.getByRole("textbox", { name: "Subject" })).toHaveValue("ontwoe");
  });

  it("leaves the next press to the browser, held or not, though the modifier stayed down", async () => {
    // Given
    await render(<EndingPage />);
    await typeTwice();

    // When
    await userEvent.keyboard("{ControlOrMeta>}z{z>2}{/z}{/ControlOrMeta}");

    // Then
    await expect.element(page.getByRole("textbox", { name: "Subject" })).toHaveValue("");
  });

  it("leaves the next press to the browser when a Mac sends no keyup for the last", async () => {
    // Given
    await render(<EndingPage />);
    const undo = { key: "z", code: "KeyZ", ...shortcutHeld };
    press(undo);
    await userEvent.click(page.getByRole("button", { name: "Elsewhere" }));

    // When
    const next = [press(undo), press({ ...undo, repeat: true })];

    // Then
    expect(next.map((event) => event.defaultPrevented)).toEqual([false, false]);
  });

  it("leaves a key that another part of the page took", async () => {
    // Given
    const run = vi.fn<() => void>();
    await render(<Page run={run} />);
    const button = page.getByRole("button", { name: "Elsewhere" }).element();
    button.addEventListener("keydown", (event) => event.preventDefault());

    // When
    press(shortcutHeld);

    // Then
    expect(run).not.toHaveBeenCalled();
  });

  it.each([
    { place: "a checkbox", role: "checkbox", name: "Pick" },
    { place: "a read-only field", role: "textbox", name: "Sent" },
  ] as const)("runs with focus on $place, where nobody types", async ({ role, name }) => {
    // Given
    const run = vi.fn<() => void>();
    await render(<Page run={run} />);
    page.getByRole(role, { name }).element().focus();

    // When
    await userEvent.keyboard("{ControlOrMeta>}b{/ControlOrMeta}");

    // Then
    expect(run).toHaveBeenCalledOnce();
  });

  it.each(["Subject", "Filter"])(
    "runs in the field %s when asked to while typing",
    async (name) => {
      // Given
      const run = vi.fn<() => void>();
      await render(<TypingPage run={run} />);
      page.getByLabelText(name).element().focus();

      // When
      await userEvent.keyboard("{ControlOrMeta>}b{/ControlOrMeta}");

      // Then
      expect(run).toHaveBeenCalledOnce();
    },
  );
});
