import { describe, expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { boxOf } from "@/test/layout";
import { themeColor } from "@/test/theme-color";
import { NoticeBox, type NoticeTone } from "./notice-box";
import { ResultLine } from "./result-line";

/**
 * Saved is a column with a button's words and children, the answer to its
 * press, under it.
 */
function Saved({ answer, says }: { answer: boolean; says?: string }) {
  return (
    <div data-testid="column" className="flex flex-col gap-4">
      <p>Save</p>
      {answer && <ResultLine>{says}</ResultLine>}
    </div>
  );
}

describe("ResultLine", () => {
  // DESIGN.md "Colour": the text colours of the status tones.
  it.each([
    { tone: "success", token: "success" },
    { tone: "neutral", token: "foreground" },
    { tone: "problem", token: "destructive" },
  ] satisfies { tone: NoticeTone; token: string }[])(
    "says a $tone with a notice's icon, in the tone's colour",
    async ({ tone, token }) => {
      // Given
      const { container } = await render(<NoticeBox tone={tone}>A notice</NoticeBox>);
      const icon = container.querySelector("svg")?.innerHTML;

      // When
      await render(<ResultLine tone={tone}>It happened.</ResultLine>);

      // Then
      const line = page.getByRole("status");
      await expect.element(line).toHaveTextContent("It happened.");
      expect(line.element().querySelector("svg")?.innerHTML).toBe(icon);
      const { color } = getComputedStyle(page.getByText("It happened.").element());
      expect(color).toBe(themeColor(token));
    },
  );

  it("has its icon beside the first line of a longer answer", async () => {
    // When
    await render(
      <div style={{ width: "8rem" }}>
        <ResultLine>Settings saved. Send a test message to check them.</ResultLine>
      </div>,
    );

    // Then
    const words = page.getByText(/^Settings saved/);
    await expect.element(words).toBeVisible();
    const { left, top, width, height } = boxOf(words);
    const line = Number.parseFloat(getComputedStyle(words.element()).lineHeight);
    expect(height).toBeGreaterThan(line);
    const icon = page.getByRole("status").element().querySelector("svg");
    expect(icon).toLineUpWith(new DOMRect(left, top, width, line), "middle");
  });

  it("takes no room while it has no words, not even a gap", async () => {
    // Given
    const { rerender } = await render(<Saved answer={false} />);
    const column = page.getByTestId("column");
    const without = boxOf(column).height;

    // When
    await rerender(<Saved answer />);

    // Then
    expect(boxOf(column).height).toBe(without);
  });

  it("has a screen reader announce the words that come into it", async () => {
    // Given: a status that is there before its words, or they may be missed.
    const { rerender } = await render(<Saved answer />);
    const status = page.getByRole("status").element();

    // When
    await rerender(<Saved answer says="Settings saved." />);

    // Then
    expect(page.getByRole("status").element()).toBe(status);
    expect(status).toHaveTextContent("Settings saved.");
  });
});
