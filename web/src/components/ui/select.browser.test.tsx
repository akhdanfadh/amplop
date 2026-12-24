import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "./select";

describe("Select", () => {
  it("stops scrolling at its list's end, so the page behind stays still", async () => {
    // Given: more than the window holds.
    const roles = Array.from({ length: 100 }, (_, index) => `Role ${index}`);
    await render(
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
      </Select>,
    );

    // When
    await userEvent.click(page.getByRole("button"));

    // Then
    const list = page.getByRole("listbox").element();
    expect(list.scrollHeight).toBeGreaterThan(list.clientHeight);
    expect(getComputedStyle(list).overscrollBehaviorY).toBe("contain");
  });
});
