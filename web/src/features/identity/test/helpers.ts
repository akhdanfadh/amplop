import { expect } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import { problem } from "@/test/server";

const unprocessable = 422;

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

/**
 * wrongPasswordText is what the server says of a wrong password where it asks
 * for the account's password again (invalidPasswordMessage in
 * identityapi/passwordproof.go).
 */
export const wrongPasswordText = "The password is incorrect. Enter the one you sign in with.";

/**
 * wrongPassword is the server's answer to a wrong password there.
 */
export function wrongPassword(): Response {
  return problem(unprocessable, "/api/v0/problems/invalid-password", {
    title: "Incorrect password",
    detail: wrongPasswordText,
    errors: [{ location: "body.currentPassword", message: wrongPasswordText }],
  });
}
