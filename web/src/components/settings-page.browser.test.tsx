import { CheckIcon } from "lucide-react";
import { useRef, type ReactElement } from "react";
import { describe, expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { Button } from "@/components/ui/button";
import { focusRingCut } from "@/test/focus-ring";
import { boxOf } from "@/test/layout";
import type { NoticeTone } from "./notice-box";
import { SettingsPage, SettingsSection } from "./settings-page";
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

/**
 * contentTop returns where the page's content starts, in pixels.
 */
function contentTop(): number {
  return page.getByText("Content").element().getBoundingClientRect().top;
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

  it.each([
    { noticeTone: "success", role: "status" },
    { noticeTone: "problem", role: "alert" },
  ] as const)(
    "stands apart from the lead above it as a $noticeTone",
    async ({ noticeTone, role }) => {
      // When
      await open("Something happened.", noticeTone);

      // Then
      const notice = page.getByRole(role).element().firstElementChild;
      if (!notice) throw new Error("no notice");
      const lead = page.getByText("The accounts.").element();
      expect(boxOf(notice).top - boxOf(lead).bottom).toBeGreaterThan(0);
    },
  );

  it("takes no space while there is none", async () => {
    // Given
    await render(
      <SettingsPage title="Connected accounts" lead="The accounts.">
        <p>Content</p>
      </SettingsPage>,
    );
    const withPlace = contentTop();

    // When the empty place for a notice is gone.
    page.getByRole("status").element().remove();
    const withoutPlace = contentTop();

    // Then
    expect(withPlace).toBe(withoutPlace);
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

/**
 * Name is a page with one section, whose Edit button, disabled while saving,
 * takes focus when its form's Save goes.
 */
function Name({ editing, saving }: { editing: boolean; saving: boolean }): ReactElement {
  const edit = useRef<HTMLButtonElement>(null);
  return (
    <SettingsPage title="Account" lead="Your account.">
      <SettingsSection title="Name" about="What others see." home={() => edit.current}>
        <Button ref={edit} isDisabled={saving}>
          Edit
        </Button>
        {editing && <Button>Save</Button>}
      </SettingsSection>
    </SettingsPage>
  );
}

describe("SettingsSection's focus home", () => {
  it.each([
    { name: "the section's home takes focus", saving: false, role: "button", takes: "Edit" },
    {
      name: "a home that can't take focus leaves it to the section's heading",
      saving: true,
      role: "heading",
      takes: "Name",
    },
  ] as const)("when a control goes, $name", async ({ saving, role, takes }) => {
    // Given
    const { rerender } = await render(<Name editing saving={saving} />);
    page.getByRole("button", { name: "Save" }).element().focus();

    // When
    await rerender(<Name editing={false} saving={saving} />);

    // Then
    const taken = page.getByRole(role, { name: takes });
    await expect.element(taken).toHaveFocus();
    await expect.poll(() => focusRingCut(taken.element())).toBeUndefined();
  });
});
