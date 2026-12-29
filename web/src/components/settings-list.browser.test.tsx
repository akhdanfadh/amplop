import type { ReactElement } from "react";
import { describe, expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { Button, WaitingBox } from "@/components/ui/button";
import { boxOf } from "@/test/layout";
import { KeptPlace } from "./kept-place";
import { SettingsList, SettingsRow } from "./settings-list";

/**
 * One is a list with one row in a box as wide as width, with a button that
 * keeps its place at actionsAt and why it failed.
 */
function One({ width, actionsAt }: { width: string; actionsAt?: "side" | "below" }): ReactElement {
  return (
    <div style={{ width }}>
      <SettingsList>
        <SettingsRow
          actions={
            <KeptPlace box={<WaitingBox working="Signing out..." />}>
              <Button variant="outline">Sign out</Button>
            </KeptPlace>
          }
          actionsAt={actionsAt}
          below={<p>Couldn't sign it out.</p>}
        >
          <p>Chrome on macOS</p>
        </SettingsRow>
      </SettingsList>
    </div>
  );
}

/**
 * Between is a list of two rows, with text above and below it if amid.
 */
function Between({ amid }: { amid: boolean }): ReactElement {
  return (
    <div>
      {amid && <p>Text above</p>}
      <SettingsList>
        <SettingsRow>
          <p>Chrome on macOS</p>
        </SettingsRow>
        <SettingsRow>
          <p>Safari on iOS</p>
        </SettingsRow>
      </SettingsList>
      {amid && <p>Text below</p>}
    </div>
  );
}

/**
 * lines reports whether element draws a line at its top and at its bottom.
 */
function lines(element: Element): { top: boolean; bottom: boolean } {
  const { borderTopWidth, borderBottomWidth } = getComputedStyle(element);
  return {
    top: Number.parseFloat(borderTopWidth) > 0,
    bottom: Number.parseFloat(borderBottomWidth) > 0,
  };
}

const words = () => page.getByText("Chrome on macOS");
const lastWords = () => page.getByText("Safari on iOS");
const button = () => page.getByRole("button", { name: "Sign out" });
const failure = () => page.getByText("Couldn't sign it out.");

describe("SettingsList", () => {
  it("draws one line between two rows, and none at an end where nothing stands", async () => {
    // When
    await render(<Between amid={false} />);

    // Then
    await expect.element(words()).toBeVisible();
    const list = page.getByRole("list");
    const [first, last] = page.getByRole("listitem").elements();
    if (!first || !last) throw new Error("no rows");
    // Either row may draw the one between them, but not both.
    expect(lines(first).bottom).not.toBe(lines(last).top);
    expect(lines(first).top).toBe(false);
    expect(lines(last).bottom).toBe(false);
    expect(lines(list.element())).toEqual({ top: false, bottom: false });
    // Its words start and end where the list does.
    expect(words()).toLineUpWith(list, "top");
    expect(lastWords()).toLineUpWith(list, "bottom");
  });

  it("draws a line, clear of its rows' words, against what stands above and below it", async () => {
    // When
    await render(<Between amid />);

    // Then
    await expect.element(words()).toBeVisible();
    const list = page.getByRole("list");
    expect(lines(list.element())).toEqual({ top: true, bottom: true });
    const { top, bottom } = boxOf(list);
    // As far in as the words stand from the line between two rows.
    const between = boxOf(page.getByRole("listitem").last()).top;
    const room = between - boxOf(words()).bottom;
    expect(room).toBeGreaterThan(1);
    expect(boxOf(words()).top - top).toBeCloseTo(room, 0);
    expect(bottom - boxOf(lastWords()).bottom).toBeCloseTo(room, 0);
  });
});

describe("SettingsRow", () => {
  it.each(["18rem", "45rem"])(
    "ends with its button, at the right of its words, and has why it failed under both, %s wide",
    async (width) => {
      // When
      await render(<One width={width} />);

      // Then
      await expect.element(button()).toBeVisible();
      expect(words()).toBeLeftOf(button());
      expect(button()).toLineUpWith(page.getByRole("list"), "right");
      expect(failure()).toBeBelow(button());
      expect(failure()).toLineUpWith(words(), "left");
    },
  );

  it.each([
    { where: "a list too narrow for both", width: "17rem", actionsAt: "side" },
    {
      where: "a wide list of two-button rows",
      width: "40rem",
      actionsAt: "below",
    },
  ] as const)("puts its button under its words, at the left, in $where", async (row) => {
    // When
    await render(<One width={row.width} actionsAt={row.actionsAt} />);

    // Then
    await expect.element(button()).toBeVisible();
    expect(button()).toBeBelow(words());
    expect(button()).toLineUpWith(words(), "left");
    expect(failure()).toBeBelow(button());
  });

  it("has its button at the middle of longer words, no higher for them", async () => {
    // Given
    const { container: alone } = await render(<Button>Sign out</Button>);
    const { height } = boxOf(alone.firstElementChild ?? alone);

    // When
    const { container } = await render(
      <SettingsList>
        <SettingsRow actions={<Button>Sign out</Button>}>
          <p>Chrome on macOS</p>
          <p>Signed in 1 Nov 2026</p>
          <p>Active now</p>
        </SettingsRow>
      </SettingsList>,
    );

    // Then
    const beside = container.querySelector("button");
    if (!beside) throw new Error("no button");
    expect(boxOf(beside).height).toBe(height);
    expect(beside).toLineUpWith(page.getByText("Signed in 1 Nov 2026"), "middle");
  });

  it("keeps its button beside words that are cut to stay on one line", async () => {
    // Given
    const long = "Chrome on macOS, signed in from a place with a long name";

    // When
    await render(
      <div style={{ width: "18rem" }}>
        <SettingsList>
          <SettingsRow actions={<Button>Sign out</Button>}>
            <p className="truncate">{long}</p>
          </SettingsRow>
        </SettingsList>
      </div>,
    );

    // Then
    await expect.element(button()).toBeVisible();
    expect(page.getByText(long)).toBeLeftOf(button());
    expect(button()).toLineUpWith(page.getByRole("list"), "right");
  });

  it("keeps two buttons apart", async () => {
    // When
    await render(
      <SettingsList>
        <SettingsRow
          actionsAt="below"
          actions={
            <>
              <Button>Check now</Button>
              <Button>Disconnect</Button>
            </>
          }
        >
          <p>ana@example.com</p>
        </SettingsRow>
      </SettingsList>,
    );

    // Then
    const second = page.getByRole("button", { name: "Disconnect" });
    await expect.element(second).toBeVisible();
    const first = page.getByRole("button", { name: "Check now" });
    expect(boxOf(second).left - boxOf(first).right).toBeGreaterThan(1);
  });
});
