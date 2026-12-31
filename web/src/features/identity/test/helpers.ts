import { expect, onTestFinished } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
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

/**
 * accountPassword is what answerPasswordDialog types.
 */
export const accountPassword = "the account's password";

/**
 * answerPasswordDialog types a password in the open PasswordDialog and presses
 * its button named button.
 */
export async function answerPasswordDialog(button: string): Promise<void> {
  const dialog = page.getByRole("dialog");
  await userEvent.fill(
    dialog.getByLabelText("Your amplop password", { exact: true }),
    accountPassword,
  );
  await userEvent.click(dialog.getByRole("button", { name: button, exact: true }));
}

/**
 * watchPage runs look now and after every change to the page, also one that
 * the next change undoes before the screen shows it.
 */
export function watchPage(look: () => void): void {
  const watcher = new MutationObserver(look);
  watcher.observe(document.body, { childList: true, subtree: true, characterData: true });
  onTestFinished(() => watcher.disconnect());
  look();
}
