import { expect } from "vite-plus/test";

/**
 * cutOffClosing cancels the closing animation of every layer on its way out,
 * as WebKit does to a dialog that closes while a transition runs over its
 * opening animation. It fails when no layer is closing.
 */
export function cutOffClosing(): void {
  const closing = [...document.querySelectorAll("[data-exiting]")].flatMap((layer) =>
    layer.getAnimations(),
  );
  expect(closing.length).toBeGreaterThan(0);
  for (const animation of closing) animation.cancel();
}
