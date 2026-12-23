import { onTestFinished } from "vite-plus/test";

/**
 * doubleTextSize sets the page's text at twice the browser's usual 16 px,
 * as a member's own text size would, for the rest of the running test.
 */
export function doubleTextSize(): void {
  onTestFinished(() => {
    document.documentElement.style.fontSize = "";
  });
  document.documentElement.style.fontSize = "32px";
}
