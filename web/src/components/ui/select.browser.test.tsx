import { describe, expect, it, onTestFinished } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { dropQuickRepeats } from "@/lib/quick-repeat";
import { dblClickPlaceOf } from "@/test/double-click";
import { glidesAfter } from "@/test/glides";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "./select";

/**
 * RoleSelect is a select that offers roles.
 */
function RoleSelect({ roles }: { roles: string[] }) {
  return (
    <Select aria-label="Role">
      <SelectTrigger>
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        {roles.map((role) => (
          <SelectItem key={role} id={role}>
            {role}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

describe("Select", () => {
  it("stops scrolling at its list's end, so the page behind stays still", async () => {
    // Given: more than the window holds.
    const roles = Array.from({ length: 100 }, (_, index) => `Role ${index}`);
    await render(<RoleSelect roles={roles} />);

    // When
    await userEvent.click(page.getByRole("button"));

    // Then
    const list = page.getByRole("listbox").element();
    expect(list.scrollHeight).toBeGreaterThan(list.clientHeight);
    expect(list).toHaveStyle("overscroll-behavior-y: contain");
  });

  it("stays open after a double click on its button", async () => {
    // Given
    onTestFinished(dropQuickRepeats());
    await render(<RoleSelect roles={["Member"]} />);
    const button = page.getByRole("button").element();

    // When
    await userEvent.dblClick(button);

    // Then
    expect(button.getAttribute("aria-expanded")).toBe("true");
  });

  it("stays closed after a double click that closes it", async () => {
    // Given
    onTestFinished(dropQuickRepeats());
    await render(<RoleSelect roles={["Member"]} />);
    const button = page.getByRole("button").element();
    await userEvent.click(button);

    // When
    await dblClickPlaceOf(button);

    // Then
    expect(button.getAttribute("aria-expanded")).toBe("false");
  });

  it("moves with its button at once when the window changes", async () => {
    // Given
    await render(
      <div className="fixed right-10">
        <RoleSelect roles={["Member"]} />
      </div>,
    );
    const button = page.getByRole("button").element();
    await userEvent.click(button);

    // When
    const glides = await glidesAfter(button, page.getByRole("listbox").element());

    // Then
    expect(glides).toEqual([]);
  });
});
