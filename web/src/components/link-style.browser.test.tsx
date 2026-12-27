import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { textLinkClass } from "./link-style";

describe("link styles", () => {
  it("underlines a link, changes the line under the pointer, and rings it on focus", async () => {
    await render(
      <a href="#text" className={textLinkClass}>
        sign in
      </a>,
    );
    const text = page.getByRole("link", { name: "sign in", exact: true }).element();

    // At rest: the pointer off the link, wherever an earlier test left it.
    await userEvent.unhover(text);
    await expect.poll(() => text.matches(":hover")).toBe(false);
    expect(text).toHaveStyle("text-decoration-line: underline");
    const atRest = getComputedStyle(text).textDecorationThickness;

    // The underline changes under the pointer, and focus shows the ring.
    await userEvent.hover(text);
    // At rest it is the font's own, "auto", which has no number.
    expect(getComputedStyle(text).textDecorationThickness).not.toBe(atRest);
    text.focus();
    await expect
      .element(page.getByRole("link", { name: "sign in", exact: true }))
      .toHaveStyle("outline-style: solid");
  });
});
