import { useState, type ReactElement } from "react";
import { describe, expect, it, onTestFinished } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { useStartTOTPEnrollment } from "@/api/generated/amplop";
import { androidBack } from "@/test/android-back";
import { holdClosing } from "@/test/hold-closing";
import { testQueryClient } from "@/test/query-client";
import { renderWithQueries } from "@/test/render-with-queries";
import { data, fakeServer, held, memberSession, problem, type Server } from "@/test/server";
import { PasswordDialog } from "./dialog";

const created = 201;
const unprocessable = 422;
const operation = "/api/v0/totp";
const answer = { secret: "JBSWY3DPEHPK3PXP", uri: "otpauth://totp/amplop" };

/**
 * Safe is a page's use of PasswordDialog: a button that opens the dialog, over
 * one of the operations that ask for the password.
 */
function Safe(): ReactElement {
  const [asking, setAsking] = useState(false);
  const mutation = useStartTOTPEnrollment({ mutation: { gcTime: 0 } });
  return (
    <>
      <button type="button" onClick={() => setAsking(true)}>
        Safe
      </button>
      <PasswordDialog
        question={
          asking
            ? {
                title: "Open the safe?",
                label: "Open the safe?",
                text: "Everyone can look inside.",
                reason: "this lets others in",
                button: "Open the safe",
                working: "Opening...",
                message: () => "The safe is still closed.",
                variables: (currentPassword) => ({ data: { currentPassword } }),
                onDone: () => setAsking(false),
              }
            : undefined
        }
        email="ana@example.com"
        mutation={mutation}
        onClose={() => setAsking(false)}
      />
    </>
  );
}

const dialog = () => page.getByRole("dialog");
const field = () => page.getByLabelText("Your amplop password", { exact: true });
const inDialog = (name: string) => dialog().getByRole("button", { name, exact: true });
const wrong = () => dialog().getByText("Enter your current password.");

/**
 * show opens the dialog over a server that takes any password. client is the
 * query client around it. openAgain presses the button behind the dialog, which
 * a pointer reaches only once the dialog has gone.
 */
async function show(client = testQueryClient()): Promise<{
  server: Server;
  openAgain: () => void;
}> {
  const server = fakeServer(memberSession).install();
  server.on("POST", operation, () => data(answer, created));
  await renderWithQueries(<Safe />, client);
  const opener = page.getByRole("button", { name: "Safe" });
  const behind = opener.element();
  await userEvent.click(opener);
  await expect.element(dialog()).toBeVisible();
  return {
    server,
    openAgain: () => behind.dispatchEvent(new MouseEvent("click", { bubbles: true })),
  };
}

/**
 * sendWrong sends a password that server finds wrong, and waits until the dialog
 * says so and can be closed again.
 */
async function sendWrong(server: Server): Promise<void> {
  server.once("POST", operation, () =>
    problem(unprocessable, "/api/v0/problems/invalid-password", {
      detail: "Enter your current password.",
      errors: [{ location: "body.currentPassword", message: "Enter your current password." }],
    }),
  );
  await userEvent.fill(field(), "a wrong password");
  await userEvent.keyboard("{Enter}");
  await expect.element(wrong()).toBeVisible();
  await expect.element(inDialog("Cancel")).toBeEnabled();
}

/**
 * fading waits until the dialog closes.
 */
async function fading(): Promise<void> {
  await expect.poll(() => dialog().element().closest("[data-exiting]")).not.toBeNull();
}

describe("PasswordDialog", () => {
  it("starts in the field, which reads what the write does and why it asks", async () => {
    // When
    await show();

    // Then
    await expect.element(field()).toHaveFocus();
    await expect
      .element(field())
      .toHaveAccessibleDescription(
        "Everyone can look inside. Enter the password you sign in with, since this lets others in.",
      );
    await expect.element(dialog().getByRole("form", { name: "Open the safe?" })).toBeVisible();
  });

  it("closes once the password is taken, and gives focus back", async () => {
    // Given
    const { server } = await show();

    // When
    await userEvent.fill(field(), "a long password");
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.element(page.getByRole("button", { name: "Safe" })).toHaveFocus();
    expect(server.requests.map(({ body }) => body)).toEqual([
      { currentPassword: "a long password" },
    ]);
  });

  it("stays while it sends, whatever would close it", async () => {
    // Given
    const pressBack = androidBack();
    const { server } = await show();
    const reply = held();
    onTestFinished(reply.resolve);
    server.once("POST", operation, async (_, earlier) => {
      await reply.promise;
      return earlier();
    });
    await userEvent.fill(field(), "a long password");
    await userEvent.keyboard("{Enter}");
    await expect.element(inDialog("Opening...")).toBeVisible();

    // When
    await userEvent.keyboard("{Escape}");
    expect(dialog().element().closest("[data-exiting]")).toBeNull();
    // Back is heard a moment after an Escape.
    await expect.poll(pressBack).toBe(true);

    // Then
    await expect.element(inDialog("Cancel")).toBeDisabled();
    expect(dialog().element().closest("[data-exiting]")).toBeNull();
  });

  it.each([
    { way: "Cancel", close: () => userEvent.click(inDialog("Cancel")) },
    { way: "Escape", close: () => userEvent.keyboard("{Escape}") },
    { way: "Android's Back", close: undefined },
  ])("closes by $way and keeps nothing of what was sent", async ({ close }) => {
    // Given
    const pressBack = androidBack();
    const client = testQueryClient();
    const { server } = await show(client);
    await sendWrong(server);

    // When
    await (close ? close() : pressBack());

    // Then
    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.element(page.getByRole("button", { name: "Safe" })).toHaveFocus();
    // Nothing visible says that the sent password is gone from memory too.
    await expect
      .poll(() =>
        JSON.stringify(
          client
            .getMutationCache()
            .getAll()
            .map(({ state }) => state),
        ),
      )
      .not.toContain("a wrong password");
    expect(server.requests).toHaveLength(1);
  });

  it("sends nothing while it fades", async () => {
    // Given
    const { server } = await show();
    await userEvent.fill(field(), "a long password");
    const letGo = holdClosing();
    await userEvent.click(inDialog("Cancel"));
    await fading();

    // When: forced, since a click waits for a button that no longer moves.
    await userEvent.click(inDialog("Open the safe"), { force: true });

    // Then
    letGo();
    await expect.element(dialog()).not.toBeInTheDocument();
    expect(server.requests).toEqual([]);
  });

  it("starts empty and in the field when it opens again as it fades", async () => {
    // Given
    const { server, openAgain } = await show();
    await sendWrong(server);
    holdClosing();
    await userEvent.keyboard("{Escape}");
    await fading();

    // When
    openAgain();

    // Then
    await expect.element(field()).toHaveValue("");
    await expect.element(field()).toHaveFocus();
    await expect.element(wrong()).not.toBeInTheDocument();
  });
});
