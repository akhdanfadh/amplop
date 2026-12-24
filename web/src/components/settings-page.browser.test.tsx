import { CheckIcon } from "lucide-react";
import { describe, expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { SettingsPage, type NoticeTone } from "./settings-page";
import { StatusBadge } from "./status-badge";

/**
 * open renders a settings page whose notice is text in tone.
 */
async function open(text: string, tone?: NoticeTone) {
  await render(
    <SettingsPage title="Connected accounts" lead="The accounts." notice={text} noticeTone={tone}>
      <p>Content</p>
    </SettingsPage>,
  );
}

describe("SettingsPage's notice", () => {
  it("reports news politely, success by default", async () => {
    await open("Your Gmail account is connected.");

    await expect
      .element(page.getByRole("status"))
      .toHaveTextContent("Your Gmail account is connected.");
    expect(page.getByRole("alert").elements()).toHaveLength(0);
  });

  it("reports news that changed nothing politely too", async () => {
    await open("Connecting was cancelled, so nothing changed.", "neutral");

    await expect
      .element(page.getByRole("status"))
      .toHaveTextContent("Connecting was cancelled, so nothing changed.");
  });

  it("interrupts with a problem to fix", async () => {
    await open("Gmail wasn't connected. Connect again.", "problem");

    await expect
      .element(page.getByRole("alert"))
      .toHaveTextContent("Gmail wasn't connected. Connect again.");
    // Its polite region stays, empty, for the next notice.
    await expect.element(page.getByRole("status")).toHaveTextContent("");
  });

  // DESIGN.md "Colour": a status's text and icons stand on its own tint.
  it.each([
    { noticeTone: "success", role: "status", badgeTone: "success" },
    { noticeTone: "problem", role: "alert", badgeTone: "destructive" },
  ] as const)(
    "has the colours of a $badgeTone badge for a $noticeTone",
    async ({ noticeTone, role, badgeTone }) => {
      // Given
      await render(
        <StatusBadge tone={badgeTone} icon={CheckIcon}>
          Badge
        </StatusBadge>,
      );

      // When
      await open("Something happened.", noticeTone);

      // Then
      const notice = page.getByRole(role).element().firstElementChild;
      if (!notice) throw new Error("no notice");
      const { backgroundColor, color } = getComputedStyle(page.getByText("Badge").element());
      expect(getComputedStyle(notice)).toMatchObject({ backgroundColor, color });
    },
  );

  // DESIGN.md "Colour": muted is a surface a step off the page.
  it("has the muted surface's fill for news that changed nothing", async () => {
    // Given
    const { container } = await render(<i style={{ backgroundColor: "var(--muted)" }} />);

    // When
    await open("Nothing changed.", "neutral");

    // Then
    const notice = page.getByRole("status").element().firstElementChild;
    const surface = container.firstElementChild;
    if (!notice || !surface) throw new Error("no notice or no surface");
    expect(getComputedStyle(notice).backgroundColor).toBe(
      getComputedStyle(surface).backgroundColor,
    );
  });
});
