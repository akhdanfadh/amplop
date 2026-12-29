import { describe, expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render, renderHook } from "vitest-browser-react";
import { twoFrames } from "@/test/wait";
import { useScrolls } from "./use-scrolls";

/**
 * Box is a box height px high that holds rows of rowHeight px each, and says
 * whether it scrolls. shown takes the box away and leaves the words.
 */
function Box({
  rows,
  height = 100,
  rowHeight = 60,
  shown = true,
}: {
  rows: number;
  height?: number;
  rowHeight?: number;
  shown?: boolean;
}) {
  const { ref, scrolls } = useScrolls();
  return (
    <>
      <output>{scrolls ? "It scrolls" : "It fits"}</output>
      {shown && (
        <div ref={ref} data-testid="box" style={{ height, overflowY: "auto" }}>
          {Array.from({ length: rows }, (_, row) => (
            <p key={row} style={{ height: rowHeight }}>{`Row ${row}`}</p>
          ))}
        </div>
      )}
    </>
  );
}

describe("useScrolls", () => {
  it("counts a box as one that scrolls until it is measured", async () => {
    // When: no box has the ref yet.
    await render(<Box rows={1} shown={false} />);

    // Then
    await expect.element(page.getByRole("status")).toHaveTextContent("It scrolls");
  });

  it.each([
    { change: "a box that gets lower", props: { height: 50 } },
    { change: "a row that grows", props: { rowHeight: 150 } },
  ])("follows $change", async ({ props }) => {
    // Given
    const { rerender } = await render(<Box rows={1} />);
    const said = page.getByRole("status");
    await expect.element(said).toHaveTextContent("It fits");

    // When
    await rerender(<Box rows={1} {...props} />);

    // Then
    await expect.element(said).toHaveTextContent("It scrolls");
  });

  it("follows a row the box gets", async () => {
    // Given
    const { rerender } = await render(<Box rows={1} />);
    const said = page.getByRole("status");
    await expect.element(said).toHaveTextContent("It fits");

    // When: a row more, which changes the size of no row before it.
    await rerender(<Box rows={2} />);

    // Then
    await expect.element(said).toHaveTextContent("It scrolls");
  });

  it("follows a row the box loses", async () => {
    // Given
    const { rerender } = await render(<Box rows={2} />);
    const said = page.getByRole("status");
    await twoFrames();
    await expect.element(said).toHaveTextContent("It scrolls");

    // When
    await rerender(<Box rows={1} />);

    // Then
    await expect.element(said).toHaveTextContent("It fits");
  });

  it("no longer follows a box that has gone", async () => {
    // Given
    const { rerender } = await render(<Box rows={1} />);
    const said = page.getByRole("status");
    await expect.element(said).toHaveTextContent("It fits");
    const box = page.getByTestId("box").element();
    await rerender(<Box rows={1} shown={false} />);

    // When: the box is back in the page by hand, and both the row it had and
    // a new one are too tall for it.
    said.element().after(box);
    const row = page.getByText("Row 0").element().cloneNode(true);
    box.append(row);
    for (const child of box.children) child.setAttribute("style", "height: 200px");
    await twoFrames();

    // Then
    expect(box.scrollHeight).toBeGreaterThan(box.clientHeight);
    await expect.element(said).toHaveTextContent("It fits");
  });

  it("gives the same ref on each render, so the box is not watched anew", async () => {
    // Given
    const { result, rerender } = await renderHook(() => useScrolls());
    const { ref } = result.current;

    // When
    await rerender();

    // Then
    expect(result.current.ref).toBe(ref);
  });
});
