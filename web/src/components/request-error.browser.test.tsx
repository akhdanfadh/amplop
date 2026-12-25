import { expect, it } from "vite-plus/test";
import { render } from "vitest-browser-react";
import { RequestError } from "./request-error";

it("draws nothing for a refusal its fields show", async () => {
  // Given: no error of its own, a request that had a reference, and what to
  // do about a failure.
  const requestId = "req-7";

  // When
  const { container } = await render(
    <RequestError errors={[]} requestId={requestId}>
      <button type="button">Check</button>
    </RequestError>,
  );

  // Then
  expect(container).toBeEmptyDOMElement();
});
