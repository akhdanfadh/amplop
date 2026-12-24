import { shortcutModifier } from "@/lib/shortcut";

/**
 * The modifier a shortcut holds on the platform the tests run on, for a
 * key press a test makes itself. For one Playwright makes, ControlOrMeta is
 * the same key.
 */
export const shortcutHeld: KeyboardEventInit =
  shortcutModifier() === "Cmd" ? { metaKey: true } : { ctrlKey: true };
