import { expect, it } from "vite-plus/test";
import { render } from "vitest-browser-react";
import { RequestError } from "./request-error";

it("shows no reference for a refusal its fields show", async () => {
  // Given: no error of its own, and a request that had a reference.
  const requestId = "req-7";

  // When
  const { container } = await render(
    <RequestError errors={[]} requestId={requestId}>
      <button type="button">Check</button>
    </RequestError>,
  );

  // Then
  expect(container.textContent).toBe("Check");
});
