import { CheckIcon } from "lucide-react";
import { afterEach, describe, expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { contrast, textContrast } from "@/test/contrast";
import { StatusBadge, type Tone } from "./status-badge";

/**
 * Each tone's text colour in the light theme, as `src/styles.css` declares it.
 */
const lightColours: [Tone, string][] = [
  ["neutral", "rgb(10, 10, 10)"],
  ["info", "rgb(37, 87, 214)"],
  ["success", "rgb(15, 102, 48)"],
  ["warning", "rgb(144, 69, 0)"],
  ["destructive", "rgb(168, 0, 10)"],
];
const tones = lightColours.map(([tone]) => tone);

afterEach(() => {
  document.documentElement.classList.remove("dark");
});

describe("StatusBadge", () => {
  it("shows a word with an icon that screen readers skip", async () => {
    await render(
      <StatusBadge tone="success" icon={CheckIcon}>
        Sent
      </StatusBadge>,
    );
    const badge = page.getByText("Sent").element();

    expect(badge.textContent).toBe("Sent");
    expect(badge.querySelector("svg")?.getAttribute("aria-hidden")).toBe("true");
  });

  it("colours each tone with its token", async () => {
    await render(
      <>
        {tones.map((tone) => (
          <StatusBadge key={tone} tone={tone} icon={CheckIcon}>
            {tone}
          </StatusBadge>
        ))}
      </>,
    );

    for (const [tone, colour] of lightColours) {
      expect(getComputedStyle(page.getByText(tone).element()).color).toBe(colour);
    }
  });

  it.each(["light", "dark"])("keeps each word readable on its tint, %s", async (theme) => {
    document.documentElement.classList.toggle("dark", theme === "dark");
    await render(
      <div className="bg-background">
        {tones.map((tone) => (
          <StatusBadge key={tone} tone={tone} icon={CheckIcon}>
            {tone}
          </StatusBadge>
        ))}
      </div>,
    );

    const unreadable = tones.filter((tone) => {
      const element = page.getByText(tone).element();
      const badge = getComputedStyle(element);
      const surface = getComputedStyle(element.parentElement ?? document.body).backgroundColor;
      return contrast(badge.color, surface, badge.backgroundColor) < textContrast;
    });
    expect(unreadable).toEqual([]);
  });
});
