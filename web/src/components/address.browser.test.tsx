import { expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { Address } from "./address";

/**
 * boxAt returns the box of the character at index in node.
 */
function boxAt(node: Text, index: number): DOMRect {
  const range = document.createRange();
  range.setStart(node, index);
  range.setEnd(node, index + 1);
  return range.getBoundingClientRect();
}

/**
 * lastTwo returns the boxes of the last two characters shown in element.
 */
function lastTwo(element: Element): DOMRect[] {
  const boxes: DOMRect[] = [];
  const texts = document.createTreeWalker(element, NodeFilter.SHOW_TEXT);
  for (let node = texts.nextNode(); node; node = texts.nextNode())
    if (node instanceof Text)
      for (let index = 0; index < node.length; index++) boxes.push(boxAt(node, index));
  return boxes.slice(-2);
}

it("keeps what follows it on its last line, wherever the address wraps", async () => {
  await render(
    <p>
      Deactivate <Address email="bartholomew@studio.example.com" after="?" />
    </p>,
  );
  const question = page.getByText(/^Deactivate/).element();
  if (!(question instanceof HTMLElement)) throw new Error("The question is no HTML element.");

  // From a line too narrow for the domain to one that holds the whole question.
  const alone: number[] = [];
  for (let width = 120; width < 420; width++) {
    question.style.width = `${width}px`;
    const [last, mark] = lastTwo(question);
    if (mark.top >= last.bottom) alone.push(width);
  }

  expect(alone).toEqual([]);
});
