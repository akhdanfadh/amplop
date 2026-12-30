import { describe, expect, it, vi } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render, renderHook } from "vitest-browser-react";
import { GridList, GridListItem } from "@/components/ui/grid-list";
import { fakeClock } from "@/test/clock";
import { twoFrames } from "@/test/wait";
import { useRestIntent } from "./list-state";

describe("useRestIntent", () => {
  it("reads only the row the pointer rests on, after 100 ms", async () => {
    const clock = fakeClock();
    const read = vi.fn<(id: string) => void>();
    const { result } = await renderHook(() => useRestIntent(read));
    result.current.rest("a");
    await clock.advance(50);
    result.current.rest("b");
    await clock.advance(99);
    expect(read).not.toHaveBeenCalled();
    await clock.advance(1);
    expect(read).toHaveBeenCalledExactlyOnceWith("b");
  });

  it("reads nothing once the pointer leaves first", async () => {
    const clock = fakeClock();
    const read = vi.fn<(id: string) => void>();
    const { result } = await renderHook(() => useRestIntent(read));
    result.current.rest("a");
    result.current.leave();
    await clock.advance(200);
    expect(read).not.toHaveBeenCalled();
  });
});

describe("useKeepPlace", () => {
  // The two tests below say what the scroll event useKeepPlace sends is for.
  // Once both fail, that event can go.

  it("is needed as a list that got shorter goes to its new end, by its last scroll event's place", async () => {
    // Given
    const items = Array.from({ length: 50 }, (_, id) => ({ id, name: `Row ${id}` }));
    const listOf = (count: number) => (
      <div className="h-50">
        <GridList aria-label="Rows" items={items.slice(0, count)} rowSize={40}>
          {({ id, name }) => (
            <GridListItem id={id} textValue={name}>
              {name}
            </GridListItem>
          )}
        </GridList>
      </div>
    );
    const { rerender } = await render(listOf(50));
    const list = page.getByRole("grid", { name: "Rows" }).element();
    list.scrollTop = 1800;
    await twoFrames();

    // When
    list.scrollTop = 1000;
    await rerender(listOf(40));

    // Then
    await expect.poll(() => list.scrollHeight).toBe(40 * 40);
    expect(list.scrollTop).toBe(40 * 40 - list.clientHeight);
  });

  it("is needed as a list that takes focus goes back to its last scroll event's place", async () => {
    // Given
    const items = Array.from({ length: 50 }, (_, id) => ({ id, name: `Row ${id}` }));
    await render(
      <div className="h-50">
        <GridList aria-label="Rows" items={items} rowSize={40}>
          {({ id, name }) => (
            <GridListItem id={id} textValue={name}>
              {name}
            </GridListItem>
          )}
        </GridList>
      </div>,
    );
    const list = page.getByRole("grid", { name: "Rows" }).element();
    const first = page.getByRole("row", { name: "Row 0" }).element();
    first.focus();
    first.blur();
    list.scrollTop = 400;
    await twoFrames();

    // When
    list.scrollTop = 300;
    list.focus();

    // Then
    expect(list.scrollTop).toBe(400);
  });
});
