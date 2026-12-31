import type { CSSProperties } from "react";
import { describe, expect, it, onTestFinished } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { boxOf, boxOfWords, stripOf } from "./layout";

/**
 * Where drawTwo draws the box called Other, in CSS pixels: it ends at 200
 * and 140.
 */
const otherSpot = { left: 100, top: 100, width: 100, height: 40 };

/**
 * drawTwo draws a box called One at spot and one called Other at otherSpot,
 * and returns their elements.
 */
async function drawTwo(spot: CSSProperties): Promise<{ one: Element; other: Element }> {
  await render(
    <>
      <p style={{ position: "fixed", ...otherSpot, ...spot }}>One</p>
      <p style={{ position: "fixed", ...otherSpot }}>Other</p>
    </>,
  );
  return { one: page.getByText("One").element(), other: page.getByText("Other").element() };
}

/**
 * drawFrame draws a frame with a border whose document holds a button, and
 * returns the button.
 */
async function drawFrame(): Promise<HTMLElement> {
  const frame = document.createElement("iframe");
  frame.style.cssText = "position: fixed; left: 100px; top: 200px; border: 5px solid";
  frame.srcdoc = `<button style="position: fixed; left: 10px; top: 20px; width: 80px; height: 30px">In the frame</button>`;
  onTestFinished(() => frame.remove());
  const loaded = new Promise((done) => frame.addEventListener("load", done, { once: true }));
  document.body.append(frame);
  await loaded;
  const button = frame.contentDocument?.querySelector("button");
  if (!button) throw new Error("no button");
  return button;
}

/**
 * failureOf returns what check fails with, and undefined when it passes.
 */
function failureOf(check: () => void): string | undefined {
  try {
    check();
  } catch (error) {
    return error instanceof Error ? error.message : String(error);
  }
  return undefined;
}

type Claim = ReturnType<typeof expect<unknown>>;

/**
 * verdictOf returns whether claim holds for place: true where claim passes
 * and its opposite, with `not`, fails, and false the other way round. Where
 * both fail it returns what claim says, and where both pass, "both pass".
 */
function verdictOf(place: unknown, claim: (claimed: Claim) => void): boolean | string {
  const plain = failureOf(() => claim(expect(place)));
  const opposite = failureOf(() => claim(expect(place).not));
  if (plain === undefined) return opposite === undefined ? "both pass" : true;
  return opposite === undefined ? false : plain;
}

describe("toBeBelow", () => {
  it.each([
    { where: "starts where the other ends", top: 140, holds: true },
    { where: "starts half a pixel over the other's end", top: 139.5, holds: true },
    { where: "starts a pixel over the other's end", top: 139, holds: false },
    { where: "is above the other", top: 20, holds: false },
  ])("tells whether a box that $where is below it", async ({ top, holds }) => {
    // Given
    const { one, other } = await drawTwo({ top });

    // Then
    expect(verdictOf(one, (claimed) => claimed.toBeBelow(other))).toBe(holds);
  });
});

describe("toBeLeftOf", () => {
  it.each([
    { where: "ends where the other starts", left: 0, holds: true },
    { where: "ends half a pixel over the other's start", left: 0.5, holds: true },
    { where: "ends a pixel over the other's start", left: 1, holds: false },
    { where: "is right of the other", left: 300, holds: false },
  ])("tells whether a box that $where is left of it", async ({ left, holds }) => {
    // Given
    const { one, other } = await drawTwo({ left });

    // Then
    expect(verdictOf(one, (claimed) => claimed.toBeLeftOf(other))).toBe(holds);
  });
});

describe("toBeInside", () => {
  it.each([
    { where: "fills the other", spot: {}, holds: true },
    { where: "is half a pixel past the other", spot: { left: 99.5 }, holds: true },
    { where: "is a pixel past its left", spot: { left: 99, width: 50 }, holds: false },
    { where: "is a pixel past its top", spot: { top: 99, height: 20 }, holds: false },
    { where: "is a pixel past its right", spot: { left: 151, width: 50 }, holds: false },
    { where: "is a pixel past its bottom", spot: { top: 121, height: 20 }, holds: false },
  ])("tells whether a box that $where is inside it", async ({ spot, holds }) => {
    // Given
    const { one, other } = await drawTwo(spot);

    // Then
    expect(verdictOf(one, (claimed) => claimed.toBeInside(other))).toBe(holds);
  });
});

describe("toLineUpWith", () => {
  it.each([
    { edge: "top", spot: { height: 90 }, off: { top: 101, height: 39 } },
    { edge: "right", spot: { left: 150, width: 50 }, off: { width: 99 } },
    { edge: "bottom", spot: { top: 120, height: 20 }, off: { height: 39 } },
    { edge: "left", spot: { width: 50 }, off: { left: 101, width: 99 } },
    { edge: "middle", spot: { top: 110, height: 20 }, off: { height: 42 } },
    { edge: "centre", spot: { left: 140, width: 20 }, off: { width: 102 } },
  ] as const)("compares the $edge alone", async ({ edge, spot, off }) => {
    // Given: a box that shares this edge with the other, and one a pixel off.
    const { one, other } = await drawTwo(spot);
    const { left, top, width, height } = { ...otherSpot, ...off };
    const pixelOff = new DOMRect(left, top, width, height);

    // Then
    expect(verdictOf(one, (claimed) => claimed.toLineUpWith(other, edge))).toBe(true);
    expect(verdictOf(pixelOff, (claimed) => claimed.toLineUpWith(other, edge))).toBe(false);
  });

  it("takes the middles of an odd and an even height for one", async () => {
    // Given: middles half a pixel apart.
    const { one, other } = await drawTwo({ height: 41 });

    // Then
    expect(verdictOf(one, (claimed) => claimed.toLineUpWith(other, "middle"))).toBe(true);
  });
});

/**
 * The matchers that compare two boxes.
 */
const relations: [string, (claimed: Claim, other: Element | DOMRect) => void][] = [
  ["toBeBelow", (claimed, other) => claimed.toBeBelow(other)],
  ["toBeLeftOf", (claimed, other) => claimed.toBeLeftOf(other)],
  ["toBeInside", (claimed, other) => claimed.toBeInside(other)],
  ["toLineUpWith", (claimed, other) => claimed.toLineUpWith(other, "top")],
];

describe("a relation", () => {
  it.each([
    { what: "an element", as: (element: Element) => element },
    { what: "a locator", as: (element: Element) => page.elementLocator(element) },
    { what: "a box", as: (element: Element) => element.getBoundingClientRect() },
    { what: "a function", as: (element: Element) => () => element.getBoundingClientRect() },
  ])("takes $what on both sides", async ({ as }) => {
    // Given
    const { one, other } = await drawTwo({ top: 140 });

    // Then
    expect(verdictOf(as(one), (claimed) => claimed.toBeBelow(as(other)))).toBe(true);
    expect(verdictOf(as(other), (claimed) => claimed.toBeBelow(as(one)))).toBe(false);
  });

  it("reads a function's box again each time the runner asks", async () => {
    // Given: a box that moves out of the way at the third look.
    const { one } = await drawTwo({ top: 140 });
    let looks = 0;
    const moving = () => new DOMRect(0, 0, 100, ++looks < 3 ? 1000 : 10);

    // When
    await expect.element(page.elementLocator(one)).toBeBelow(moving);

    // Then
    expect(looks).toBe(3);
  });

  it("names both and says where they are as it fails", async () => {
    // Given
    const { one, other } = await drawTwo({ top: 139 });

    // Then
    expect(failureOf(() => expect(one).toBeBelow(other))).toBe(
      `expected <p> "One" to be below <p> "Other" (it starts at 139 px, the other ends at 140 px)`,
    );
    expect(failureOf(() => expect(other).not.toBeInside(other))).toBe(
      `expected <p> "Other" not to be inside <p> "Other" (it is)`,
    );
  });

  it.each([
    [
      "the words that show",
      <p key="one">
        One <span hidden>two</span>
      </p>,
      `<p> "One"`,
    ],
    [
      "its label",
      <p key="one" aria-label="First">
        One
      </p>,
      `<p> "First"`,
    ],
    [
      "the start of long words",
      <p key="one">{"word ".repeat(20)}</p>,
      `<p> "${"word ".repeat(8)}..."`,
    ],
    ["its tag where it has no words", <hr key="one" />, "<hr>"],
  ])("names an element by %s as it fails", async (_, element, name) => {
    // Given
    const { container } = await render(element);
    const [one] = container.children;

    // Then
    expect(failureOf(() => expect(one).not.toLineUpWith(one, "top"))).toContain(
      `expected ${name} not to`,
    );
  });

  it.each(relations)("%s fails for what is not drawn, with not too", async (_, claim) => {
    // Given
    const { one, other } = await drawTwo({ display: "none" });
    const missing = document.querySelector("#nothing");

    // Then
    expect(verdictOf(one, (claimed) => claim(claimed, other))).toContain("is not drawn");
    expect(verdictOf(other, (claimed) => claim(claimed, one))).toContain("is not drawn");
    expect(verdictOf(new DOMRect(), (claimed) => claim(claimed, other))).toContain("is not drawn");
    expect(verdictOf(missing, (claimed) => claim(claimed, other))).toContain(
      "no element to measure",
    );
  });

  it.each(relations)("%s fails for an empty element, with not too", async (_, claim) => {
    // Given
    const { one, other } = await drawTwo({ width: 0, height: 0 });
    one.replaceChildren();

    // Then
    expect(verdictOf(one, (claimed) => claim(claimed, other))).toContain("is not drawn");
    expect(verdictOf(other, (claimed) => claim(claimed, one))).toContain("is not drawn");
  });

  it.each([
    { length: "left", off: { left: Number.NaN } },
    { length: "top", off: { top: Number.NaN } },
    { length: "width", off: { width: Number.NaN } },
    { length: "height", off: { height: Number.NaN } },
  ])("fails for a box whose $length is no number, with not too", async ({ off }) => {
    // Given
    const { one, other } = await drawTwo({});
    const { left, top, width, height } = { ...otherSpot, ...off };
    const unknown = new DOMRect(left, top, width, height);

    // Then
    expect(verdictOf(one, (claimed) => claimed.toBeInside(unknown))).toContain("no number");
    expect(verdictOf(unknown, (claimed) => claimed.toBeInside(other))).toContain("no number");
  });

  it("measures an element in a frame from the window's corner", async () => {
    // When
    const button = await drawFrame();

    // Then: the frame's corner, its border, and the button's own place in it.
    expect(boxOf(button)).toMatchObject({
      left: 100 + 5 + 10,
      top: 200 + 5 + 20,
      width: 80,
      height: 30,
    });
  });
});

describe("boxOfWords", () => {
  it("measures the words alone, between what stands before and after them", async () => {
    // Given
    const icon = { display: "inline-block", width: 20, height: 20 };
    await render(
      <button>
        <i data-testid="before" style={icon} />
        Show more
        <i data-testid="after" style={icon} />
      </button>,
    );

    // When
    const words = boxOfWords("Show more");

    // Then
    expect(words.left).toBeCloseTo(boxOf(page.getByTestId("before")).right);
    expect(words.right).toBeCloseTo(boxOf(page.getByTestId("after")).left);
  });

  it.each([
    [
      "a part stands in a child",
      <p key="one">
        Show <b>more</b>
      </p>,
    ],
    ["the spaces are others", <p key="one">{"Show  more"}</p>],
  ])("fails for words of which %s", async (_, element) => {
    // Given
    await render(element);

    // Then
    expect(failureOf(() => boxOfWords("Show more"))).toBe(
      '<p> "Show more" does not hold "Show more" in one piece, spaces included',
    );
  });

  it("fails for words that are not drawn", async () => {
    // Given
    await render(<p hidden>Show more</p>);

    // Then
    expect(failureOf(() => boxOfWords("Show more"))).toContain("is not drawn");
  });
});

describe("stripOf", () => {
  it.each([
    { where: "beside the other", spot: { left: 400 }, holds: true },
    { where: "a pixel above the other's top", spot: { left: 400, top: 99 }, holds: false },
    { where: "a pixel below the other's bottom", spot: { left: 400, top: 101 }, holds: false },
  ])("tells whether a box $where is in its strip", async ({ spot, holds }) => {
    // Given
    const { one, other } = await drawTwo(spot);

    // Then
    expect(verdictOf(one, (claimed) => claimed.toBeInside(stripOf(other)))).toBe(holds);
  });
});

/**
 * drawText draws a line of words wider than 100 px in a box with style, and
 * returns the box.
 */
async function drawText(style: CSSProperties): Promise<Element> {
  await render(<p style={{ whiteSpace: "nowrap", ...style }}>Words that are wider than that</p>);
  return page.getByText("Words that are wider than that").element();
}

describe("toBeCutOff", () => {
  it.each([
    { text: "fits", style: { width: 600, overflow: "hidden" }, cut: false },
    { text: "fits in a box that cuts nothing", style: { width: 600 }, cut: false },
    { text: "is cut", style: { width: 100, overflow: "hidden" }, cut: true },
    { text: "is clipped", style: { width: 100, overflow: "clip" }, cut: true },
    { text: "is squeezed to nothing", style: { width: 0, overflow: "hidden" }, cut: true },
    {
      text: "is cut at its left, as right to left text is,",
      style: { width: 100, overflow: "hidden", direction: "rtl" } as const,
      cut: true,
    },
  ])("tells whether text that $text is cut off", async ({ style, cut }) => {
    // Given
    const box = await drawText(style);

    // Then
    expect(verdictOf(box, (claimed) => claimed.toBeCutOff())).toBe(cut);
  });

  it.each([
    { direction: "ltr", side: "right" },
    { direction: "rtl", side: "left" },
  ] as const)(
    "sees text cut at its $side by a part of a pixel, inside its padding and border",
    async ({ direction }) => {
      // Given: a box as wide as its text.
      const box = await drawText({
        boxSizing: "border-box",
        width: "max-content",
        overflow: "hidden",
        padding: "0 10px",
        border: "3px solid",
        direction,
      });
      expect(verdictOf(box, (claimed) => claimed.toBeCutOff())).toBe(false);
      if (!(box instanceof HTMLElement)) throw new Error("no box");

      // When
      box.style.width = `${box.getBoundingClientRect().width - 0.1}px`;

      // Then
      expect(verdictOf(box, (claimed) => claimed.toBeCutOff())).toBe(true);
    },
  );

  it("sees that words fit in a box whose width is no whole pixel", async () => {
    // Given: 100.4 px of words between two paddings of 100 px.
    await render(
      <p
        data-testid="box"
        style={{ boxSizing: "border-box", width: 300.4, padding: "0 100px", overflow: "hidden" }}
      >
        <span style={{ display: "inline-block", width: 100.4 }}>Words</span>
      </p>,
    );

    // Then
    expect(verdictOf(page.getByTestId("box"), (claimed) => claimed.toBeCutOff())).toBe(false);
  });

  it("sees words cut after an indent, though they are narrower than the box", async () => {
    // Given
    const box = await drawText({ width: 300, overflow: "hidden" });
    expect(verdictOf(box, (claimed) => claimed.toBeCutOff())).toBe(false);
    if (!(box instanceof HTMLElement)) throw new Error("no box");

    // When
    box.style.textIndent = "200px";

    // Then
    expect(verdictOf(box, (claimed) => claimed.toBeCutOff())).toBe(true);
  });

  it.each([
    { sizing: "border-box", scale: "0.95" },
    { sizing: "content-box", scale: "0.95" },
  ] as const)("sees that text fits in a $sizing drawn at $scale", async ({ sizing, scale }) => {
    // Given: a box as wide as its text, as a menu that is still opening is.
    const box = await drawText({
      width: "max-content",
      overflow: "hidden",
      padding: "0 20px",
      border: "3px solid",
      boxSizing: sizing,
      scale,
    });

    // Then
    expect(verdictOf(box, (claimed) => claimed.toBeCutOff())).toBe(false);
  });

  it.each([
    { text: "fits", width: 300, cut: false },
    { text: "does not fit", width: 40, cut: true },
  ])("tells whether text that $text in a frame's element is cut off", async ({ width, cut }) => {
    // Given
    const button = await drawFrame();
    button.style.cssText += `; width: ${width}px; overflow: hidden; white-space: nowrap; text-align: left`;

    // Then
    expect(verdictOf(button, (claimed) => claimed.toBeCutOff())).toBe(cut);
  });

  it.each([
    { field: "an input", element: <input aria-label="Field" defaultValue="Ana" /> },
    { field: "a text area", element: <textarea aria-label="Field" defaultValue="Ana" /> },
    {
      field: "a select",
      element: (
        <select aria-label="Field">
          <option>Ana</option>
        </select>
      ),
    },
  ])("fails for $field, with not too", async ({ element }) => {
    // Given
    await render(element);

    // Then
    expect(verdictOf(page.getByLabelText("Field"), (claimed) => claimed.toBeCutOff())).toContain(
      "is a field",
    );
  });

  it("fails for an element without words, with not too", async () => {
    // Given
    const box = await drawText({ width: 100, overflow: "hidden", height: 20 });
    box.replaceChildren();

    // Then
    expect(verdictOf(box, (claimed) => claimed.toBeCutOff())).toContain("has no words");
  });

  it.each([
    { text: "spills out", style: { width: 100 }, why: "is not cut off, but its text" },
    { text: "scrolls", style: { width: 100, overflow: "auto" }, why: "is not cut off, but" },
    { text: "is in no box", style: { display: "inline" }, why: "no box of its own" },
    { text: "is not drawn", style: { display: "none" }, why: "is not drawn" },
  ])("fails for text that $text, with not too", async ({ style, why }) => {
    // Given
    const box = await drawText(style);

    // Then
    expect(verdictOf(box, (claimed) => claimed.toBeCutOff())).toContain(why);
  });
});

/**
 * drawSvgText draws a word in an SVG, and returns its element.
 */
async function drawSvgText(): Promise<Element> {
  await render(
    <svg>
      <text y={20}>Word</text>
    </svg>,
  );
  return page.getByText("Word").element();
}

describe("an SVG's text", () => {
  it.each<[string, (claimed: Claim) => void]>([
    ["toBeCutOff", (claimed) => claimed.toBeCutOff()],
    ["toScrollSideways", (claimed) => claimed.toScrollSideways()],
  ])("fails %s, with not too", async (_, claim) => {
    // Given
    const text = await drawSvgText();

    // Then
    expect(verdictOf(text, claim)).toContain("no box of its own");
  });
});

describe("toScrollSideways", () => {
  it.each([
    { content: "fits", style: { width: 600, overflow: "auto" }, scrolls: false },
    { content: "fits in a box that can't scroll", style: { width: 600 }, scrolls: false },
    { content: "is wider", style: { width: 100, overflow: "auto" }, scrolls: true },
    { content: "is squeezed to nothing", style: { width: 0, overflow: "auto" }, scrolls: true },
  ])("tells whether a box whose content $content scrolls", async ({ style, scrolls }) => {
    // Given
    const box = await drawText(style);

    // Then
    expect(verdictOf(box, (claimed) => claimed.toScrollSideways())).toBe(scrolls);
  });

  it("tells whether the page scrolls, whose root needs no overflow of its own", async () => {
    // Given
    const box = await drawText({ width: 100 });
    expect(verdictOf(document.documentElement, (claimed) => claimed.toScrollSideways())).toBe(
      false,
    );
    if (!(box instanceof HTMLElement)) throw new Error("no box");

    // When
    box.style.width = "5000px";

    // Then
    expect(verdictOf(document.documentElement, (claimed) => claimed.toScrollSideways())).toBe(true);
  });

  it.each([
    { content: "spills out", style: { width: 100 }, why: "can't scroll, but its content" },
    { content: "is cut", style: { width: 100, overflow: "hidden" }, why: "can't scroll, but" },
    {
      content: "is squeezed to nothing and cut",
      style: { width: 0, overflow: "hidden" },
      why: "can't scroll, but",
    },
    { content: "is in no box", style: { display: "inline" }, why: "no box of its own" },
    { content: "is not drawn", style: { display: "none" }, why: "is not drawn" },
  ])("fails for a box whose content $content, with not too", async ({ style, why }) => {
    // Given
    const box = await drawText(style);

    // Then
    expect(verdictOf(box, (claimed) => claimed.toScrollSideways())).toContain(why);
  });
});

describe("toBeCovered", () => {
  it.each([
    { what: "nothing over it", over: { left: 300 }, covered: false },
    { what: "another box over its middle", over: {}, covered: true },
    { what: "another box over its edge alone", over: { left: 160 }, covered: false },
  ])("tells whether a box with $what is covered", async ({ over, covered }) => {
    // Given
    await render(
      <>
        <p style={{ position: "fixed", ...otherSpot }}>
          <span>Its own words</span>
        </p>
        <p style={{ position: "fixed", ...otherSpot, ...over }}>Over it</p>
      </>,
    );
    const box = page.getByText("Its own words").element().parentElement;

    // Then
    expect(verdictOf(box, (claimed) => claimed.toBeCovered())).toBe(covered);
  });

  it.each([
    { what: "a box that lets presses through", style: { pointerEvents: "none" }, inert: false },
    { what: "a hidden box", style: { visibility: "hidden" }, inert: false },
    { what: "a box in an inert one", style: {}, inert: true },
  ] as const)("fails for $what, with not too", async ({ style, inert }) => {
    // Given: nothing over it.
    await render(
      <section inert={inert}>
        <p style={{ position: "fixed", ...otherSpot, ...style }}>One</p>
      </section>,
    );
    const box = page.getByText("One");

    // Then
    expect(verdictOf(box, (claimed) => claimed.toBeCovered())).toContain("takes no press");
  });

  it("fails for a box whose middle is out of the window, with not too", async () => {
    // Given
    const { one } = await drawTwo({ left: -80 });

    // Then
    expect(verdictOf(one, (claimed) => claimed.toBeCovered())).toContain("is out of the window");
  });

  it("fails for what is in a frame, with not too", async () => {
    // Given
    const button = await drawFrame();

    // Then
    expect(verdictOf(button, (claimed) => claimed.toBeCovered())).toContain("is in a frame");
  });
});

describe("toContainFocus", () => {
  it.each([
    { where: "in it", focused: "Inside", contains: true },
    { where: "on itself", focused: "Box", contains: true },
    { where: "elsewhere", focused: "Outside", contains: false },
  ])("tells whether a box has focus $where", async ({ focused, contains }) => {
    // Given
    await render(
      <>
        <section tabIndex={-1} aria-label="Box">
          <button>Inside</button>
        </section>
        <button>Outside</button>
      </>,
    );
    const box = page.getByRole("region", { name: "Box" });
    const target = focused === "Box" ? box : page.getByRole("button", { name: focused });

    // When
    target.element().focus();

    // Then
    expect(verdictOf(box, (claimed) => claimed.toContainFocus())).toBe(contains);
  });

  it("fails for what is in a frame, with not too", async () => {
    // Given
    const button = await drawFrame();

    // When
    button.focus();

    // Then
    expect(verdictOf(button, (claimed) => claimed.toContainFocus())).toContain("is in a frame");
  });
});
