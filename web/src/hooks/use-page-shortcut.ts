// oxlint-disable-next-line no-restricted-imports -- this hook wraps TanStack Hotkeys.
import { useHotkey } from "@tanstack/react-hotkeys";

/**
 * usePageShortcut runs run when the member presses letter with the
 * platform's modifier alone, Cmd on an Apple keyboard and Ctrl on the rest,
 * anywhere in the page, an open menu or dialog included: once, however long
 * the keys are held. On a layout without the letter, e.g. Cyrillic, it is
 * the key where QWERTY has it. shortcutName gives the words for it.
 *
 * It leaves alone a key another handler took, one composing text, one typed
 * in a text field unless whileTyping, and every key while not enabled; the
 * browser may act on those. It keeps the browser from a press it takes, and
 * from the repeats until another key goes down, also when run does nothing,
 * turns enabled off, or moves focus to a text field.
 *
 * A letter has one caller at a time: two would both run.
 */
export function usePageShortcut(
  letter: "B" | "Z",
  run: () => void,
  { enabled = true, whileTyping = false }: { enabled?: boolean; whileTyping?: boolean } = {},
): void {
  useHotkey(
    `Mod+${letter}`,
    (event) => {
      // Not the library's requireReset: it runs a held key whose first press
      // it did not take, e.g. one that began in a text field.
      if (event.repeat) return;
      preventRepeats();
      run();
    },
    {
      // In a field the keys can already mean something, e.g. Ctrl+Z undo
      // typing. By default the library would take them there.
      // NOTE: a read-only field does not count as one: the library's guide
      // (inputs-and-browser-defaults.md in @tanstack/hotkeys) says "editable
      // inputs", this option's own comment does not. Nobody types there, so
      // the keys are free.
      ignoreInputs: !whileTyping,
      ignoreDefaultPrevented: true,
      preventDefault: true,
      stopPropagation: false,
      // NOTE: React Aria's Autocomplete sends a copy of most keys on to its
      // list, or to the option marked there, where the library sees no field
      // (React Aria's useAutocomplete, from its source).
      enabled: () => enabled && (whileTyping || !inListField()),
    },
  );
}

/**
 * preventRepeats keeps the browser from acting on the keys just pressed
 * while they stay held, wherever focus is by then. Else a held Ctrl+Z would
 * run the browser's own undo as soon as ours has run, and take back text
 * the member typed.
 */
function preventRepeats(): void {
  const onKeyDown = (event: KeyboardEvent) => {
    if (event.repeat) {
      event.preventDefault();
      return;
    }
    // The next press ends it, not the keyup: a Mac may send none for a
    // letter let go while Cmd is held.
    window.removeEventListener("keydown", onKeyDown, { capture: true });
  };
  // In the capture phase, so a field that stops its key presses, as React
  // Aria's can, does not hide them.
  window.addEventListener("keydown", onKeyDown, { capture: true });
}

/**
 * inListField reports whether focus is in a text field that filters or
 * completes from a list, e.g. "Filter labels".
 */
function inListField(): boolean {
  return document.querySelector(":focus[aria-autocomplete]") !== null;
}
