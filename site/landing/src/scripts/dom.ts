// What the page's scripts share: element lookup, the visitor's motion
// and colour preferences, and stagger, the delays of a group moving
// together.

// byId returns the element with id, of the type the caller names. The
// page's markup has every id these scripts ask for, so a missing one is a
// bug in the page, and throws.
export function byId<T extends HTMLElement = HTMLElement>(id: string): T {
  const element = document.getElementById(id);
  if (!element) throw new Error(`No element #${id}`);
  return element as T;
}

export const reduceMotion = matchMedia("(prefers-reduced-motion: reduce)");
export const systemDark = matchMedia("(prefers-color-scheme: dark)");

// stagger returns the delay in ms of the i-th of a group moving together:
// each gap 10 ms shorter than the one before, from first down to least.
//
// DESIGN: shrinking gaps make the group gather pace instead of ticking
// like a clock.
export function stagger(i: number, first: number, least = 20): number {
  let delay = 0;
  for (let j = 0; j < i; j++) delay += Math.max(least, first - 10 * j);
  return delay;
}
