import { describe, expect, it, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { QueryClientProvider } from "@tanstack/react-query";
import { SignedOutPage } from "@/components/signed-out-page";
import type { ApiError } from "@/api/transport";
import { boxesOf } from "@/test/layout";
import { testQueryClient } from "@/test/query-client";
import { fakeServer, problem } from "@/test/server";
import { doubleTextSize } from "@/test/text-size";
import { narrowestWidth, phoneSize } from "@/test/viewport";
import { CodeForm } from "./code-form";
import { waitFor } from "@/test/wait";

const unauthorized = 401;
const forbidden = 403;
const unprocessable = 422;
const tooManyRequests = 429;
const fault = 500;

/**
 * challengeExpired answers a code with the attempt already expired.
 */
function challengeExpired(): Response {
  return problem(unauthorized, "/api/v0/problems/sign-in-challenge-invalid", {
    title: "Sign in again",
    detail: "Enter your email and password to start sign-in again.",
  });
}

describe("CodeForm", () => {
  it("takes a code typed as soon as the step opens", async () => {
    // A visitor's server; the test sends it nothing.
    fakeServer().install();
    await render(
      <QueryClientProvider client={testQueryClient()}>
        {/* As the sign-in page shows it: the title takes focus first. */}
        <SignedOutPage title="Verify your sign-in" step="code">
          <CodeForm
            address="ana@example.com"
            onDone={vi.fn<() => Promise<void>>()}
            onEnded={vi.fn<(err: ApiError) => void>()}
            onRestart={vi.fn<() => void>()}
          />
        </SignedOutPage>
      </QueryClientProvider>,
    );
    const code = page.getByRole("textbox", { name: "Authenticator code" });

    await expect.element(code).toHaveFocus();
    await userEvent.keyboard("123456");

    await expect.element(code).toHaveValue("123456");
    await expect
      .element(code)
      .toHaveAccessibleDescription("Enter the code from your authenticator app.");
  });

  it("takes a backup code in an empty field, typed as soon as the member turns to one", async () => {
    // Given
    fakeServer().install();
    await render(
      <QueryClientProvider client={testQueryClient()}>
        <CodeForm
          address="ana@example.com"
          onDone={vi.fn<() => Promise<void>>()}
          onEnded={vi.fn<(err: ApiError) => void>()}
          onRestart={vi.fn<() => void>()}
        />
      </QueryClientProvider>,
    );
    await expect.element(page.getByRole("textbox", { name: "Authenticator code" })).toHaveFocus();
    await userEvent.keyboard("123");

    // When
    await userEvent.click(page.getByRole("button", { name: "Use a backup code" }));
    await userEvent.keyboard("abcdefghjk");

    // Then: the whole code, so its field had focus and was empty.
    const code = page.getByRole("textbox", { name: "Backup code" });
    await expect.element(code).toHaveValue("abcdefghjk");
    await expect
      .element(code)
      .toHaveAccessibleDescription("Enter a backup code you haven't used yet.");
    await expect.element(page.getByRole("button", { name: "Use authenticator app" })).toBeVisible();
  });

  it.each([
    { kind: "Authenticator code", pasted: "123 456", code: "123456" },
    { kind: "Backup code", pasted: "abcde-fghjk", code: "abcdefghjk" },
  ])("fills in and sends a pasted $kind without its separator", async ({ kind, pasted, code }) => {
    // Given
    const server = fakeServer().install();
    server.on("POST", "/api/v0/sessions/totp", () => problem(tooManyRequests));
    await render(
      <QueryClientProvider client={testQueryClient()}>
        <CodeForm
          address="ana@example.com"
          onDone={vi.fn<() => Promise<void>>()}
          onEnded={vi.fn<(err: ApiError) => void>()}
          onRestart={vi.fn<() => void>()}
        />
      </QueryClientProvider>,
    );
    if (kind === "Backup code")
      await userEvent.click(page.getByRole("button", { name: "Use a backup code" }));
    const field = page.getByRole("textbox", { name: kind });
    await expect.element(field).toHaveFocus();

    // When: userEvent.paste only pastes what was copied, so the event carries
    // the code.
    const clipboardData = new DataTransfer();
    clipboardData.setData("text/plain", pasted);
    field.element().dispatchEvent(new ClipboardEvent("paste", { clipboardData, bubbles: true }));
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(field).toHaveValue(code);
    await expect.element(page.getByRole("alert")).toBeVisible();
    const sent = server.requests.filter(({ path }) => path === "/api/v0/sessions/totp");
    expect(sent.map(({ body }) => body)).toEqual([{ code }]);
  });

  it.each([
    { refusal: "a challenge no longer valid", answer: challengeExpired, status: unauthorized },
    { refusal: "a 403", answer: () => problem(forbidden), status: forbidden },
  ])(
    "reports an attempt ended by $refusal, for the page's end screen",
    async ({ answer, status }) => {
      // Given
      const server = fakeServer().install();
      server.on("POST", "/api/v0/sessions/totp", answer);
      const onEnded = vi.fn<(err: ApiError) => void>();
      await render(
        <QueryClientProvider client={testQueryClient()}>
          <CodeForm
            address="ana@example.com"
            onDone={vi.fn<() => Promise<void>>()}
            onEnded={onEnded}
            onRestart={vi.fn<() => void>()}
          />
        </QueryClientProvider>,
      );

      // When
      await userEvent.keyboard("123456{Enter}");

      // Then
      await waitFor(() => expect(onEnded).toHaveBeenCalledTimes(1));
      expect(onEnded.mock.calls[0]?.[0].status).toBe(status);
    },
  );

  it.each([
    { refusal: "a rejected code", answer: () => problem(unprocessable) },
    { refusal: "a server fault", answer: () => problem(fault) },
    { refusal: "a 401 that is not amplop's", answer: () => problem(unauthorized) },
  ])("keeps the attempt after $refusal", async ({ answer }) => {
    // Given
    const server = fakeServer().install();
    server.on("POST", "/api/v0/sessions/totp", answer);
    const onEnded = vi.fn<(err: ApiError) => void>();
    await render(
      <QueryClientProvider client={testQueryClient()}>
        <CodeForm
          address="ana@example.com"
          onDone={vi.fn<() => Promise<void>>()}
          onEnded={onEnded}
          onRestart={vi.fn<() => void>()}
        />
      </QueryClientProvider>,
    );

    // When
    await userEvent.keyboard("123456{Enter}");

    // Then
    await expect.element(page.getByRole("alert")).toBeVisible();
    expect(onEnded).not.toHaveBeenCalled();
  });

  it.each([
    { what: "changes the code", act: () => userEvent.keyboard("{Backspace}") },
    {
      what: "turns to a backup code",
      act: () => userEvent.click(page.getByRole("button", { name: "Use a backup code" })),
    },
  ])("drops why a code failed as the member $what", async ({ act }) => {
    // Given
    const server = fakeServer().install();
    server.on("POST", "/api/v0/sessions/totp", () => problem(tooManyRequests));
    await render(
      <QueryClientProvider client={testQueryClient()}>
        <CodeForm
          address="ana@example.com"
          onDone={vi.fn<() => Promise<void>>()}
          onEnded={vi.fn<(err: ApiError) => void>()}
          onRestart={vi.fn<() => void>()}
        />
      </QueryClientProvider>,
    );
    await userEvent.keyboard("123456{Enter}");
    await expect.element(page.getByRole("alert")).toBeVisible();
    await userEvent.click(page.getByRole("textbox", { name: "Authenticator code" }));

    // When
    await act();

    // Then
    await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
  });

  it("starts each line of the other kind's button at the left where large text wraps it", async () => {
    // Given
    await page.viewport(narrowestWidth, phoneSize.height);
    doubleTextSize();
    fakeServer().install();

    // When
    await render(
      <QueryClientProvider client={testQueryClient()}>
        <SignedOutPage title="Verify your sign-in" step="code">
          <CodeForm
            address="ana@example.com"
            onDone={vi.fn<() => Promise<void>>()}
            onEnded={vi.fn<(err: ApiError) => void>()}
            onRestart={vi.fn<() => void>()}
          />
        </SignedOutPage>
      </QueryClientProvider>,
    );

    // Then
    const other = page.getByRole("button", { name: "Use a backup code" });
    await expect.element(other).toBeVisible();
    // Where each line starts, by the line's top.
    const starts = new Map<number, number>();
    for (const { top, left } of boxesOf(other.element()))
      starts.set(top, Math.min(left, starts.get(top) ?? Infinity));
    expect(starts.size).toBeGreaterThan(1);
    expect(new Set([...starts.values()].map(Math.round)).size).toBe(1);
  });
});
