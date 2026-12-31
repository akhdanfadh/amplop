import { onTestFinished } from "vite-plus/test";

/**
 * holdClosing keeps every layer that closes by a CSS animation in the page, at
 * the start of its fade, so a test can look at it and press in it however slow
 * the machine is. A layer already fading is held too, e.g. the menu a dialog
 * was opened from, so a test names the layer it means. A Sheet closes by a
 * transition, which this does not hold. The function it returns lets the fades
 * run on; the end of the test does too.
 */
export function holdClosing(): () => void {
  const slow = new CSSStyleSheet();
  // A long fade, not a paused one: React Aria takes a layer away at once when
  // none of its animations runs (useExitAnimation).
  slow.replaceSync("[data-exiting] { animation-duration: 3600s !important; }");
  document.adoptedStyleSheets.push(slow);

  const letGo = () => {
    document.adoptedStyleSheets = document.adoptedStyleSheets.filter((sheet) => sheet !== slow);
  };
  onTestFinished(letGo);
  return letGo;
}
