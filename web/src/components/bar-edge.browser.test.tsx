import type { ReactElement } from "react";
import { expect, it, vi } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { useStuck } from "./bar-edge";

/**
 * Bar says whether its bar has the line of one that content scrolls under.
 */
function Bar(): ReactElement {
  const { mark, stuck } = useStuck();
  return (
    <>
      <span ref={mark} />
      <p>{stuck ? "a line" : "no line"}</p>
    </>
  );
}

it.each([
  { ends: "away from the top", before: true, told: [true, false], says: "a line" },
  { ends: "at the top", before: false, told: [false, true], says: "no line" },
])("a bar has $says once quick scrolling ends $ends", async ({ before, told, says }) => {
  // Given: a browser tells several at once only on a busy page, so this one is
  // told what to say.
  let tell: ((sights: boolean[]) => void) | undefined;
  vi.stubGlobal(
    "IntersectionObserver",
    class {
      constructor(callback: (entries: { isIntersecting: boolean }[]) => void) {
        tell = (sights) => callback(sights.map((isIntersecting) => ({ isIntersecting })));
      }
      observe = () => undefined;
      disconnect = () => undefined;
    },
  );
  await render(<Bar />);
  tell?.([before]);
  await expect.element(page.getByText(before ? "no line" : "a line")).toBeInTheDocument();

  // When
  tell?.(told);

  // Then
  await expect.element(page.getByText(says)).toBeInTheDocument();
});
