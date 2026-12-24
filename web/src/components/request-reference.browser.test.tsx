import { expect, it } from "vite-plus/test";
import { render } from "vitest-browser-react";
import { RequestReference } from "./request-reference";

it("shows nothing for a failure that has no reference", async () => {
  // Given: the API never answered, so it gave none.
  const id = undefined;

  // When
  const { container } = await render(<RequestReference id={id} />);

  // Then
  expect(container.textContent).toBe("");
});
