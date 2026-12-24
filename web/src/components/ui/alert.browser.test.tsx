import { expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { Alert, AlertDescription, AlertTitle } from "./alert";

// DESIGN.md "Colour": destructive is a status's text, never see-through.
it("describes a destructive alert in the colour of its title", async () => {
  // When
  await render(
    <Alert variant="destructive">
      <AlertTitle>Not sent</AlertTitle>
      <AlertDescription>The address is wrong.</AlertDescription>
    </Alert>,
  );

  // Then
  const title = getComputedStyle(page.getByText("Not sent").element());
  const description = getComputedStyle(page.getByText("The address is wrong.").element());
  expect(description.color).toBe(title.color);
});
