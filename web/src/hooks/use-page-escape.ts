// oxlint-disable-next-line no-restricted-imports -- this hook wraps TanStack Hotkeys.
import { useHotkey } from "@tanstack/react-hotkeys";
import { isBesidePage } from "@/lib/focus-home";

/**
 * usePageEscape runs run when the member presses Escape anywhere on the page,
 * once, however long the key is held. What is open takes the key first: a
 * dialog, also one that refuses to close while it sends, a menu, a showing
 * tooltip, whose hiding must change nothing else (WCAG 1.4.13), or a field that
 * uses it. It leaves alone an Escape that ends the composing of text, and one
 * pressed while focus is beside the page (isBesidePage), e.g. in the compose
 * window. It has one caller at a time: two would both run.
 *
 * DESIGN: TanStack Hotkeys rather than a listener of our own: it leaves Escape
 * to the dialog or menu focus is in
 * (https://tanstack.com/hotkeys/latest/docs/guides/ui-libraries-and-overlays#let-an-open-overlay-handle-escape),
 * and skips a key React Aria stopped, which a plain listener on the document
 * still hears, as React listens there too.
 */
export function usePageEscape(run: () => void): void {
  useHotkey(
    "Escape",
    (event) => {
      // A held key closes a menu with its first press; React Aria leaves the
      // repeats alone, so they arrive here.
      if (!event.repeat) run();
    },
    {
      ignoreInputs: false,
      // The search box prevents the default and stops nothing.
      ignoreDefaultPrevented: true,
      preventDefault: true,
      stopPropagation: false,
      enabled: () => !isBesidePage(),
    },
  );
}
