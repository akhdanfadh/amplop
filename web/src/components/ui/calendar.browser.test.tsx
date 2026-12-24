import { CalendarDate } from "@internationalized/date";
import { expect, it, onTestFinished } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { dropQuickRepeats } from "@/lib/quick-repeat";
import { Calendar } from "./calendar";

it.each([
  { button: "Next month", month: "August 2026" },
  { button: "Previous month", month: "April 2026" },
])("moves a month for each click of a double click on $button", async ({ button, month }) => {
  // Given
  onTestFinished(dropQuickRepeats());
  await render(<Calendar aria-label="Since" defaultValue={new CalendarDate(2026, 6, 15)} />);

  // When: React Aria draws a hidden second Next month after the days.
  await userEvent.dblClick(page.getByRole("button", { name: button }).first());

  // Then
  await expect.element(page.getByRole("application")).toHaveAccessibleName(`Since, ${month}`);
});
