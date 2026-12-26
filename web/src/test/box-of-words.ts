import { page } from "vite-plus/test/browser/context";

/**
 * boxOfWords returns the box of the text alone, without what stands beside
 * it in the same element.
 */
export function boxOfWords(text: string): DOMRect {
  const words = page.getByText(text, { exact: true }).element();
  const range = document.createRange();
  range.selectNodeContents(words.lastChild ?? words);
  return range.getBoundingClientRect();
}
