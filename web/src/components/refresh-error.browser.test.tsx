import { expect, it } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { ApiError } from "@/api/transport";
import { RefreshError } from "./refresh-error";
import { SettingsPage, SettingsSection } from "./settings-page";

it("says why a refresh failed in text as large as the sections' own", async () => {
  // Given
  const failure = {
    error: new ApiError("http", { status: 500 }),
    retrying: false,
    retry: () => {},
  } as const;

  // When
  await render(
    <SettingsPage title="Security" lead="How you sign in.">
      <RefreshError message="Couldn't check it." failure={failure} />
      <SettingsSection title="Password" about="What you sign in with.">
        <p>Changed today</p>
      </SettingsSection>
    </SettingsPage>,
  );

  // Then
  const said = page.getByText(/^Couldn't check it\./);
  await expect.element(said).toBeVisible();
  const size = (text: typeof said) => getComputedStyle(text.element()).fontSize;
  expect(size(said)).toBe(size(page.getByText("Changed today")));
});
