import { expect, it, vi } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import type { ReactElement } from "react";
import { render } from "vitest-browser-react";
import { shortcutName } from "@/lib/shortcut";
import { usePageShortcut } from "./use-page-shortcut";

// CI runs on Linux only, where the other tests press Ctrl, so this one runs
// as a Mac on every machine.
// NOTE: it has a file of its own because the library reads the platform
// once, when the page's first shortcut registers (HotkeyManager's
// constructor, from its source).

/**
 * Page has a shortcut on B and a button named after it.
 */
function Page({ run }: { run: () => void }): ReactElement {
  usePageShortcut("B", run);
  return <button type="button">{shortcutName("B")}</button>;
}

it("names Cmd and takes Cmd alone on a Mac", async () => {
  // Given
  // Not userAgent too: a word picked by a check of its own on userAgent
  // would then agree with the key, and this test would not see it.
  vi.spyOn(navigator, "platform", "get").mockReturnValue("MacIntel");
  const run = vi.fn<() => void>();
  await render(<Page run={run} />);
  const button = page.getByRole("button", { name: "Cmd+B", exact: true }).element();
  button.focus();

  // When
  const runsAfter = [{ ctrlKey: true }, { metaKey: true }].map((held) => {
    button.dispatchEvent(
      new KeyboardEvent("keydown", { bubbles: true, key: "b", code: "KeyB", ...held }),
    );
    return run.mock.calls.length;
  });

  // Then
  expect(runsAfter).toEqual([0, 1]);
});
