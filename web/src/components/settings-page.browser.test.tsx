import { CheckIcon } from "lucide-react";
import { useRef, type ReactElement } from "react";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { Button } from "@/components/ui/button";
import { InputOTP, InputOTPGroup, InputOTPSlot } from "@/components/ui/input-otp";
import { focusRingCut } from "@/test/focus-ring";
import { boxOf } from "@/test/layout";
import { fullSize, phoneSize } from "@/test/viewport";
import { twoFrames } from "@/test/wait";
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

it.each([
  { where: "over its controls on a phone", layout: "columns", ...phoneSize },
  { where: "beside its controls on a computer", layout: "columns", ...fullSize },
  { where: "over its controls on a computer", layout: "stacked", ...fullSize },
] as const)(
  "starts a section's heading where the page's title starts, $where",
  async ({ layout, width, height }) => {
    // Given
    await page.viewport(width, height);

    // When
    await render(
      <SettingsPage title="Account" lead="Your account.">
        <SettingsSection title="Name" about="What others see." layout={layout}>
          <Button>Edit</Button>
        </SettingsSection>
      </SettingsPage>,
    );

    // Then
    const heading = page.getByRole("heading", { name: "Name" });
    await expect.element(heading).toBeVisible();
    expect(heading).toLineUpWith(page.getByRole("heading", { name: "Account" }), "left");
  },
);

/**
 * openStep opens a page in a box that scrolls it, as the frame's does, with a
 * step laid out "stacked": a code field, then more buttons than fit. It returns
 * the box and scrollTo, which puts place at the box's top, cut by a few pixels.
 */
async function openStep() {
  await render(
    <div data-slot="page" className="relative h-96 overflow-y-auto">
      <SettingsPage title="Two-factor authentication" lead="How you sign in.">
        <SettingsSection title="Turn off" about="Needs a code." layout="stacked">
          <InputOTP maxLength={6} aria-label="Code">
            <InputOTPGroup>
              {Array.from({ length: 6 }, (_, n) => (
                <InputOTPSlot key={n} index={n} />
              ))}
            </InputOTPGroup>
          </InputOTP>
          {Array.from({ length: 30 }, (_, n) => (
            <Button key={n}>{`Step ${n}`}</Button>
          ))}
        </SettingsSection>
      </SettingsPage>
    </div>,
  );
  const box = document.querySelector("[data-slot=page]");
  if (!box) throw new Error("no page");
  const scrollTo = async (place: Element) => {
    box.scrollTop += boxOf(place).top - boxOf(box).top + 5;
    await twoFrames();
  };
  return { box, scrollTo };
}

const stepTitle = () => page.getByRole("heading", { name: "Turn off" });

/**
 * step returns the nth button of openStep's page.
 */
function step(n: number): HTMLElement {
  const button = page.getByRole("button", { name: `Step ${n}`, exact: true }).element();
  if (!(button instanceof HTMLElement)) throw new Error("no button");
  return button;
}

// Every test starts in a computer's window, where the page is wide enough for a
// heading beside its controls.
describe("a section's title over a step on a computer", () => {
  it("stays at the top, from side to side of the page, with its line", async () => {
    // Given
    const { box, scrollTo } = await openStep();

    // When
    await scrollTo(step(12));

    // Then
    const bar = stepTitle().element().closest("[data-slot=section-title]");
    if (!bar) throw new Error("no bar");
    expect(bar).toLineUpWith(box, "top");
    expect(bar).toLineUpWith(page.getByRole("main"), "left");
    expect(bar).toLineUpWith(page.getByRole("main"), "right");
    await expect.poll(() => getComputedStyle(bar, "::after").display).not.toBe("none");
  });

  it("never covers what Shift+Tab reaches", async () => {
    // Given
    const { scrollTo } = await openStep();
    await scrollTo(step(12));
    step(13).focus({ preventScroll: true });

    // When
    await userEvent.keyboard("{Shift>}{Tab}{/Shift}");

    // Then
    expect(step(12)).toHaveFocus();
    expect(step(12)).toBeBelow(page.getByText("Needs a code."));
  });
});

/**
 * activeBox returns the box of openStep's code field that takes the next digit.
 */
const activeBox = () => document.querySelector("[data-slot=input-otp-slot][data-active=true]");

it("lets no box of a code field over a section's title on a phone", async () => {
  // Given
  await page.viewport(phoneSize.width, phoneSize.height);
  const { scrollTo } = await openStep();
  const code = page.getByRole("textbox", { name: "Code" });
  code.element().focus();
  await expect.poll(activeBox).not.toBeNull();
  const active = activeBox();
  if (!active) throw new Error("no active box");

  // When
  await scrollTo(active);

  // Then
  expect(boxOf(active).top).toBeLessThan(boxOf(stepTitle()).bottom);
  expect(stepTitle()).not.toBeCovered();
});
