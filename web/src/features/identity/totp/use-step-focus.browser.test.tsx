import { useRef, useState, type ReactElement } from "react";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { SettingsSection } from "@/components/settings-page";
import { held } from "@/test/server";
import { useStepFocus } from "./use-step-focus";

// What no page has yet. Where a step starts the keyboard, and whom it leaves
// alone, is tested on the setup's and the replacement's own pages.

/**
 * Step is a task's next step, which starts at its heading.
 */
function Step(): ReactElement {
  const heading = useRef<HTMLHeadingElement>(null);
  useStepFocus(() => heading.current, { later: true });
  return (
    <h3 ref={heading} tabIndex={-1}>
      Next step
    </h3>
  );
}

/**
 * Task is a section whose home is Start again, which stays: Continue gives way
 * to the next step once answer comes.
 */
function Task({ answer }: { answer: Promise<unknown> }): ReactElement {
  const opener = useRef<HTMLButtonElement>(null);
  const [next, setNext] = useState(false);
  return (
    <SettingsSection title="Task" about="In steps." home={() => opener.current}>
      <button ref={opener} type="button">
        Start again
      </button>
      {next ? (
        <Step />
      ) : (
        <button type="button" onClick={() => void answer.then(() => setNext(true))}>
          Continue
        </button>
      )}
    </SettingsSection>
  );
}

describe("useStepFocus", () => {
  // The home gets focus as Continue goes, before the step can take it.
  it("starts the next step at its heading where the section's home is a button", async () => {
    // Given
    const answer = held();
    await render(<Task answer={answer.promise} />);
    await userEvent.click(page.getByRole("button", { name: "Continue" }));

    // When
    answer.resolve();

    // Then
    await expect.element(page.getByRole("heading", { name: "Next step" })).toHaveFocus();
  });
});
