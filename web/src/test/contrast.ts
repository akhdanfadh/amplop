import { blend, parse, wcagContrast } from "culori";

/**
 * WCAG 2.2's minimum contrast for text (success criterion 1.4.3, level AA).
 */
export const textContrast = 4.5;

/**
 * WCAG 2.2's minimum contrast for a mark that carries meaning, e.g. a
 * field's outline (success criterion 1.4.11, level AA).
 */
export const markContrast = 3;

/**
 * contrast returns the WCAG 2.2 contrast ratio of a colour against what it
 * is drawn over: an opaque surface, then any see-through tints on it. Each
 * is a CSS colour as a computed style gives it.
 */
export function contrast(colour: string, surface: string, ...tints: string[]): number {
  // The ratio ignores alpha, so a see-through surface would be scored as
  // if it were opaque.
  if ((parse(surface)?.alpha ?? 1) < 1) {
    throw new Error(`${surface} is not an opaque surface`);
  }

  const ratio = wcagContrast(blend([surface, ...tints, colour]), blend([surface, ...tints]));

  // A colour read with a channel missing, e.g. color(srgb none 0.9 0.9),
  // gives no number, which no bar's comparison would flag.
  if (!Number.isFinite(ratio)) {
    throw new Error(`${colour} on ${surface} gives no contrast ratio`);
  }

  return ratio;
}
