import { describe, expect, it } from "vite-plus/test";
import { isWhereLeft, keptRow } from "./list-state";

const rows = (ids: string) => ids.split("").map((id) => ({ id }));

describe("keptRow", () => {
  it.each([
    ["nothing changes: it stays", "abcdef", "c"],
    ["one above it leaves: it stays", "acdef", "c"],
    ["it leaves: the next one takes its place", "abdef", "d"],
    ["it and one above it leave: the next one takes its place", "bdef", "d"],
    ["it and the one after it leave: the one after those takes its place", "abef", "e"],
    ["it is back with one above it still gone: it has its place again", "bcdef", "c"],
    ["rows come above it: it stays", "xyabcdef", "c"],
    ["it moves to the top: it stays the one", "cabdef", "c"],
    ["none from it down stays: no row is kept", "ab", undefined],
    ["the list empties: no row is kept", "", undefined],
  ])("%s", (_what, now, stands) => {
    // Given the rows from the first on screen, c, down, and the rows now.
    const from = rows("cdef");

    // When the row to keep first on screen is looked for.
    const index = keptRow(from, rows(now));

    // Then it is the one that stands there, if any.
    expect(index === undefined ? undefined : now[index]).toBe(stands);
  });
});

describe("isWhereLeft", () => {
  it.each([
    [
      "it was not scrolled: yes",
      { scrollTop: 300, scrollHeight: 1000, clientHeight: 400 },
      300,
      true,
    ],
    [
      "the list got shorter, which stopped it at the end: yes",
      { scrollTop: 200, scrollHeight: 600, clientHeight: 400 },
      300,
      true,
    ],
    [
      "the same, the end rounded down: yes",
      { scrollTop: 200.4, scrollHeight: 600, clientHeight: 400 },
      300,
      true,
    ],
    [
      "the same, the end rounded up: yes",
      { scrollTop: 199.6, scrollHeight: 600, clientHeight: 400 },
      300,
      true,
    ],
    [
      "it was scrolled down by 1 px: no",
      { scrollTop: 301, scrollHeight: 1000, clientHeight: 400 },
      300,
      false,
    ],
    [
      "it was scrolled up by 1 px: no",
      { scrollTop: 299, scrollHeight: 1000, clientHeight: 400 },
      300,
      false,
    ],
    [
      "it was scrolled up from the end of a list that got shorter: no",
      { scrollTop: 150, scrollHeight: 600, clientHeight: 400 },
      300,
      false,
    ],
  ])("%s", (_what, box, at, still) => {
    // Given box, a scrolling box's numbers now, and at, its scrollTop as it was
    // left.
    // When it is asked whether the box is where it was left.
    const found = isWhereLeft(box, at);

    // Then only a scroll since makes it another place.
    expect(found).toBe(still);
  });
});
