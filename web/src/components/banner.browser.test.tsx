import { useState } from "react";
import { CheckIcon } from "lucide-react";
import { expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { Banner, ConditionBanner } from "./banner";
import { StatusBadge } from "./status-badge";

// DESIGN.md "Colour": a status's text and icons stand on its own tint.
it.each(["warning", "info"] as const)("has the colours of its tone's badge, %s", async (tone) => {
  // When
  const { container } = await render(
    <>
      <Banner tone={tone} icon={CheckIcon}>
        Something lasts.
      </Banner>
      <StatusBadge tone={tone} icon={CheckIcon}>
        Badge
      </StatusBadge>
    </>,
  );

  // Then
  const banner = container.firstElementChild;
  if (!banner) throw new Error("no banner");
  const { backgroundColor, color } = getComputedStyle(page.getByText("Badge").element());
  expect(getComputedStyle(banner)).toMatchObject({ backgroundColor, color });
});

/**
 * Condition is a ConditionBanner whose condition a button turns on and off.
 */
function Condition() {
  const [holds, setHolds] = useState(false);
  return (
    <>
      <ConditionBanner tone="warning" label="Condition" icon={CheckIcon}>
        {holds && "Something lasts."}
      </ConditionBanner>
      <button type="button" onClick={() => setHolds(!holds)}>
        Change
      </button>
    </>
  );
}

/**
 * status returns the element that tells of the condition. While it is empty it
 * has no box, which a search by role counts as hidden.
 */
const status = () => page.getByRole("status", { includeHidden: true }).element();

/**
 * change turns the condition on or off.
 */
const change = () => userEvent.click(page.getByRole("button", { name: "Change" }));

/**
 * banner returns the condition's banner, a landmark in the status.
 */
const banner = () => page.getByRole("status").getByRole("region", { name: "Condition" });

// A screen reader announces what changes in a status that was there before
// (WCAG 2.2, 4.1.3).
it("comes with its condition, in a status that was there before", async () => {
  // Given
  await render(<Condition />);
  const before = status();
  expect(banner().elements()).toHaveLength(0);

  // When
  await change();

  // Then
  await expect.element(banner()).toHaveTextContent("Something lasts.");
  expect(status()).toBe(before);
});

it("goes with its condition, its status left for the next", async () => {
  // Given
  await render(<Condition />);
  await change();
  await expect.element(banner()).toBeVisible();
  const before = status();

  // When
  await change();

  // Then
  await expect.element(banner()).not.toBeInTheDocument();
  expect(status()).toBe(before);
});
