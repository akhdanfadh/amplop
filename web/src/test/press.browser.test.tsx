import { describe, expect, it, onTestFinished } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { Button } from "@/components/ui/button";
import { tap } from "./press";

describe("tap", () => {
  it("ends with the browser's click, not with the one React Aria makes without it", async () => {
    await render(<Button>Save</Button>);
    const button = page.getByRole("button", { name: "Save" });
    const heard: string[] = [];
    const note = (event: Event) => heard.push(event.isTrusted ? "browser" : "React Aria");
    window.addEventListener("click", note, true);
    onTestFinished(() => window.removeEventListener("click", note, true));
    // The browser then sends no click after the finger is up.
    button.element().addEventListener("touchend", (event) => event.preventDefault());

    const tapped = tap(button.element()).then(() => heard.push("tap ended"));
    await expect.poll(() => heard).toContain("React Aria");
    await userEvent.click(button);
    await tapped;

    expect(heard).toEqual(["React Aria", "browser", "tap ended"]);
  });
});
