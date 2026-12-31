import { StrictMode } from "react";
import { describe, expect, it, vi } from "vite-plus/test";
import { userEvent, page } from "vite-plus/test/browser/context";
import { CatchBoundary } from "@tanstack/react-router";
import type { SignInResult } from "@/api/generated/model";
import { stripOf } from "@/test/layout";
import { data, fakeServer, held, problem } from "@/test/server";
import { stubRouter } from "@/test/stub-router";
import { SignInForm } from "./sign-in-form";
import { twoFrames, waitFor } from "@/test/wait";
import { repeatEnter } from "@/test/held-key";

const created = 201;
const unauthorized = 401;
const forbidden = 403;

/**
 * signedIn answers a sign-in with step: "complete", or "totp" when the
 * account needs its authenticator code next.
 */
function signedIn(step: SignInResult["step"]): Response {
  const result: SignInResult = { step };
  return data(result, created);
}

/**
 * refused answers a sign-in whose email or password is wrong.
 */
function refused(): Response {
  return problem(unauthorized, "/api/v0/problems/invalid-credentials");
}

/**
 * show renders the form in Strict Mode, as the app runs in development, on
 * a page of its own (its "Forgot password?" is a router link), on a
 * visitor's server that holds a sign-in until answer.send is called with
 * its answer. It returns the callbacks, the answer, the server, the query
 * client, and the rendered screen.
 */
async function show() {
  const server = fakeServer().install();
  const sent = held();
  const answer: { response?: Response; send: (response: Response) => void } = {
    send: (response) => {
      answer.response = response;
      sent.resolve();
    },
  };
  server.on("POST", "/api/v0/sessions", async () => {
    await sent.promise;
    return answer.response ?? refused();
  });
  const onDone = vi.fn<() => Promise<void>>();
  const onCodeRequired = vi.fn<(address: string) => void>();
  const onPasswordExpired = vi.fn<(address: string) => Promise<void>>();
  const { client, screen } = await stubRouter(
    <StrictMode>
      <CatchBoundary getResetKey={() => 0} errorComponent={() => <p>Crashed</p>}>
        <SignInForm
          onDone={onDone}
          onCodeRequired={onCodeRequired}
          onPasswordExpired={onPasswordExpired}
        />
      </CatchBoundary>
    </StrictMode>,
  );
  return { answer, server, client, onDone, onCodeRequired, onPasswordExpired, screen };
}

const email = () => page.getByRole("textbox", { name: "Email address" });
const password = () => page.getByLabelText("Password", { exact: true });

/**
 * signIn shows the form, fills it, and submits, as show returns.
 */
async function signIn() {
  const shown = await show();
  await userEvent.type(email(), "ana@example.com");
  await userEvent.type(password(), "a long password");
  await userEvent.click(page.getByRole("button", { name: "Sign in" }));
  await waitFor(() =>
    expect(shown.server.requests.map((asked) => `${asked.method} ${asked.path}`)).toContain(
      "POST /api/v0/sessions",
    ),
  );
  return shown;
}

describe("SignInForm", () => {
  it('puts "Forgot password?" on the label\'s line, after the password in Tab order', async () => {
    await show();
    const forgot = page.getByRole("link", { name: "Forgot password?" });

    await userEvent.click(email());
    await userEvent.tab();
    await expect.element(password()).toHaveFocus();
    await userEvent.tab();
    await expect.element(page.getByRole("button", { name: "Show password" })).toHaveFocus();
    await userEvent.tab();

    await expect.element(forgot).toHaveFocus();
    await expect
      .element(page.getByText("Password", { exact: true }))
      .toBeInside(() => stripOf(forgot));
  });

  it.each([
    ["complete", "onDone"],
    ["totp", "onCodeRequired"],
  ] as const)("reports a %s sign-in once", async (step, callback) => {
    const signedInWith = await signIn();

    signedInWith.answer.send(signedIn(step));

    await waitFor(() => expect(signedInWith[callback]).toHaveBeenCalledTimes(1));
  });

  it.each(["complete", "totp"] as const)(
    "ignores a %s sign-in that answers after the member left the form",
    async (step) => {
      const { answer, client, onDone, onCodeRequired, screen } = await signIn();

      // The member follows "Forgot password?" while the request runs.
      await screen.unmount();
      answer.send(signedIn(step));
      await waitFor(() => expect(client.isMutating()).toBe(0));
      // The awaited code resumes a task after the request settles.
      await new Promise((resolve) => setTimeout(resolve, 0));

      expect(onDone).not.toHaveBeenCalled();
      expect(onCodeRequired).not.toHaveBeenCalled();
    },
  );

  it("says it signs in until the page for an expired password shows", async () => {
    // Given
    const { answer, onPasswordExpired } = await signIn();
    const shows = held();
    onPasswordExpired.mockReturnValue(shows.promise);

    // When
    answer.send(problem(forbidden, "/api/v0/problems/password-expired"));
    await waitFor(() => expect(onPasswordExpired).toHaveBeenCalledWith("ana@example.com"));
    await twoFrames();

    // Then
    expect(page.getByRole("button", { name: "Signing in..." }).query()).not.toBeNull();
    shows.resolve();
    await expect.element(page.getByRole("button", { name: "Sign in" })).toBeVisible();
  });

  it("shows a refused sign-in under the button, not on the crash screen", async () => {
    const { answer } = await signIn();

    answer.send(refused());

    await expect.element(page.getByRole("alert")).toBeVisible();
    await expect.element(page.getByText("Crashed")).not.toBeInTheDocument();
  });

  it("shows no code to report under a refused sign-in", async () => {
    // Given an answer with a request code, as each of amplop's has.
    const { answer } = await signIn();
    const refusal = refused();
    refusal.headers.set("X-Request-ID", "req-7");

    // When
    answer.send(refusal);

    // Then
    await expect.element(page.getByRole("alert")).toBeVisible();
    expect(page.getByText(/^Code for reporting this problem/).query()).toBeNull();
  });

  it("drops why a sign-in failed as the member changes the password", async () => {
    // Given
    const { answer } = await signIn();
    answer.send(refused());
    await expect.element(page.getByRole("alert")).toBeVisible();

    // When
    await userEvent.type(password(), "x");

    // Then
    await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
  });

  // Each refusal counts toward the server's limit on failed sign-ins.
  it.each([
    ["the password", password],
    ["the button", () => page.getByRole("button", { name: "Sign in" })],
  ])("sends once for an Enter held in %s through a refusal", async (_where, control) => {
    // Given
    const { answer, server } = await show();
    answer.send(refused());
    await userEvent.type(email(), "ana@example.com");
    await userEvent.type(password(), "a long password");
    control().element().focus();
    await userEvent.keyboard("{Enter>}");
    await expect.element(page.getByRole("alert")).toBeVisible();

    // When
    await repeatEnter();

    // Then
    await userEvent.keyboard("{/Enter}");
    const signIns = server.requests.filter((asked) => asked.method === "POST");
    expect(signIns).toHaveLength(1);
  });
});
