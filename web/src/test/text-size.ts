import { onTestFinished } from "vite-plus/test";

/**
 * doubleTextSize sets the page's text at twice the browser's usual size, as
 * textSize does.
 */
export function doubleTextSize(): void {
  textSize(200);
}

/**
 * textSize sets the page's text at percent of the browser's usual 16 px, as a
 * member's own text size would, for the rest of the running test.
 */
export function textSize(percent: number): void {
  onTestFinished(() => {
    document.documentElement.style.fontSize = "";
  });
  document.documentElement.style.fontSize = `${(16 * percent) / 100}px`;
}
