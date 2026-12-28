import { expect, it, onTestFinished } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { Button } from "@/components/ui/button";

/**
 * messages finds what React Aria has screen readers say about a control, each
 * an image named by that control. Not found by its name, which goes with the
 * control.
 */
const messages = () => page.getByRole("log").getByRole("img").elements();

it("takes a test's messages for screen readers away after it", async () => {
  // Given a button that says that it works, which React Aria reads out.
  const { rerender } = await render(
    <Button isPending={false} working="Sending...">
      Send
    </Button>,
  );
  page.getByRole("button").element().focus();
  await rerender(
    <Button isPending working="Sending...">
      Send
    </Button>,
  );
  await expect.poll(messages).toHaveLength(1);

  // When the test ends and every afterEach has run, the setup's cleanup too.
  // Then
  onTestFinished(() => expect(messages()).toHaveLength(0));
});
