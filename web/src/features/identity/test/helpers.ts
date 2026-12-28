import { expect } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";

/**
 * expectNothingOfAna checks that no word of the page tells that Ana, or anyone,
 * is signed in here.
 */
export function expectNothingOfAna(): void {
  expect(document.body.textContent).not.toMatch(/ana@|signed in/i);
}

/**
 * expectSignInForm waits for sign-in's form, which says nothing of Ana, who is
 * signed in here.
 */
export async function expectSignInForm(): Promise<void> {
  await expect.element(page.getByRole("heading", { name: "Sign in to amplop" })).toBeVisible();
  expectNothingOfAna();
}
