import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { usePageEscape } from "./use-page-escape";

// What takes Escape before the page does, e.g. a menu, or focus in the compose
// window, is tested where rows are picked (picking.browser.test.tsx).

/**
 * Page runs run on Escape, beside a button.
 */
function Page({ run }: { run: () => void }): ReactElement {
  usePageEscape(run);
  return <button type="button">Elsewhere</button>;
}

/**
 * press sends a keydown of Escape with init to the button, focused as it would
 * be for a real key, and returns the event.
 */
function press(init: KeyboardEventInit = {}): KeyboardEvent {
  const event = new KeyboardEvent("keydown", {
    bubbles: true,
    cancelable: true,
    key: "Escape",
    code: "Escape",
    ...init,
  });
  const button = page.getByRole("button", { name: "Elsewhere" }).element();
  button.focus();
  button.dispatchEvent(event);
  return event;
}

describe("usePageEscape", () => {
  it("runs in place of the browser's own use of the key, which others still hear", async () => {
    // Given
    const run = vi.fn<() => void>();
    await render(<Page run={run} />);
    const heard = vi.fn<() => void>();
    window.addEventListener("keydown", heard, { once: true });

    // When
    const event = press();

    // Then
    window.removeEventListener("keydown", heard);
    expect(run).toHaveBeenCalledOnce();
    expect(event.defaultPrevented).toBe(true);
    expect(heard).toHaveBeenCalledOnce();
  });

  it("leaves alone the press that ends the composing of text, e.g. Japanese", async () => {
    // Given
    const run = vi.fn<() => void>();
    await render(<Page run={run} />);

    // When
    press({ isComposing: true });

    // Then
    expect(run).not.toHaveBeenCalled();
  });
});
