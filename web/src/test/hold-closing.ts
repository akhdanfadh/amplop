import { onTestFinished } from "vite-plus/test";

/**
 * holdClosing keeps every dialog that closes from now on in the page, at the
 * start of its fade, so a test can look at it and press in it however slow the
 * machine is. The function it returns lets the fades run on; the end of the
 * test does too.
 */
export function holdClosing(): () => void {
  const slow = new CSSStyleSheet();
  // A long fade, not a paused one: React Aria takes a dialog away at once when
  // none of its animations runs (useExitAnimation).
  slow.replaceSync("[data-exiting] { animation-duration: 1h !important; }");
  document.adoptedStyleSheets.push(slow);

  const letGo = () => {
    document.adoptedStyleSheets = document.adoptedStyleSheets.filter((sheet) => sheet !== slow);
  };
  onTestFinished(letGo);
  return letGo;
}
