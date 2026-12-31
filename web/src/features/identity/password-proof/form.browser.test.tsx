import type { ReactElement } from "react";
import { describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { useStartTOTPEnrollment } from "@/api/generated/amplop";
import type { ApiError } from "@/api/transport";
import { boxesOf } from "@/test/layout";
import { testQueryClient } from "@/test/query-client";
import { renderWithQueries } from "@/test/render-with-queries";
import { data, fakeServer, held, memberSession, problem, type Server } from "@/test/server";
import { PasswordForm } from "./form";

const created = 201;
const unprocessable = 422;
const fault = 500;
const operation = "/api/v0/totp";
const answer = { secret: "JBSWY3DPEHPK3PXP", uri: "otpauth://totp/amplop" };

const field = () => page.getByLabelText("Your amplop password", { exact: true });
const button = () => page.getByRole("button", { name: "Open the safe" });

/**
 * SafeForm is a PasswordForm with words of its own, on one of the operations
 * that ask for the password, as two-factor's setup asks it. extra replaces or
 * adds props.
 */
function SafeForm(
  extra: Partial<Omit<Parameters<typeof PasswordForm>[0], "mutation" | "variables">>,
): ReactElement {
  const mutation = useStartTOTPEnrollment({ mutation: { gcTime: 0 } });
  return (
    <PasswordForm
      email="ana@example.com"
      label="Safe"
      fieldLabel="Your amplop password"
      lead="It keeps the safe closed to others."
      button="Open the safe"
      working="Opening..."
      onDone={() => {}}
      {...extra}
      mutation={mutation}
      variables={(currentPassword) => ({ data: { currentPassword } })}
    />
  );
}

/**
 * show renders SafeForm with extra, for a signed-in member of the returned
 * server, which takes any password. client is the query client around it.
 */
async function show(
  extra: Parameters<typeof SafeForm>[0] = {},
  client = testQueryClient(),
): Promise<Server> {
  const server = fakeServer(memberSession).install();
  server.on("POST", operation, () => data(answer, created));
  await renderWithQueries(<SafeForm {...extra} />, client);
  return server;
}

/**
 * send types a password and presses Enter.
 */
async function send(): Promise<void> {
  await userEvent.fill(field(), " pass word ");
  await userEvent.keyboard("{Enter}");
}

describe("PasswordForm", () => {
  it("takes its name, its field's, and its button's words from its caller", async () => {
    // When
    await show();

    // Then
    await expect.element(page.getByRole("form", { name: "Safe" })).toBeVisible();
    await expect
      .element(field())
      .toHaveAccessibleDescription("It keeps the safe closed to others.");
    await expect.element(button()).toBeVisible();
  });

  it("says that it works in its caller's words", async () => {
    // Given
    const server = await show();
    const reply = held();
    onTestFinished(reply.resolve);
    server.once("POST", operation, async (_, earlier) => {
      await reply.promise;
      return earlier();
    });

    // When
    await send();

    // Then
    await expect.element(page.getByRole("button", { name: "Opening..." })).toBeVisible();
  });

  it("sends the password as typed, hands on the answer, and keeps no password", async () => {
    // Given
    const onDone = vi.fn<(result: unknown) => void>();
    const client = testQueryClient();
    const server = await show({ onDone }, client);

    // When
    await send();

    // Then
    await expect.poll(() => onDone.mock.calls).toEqual([[{ data: answer }]]);
    expect(server.requests.map(({ body }) => body)).toEqual([{ currentPassword: " pass word " }]);
    await expect.element(field()).toHaveValue("");
    // Nothing visible says that the sent password is gone from memory too.
    await expect.poll(() => client.getMutationCache().getAll()).toEqual([]);
  });

  it("shows a wrong password on the field, and tells its caller", async () => {
    // Given
    const onDone = vi.fn<() => void>();
    const onRefused = vi.fn<(err: ApiError) => void>();
    const server = await show({ onDone, onRefused });
    server.once("POST", operation, () =>
      problem(unprocessable, "/api/v0/problems/invalid-password", {
        detail: "Enter your current password.",
        errors: [{ location: "body.currentPassword", message: "Enter your current password." }],
      }),
    );

    // When
    await send();

    // Then
    await expect
      .element(field())
      .toHaveAccessibleDescription(
        "It keeps the safe closed to others. Enter your current password.",
      );
    await expect.element(field()).toHaveAttribute("aria-invalid", "true");
    await expect
      .poll(() => onRefused.mock.calls.map(([err]) => err.status))
      .toEqual([unprocessable]);
    expect(onDone).not.toHaveBeenCalled();
    await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
  });

  it("asks for a password before it sends anything", async () => {
    // Given
    const server = await show();
    await userEvent.click(field());

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect
      .element(field())
      .toHaveAccessibleDescription("It keeps the safe closed to others. Enter your password.");
    expect(server.requests).toEqual([]);
  });

  // DESIGN.md "Forms": a reference only for faults.
  it("says what went wrong, with the code to report it, where its caller has no words", async () => {
    // Given
    const server = await show();
    server.once("POST", operation, () => {
      const reply = problem(fault);
      reply.headers.set("X-Request-ID", "req-7");
      return reply;
    });

    // When
    await send();

    // Then
    await expect
      .element(page.getByRole("alert"))
      .toHaveTextContent("It failed. This might not have worked. Try again.");
    await expect.element(page.getByText("Code for reporting this problem: req-7")).toBeVisible();
  });

  // DESIGN.md "Forms": a failure stands under the button, or just above the
  // bar of buttons that ends a dialog.
  it("says why it failed in its caller's words, under the button", async () => {
    // Given
    const server = await show({ message: () => "The safe is still closed." });
    server.once("POST", operation, () => problem(fault));

    // When
    await send();

    // Then
    const failure = page.getByRole("alert");
    await expect.element(failure).toHaveTextContent("The safe is still closed.");
    await expect.element(failure).toBeBelow(button());
  });

  it("puts what its caller adds beside the button", async () => {
    // When
    await show({ beside: <button type="button">Leave</button> });

    // Then
    await expect.element(page.getByRole("button", { name: "Leave" })).toBeLeftOf(button());
  });

  it("says why it failed above the button and what stands beside it", async () => {
    // Given
    const server = await show({ beside: <button type="button">Leave</button> });
    server.once("POST", operation, () => problem(fault));

    // When
    await send();

    // Then
    const failure = page.getByRole("alert");
    await expect.element(failure).toBeVisible();
    await expect.element(button()).toBeBelow(failure);
    await expect.element(page.getByRole("button", { name: "Leave" })).toBeBelow(failure);
  });

  it("shows a notice's paragraphs above the field, and reads them with it, first", async () => {
    // When
    await show({ notice: "The safe closed.\n\nNothing is lost." });

    // Then
    await expect
      .element(field())
      .toHaveAccessibleDescription(
        "The safe closed. Nothing is lost. It keeps the safe closed to others.",
      );
    const notice = page.getByText(/^The safe closed\./);
    await expect.element(field()).toBeBelow(notice);
    const letters = boxesOf(notice.element()).filter(({ width }) => width > 0);
    const [first, last] = [letters[0], letters.at(-1)];
    if (!first || !last) throw new Error("the notice has no letters");
    // An empty line stands between the two.
    expect(last.top - first.bottom).toBeGreaterThan(first.height);
  });

  // No role, label, or text finds the hidden field.
  it("tells a password manager whose password it asks for", async () => {
    // When
    await show();

    // Then
    await expect.element(field()).toHaveAttribute("autocomplete", "current-password");
    const username = field().element().closest("form")?.querySelector("[autocomplete=username]");
    expect(username).toHaveValue("ana@example.com");
    expect(username).not.toBeVisible();
  });
});
