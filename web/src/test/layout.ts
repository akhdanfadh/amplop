import type { MatcherState } from "vite-plus/test";
import { page, type Locator } from "vite-plus/test/browser/context";

/**
 * Place is what a matcher compares by its box: an element, the one element
 * a locator finds, or a box a test made itself, e.g. of one line of text. A
 * matcher that is asked again reads a function's box again.
 */
type Place = Element | Locator | DOMRect | (() => DOMRect);

/**
 * How far apart, in CSS pixels, two edges or middles may be and still count
 * as in one place: the middles of two boxes are half a pixel apart where
 * their heights differ by an odd number.
 */
const slack = 0.5;

/**
 * The smallest length Chromium lays out, in CSS pixels: its LayoutUnit counts
 * in 64ths of one (third_party/blink/renderer/platform/geometry/layout_unit.h).
 */
const layoutUnit = 1 / 64;

/**
 * Edge is a side of a box, the middle between its top and its bottom, or the
 * centre between its left and its right.
 */
type Edge = "top" | "right" | "bottom" | "left" | "middle" | "centre";

/**
 * elementOf returns the element place is or finds, and fails for none, e.g.
 * what a query of the page did not find yet.
 */
function elementOf(place: Element | Locator | null): Element {
  if (!place) throw new Error("there is no element to measure");
  // Not instanceof: an element in a message's frame is another window's.
  return "element" in place ? place.element() : place;
}

/**
 * elementOfPage returns the element place is or finds, and fails for one in a
 * message's frame: the page finds only the frame there.
 */
function elementOfPage(place: Element | Locator | null): Element {
  const element = elementOf(place);
  if (element.ownerDocument !== document)
    throw new Error(`${nameOf(element)} is in a frame, where the page finds only the frame`);
  return element;
}

/**
 * drawnBox returns the box of place in the window of its own document, and
 * fails for what is not drawn, or is empty: a box of no width and no height
 * would lie inside others. It also fails for a box a test made of a length
 * that is no number, e.g. a line height of "normal": every comparison with NaN
 * is false, so a matcher would answer from none.
 */
function drawnBox(place: Element | DOMRect): DOMRect {
  const box = place instanceof DOMRect ? place : place.getBoundingClientRect();
  // left is NaN where the width is too, and top where the height is (Geometry
  // Interfaces Module Level 1, section 3, "NaN-safe minimum").
  if (Number.isNaN(box.left + box.top))
    throw new Error(`${nameOf(place)} has a length that is no number`);
  if (box.width === 0 && box.height === 0) throw new Error(`${nameOf(place)} is not drawn`);
  return box;
}

/**
 * theWindow returns the window's own box, which holds what a member sees.
 */
export function theWindow(): DOMRect {
  return new DOMRect(0, 0, innerWidth, innerHeight);
}

/**
 * boxOf returns where place is drawn in the window, one in a frame included,
 * and fails for what is not drawn. What is hidden but keeps its place has a
 * box, so a test that needs it seen also asks toBeVisible.
 */
export function boxOf(place: Place): DOMRect {
  if (typeof place === "function") return boxOf(place());
  if (place instanceof DOMRect) return drawnBox(place);
  const element = elementOf(place);
  const box = drawnBox(element);
  const frame = [...document.querySelectorAll("iframe")].find(
    (one) => one.contentDocument === element.ownerDocument,
  );
  if (!frame) return box;
  // A box in a frame counts from the frame's corner, inside its border.
  const { left, top } = boxOf(frame);
  return new DOMRect(
    left + frame.clientLeft + box.left,
    top + frame.clientTop + box.top,
    box.width,
    box.height,
  );
}

/**
 * boxOfWords returns the box of the text alone, without what stands before
 * or after it in the same element, e.g. an icon. It fails for text that is
 * not drawn, and for text that is not one piece, e.g. with a part of it in a
 * child, in bold.
 */
export function boxOfWords(text: string): DOMRect {
  const element = page.getByText(text, { exact: true }).element();
  const words = [...element.childNodes].find((node) => node.textContent === text);
  if (!words)
    throw new Error(
      `${nameOf(element)} does not hold ${JSON.stringify(text)} in one piece, spaces included`,
    );
  const range = document.createRange();
  range.selectNode(words);
  return boxOf(range.getBoundingClientRect());
}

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
 * boxesOf returns the box of each character of element's text, in order. A
 * character that is not drawn, e.g. a space at a line's end, has an empty box.
 * It sees no text in a message's frame.
 */
export function boxesOf(element: Element): DOMRect[] {
  const boxes: DOMRect[] = [];
  const texts = document.createTreeWalker(element, NodeFilter.SHOW_TEXT);
  for (let node = texts.nextNode(); node; node = texts.nextNode())
    if (node instanceof Text)
      for (let index = 0; index < node.length; index++) boxes.push(boxAt(node, index));
  return boxes;
}

/**
 * stripOf returns the strip across the window as high as place, for a test that
 * another element is in the same row, e.g. a label and the link at its end:
 * `expect(label).toBeInside(() => stripOf(link))`.
 *
 * DESIGN: not that their middles line up: what stands on the text's baseline
 * is placed by the font, and each system rounds that its own way.
 */
export function stripOf(place: Place): DOMRect {
  const { top, height } = boxOf(place);
  return new DOMRect(0, top, innerWidth, height);
}

/**
 * nameOf returns place as a failure names it: its opening tag's name, and
 * the start of its label, or of its words where it has none.
 */
function nameOf(place: Place): string {
  if (place instanceof DOMRect || typeof place === "function") return "the box";
  const element = elementOf(place);
  // innerText is what shows: the page's own textContent starts with its script.
  const text = element instanceof HTMLElement ? element.innerText : element.textContent;
  const words = (element.getAttribute("aria-label") ?? text).replaceAll(/\s+/g, " ").trim();
  const said = words.length > 40 ? `${words.slice(0, 40)}...` : words;
  return `<${element.tagName.toLowerCase()}>${said && ` "${said}"`}`;
}

/**
 * px returns length as a failure prints it, to a tenth of a pixel.
 */
function px(length: number): string {
  return `${Math.round(length * 10) / 10} px`;
}

/**
 * expected returns what a matcher answers: whether it passed, and the
 * sentence it fails with.
 */
function expected(state: MatcherState, pass: boolean, place: Place, claim: string, found: string) {
  return {
    pass,
    message: () => `expected ${nameOf(place)} ${state.isNot ? "not " : ""}${claim} (${found})`,
  };
}

/**
 * expectBlock fails for an element that has no box to cut or scroll its
 * text: an inline one, or an SVG's text, whose box is its words'.
 */
function expectBlock(element: Element): void {
  const { display, width } = getComputedStyle(element);
  if (display === "inline" || width === "auto")
    throw new Error(`${nameOf(element)} has no box of its own that cuts or scrolls its text`);
}

/**
 * textAndRoom returns where element's text is drawn, and the room for it
 * inside element's padding, from left to right.
 *
 * DESIGN: not scrollWidth and clientWidth, which are whole pixels: text cut
 * by less than half of one has the two equal.
 */
function textAndRoom(element: Element): { text: DOMRect; room: { left: number; right: number } } {
  // As the text's: in a frame, both count from the frame's corner.
  const box = drawnBox(element);
  expectBlock(element);
  if (element.matches("input, textarea, select"))
    throw new Error(`${nameOf(element)} is a field, whose words no range measures`);
  const words = document.createRange();
  words.selectNodeContents(element);
  const text = words.getBoundingClientRect();
  if (text.width === 0) throw new Error(`${nameOf(element)} has no words to cut off`);
  const style = getComputedStyle(element);
  const [left, right] = [
    Number.parseFloat(style.paddingLeft) + Number.parseFloat(style.borderLeftWidth),
    Number.parseFloat(style.paddingRight) + Number.parseFloat(style.borderRightWidth),
  ];
  // The style's lengths are those before a transform, and the boxes those
  // drawn, e.g. at 95% while a menu opens. offsetWidth is in whole pixels.
  const inner = style.boxSizing === "content-box" ? left + right : 0;
  const laidOut = Number.parseFloat(style.width) + inner;
  // Text squeezed to nothing has no width to scale by: 0 / 0 is NaN.
  const scale = laidOut > 0 ? box.width / laidOut : 1;
  return {
    text,
    room: { left: box.left + left * scale, right: box.right - right * scale },
  };
}

/**
 * layoutMatchers are the kit's own matchers, which browser-setup.ts adds to
 * expect: where things are drawn, and what has focus.
 *
 * Under `expect.element` or `expect.poll` a matcher is asked again until it
 * holds, so one with `not` can pass at its first look, before what would make
 * it fail is there: first wait for that, e.g. for the toast that could cover
 * a button.
 *
 * toBeCutOff looks sideways only, so it does not see lines that `line-clamp`
 * leaves out, and at the element's own box alone: where that can grow with its
 * text, also ask toBeInside of what is around it. Ask it of the element that
 * holds the words: all text inside counts, a screen reader's `sr-only` too.
 *
 * toBeCovered asks what a press at the middle lands on, so it does not see a
 * cover over another part, or one that takes no press.
 *
 * DESIGN: what can't be measured, or is in neither state a matcher tells
 * apart, throws, which fails the matcher with `not` too.
 */
export const layoutMatchers = {
  toBeBelow(this: MatcherState, place: Place, other: Place) {
    const [{ top }, { bottom }] = [boxOf(place), boxOf(other)];
    const found = `it starts at ${px(top)}, the other ends at ${px(bottom)}`;
    return expected(this, top >= bottom - slack, place, `to be below ${nameOf(other)}`, found);
  },
  toBeLeftOf(this: MatcherState, place: Place, other: Place) {
    const [{ right }, { left }] = [boxOf(place), boxOf(other)];
    const found = `it ends at ${px(right)}, the other starts at ${px(left)}`;
    return expected(this, right <= left + slack, place, `to be left of ${nameOf(other)}`, found);
  },
  toBeInside(this: MatcherState, place: Place, other: Place) {
    const [box, around] = [boxOf(place), boxOf(other)];
    const past = {
      left: around.left - box.left,
      top: around.top - box.top,
      right: box.right - around.right,
      bottom: box.bottom - around.bottom,
    };
    const out = Object.entries(past).filter(([, by]) => by > slack);
    const found = out.map(([side, by]) => `${px(by)} past its ${side}`).join(", ") || "it is";
    return expected(this, out.length === 0, place, `to be inside ${nameOf(other)}`, found);
  },
  toLineUpWith(this: MatcherState, place: Place, other: Place, edge: Edge) {
    const [own, theirs] = [boxOf(place), boxOf(other)].map((box) => {
      if (edge === "middle") return (box.top + box.bottom) / 2;
      return edge === "centre" ? (box.left + box.right) / 2 : box[edge];
    });
    const found = `its ${edge} is at ${px(own)}, the other's at ${px(theirs)}`;
    const claim = `to line up with the ${edge} of ${nameOf(other)}`;
    return expected(this, Math.abs(own - theirs) <= slack, place, claim, found);
  },
  toBeCutOff(this: MatcherState, place: Element | Locator) {
    const element = elementOf(place);
    const { text, room } = textAndRoom(element);
    const { overflowX } = getComputedStyle(element);
    const past = Math.max(room.left - text.left, text.right - room.right);
    const [from, to] = [text, room].map(
      ({ left, right }) => `${left.toFixed(2)} to ${right.toFixed(2)} px`,
    );
    const found = `text from ${from} in a room from ${to}, overflow ${overflowX}`;
    const over = past > layoutUnit;
    if (over && overflowX !== "hidden" && overflowX !== "clip")
      throw new Error(`${nameOf(element)} is not cut off, but its text does not fit (${found})`);
    return expected(this, over, element, "to be cut off", found);
  },
  toScrollSideways(this: MatcherState, place: Element | Locator) {
    const element = elementOf(place);
    const { scrollWidth, clientWidth } = element;
    const { overflowX } = getComputedStyle(element);
    const found = `content ${scrollWidth} px wide in a box of ${clientWidth} px, overflow ${overflowX}`;
    // What is not drawn fails here: its two widths are both zero, as if the
    // content fit.
    boxOf(element);
    expectBlock(element);
    const over = scrollWidth > clientWidth;
    const root = element === element.ownerDocument.documentElement;
    const scrolls =
      overflowX === "auto" || overflowX === "scroll" || (root && overflowX === "visible");
    if (over && !scrolls)
      throw new Error(`${nameOf(element)} can't scroll, but its content does not fit (${found})`);
    return expected(this, over, element, "to scroll sideways", found);
  },
  toBeCovered(this: MatcherState, place: Element | Locator) {
    const element = elementOfPage(place);
    const { pointerEvents, visibility } = getComputedStyle(element);
    if (pointerEvents === "none" || visibility !== "visible" || element.closest("[inert]"))
      throw new Error(`${nameOf(element)} takes no press, so none tells what covers it`);
    const { left, right, top, bottom } = boxOf(element);
    const front = document.elementFromPoint((left + right) / 2, (top + bottom) / 2);
    if (!front) throw new Error(`the middle of ${nameOf(element)} is out of the window`);
    return expected(
      this,
      !element.contains(front),
      element,
      "to be covered",
      `at its middle is ${nameOf(front)}`,
    );
  },
  toContainFocus(this: MatcherState, place: Element | Locator) {
    const element = elementOfPage(place);
    const focused = elementOf(document.activeElement);
    const found = `focus is on ${nameOf(focused)}`;
    return expected(this, element.contains(focused), element, "to contain focus", found);
  },
};

declare module "vite-plus/test" {
  interface Matchers<R, T> {
    toBeBelow(other: Place): R;
    toBeLeftOf(other: Place): R;
    toBeInside(other: Place): R;
    toLineUpWith(other: Place, edge: Edge): R;
    toBeCutOff(): R;
    toScrollSideways(): R;
    toBeCovered(): R;
    toContainFocus(): R;
  }
}
