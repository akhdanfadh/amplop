// The window sizes browser tests set, one in each layout of useLayout, and the
// narrowest width. vite.config.ts reads this file too, so it imports nothing
// of the browser.

/**
 * The full layout, where the sidebar sits beside the content. Every browser
 * test starts at this size, and a test about another sets it with
 * `page.viewport`.
 */
export const fullSize = { width: 1440, height: 900 };

/**
 * The rail layout.
 */
export const railSize = { width: 1100, height: 800 };

/**
 * The drawer layout.
 */
export const drawerSize = { width: 900, height: 800 };

/**
 * The phone layout.
 */
export const phoneSize = { width: 390, height: 844 };

/**
 * The narrowest window a page must fit: 1280 px at 400% zoom (WCAG 2.2,
 * 1.4.10).
 */
export const narrowestWidth = 320;
