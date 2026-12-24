import { expect, it } from "vite-plus/test";
import { cdp, page } from "vite-plus/test/browser/context";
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
 * boxesOf returns the box of each character shown in element, in order.
 */
function boxesOf(element: Element): DOMRect[] {
  const boxes: DOMRect[] = [];
  const texts = document.createTreeWalker(element, NodeFilter.SHOW_TEXT);
  for (let node = texts.nextNode(); node; node = texts.nextNode())
    if (node instanceof Text)
      for (let index = 0; index < node.length; index++) boxes.push(boxAt(node, index));
  return boxes;
}

/**
 * newLinesOf returns the index of each character in element's text that
 * starts a new line.
 */
function newLinesOf(element: Element): number[] {
  const boxes = boxesOf(element);
  return boxes.flatMap((box, index) =>
    index > 0 && box.top >= boxes[index - 1].bottom ? [index] : [],
  );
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
    const [last, mark] = boxesOf(question).slice(-2);
    if (mark.top >= last.bottom) alone.push(width);
  }

  expect(alone).toEqual([]);
});

it.each([
  { email: "maria-jose-garcia--lopez.ortega-montoya@my-company.example.org", narrowest: 80 },
  // Chromium itself breaks between a dot and a Chinese character.
  { email: "maria.\u6F22.ana@ex.org", narrowest: 45 },
  // Eight hyphens, the longest run held whole.
  { email: "ana--------maria@example.org", narrowest: 100 },
])("starts $email's new lines on its @, a dot, or a hyphen", async ({ email, narrowest }) => {
  // Given
  const { container } = await render(<Address email={email} />);
  const address = container.firstElementChild;
  if (!address) throw new Error("No address is shown.");

  // When: from a line that holds each piece to one that holds the address.
  const starts = new Set<string>();
  for (let width = narrowest; width < 520; width++) {
    container.style.width = `${width}px`;
    for (const index of newLinesOf(address))
      starts.add(address.textContent.slice(index - 1, index + 1));
  }

  // Then: the character before each new line, and its first.
  expect([...starts].filter((pair) => !/^[^.@-][.@-]$/.test(pair))).toEqual([]);
});

it("breaks before its @ first, so each half stays whole while it fits", async () => {
  // Given
  const { container } = await render(<Address email="ana.maria@studio.example.org" />);
  const address = container.firstElementChild;
  if (!address) throw new Error("No address is shown.");

  // When: a line just too narrow for the whole.
  container.style.width = `${address.getBoundingClientRect().width - 1}px`;

  // Then
  const lines = newLinesOf(address).map((index) => address.textContent.slice(index));
  expect(lines).toEqual(["@studio.example.org"]);
});

it("wraps a long run of hyphens, each new line starting on one", async () => {
  // Given
  const { container } = await render(<Address email={`a${"-".repeat(60)}b@example.org`} />);
  const address = container.firstElementChild;
  if (!address) throw new Error("No address is shown.");

  // When: a line that holds eight of them, not all.
  container.style.width = "100px";

  // Then
  expect(container.scrollWidth).toBeLessThanOrEqual(container.clientWidth);
  const starts = newLinesOf(address).map((index) => address.textContent[index]);
  expect(starts).toContain("-");
  expect(starts.filter((start) => !/[.@-]/.test(start))).toEqual([]);
});

// In such a line Chromium holds two inline blocks together, as the halves
// of an address are, unless a break opportunity stands between them.
it("breaks before its @ in a line that does not wrap, e.g. a table cell's", async () => {
  // Given
  const { container } = await render(
    <p className="whitespace-nowrap">
      <Address email="bartholomew@example.com" />
    </p>,
  );

  // When: a line that holds each half, not both.
  container.style.width = "130px";

  // Then
  const boxes = boxesOf(container);
  const at = "bartholomew".length;
  expect(boxes[at].top).toBeGreaterThanOrEqual(boxes[at - 1].bottom);
  expect(container.scrollWidth).toBeLessThanOrEqual(container.clientWidth);
});

it.each(["foo-@example.org", "-a--.b-@x-y.example", "ana.maria@example.org"])(
  "shows the whole of %s",
  async (email) => {
    // When
    const { container } = await render(<Address email={email} />);

    // Then
    expect(container.textContent).toBe(email);
    // Nothing visible says that a browser's translator leaves it alone.
    expect(container.firstElementChild?.getAttribute("translate")).toBe("no");
  },
);

// DESIGN.md "Known limits": an address is read in parts, e.g. "ana
// @example.com", and in no more than these two.
it("is named to a screen reader with a space before its @ alone", async () => {
  // Given
  await render(
    <h1>
      <Address email="jean-pierre.dubois-martin@studio-example.org" />
    </h1>,
  );

  // When: the name as Chromium works it out. The test's page is a frame of
  // the page the session reaches.
  const session = cdp();
  const { result } = await session.send("Runtime.evaluate", {
    expression: `document.querySelector("iframe").contentDocument.querySelector("h1")`,
  });
  const { nodes } = await session.send("Accessibility.getPartialAXTree", {
    objectId: result.objectId,
    fetchRelatives: false,
  });

  // Then
  expect(nodes.map((node) => node.name?.value)).toEqual([
    "jean-pierre.dubois-martin @studio-example.org",
  ]);
});

// Read from the text itself: only Safari draws a cut character as two
// marks, and the suite runs in Chromium.
it("keeps a character after a hyphen in one piece", async () => {
  // Given: an emoji, and an "e" with its accent as a character of its own.
  const email = "ana-\u{1F600}l-e\u0301lena@example.org";

  // When
  const { container } = await render(<Address email={email} />);

  // Then
  const texts = document.createTreeWalker(container, NodeFilter.SHOW_TEXT);
  const starts: string[] = [];
  for (let node = texts.nextNode(); node; node = texts.nextNode())
    if (node.nodeValue) starts.push(node.nodeValue);
  expect(starts.filter((text) => /^(?:[\u{DC00}-\u{DFFF}]|\u0301)/u.test(text))).toEqual([]);
});

it("breaks a piece longer than its line rather than spill", async () => {
  // Given: 64 characters before the "@", the most RFC 5321 allows (section
  // 4.5.3.1.1).
  const email = `ana-${"b".repeat(60)}@example.org`;
  const { container } = await render(<Address email={email} />);

  // When
  container.style.width = "160px";

  // Then
  expect(container.scrollWidth).toBeLessThanOrEqual(container.clientWidth);
});

it("wraps the rest of an address that holds a character wider than its line", async () => {
  // Given: 19 Korean consonants in a row, which are drawn as one character.
  const wide = "\u1100".repeat(19);
  const { container } = await render(<Address email={`${wide}.maria-lopez-garcia@example.org`} />);

  // When: a line that holds each piece but the wide one.
  container.style.width = "100px";

  // Then
  const { right } = container.getBoundingClientRect();
  const rest = boxesOf(container).slice(wide.length);
  expect(rest.filter((box) => box.right > right)).toEqual([]);
});
