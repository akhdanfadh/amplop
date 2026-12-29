import { expect, it, vi } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { clockTime, dayAndTime, dayDate, formatMoment } from "@/lib/datetime";
import { fakeClock } from "@/test/clock";
import { boxOf } from "@/test/layout";
import { When } from "./when";

const today = "2026-12-28T12:00:00Z";
const another = "2026-11-12T22:32:00Z";

it.each([
  { show: "day", on: "another day", iso: another, says: dayDate.format(new Date(another)) },
  { show: "day", on: "today", iso: today, says: dayDate.format(new Date(today)) },
  {
    show: "day-and-time",
    on: "another day",
    iso: another,
    says: dayAndTime.format(new Date(another)),
  },
  { show: "day-and-time", on: "today", iso: today, says: dayAndTime.format(new Date(today)) },
  {
    show: "time-today",
    on: "another day",
    iso: another,
    says: formatMoment(another, new Date(today)),
  },
  { show: "time-today", on: "today", iso: today, says: formatMoment(today, new Date(today)) },
] as const)("When writes $show of $on as amplop writes one", async ({ show, iso, says }) => {
  // Given
  fakeClock();
  vi.setSystemTime(today);

  // When
  const { container } = await render(<When iso={iso} show={show} />);

  // Then
  expect(container.textContent).toBe(says);
});

it("When keeps a day on one line, and a time, where there is no room for either", async () => {
  // Given
  const day = page.getByText(`${dayDate.format(new Date(another))},`, { exact: true });
  const time = page.getByText(clockTime.format(new Date(another)), { exact: true });
  const { rerender } = await render(<When iso={another} show="day-and-time" />);
  const line = boxOf(day).height;

  // When
  await rerender(
    <div style={{ width: "1px" }}>
      <When iso={another} show="day-and-time" />
    </div>,
  );

  // Then
  expect(boxOf(day).height).toBe(line);
  expect(boxOf(time).height).toBe(line);
});
