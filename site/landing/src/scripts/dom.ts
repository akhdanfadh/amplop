// What the page's scripts share: element lookup, and the visitor's
// motion and colour preferences.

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
