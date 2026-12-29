/**
 * edgeFade returns how far, in CSS pixels, a scrolling box fades in from its
 * top and its bottom edge: 0 where it does not. It reads the properties that
 * move the box's mask (edge-fade-y in src/styles.css), since
 * nothing else on the page says it.
 */
export function edgeFade(box: Element): { top: number; bottom: number } {
  const style = getComputedStyle(box);
  return {
    top: Number.parseFloat(style.getPropertyValue("--edge-fade-top")),
    bottom: Number.parseFloat(style.getPropertyValue("--edge-fade-bottom")),
  };
}
