import { RouterProvider } from "@tanstack/react-router";
import { CheckIcon } from "lucide-react";
import { expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import type { TotpStatus } from "@/api/generated/model";
import { StatusBadge } from "@/components/status-badge";
import { appRouter } from "@/test/app-router";
import { adminSession, data, fakeServer, type Server } from "@/test/server";

const created = 201;
const twoFactorOff: TotpStatus = {
  status: "off",
  backupCodesLeft: 0,
  backupCodesWaiting: false,
  offered: true,
};

// The tests of the setup form, which the app shows until the first
// administrator exists, and of the notice on the page after it
// (SetupDoneNotice).

// A browser's own password manager pairs the new-password fields it finds,
// so only the administrator's password and its confirmation are those.
it("asks for the setup token as a code, apart from the new password", async () => {
  const server = fakeServer();
  server.on("GET", "/api/v0/setup", () => data({ status: "open" }));
  await render(<RouterProvider router={await appRouter("/setup", server)} />);

  const token = page.getByLabelText("Setup token", { exact: true });
  await expect.element(token).toHaveAttribute("autocomplete", "one-time-code");
  await expect
    .element(page.getByLabelText("Password", { exact: true }))
    .toHaveAttribute("autocomplete", "new-password");
});

/**
 * setUp opens the setup form on server and creates the administrator with
 * it, as an operator does.
 */
async function setUp(server: Server): Promise<void> {
  server.on("GET", "/api/v0/setup", () => data({ status: "open" }));
  await render(<RouterProvider router={await appRouter("/setup", server)} />);
  const password = "correct horse battery staple";
  await userEvent.fill(page.getByLabelText("Setup token", { exact: true }), "a".repeat(32));
  await userEvent.fill(page.getByLabelText("Email address"), "ana@example.com");
  await userEvent.fill(page.getByLabelText("Password", { exact: true }), password);
  await userEvent.fill(page.getByLabelText("Confirm password", { exact: true }), password);
  await userEvent.click(page.getByRole("button", { name: "Create administrator" }));
}

// features/identity/README.md, "The two-factor offer": setup signs them in,
// and leads to the offer.
it("asks to remove the setup token on the page after setup", async () => {
  const server = fakeServer();
  server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
  server.on("POST", "/api/v0/setup", () => {
    server.session = adminSession;
    server.on("GET", "/api/v0/setup", () => data({ status: "done" }));
    return data({ id: 1, email: "ana@example.com" }, created);
  });

  await setUp(server);

  await expect.element(page.getByRole("heading", { name: /^Turn on two/ })).toBeVisible();
  const notice = page.getByText(/Remove AMPLOP_SETUP_TOKEN/);
  await expect.element(notice).toBeVisible();
  // The risk stays right under the lead, which its "it" means.
  expect(notice).toBeBelow(page.getByText(/^Without it, anyone who knows your password/));
});

it("asks to remove the setup token on sign-in when setup didn't sign them in", async () => {
  const server = fakeServer();
  server.on("POST", "/api/v0/setup", () => {
    server.on("GET", "/api/v0/setup", () => data({ status: "done" }));
    return data({ id: 1, email: "ana@example.com" }, created);
  });

  await setUp(server);

  await expect.element(page.getByRole("button", { name: "Sign in" })).toBeVisible();
  await expect.element(page.getByText(/Remove AMPLOP_SETUP_TOKEN/)).toBeVisible();
});

// DESIGN.md "Colour": a status's text and icons stand on its own tint.
it("tells of a finished setup with an icon, in the colours of a success badge", async () => {
  // Given
  await render(
    <StatusBadge tone="success" icon={CheckIcon}>
      Badge
    </StatusBadge>,
  );
  const server = fakeServer();
  server.on("POST", "/api/v0/setup", () => {
    server.on("GET", "/api/v0/setup", () => data({ status: "done" }));
    return data({ id: 1, email: "ana@example.com" }, created);
  });

  // When
  await setUp(server);

  // Then
  await expect.element(page.getByText(/Remove AMPLOP_SETUP_TOKEN/)).toBeVisible();
  const notice = page.getByRole("status").element().firstElementChild;
  if (!notice) throw new Error("no notice");
  const { backgroundColor, color } = getComputedStyle(page.getByText("Badge").element());
  expect(getComputedStyle(notice)).toMatchObject({ backgroundColor, color });
  expect(notice.querySelector("svg")).toBeVisible();
});

it("sets the result and the setting's name apart in the notice after setup", async () => {
  // Given
  const server = fakeServer();
  server.on("POST", "/api/v0/setup", () => {
    server.on("GET", "/api/v0/setup", () => data({ status: "done" }));
    return data({ id: 1, email: "ana@example.com" }, created);
  });

  // When
  await setUp(server);

  // Then
  const notice = page.getByRole("status");
  await expect.element(notice.getByRole("strong")).toHaveTextContent("amplop is set up.");
  await expect.element(notice.getByRole("code")).toHaveTextContent("AMPLOP_SETUP_TOKEN");
});

it("says nothing of setup on sign-in when setup was done before", async () => {
  await render(<RouterProvider router={await appRouter("/sign-in", fakeServer())} />);

  await expect.element(page.getByRole("button", { name: "Sign in" })).toBeVisible();
  expect(page.getByText("amplop is set up.").elements()).toHaveLength(0);
});
