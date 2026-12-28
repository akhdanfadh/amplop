import { onTestFinished } from "vite-plus/test";

/**
 * wordsShown returns the page's words after each change from now on, e.g. to
 * tell that one page gave way to the next with nothing between them. Hidden
 * words are left out.
 */
export function wordsShown(): string[] {
  const shown: string[] = [];
  const watch = new MutationObserver(() => shown.push(document.body.innerText.trim()));
  watch.observe(document.body, {
    attributes: true,
    characterData: true,
    childList: true,
    subtree: true,
  });
  onTestFinished(() => watch.disconnect());
  return shown;
}
