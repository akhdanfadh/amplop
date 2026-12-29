import { useRef, type ReactElement } from "react";
import { describe, expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { Button, WaitingBox } from "@/components/ui/button";
import { useFocusHome } from "@/lib/focus-home";
import { boxOf, boxOfWords } from "@/test/layout";
import { KeptPlace } from "./kept-place";

const says = "Signing out...";

/**
 * Browser is a row with text beside a Sign out in its kept place, which runs
 * while isPending and gives way to result, and text below it. The row's
 * heading is its home.
 */
function Browser({
  isPending = false,
  result = false,
}: {
  isPending?: boolean;
  result?: string | false;
}): ReactElement {
  const row = useRef<HTMLDivElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  useFocusHome(row, () => heading.current);
  return (
    <>
      <div ref={row} className="flex w-64 items-center gap-4 text-sm">
        <h2 ref={heading} tabIndex={-1} className="flex-1">
          Chrome on macOS, signed in today
        </h2>
        <KeptPlace box={<WaitingBox variant="outline" working={says} />} result={result}>
          <Button variant="outline" isPending={isPending} working={says}>
            Sign out
          </Button>
        </KeptPlace>
      </div>
      <p>Safari on iOS</p>
    </>
  );
}

/**
 * places returns where the row's text and the text below the row stand, as
 * plain numbers: two DOMRects are equal to toEqual whatever they hold.
 */
function places(): unknown[] {
  const texts = [page.getByRole("heading"), page.getByText("Safari on iOS")];
  return texts.map((text) => boxOf(text).toJSON());
}

describe("KeptPlace", () => {
  it("moves nothing around it as its button runs", async () => {
    // Given
    const { rerender } = await render(<Browser />);
    const button = page.getByRole("button", { name: "Sign out" });
    await expect.element(button).toBeVisible();
    const atRest = places();
    const { width } = boxOf(button);

    // When
    await rerender(<Browser isPending />);

    // Then: the button grew, into the room kept for it.
    const running = page.getByRole("button", { name: says });
    await expect.element(running).toBeVisible();
    expect(boxOf(running).width).toBeGreaterThan(width);
    expect(places()).toEqual(atRest);
  });

  it("moves nothing around it as a result takes its button's place, on the button's middle", async () => {
    // Given
    const { rerender } = await render(<Browser />);
    const button = page.getByRole("button", { name: "Sign out" });
    await expect.element(button).toBeVisible();
    const atRest = places();
    const room = boxOf(button);

    // When
    await rerender(<Browser result="Signed out" />);

    // Then
    await expect.element(page.getByText("Signed out")).toBeVisible();
    expect(page.getByRole("button").query()).toBeNull();
    expect(places()).toEqual(atRest);
    expect(boxOfWords("Signed out")).toLineUpWith(room, "middle");
  });

  it("has a screen reader announce its result, and gives the button's focus home", async () => {
    // Given: a status that is there before its words, or they may be missed.
    const { rerender } = await render(<Browser isPending />);
    const status = page.getByRole("status").element();
    expect(status).toHaveTextContent("");
    page.getByRole("button").element().focus();

    // When
    await rerender(<Browser result="Signed out" />);

    // Then
    expect(page.getByRole("status").element()).toBe(status);
    expect(status).toHaveTextContent("Signed out");
    await expect.element(page.getByRole("heading")).toHaveFocus();
  });

  it("keeps the room with a spinner that stands still and that nobody hears of", async () => {
    // When
    await render(<Browser />);

    // Then
    await expect.element(page.getByRole("button", { name: "Sign out" })).toBeVisible();
    const kept = page.getByText(says, { exact: true });
    expect(kept).not.toBeVisible();
    const spinner = kept.element().querySelector("svg");
    if (!spinner) throw new Error("no spinner");
    expect(spinner.getAnimations()).toHaveLength(0);
  });
});
