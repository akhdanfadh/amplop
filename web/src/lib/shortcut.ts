// oxlint-disable-next-line no-restricted-imports -- the check the library picks the key by, so the word names the key that acts.
import { detectPlatform } from "@tanstack/react-hotkeys";

/**
 * The key a shortcut holds down with a letter or Enter, as the platform's
 * keyboard writes it.
 */
type ShortcutModifier = "Cmd" | "Ctrl";

/**
 * shortcutModifier returns the modifier key that shortcuts name on the
 * platform userAgent describes, the browser's own by default: Cmd on Apple
 * keyboards, Ctrl on the rest. Words, not the Command symbol, which no
 * keyboard types.
 */
export function shortcutModifier(userAgent?: string): ShortcutModifier {
  return detectPlatform(userAgent) === "mac" ? "Cmd" : "Ctrl";
}

/**
 * shortcutName returns the words for the platform's modifier with letter,
 * e.g. "Ctrl+B", or "Cmd+B" on an Apple keyboard.
 */
export function shortcutName(letter: string): string {
  return `${shortcutModifier()}+${letter.toUpperCase()}`;
}
