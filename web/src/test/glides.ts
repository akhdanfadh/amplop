import { expect, onTestFinished } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { boxOf } from "./layout";
import { railSize } from "./viewport";

/**
 * glidesAfter narrows the window, so that button moves, and waits until the
 * open layer around content, e.g. a menu, is in its place beside button again.
 * It returns the properties of the layer that a CSS transition changed on the
 * way: none when the layer moved at once. It fails when button stays where it
 * is.
 */
export async function glidesAfter(button: Element, content: Element): Promise<string[]> {
  // React Aria marks a popover and a tooltip so once it has placed them.
  await expect.poll(() => content.closest("[data-placement]")).not.toBeNull();
  const layer = content.closest("[data-placement]")!;
  await expect.poll(() => layer.hasAttribute("data-entering")).toBe(false);

  const glides: string[] = [];
  const heard = (event: TransitionEvent) => {
    if (event.target === layer) glides.push(event.propertyName);
  };
  document.addEventListener("transitionrun", heard);
  onTestFinished(() => document.removeEventListener("transitionrun", heard));

  const start = middle(button);
  const beside = middle(layer) - start;
  await page.viewport(railSize.width, railSize.height);
  await expect.poll(() => middle(button)).not.toBe(start);
  await expect.poll(() => middle(layer) - middle(button)).toBeCloseTo(beside, 0);
  return glides;
}

/**
 * middle returns where the middle between element's left and right edge is.
 */
function middle(element: Element): number {
  const { left, right } = boxOf(element);
  return (left + right) / 2;
}
