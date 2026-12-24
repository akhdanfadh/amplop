import { CheckIcon } from "lucide-react";
import { expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { Banner } from "./banner";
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
