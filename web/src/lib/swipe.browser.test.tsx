import { useState } from "react";
import { flushSync } from "react-dom";
import { Button, GridList, GridListItem, Link, Menu, MenuItem } from "react-aria-components";
import { afterEach, beforeEach, describe, expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { fakeClock } from "@/test/clock";
import { fingerEvent, tap } from "@/test/press";
import { dropSwipes } from "./swipe";

/**
 * Row is a button as wide as a list's row, which counts its presses, and a
 * checkbox beside it.
 */
function Row() {
  const [presses, setPresses] = useState(0);
  return (
    <>
      <Button style={{ width: 300, height: 60 }} onPress={() => setPresses((n) => n + 1)}>
        Row
      </Button>
      <input type="checkbox" aria-label="Unread" />
      <output>{`${presses} pressed`}</output>
    </>
  );
}

/**
 * finger sends one event of a finger, x px to the right of where a press on the
 * row begins and y px below it, to the row, or to on. The second finger is not
 * the primary one.
 */
function finger(
  type: Parameters<typeof fingerEvent>[0],
  x: number,
  {
    y = 0,
    second = false,
    on = row().element(),
  }: { y?: number; second?: boolean; on?: Element } = {},
): void {
  const box = row().element().getBoundingClientRect();
  const event = fingerEvent(type, box.x + 20 + x, {
    pointerId: second ? 3 : 2,
    isPrimary: !second,
    clientY: box.y + 30 + y,
  });
  flushSync(() => on.dispatchEvent(event));
}

/**
 * swipe puts a finger down on the row and lifts it x px to the right and y px
 * further down, with no click after it, as Safari sends a swipe back.
 */
function swipe(x: number, y = 0): void {
  finger("pointerdown", 0);
  finger("pointerup", x, { y });
}

/**
 * byCode returns a click made by code, as element.click() makes it.
 */
function byCode(): PointerEvent {
  return new PointerEvent("click", { bubbles: true, cancelable: true });
}

const row = () => page.getByRole("button");
const presses = () => page.getByRole("status");

describe("dropSwipes", () => {
  let stop: () => void;
  beforeEach(() => {
    stop = dropSwipes();
  });
  afterEach(() => stop());

  it.each([
    // pressMovePx: 10.
    {
      name: "a finger held still presses, though the browser sends no click",
      x: 10,
      y: 0,
      pressed: 1,
    },
    { name: "a finger that moved on across the control presses nothing", x: 11, y: 0, pressed: 0 },
    {
      name: "a finger that moved at a slant across the control presses nothing",
      x: 8,
      y: 8,
      pressed: 0,
    },
  ])("$name", async ({ x, y, pressed }) => {
    // Given
    const clock = fakeClock();
    await render(<Row />);

    // When
    swipe(x, y);

    // Then: React Aria's own click has come (80 ms, usePress).
    await clock.advance(100);
    expect(presses().element().textContent).toBe(`${pressed} pressed`);
    await expect.element(row()).not.toHaveAttribute("data-pressed");
  });

  it("presses nothing for a finger that moved away and came back", async () => {
    // Given
    const clock = fakeClock();
    await render(<Row />);

    // When
    finger("pointerdown", 0);
    finger("pointermove", 100);
    finger("pointermove", 2);
    finger("pointerup", 2);

    // Then
    await clock.advance(100);
    expect(presses().element().textContent).toBe("0 pressed");
  });

  it.each([
    { name: "a second finger elsewhere does not let a swipe press", moved: 100, pressed: 0 },
    { name: "a second finger elsewhere lets a finger held still press", moved: 0, pressed: 1 },
  ])("$name", async ({ moved, pressed }) => {
    // Given
    const clock = fakeClock();
    await render(<Row />);
    const elsewhere = { second: true, on: presses().element() };

    // When
    finger("pointerdown", 0);
    finger("pointerdown", 100, elsewhere);
    finger("pointermove", 100, elsewhere);
    finger("pointerup", moved);

    // Then
    await clock.advance(100);
    expect(presses().element().textContent).toBe(`${pressed} pressed`);
  });

  it("lets a finger held still press after a swipe", async () => {
    // Given
    const clock = fakeClock();
    await render(<Row />);
    swipe(100);
    await clock.advance(100);

    // When
    swipe(0);

    // Then
    await clock.advance(100);
    expect(presses().element().textContent).toBe("1 pressed");
  });

  it("follows no link a finger moved across", async () => {
    // Given
    const clock = fakeClock();
    await render(<Link href="#swiped">Outbox</Link>);
    const link = page.getByRole("link").element();

    // When
    link.dispatchEvent(fingerEvent("pointerdown", 0));
    link.dispatchEvent(fingerEvent("pointerup", 30));

    // Then
    await clock.advance(100);
    expect(window.location.hash).toBe("");
  });

  it("keeps a button's drifting press half a second after a swipe on a row began", async () => {
    // Given: a row that a long press picks, and a swipe on it that has ended.
    const clock = fakeClock();
    await render(
      <>
        <GridList aria-label="Mail" selectionMode="multiple" onAction={() => undefined}>
          <GridListItem textValue="Subject">Subject</GridListItem>
        </GridList>
        <Button>Save</Button>
      </>,
    );
    const mail = page.getByRole("row", { name: "Subject" }).element();
    const save = page.getByRole("button", { name: "Save" }).element();
    mail.dispatchEvent(fingerEvent("pointerdown", 0));
    mail.dispatchEvent(fingerEvent("pointerup", 30));
    await clock.advance(300);

    // When: the finger is on the button as longPressMs, 500, ends for the row.
    save.dispatchEvent(fingerEvent("pointerdown", 0));
    save.dispatchEvent(fingerEvent("pointermove", 30));
    await clock.advance(300);

    // Then
    expect(save).toHaveAttribute("data-pressed");
  });

  it("lets a tap the browser sends a click for press, though the finger moved", async () => {
    // Given
    await render(<Row />);

    // When: past pressMovePx, and within what Chromium still takes for a tap.
    await tap(row().element(), 12);

    // Then
    await expect.element(presses()).toHaveTextContent("1 pressed");
  });

  it("lets a click made by code press once the browser's own click has come", async () => {
    // Given
    await render(<Row />);
    await tap(row().element(), 12);
    await expect.element(presses()).toHaveTextContent("1 pressed");

    // When
    row().element().dispatchEvent(byCode());

    // Then
    await expect.element(presses()).toHaveTextContent("2 pressed");
  });

  it.each([
    { name: "Enter", key: "Enter" },
    { name: "Space", key: " " },
  ])("lets $name press what a finger slid off before", async ({ key }) => {
    // Given
    await render(<Row />);
    finger("pointerdown", 0);
    finger("pointerup", 400, { on: document.body });

    // When: what React Aria makes of the key in a menu, a key and a click by code.
    document.body.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true }));
    row().element().dispatchEvent(byCode());

    // Then
    await expect.element(presses()).toHaveTextContent("1 pressed");
  });

  it("lets a mouse press what a finger slid off before", async () => {
    // Given
    await render(<Row />);
    finger("pointerdown", 0);
    finger("pointerup", 400, { on: document.body });

    // When: what React Aria makes of a mouse let go over a menu's item, a click
    // by code.
    const mouse = { bubbles: true, pointerId: 1, isPrimary: true, pointerType: "mouse" };
    document.body.dispatchEvent(new PointerEvent("pointerdown", mouse));
    row().element().dispatchEvent(byCode());

    // Then
    await expect.element(presses()).toHaveTextContent("1 pressed");
  });

  it("lets a click the app makes elsewhere count after a swipe", async () => {
    // Given
    await render(<Row />);
    swipe(100);

    // When
    page.getByRole("checkbox").element().dispatchEvent(byCode());

    // Then
    await expect.element(page.getByRole("checkbox")).toBeChecked();
  });

  it.each([
    { name: "a finger on a button", pointerType: "touch", role: "button", label: "Save" },
    { name: "a finger on a row's button", pointerType: "touch", role: "button", label: "Star" },
    {
      name: "a finger on a menu's choice",
      pointerType: "touch",
      role: "menuitemradio",
      label: "Dark",
    },
    { name: "a pen on a row", pointerType: "pen", role: "row", label: "Subject" },
  ])(
    "keeps the slow press of $name that moved for the browser's click",
    async ({ pointerType, role, label }) => {
      // Given: a row that a long press picks.
      const clock = fakeClock();
      await render(
        <>
          <Button>Save</Button>
          <GridList aria-label="Mail" selectionMode="multiple" onAction={() => undefined}>
            <GridListItem textValue="Subject">
              Subject <Button>Star</Button>
            </GridListItem>
          </GridList>
          <Menu aria-label="Theme" selectionMode="single">
            <MenuItem>Dark</MenuItem>
          </Menu>
        </>,
      );
      const pressed = page.getByRole(role, { name: label }).element();

      // When: longer than longPressMs, 500.
      pressed.dispatchEvent(fingerEvent("pointerdown", 0, { pointerType }));
      pressed.dispatchEvent(fingerEvent("pointermove", 30, { pointerType }));
      await clock.advance(600);

      // Then
      expect(pressed).toHaveAttribute("data-pressed");
    },
  );

  it("lets a finger that moved press once it is stopped", async () => {
    // Given
    const clock = fakeClock();
    await render(<Row />);
    stop();

    // When
    swipe(100);

    // Then
    await clock.advance(100);
    expect(presses().element().textContent).toBe("1 pressed");
  });

  it("lets a mouse that moves press, however long it is down", async () => {
    // Given
    const clock = fakeClock();
    await render(<Row />);
    const button = row().element();
    const mouse = { bubbles: true, pointerId: 1, isPrimary: true, pointerType: "mouse" };

    // When
    button.dispatchEvent(new PointerEvent("pointerdown", { ...mouse, clientX: 0 }));
    button.dispatchEvent(new PointerEvent("pointermove", { ...mouse, clientX: 100 }));
    await clock.advance(600);
    button.dispatchEvent(new PointerEvent("pointerup", { ...mouse, clientX: 100 }));
    flushSync(() => button.dispatchEvent(new PointerEvent("click", { ...mouse, detail: 1 })));

    // Then
    expect(presses().element().textContent).toBe("1 pressed");
  });
});
