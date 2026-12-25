import { describe, expect, it, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { EditorCard } from "./editor";

describe("EditorCard", () => {
  it("sends on Ctrl+Enter after the field's own key handling", async () => {
    const order: string[] = [];
    vi.spyOn(HTMLFormElement.prototype, "requestSubmit").mockImplementation(() => {
      order.push("submit");
    });
    await render(
      // oxlint-disable-next-line react/forbid-elements -- the editor's own test: a plain form receives the submit it asks for.
      <form aria-label="Message">
        <EditorCard send={<button type="submit">Send</button>}>
          <input
            aria-label="To"
            // As a recipient row keeps its typed text as chips.
            onKeyDown={(event) => event.key === "Enter" && order.push("field")}
          />
        </EditorCard>
      </form>,
    );

    await userEvent.click(page.getByRole("textbox", { name: "To" }));
    await userEvent.keyboard("{Control>}{Enter}{/Control}");

    expect(order).toEqual(["field", "submit"]);
  });

  it("gives no room to a failure before there is one", async () => {
    // When
    const { container } = await render(
      <EditorCard send={null} failure={null}>
        <p>Rows</p>
      </EditorCard>,
    );

    // Then
    const rows = page.getByText("Rows").element();
    expect(container.firstElementChild?.clientHeight).toBe(rows.clientHeight);
  });
});
