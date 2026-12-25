import { CheckIcon } from "lucide-react";
import { useState } from "react";
import { describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import * as z from "zod";
import { emailAddress } from "@/api/validation";
import { RecipientInput } from "./recipient-input";
import { StatusBadge } from "./status-badge";

const none: string[] = [];
const address = emailAddress(z.string());

/**
 * isAddress is the contract's rule for one address, as a form passes it.
 */
function isAddress(value: string): boolean {
  return address.safeParse(value).success;
}
function ignore(): void {}

/**
 * Field renders a To field that starts with initial and reports each list
 * it is given to onChange.
 */
function Field({
  initial = none,
  onChange = ignore,
  onBlur = ignore,
  readOnly = false,
}: {
  initial?: string[];
  onChange?: (value: string[]) => void;
  onBlur?: () => void;
  readOnly?: boolean;
}) {
  const [value, setValue] = useState(initial);
  return (
    <>
      <label htmlFor="to">To</label>
      <RecipientInput
        id="to"
        label="To"
        isAddress={isAddress}
        value={value}
        onChange={(next) => {
          setValue(next);
          onChange(next);
        }}
        onBlur={onBlur}
        readOnly={readOnly}
      />
      <button type="button">Elsewhere</button>
    </>
  );
}

const input = () => page.getByRole("textbox", { name: "To" });
const chips = () => page.getByRole("row");

/**
 * chipWidth returns the one chip's width, in CSS pixels.
 */
const chipWidth = () => chips().element().getBoundingClientRect().width;

describe("RecipientInput", () => {
  it("turns an address into a chip on comma, semicolon, Enter, and leaving", async () => {
    const onChange = vi.fn<(value: string[]) => void>();
    await render(<Field onChange={onChange} />);

    await userEvent.click(input());
    await userEvent.keyboard("ana@example.com,bo@example.com;cy@example.com{Enter}di@example.com");
    await userEvent.click(page.getByRole("button", { name: "Elsewhere" }));

    expect(onChange).toHaveBeenLastCalledWith([
      "ana@example.com",
      "bo@example.com",
      "cy@example.com",
      "di@example.com",
    ]);
    await expect.element(chips()).toHaveLength(4);
    await expect.element(input()).toHaveValue("");
  });

  it("splits a pasted list into chips", async () => {
    const onChange = vi.fn<(value: string[]) => void>();
    await render(<Field onChange={onChange} />);

    await userEvent.click(input());
    // userEvent.paste only pastes what was copied, so the event carries the list.
    const data = new DataTransfer();
    data.setData("text", "Ana <ana@example.com>, bo@example.com\ncy@example.com");
    input()
      .element()
      .dispatchEvent(new ClipboardEvent("paste", { clipboardData: data, bubbles: true }));

    expect(onChange).toHaveBeenLastCalledWith([
      "ana@example.com",
      "bo@example.com",
      "cy@example.com",
    ]);
  });

  it("removes a chip by its button, by Delete on it, and the last by Backspace", async () => {
    const onChange = vi.fn<(value: string[]) => void>();
    await render(
      <Field
        initial={["ana@example.com", "bo@example.com", "cy@example.com"]}
        onChange={onChange}
      />,
    );

    await userEvent.click(page.getByRole("button", { name: "Remove bo@example.com" }));
    expect(onChange).toHaveBeenLastCalledWith(["ana@example.com", "cy@example.com"]);

    await userEvent.click(input());
    await userEvent.keyboard("{Backspace}");
    expect(onChange).toHaveBeenLastCalledWith(["ana@example.com"]);

    await userEvent.keyboard("{Shift>}{Tab}{/Shift}");
    await expect.element(page.getByRole("row", { name: "ana@example.com" })).toHaveFocus();
    await userEvent.keyboard("{Delete}");
    expect(onChange).toHaveBeenLastCalledWith([]);
  });

  it.each([
    {
      by: "its button",
      remove: () => userEvent.click(page.getByRole("button", { name: "Remove ana@example.com" })),
    },
    { by: "Backspace on it", remove: () => userEvent.keyboard("{Backspace}") },
  ])("takes focus once its only chip is removed by $by", async ({ remove }) => {
    // Given
    await render(<Field initial={["ana@example.com"]} />);
    chips().element().focus();
    await expect.element(chips()).toHaveFocus();

    // When
    await remove();

    // Then
    await expect.element(chips()).not.toBeInTheDocument();
    await expect.element(input()).toHaveFocus();
  });

  // DESIGN.md "Colour never alone": the red text is not the only mark.
  it("marks an address that isn't one with an icon that says so", async () => {
    await render(<Field initial={["ana@example.com", "bo@"]} />);

    const mark = { name: "not an email address" };
    const wrong = page.getByRole("row", { name: "bo@, not an email address" });
    await expect.element(wrong.getByRole("img", mark)).toBeVisible();
    const right = page.getByRole("row", { name: "ana@example.com" });
    await expect.element(right).toBeVisible();
    expect(right.getByRole("img", mark).elements()).toHaveLength(0);
  });

  // DESIGN.md "Colour": a status's text and icons stand on its own tint.
  it("colours an address that isn't one as a destructive badge, in the dark theme", async () => {
    // Given
    const html = document.documentElement;
    html.classList.add("dark");
    onTestFinished(() => html.classList.remove("dark"));

    // When
    await render(
      <>
        <Field initial={["ana"]} />
        <StatusBadge tone="destructive" icon={CheckIcon}>
          Not sent
        </StatusBadge>
      </>,
    );

    // Then
    const { backgroundColor, color } = getComputedStyle(page.getByText("Not sent").element());
    expect(getComputedStyle(chips().element())).toMatchObject({ backgroundColor, color });
  });

  it("reports leaving the field, after keeping what was typed", async () => {
    const onChange = vi.fn<(value: string[]) => void>();
    const onBlur = vi.fn<() => void>();
    await render(<Field onChange={onChange} onBlur={onBlur} />);

    await userEvent.click(input());
    await userEvent.keyboard("ana@example.com");
    await userEvent.click(page.getByRole("button", { name: "Elsewhere" }));

    expect(onChange).toHaveBeenLastCalledWith(["ana@example.com"]);
    expect(onBlur).toHaveBeenCalledOnce();
  });

  it("takes no paste while read-only, e.g. while sending", async () => {
    const onChange = vi.fn<(value: string[]) => void>();
    await render(<Field initial={["ana@example.com"]} onChange={onChange} readOnly />);

    await userEvent.click(input());
    const data = new DataTransfer();
    data.setData("text", "bo@example.com, cy@example.com");
    input()
      .element()
      .dispatchEvent(new ClipboardEvent("paste", { clipboardData: data, bubbles: true }));

    expect(onChange).not.toHaveBeenCalled();
  });

  it("keeps nothing for a form it is no longer in", async () => {
    // Given
    const onChange = vi.fn<(value: string[]) => void>();
    const form = (field: "shown" | "gone") => (
      // oxlint-disable-next-line react/forbid-elements -- only a form that outlives its field.
      <form aria-label="Message" onSubmit={(event) => event.preventDefault()}>
        {field === "shown" && <Field onChange={onChange} />}
      </form>
    );
    const { rerender } = await render(form("shown"));
    await userEvent.click(input());
    await userEvent.keyboard("ana@example.com");
    await rerender(form("gone"));
    onChange.mockClear();

    // When
    const element = page.getByRole("form").element();
    if (element instanceof HTMLFormElement) element.requestSubmit();

    // Then
    expect(onChange).not.toHaveBeenCalled();
  });

  it("hides a chip's remove button while read-only but keeps its width, so the rows below stay put", async () => {
    // Given
    const { rerender } = await render(<Field initial={["ana@example.com"]} />);
    const editable = chipWidth();
    await expect.element(page.getByRole("button", { name: /^Remove/ })).toBeVisible();

    // When
    await rerender(<Field initial={["ana@example.com"]} readOnly />);
    await expect.element(input()).toHaveAttribute("readonly");

    // Then
    expect(chipWidth()).toBe(editable);
    expect(page.getByRole("button", { name: /^Remove/ }).elements()).toEqual([]);
  });
});
