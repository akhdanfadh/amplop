import { useState } from "react";
import { flushSync } from "react-dom";
import { Button } from "react-aria-components/Button";
import { afterEach, beforeEach, describe, expect, it, onTestFinished } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { fakeClock } from "@/test/clock";
import {
  closesOnOutsidePress,
  dropQuickRepeats,
  dropQuickRepeatsIn,
  shownOnHover,
  takesQuickRepeats,
} from "./quick-repeat";

/**
 * Counter counts its button's presses and draws the button anew after each,
 * so a second press meets another control in the same place.
 */
function Counter({ repeats = false }: { repeats?: boolean }) {
  const [presses, setPresses] = useState(0);
  return (
    <>
      <Button
        key={presses}
        {...(repeats && takesQuickRepeats)}
        onPress={() => setPresses(presses + 1)}
      >
        Archive
      </Button>
      <output>{`${presses} pressed`}</output>
    </>
  );
}

/**
 * Title is a button whose press puts a heading in its place, as a dialog that
 * opens over its button does.
 */
function Title() {
  const [open, setOpen] = useState(false);
  if (open) return <h2 style={{ width: 100, height: 40 }}>Disconnect</h2>;
  return (
    <button type="button" style={{ width: 100, height: 40 }} onClick={() => setOpen(true)}>
      Open
    </button>
  );
}

/**
 * at is where the button's middle is, x px to its right, for a pointer of
 * pointerType.
 */
function at(pointerType: "mouse" | "touch" | "pen", x = 0) {
  const box = page.getByRole("button").element().getBoundingClientRect();
  return {
    bubbles: true,
    cancelable: true,
    clientX: box.x + box.width / 2 + x,
    clientY: box.y + box.height / 2,
    pointerId: 2,
    isPrimary: true,
    pointerType,
  };
}

/**
 * pointerDown puts a pointer down on the button at ms.
 */
function pointerDown(where: ReturnType<typeof at>, ms: number): void {
  const down = new PointerEvent("pointerdown", where);
  Object.defineProperty(down, "timeStamp", { value: ms });
  page.getByRole("button").element().dispatchEvent(down);
}

/**
 * press sends the events of one press of the button, down at ms. count is
 * what the browser counts its click as: 1 for each tap of a double tap on
 * some phones.
 */
function press(where: ReturnType<typeof at>, ms: number, count = 1): void {
  const button = page.getByRole("button").element();
  pointerDown(where, ms);
  button.dispatchEvent(new PointerEvent("pointerup", where));
  button.dispatchEvent(new PointerEvent("click", { ...where, detail: count }));
}

/**
 * clickAlone clicks the button with no press before it.
 */
function clickAlone(): void {
  const click = new PointerEvent("click", { bubbles: true, cancelable: true });
  page.getByRole("button").element().dispatchEvent(click);
}

/**
 * close is what an open overlay does with a click outside it.
 */
function close(event: MouseEvent): void {
  expect(closesOnOutsidePress()).toBe(true);
  event.stopPropagation();
}

/**
 * closeOverlay presses the button at 1000 ms as an open overlay hears it:
 * it asks closesOnOutsidePress, closes, and stops the click.
 */
function closeOverlay(where: ReturnType<typeof at>): void {
  document.addEventListener("click", close, { capture: true, once: true });
  press(where, 1000);
}

/**
 * countDowns counts, from now on, the presses the button hears going down.
 */
function countDowns(): { downs: number } {
  const count = { downs: 0 };
  page
    .getByRole("button")
    .element()
    .addEventListener("pointerdown", () => count.downs++);
  return count;
}

/**
 * ask is what an overlay under the topmost one does with a click outside it.
 */
function ask(): void {
  closesOnOutsidePress();
}

const presses = () => page.getByRole("status");

describe("dropQuickRepeats", () => {
  let stop: () => void;
  beforeEach(() => {
    stop = dropQuickRepeats();
  });
  afterEach(() => stop());

  it("lets a double click press once, whatever the first click drew there", async () => {
    // Given
    const clock = fakeClock();
    await render(<Counter />);

    // When
    await userEvent.dblClick(page.getByRole("button"));

    // Then: nor does React Aria press it later by itself (80 ms, usePress).
    await clock.advance(100);
    expect(presses().element().textContent).toBe("1 pressed");
  });

  it("lets a double click change a native control once", async () => {
    // Given
    await render(<input type="checkbox" aria-label="Unread" />);

    // When
    await userEvent.dblClick(page.getByRole("checkbox"));

    // Then
    await expect.element(page.getByRole("checkbox")).toBeChecked();
  });

  it.each([
    // quick: under 500 ms and under 22 px, half of a control's 44.
    {
      name: "a second tap just within half a second presses nothing",
      type: "touch",
      taps: [[0], [499]],
      pressed: 1,
    },
    {
      name: "a second tap just within half a control presses nothing",
      type: "touch",
      taps: [[0], [300, 21]],
      pressed: 1,
    },
    { name: "a double tap by pen presses once", type: "pen", taps: [[0], [300]], pressed: 1 },
    {
      name: "a third tap half a second after the first counts, however soon after the second",
      type: "touch",
      taps: [[0], [300], [500]],
      pressed: 2,
    },
    { name: "a tap half a second later counts", type: "touch", taps: [[0], [500]], pressed: 2 },
    {
      name: "a tap on the control beside it counts",
      type: "touch",
      taps: [[0], [300, 44]],
      pressed: 2,
    },
    {
      name: "a tap on the next row counts, also where Android counts it as a second one",
      type: "touch",
      taps: [[0], [300, 76, 2]],
      pressed: 2,
    },
    {
      name: "two mouse clicks the browser counts apart both count",
      type: "mouse",
      taps: [[0], [300]],
      pressed: 2,
    },
  ] as const)("$name", async ({ type, taps, pressed }) => {
    // Given
    const clock = fakeClock();
    await render(<Counter />);

    // When
    for (const [ms, x, count] of taps) {
      flushSync(() => press(at(type, x), 1000 + ms, count));
    }

    // Then
    await clock.advance(100);
    expect(presses().element().textContent).toBe(`${pressed} pressed`);
  });

  it("lets a click with no press, e.g. a screen reader's, press right after a tap", async () => {
    // Given
    const clock = fakeClock();
    await render(<Counter />);
    flushSync(() => press(at("touch"), 1000));

    // When
    flushSync(clickAlone);

    // Then
    await clock.advance(100);
    expect(presses().element().textContent).toBe("2 pressed");
  });

  it("lets a click with no press press after a tap and a scroll begun in the same place", async () => {
    // Given
    const clock = fakeClock();
    await render(<Counter />);
    flushSync(() => press(at("touch"), 1000));
    pointerDown(at("touch"), 1300);
    const scroll = new PointerEvent("pointercancel", at("touch"));
    page.getByRole("button").element().dispatchEvent(scroll);

    // When
    flushSync(clickAlone);

    // Then
    await clock.advance(100);
    expect(presses().element().textContent).toBe("2 pressed");
  });

  it.each([
    { key: "Control", held: { ctrlKey: true } },
    { key: "Meta", held: { metaKey: true } },
  ])("holds the second press with $key though the held key repeats between", async (row) => {
    // Given
    await render(<button type="button">Row</button>);
    const withKey = { ...at("mouse"), ...row.held };
    press(withKey, 1000);
    const count = countDowns();

    // When
    const repeated = new KeyboardEvent("keydown", { key: row.key, repeat: true, bubbles: true });
    page.getByRole("button").element().dispatchEvent(repeated);
    press(withKey, 1200, 2);

    // Then
    expect(count.downs).toBe(0);
  });

  it("holds the second press on a button that closed its overlay in a page that is itself in a frame", async () => {
    // Given
    const around = window.frameElement;
    if (!around) throw new Error("the tests run in no frame");
    const style = around.getAttribute("style") ?? "";
    around.setAttribute("style", `${style}; translate: 100px 150px`);
    onTestFinished(() => around.setAttribute("style", style));
    await render(
      <button type="button" aria-haspopup="menu" aria-expanded data-pressed>
        More
      </button>,
    );
    const where = { ...at("mouse"), view: window };
    closeOverlay(where);
    const count = countDowns();

    // When
    press(where, 1200, 2);

    // Then
    expect(count.downs).toBe(0);
  });

  it("lets an overlay close again once a double click is over", async () => {
    // Given
    await render(<Counter />);

    // When
    await userEvent.dblClick(page.getByRole("button"));

    // Then: React Aria asks also when focus leaves the overlay.
    expect(closesOnOutsidePress()).toBe(true);
  });

  it("lets every click of a control marked for quick repeats count", async () => {
    // Given
    await render(<Counter repeats />);

    // When
    await userEvent.dblClick(page.getByRole("button"));

    // Then
    await expect.element(presses()).toHaveTextContent("2 pressed");
  });

  it.each([
    {
      name: "a triple click leaves it closed",
      pointer: "mouse",
      next: [
        [300, 2],
        [600, 3],
      ],
      heard: 0,
    },
    {
      name: "a triple tap leaves it closed",
      pointer: "touch",
      next: [
        [200, 1],
        [400, 1],
      ],
      heard: 0,
    },
    {
      name: "a press half a second later opens it",
      pointer: "mouse",
      next: [[500, 1]],
      heard: 1,
    },
    {
      name: "a third tap half a second after the first opens it",
      pointer: "touch",
      next: [
        [300, 1],
        [500, 1],
      ],
      heard: 1,
    },
  ] as const)(
    "after a press on its button closed an overlay, $name",
    async ({ pointer, next, heard }) => {
      // Given
      await render(
        <button type="button" aria-haspopup="menu" aria-expanded data-pressed>
          More
        </button>,
      );
      const button = page.getByRole("button").element();
      closeOverlay(at(pointer));
      button.removeAttribute("data-pressed");
      const count = countDowns();

      // When
      for (const [ms, clicks] of next) press(at(pointer), 1000 + ms, clicks);

      // Then
      expect(count.downs).toBe(heard);
    },
  );

  it.each([
    { pointer: "mouse", counts: [2, 3] },
    { pointer: "touch", counts: [1, 1] },
  ] as const)(
    "after a press by $pointer elsewhere closed an overlay, a quick second one acts, once",
    async ({ pointer, counts }) => {
      // Given
      const clock = fakeClock();
      await render(<Counter />);
      closeOverlay(at(pointer));

      // When
      flushSync(() => press(at(pointer), 1200, counts[0]));
      flushSync(() => press(at(pointer), 1400, counts[1]));

      // Then
      await clock.advance(100);
      expect(presses().element().textContent).toBe("1 pressed");
    },
  );

  it.each([
    { side: "left of", x: -1, y: 0 },
    { side: "right of", x: 1, y: 0 },
    { side: "above", x: 0, y: -1 },
    { side: "below", x: 0, y: 1 },
  ])("after a press $side its button closed an overlay, the second one acts", async ({ x, y }) => {
    // Given
    await render(
      <button
        type="button"
        aria-haspopup="menu"
        aria-expanded
        data-pressed
        style={{ position: "fixed", left: 100, top: 100 }}
      >
        More
      </button>,
    );
    const box = page.getByRole("button").element().getBoundingClientRect();
    const middle = at("mouse");
    const beside = {
      ...middle,
      clientX: middle.clientX + x * box.width,
      clientY: middle.clientY + y * box.height,
    };
    closeOverlay(beside);
    const count = countDowns();

    // When
    press(beside, 1200, 2);

    // Then
    expect(count.downs).toBe(1);
  });

  it("lets a quick press act on the control beside the button that closed an overlay", async () => {
    // Given
    let downs = 0;
    await render(
      <>
        <button type="button" aria-haspopup="menu" aria-expanded data-pressed>
          More
        </button>
        <a href="/" onPointerDown={() => downs++}>
          Beside
        </a>
      </>,
    );
    closeOverlay(at("mouse"));

    // When
    const beside = new PointerEvent("pointerdown", at("mouse", 12));
    Object.defineProperty(beside, "timeStamp", { value: 1200 });
    flushSync(() => page.getByRole("link").element().dispatchEvent(beside));

    // Then
    expect(downs).toBe(1);
  });

  it("lets the second press act after a press on a button that folds the page closed an overlay", async () => {
    // Given
    const clock = fakeClock();
    let folds = 0;
    await render(
      <button type="button" aria-expanded onClick={() => folds++}>
        Work
      </button>,
    );
    closeOverlay(at("mouse"));

    // When
    press(at("mouse"), 1200, 2);

    // Then
    await clock.advance(100);
    expect(folds).toBe(1);
  });

  it("lets a double click on a menu's item act once, though focus leaves the menu between", async () => {
    // Given
    const clock = fakeClock();
    await render(<Counter />);

    // When: React Aria asks as focus leaves too.
    flushSync(() => press(at("mouse"), 1000, 1));
    closesOnOutsidePress();
    flushSync(() => press(at("mouse"), 1200, 2));

    // Then
    await clock.advance(100);
    expect(presses().element().textContent).toBe("1 pressed");
  });

  it("forgets the press that closed an overlay once stopped", async () => {
    // Given
    await render(
      <button type="button" aria-haspopup="menu" aria-expanded data-pressed>
        More
      </button>,
    );
    closeOverlay(at("mouse"));
    const count = countDowns();

    // When
    stop();
    stop = dropQuickRepeats();
    pointerDown(at("mouse"), 1200);

    // Then
    expect(count.downs).toBe(1);
  });

  it.each([
    { pointer: "mouse", count: 2 },
    { pointer: "touch", count: 1 },
  ] as const)(
    "lets a double press by $pointer act once above an open overlay, which is asked too",
    async ({ pointer, count }) => {
      // Given: a dialog's button, over a drawer that stays open.
      const clock = fakeClock();
      await render(<Counter />);
      document.addEventListener("click", ask, true);
      onTestFinished(() => document.removeEventListener("click", ask, true));

      // When
      flushSync(() => press(at(pointer), 1000));
      flushSync(() => press(at(pointer), 1200, count));

      // Then
      await clock.advance(100);
      expect(presses().element().textContent).toBe("1 pressed");
    },
  );

  it("lets the second click of one that closed an overlay press nothing the first could not see", async () => {
    // Given
    const clock = fakeClock();
    let archived = 0;
    await render(
      <div {...shownOnHover}>
        <Button onPress={() => archived++}>Archive</Button>
      </div>,
    );
    closeOverlay(at("mouse"));

    // When
    press(at("mouse"), 1200, 2);

    // Then
    await clock.advance(100);
    expect(archived).toBe(0);
  });

  it("lets a click of its own press a control shown on hover after one that closed an overlay", async () => {
    // Given
    const clock = fakeClock();
    let archived = 0;
    await render(
      <div {...shownOnHover}>
        <Button onPress={() => archived++}>Archive</Button>
      </div>,
    );
    closeOverlay(at("mouse"));

    // When
    press(at("mouse"), 1700, 1);

    // Then
    await clock.advance(100);
    expect(archived).toBe(1);
  });

  it("lets a double click select no word that its first click put there", async () => {
    // Given
    await render(<Title />);

    // When
    await userEvent.dblClick(page.getByRole("button"), { position: { x: 20, y: 10 } });

    // Then
    await expect.element(page.getByRole("heading")).toBeVisible();
    expect(getSelection()?.toString()).toBe("");
  });

  it.each([
    {
      name: "a quick tap on the next control, which Android counts as a second one",
      closes: false,
    },
    { name: "the second click of one that closed an overlay", closes: true },
  ])("lets $name focus a field", async ({ closes }) => {
    // Given
    await render(
      <>
        <button type="button">Open</button>
        <input aria-label="To" />
      </>,
    );
    const where = at(closes ? "mouse" : "touch");
    if (closes) closeOverlay(where);
    else press(where, 1000);

    // When
    pointerDown(where, 1200);
    const down = new MouseEvent("mousedown", { bubbles: true, cancelable: true, detail: 2 });
    page.getByRole("textbox").element().dispatchEvent(down);

    // Then: a browser moves focus unless the press is prevented.
    expect(down.defaultPrevented).toBe(false);
  });

  it("lets a double click on text select its word", async () => {
    // Given
    await render(<p>Disconnect</p>);

    // When
    await userEvent.dblClick(page.getByText("Disconnect"), { position: { x: 20, y: 10 } });

    // Then
    expect(getSelection()?.toString()).toBe("Disconnect");
  });

  it.each<{
    name: string;
    type: "mouse" | "touch";
    ms: number;
    count: number;
    x?: number;
    marks?: Record<string, string>;
    opens: boolean;
  }>([
    {
      name: "the second click of a double click opens no link in a frame",
      type: "mouse",
      ms: 200,
      count: 2,
      opens: false,
    },
    {
      name: "a link in a frame can't mark itself to take the second click",
      type: "mouse",
      ms: 200,
      count: 2,
      marks: takesQuickRepeats,
      opens: false,
    },
    {
      name: "a click of its own opens a link in a frame",
      type: "mouse",
      ms: 200,
      count: 1,
      opens: true,
    },
    {
      name: "the second tap of a double tap opens no link in a frame",
      type: "touch",
      ms: 200,
      count: 1,
      opens: false,
    },
    {
      name: "a tap well after the first opens a link in a frame",
      type: "touch",
      ms: 600,
      count: 1,
      opens: true,
    },
    {
      name: "a tap beside the first opens a link in a frame",
      type: "touch",
      ms: 200,
      count: 1,
      x: 22,
      opens: true,
    },
  ])("$name", async ({ type, ms, count, x = 0, marks = {}, opens }) => {
    // Given: a frame whose link comes up where the button was pressed, made
    // after the machine slept, which moves its origin from the page's.
    await render(
      <>
        <button type="button">Open</button>
        <iframe
          title="Message"
          sandbox="allow-same-origin"
          style={{ position: "fixed", left: 30, top: 40 }}
        />
      </>,
    );
    const frame = document.querySelector("iframe");
    const inside = frame?.contentDocument;
    if (!frame || !inside?.defaultView) throw new Error("no frame");
    const link = inside.createElement("a");
    for (const [name, value] of Object.entries(marks)) link.setAttribute(name, value);
    inside.body.append(link);
    const clock = inside.defaultView.performance;
    const slept = 8 * 60 * 60 * 1000;
    Object.defineProperty(clock, "timeOrigin", { value: clock.timeOrigin + slept });
    const stopInside = dropQuickRepeatsIn(inside);
    onTestFinished(stopInside);
    press(at(type), 1000);

    // When
    const box = frame.getBoundingClientRect();
    const where = at(type, x);
    const init = {
      ...where,
      clientX: where.clientX - box.x,
      clientY: where.clientY - box.y,
      view: inside.defaultView,
    };
    const down = new PointerEvent("pointerdown", init);
    const later = performance.now() - clock.now();
    Object.defineProperty(down, "timeStamp", { value: 1000 + ms - later });
    link.dispatchEvent(down);
    const click = new PointerEvent("click", { ...init, detail: count });
    link.dispatchEvent(click);

    // Then
    expect(click.defaultPrevented).toBe(!opens);
  });

  it("leaves the keyboard's presses alone", async () => {
    // Given
    let stars = 0;
    await render(<Button onPress={() => stars++}>Star</Button>);
    page.getByRole("button").element().focus();

    // When
    await userEvent.keyboard("{Enter}{Enter}");

    // Then
    expect(stars).toBe(2);
  });
});
