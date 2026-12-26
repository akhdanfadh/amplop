import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import type { RegistrationAvailability } from "@/api/generated/model";
import { appRouter } from "@/test/app-router";
import { data, fakeServer, lose, problem, type Server } from "@/test/server";

// The tests of a visitor's registration pages, /register and
// /register/complete, through the app's own routes.

const notFound = 404;
const conflict = 409;
const unprocessable = 422;
const tooManyRequests = 429;
const badGateway = 502;

const linksPath = "/api/v0/registration/links";
const redeemPath = "/api/v0/registration/links/redeem";

/**
 * open shows the app at address, e.g. "/register/complete#secret=abc" for a
 * link with a secret, over server, and returns the router.
 */
async function open(address: string, server: Server) {
  const router = await appRouter(address, server);
  await render(<RouterProvider router={router} />);
  return router;
}

/**
 * registration returns a visitor's server that says whether registration
 * is open as availability does.
 */
function registration(availability: RegistrationAvailability): Server {
  const server = fakeServer();
  server.on("GET", "/api/v0/registration", () => data(availability));
  return server;
}

/**
 * fillCompleteForm types email and a password, twice, into the form that
 * creates an account.
 */
async function fillCompleteForm(email: string) {
  await userEvent.type(page.getByRole("textbox", { name: "Email address" }), email);
  await userEvent.type(page.getByLabelText("Password", { exact: true }), "a long new password");
  await userEvent.type(
    page.getByLabelText("Confirm password", { exact: true }),
    "a long new password",
  );
}

/**
 * sendLinkRequest types email into the sign-up form and sends it.
 */
async function sendLinkRequest(email: string) {
  await userEvent.type(page.getByRole("textbox", { name: "Email address" }), email);
  await userEvent.click(page.getByRole("button", { name: "Send sign-up link" }));
}

describe("registration's visitor pages", () => {
  it("send a sign-up link, say to check the inbox, and say that messages a day are limited", async () => {
    const server = registration({ open: true });
    server.on("POST", linksPath, () => data({ status: "requested" }));
    await open("/register", server);

    await sendLinkRequest("ana@example.com");

    await expect.element(page.getByRole("heading", { name: "Check your email" })).toBeVisible();
    await expect.element(page.getByText("ana@example.com")).toBeVisible();
    await expect.element(page.getByText("Look for a message at this address.")).toBeVisible();
    await expect.element(page.getByText(/^amplop sends only a few messages a day/u)).toBeVisible();
  });

  it("say when to ask again after too many requests", async () => {
    const server = registration({ open: true });
    server.on("POST", linksPath, () =>
      problem(tooManyRequests, "/api/v0/problems/registration-throttled", {
        detail: "Too many registration requests were made recently.",
        retryAfter: 600,
      }),
    );
    await open("/register", server);

    await sendLinkRequest("ana@example.com");

    await expect
      .element(
        page.getByText(/^Too many registration requests were made recently\. Try again after /),
      )
      .toBeVisible();
  });

  it("say a link from a failed send may still arrive and work", async () => {
    const server = registration({ open: true });
    server.on("POST", linksPath, () =>
      problem(badGateway, "/api/v0/problems/email-not-sent", {
        detail: "The email could not be sent. Try again later.",
      }),
    );
    await open("/register", server);

    await sendLinkRequest("ana@example.com");

    await expect
      .element(
        page.getByText(
          "The email could not be sent. Try again later. If an email still arrives, its link works.",
        ),
      )
      .toBeVisible();
  });

  it("turn to closed when a request finds registration closed", async () => {
    const server = registration({ open: false });
    server.once("GET", "/api/v0/registration", () => data({ open: true }));
    server.on("POST", linksPath, () =>
      problem(conflict, "/api/v0/problems/registration-closed", {
        detail: "Registration is not open right now.",
      }),
    );
    await open("/register", server);

    await sendLinkRequest("ana@example.com");

    await expect
      .element(page.getByRole("heading", { name: "Registration is closed" }))
      .toBeVisible();
  });

  it("land on sign-in with the new account's email once it is created", async () => {
    const server = registration({ open: false });
    server.on("POST", redeemPath, () => data({ id: 7, email: "ana@example.com" }, 201));
    await open("/register/complete#secret=abc", server);
    await fillCompleteForm("ana@example.com");

    await userEvent.click(page.getByRole("button", { name: "Create account" }));

    await expect.element(page.getByRole("heading", { name: "Sign in to amplop" })).toBeVisible();
    await expect.element(page.getByText(/Your account is created\./)).toBeVisible();
    await expect
      .element(page.getByRole("textbox", { name: "Email address" }))
      .toHaveValue("ana@example.com");
  });

  it("mark the email when the link was sent to another one", async () => {
    const server = fakeServer();
    server.on("POST", redeemPath, () =>
      problem(unprocessable, "/api/v0/problems/validation-error", {
        detail: "The request inputs are invalid.",
        errors: [
          { location: "body.email", message: "Enter the email address this link was sent to." },
        ],
      }),
    );
    await open("/register/complete#secret=abc", server);
    await fillCompleteForm("ana@example.com");

    await userEvent.click(page.getByRole("button", { name: "Create account" }));

    await expect
      .element(page.getByRole("textbox", { name: "Email address" }))
      .toHaveAccessibleDescription(/Enter the email address this link was sent to\./);
  });

  it("end the page when the email already has an account", async () => {
    const server = fakeServer();
    server.on("POST", redeemPath, () =>
      problem(conflict, "/api/v0/problems/registration-account-exists", {
        detail: "This email already has an account. Sign in instead.",
      }),
    );
    await open("/register/complete#secret=abc", server);
    await fillCompleteForm("ana@example.com");

    await userEvent.click(page.getByRole("button", { name: "Create account" }));

    await expect
      .element(page.getByRole("heading", { name: "You already have an account" }))
      .toBeVisible();
  });

  it("start afresh on sign-up with a new link pasted after one ended", async () => {
    const server = fakeServer();
    server.on("POST", redeemPath, () =>
      problem(notFound, "/api/v0/problems/registration-link-invalid", {
        detail: "This link has expired or is not valid. Ask for a new one.",
      }),
    );
    const router = await open("/register/complete#secret=old", server);
    await userEvent.type(page.getByRole("textbox", { name: "Email address" }), "ana@example.com");
    await userEvent.type(page.getByLabelText("Password", { exact: true }), "a long new password");
    await userEvent.type(
      page.getByLabelText("Confirm password", { exact: true }),
      "a long new password",
    );
    await userEvent.click(page.getByRole("button", { name: "Create account" }));
    await expect
      .element(page.getByRole("heading", { name: "This link no longer works" }))
      .toBeVisible();

    await router.navigate({ to: "/register/complete", hash: "secret=fresh" });

    await expect.element(page.getByRole("heading", { name: "Create your account" })).toBeVisible();
    expect(server.requests.filter((asked) => asked.path === redeemPath)).toHaveLength(1);
  });

  it("say an earlier try probably created the account when a retry finds it", async () => {
    const server = fakeServer();
    server.on("POST", redeemPath, () =>
      problem(conflict, "/api/v0/problems/registration-account-exists", {
        detail: "This email already has an account. Sign in instead.",
      }),
    );
    // The first try creates the account, but its answer is lost.
    server.once("POST", redeemPath, () => lose());
    await open("/register/complete#secret=abc", server);
    await fillCompleteForm("ana@example.com");
    await userEvent.click(page.getByRole("button", { name: "Create account" }));
    await expect.element(page.getByText(/Your account might not have been created/)).toBeVisible();

    await userEvent.click(page.getByRole("button", { name: "Create account" }));

    await expect
      .element(page.getByRole("heading", { name: "Your account was probably created" }))
      .toBeVisible();
    expect(server.requests.filter((asked) => asked.path === redeemPath)).toHaveLength(2);
  });

  it("end the page when a completion finds registration closed", async () => {
    const server = fakeServer();
    server.on("POST", redeemPath, () =>
      problem(conflict, "/api/v0/problems/registration-closed", {
        detail: "Registration is closed, and links sent before it closed no longer work.",
      }),
    );
    await open("/register/complete#secret=abc", server);
    await fillCompleteForm("ana@example.com");

    await userEvent.click(page.getByRole("button", { name: "Create account" }));

    await expect
      .element(page.getByRole("heading", { name: "Registration is closed" }))
      .toBeVisible();
    await expect
      .element(
        page.getByText(
          "Registration is closed, and links sent before it closed no longer work. Ask an administrator to open it again.",
        ),
      )
      .toBeVisible();
  });

  it("keep a title still when a check finds the form under it", async () => {
    await open("/register", registration({ open: true }));

    await expect.element(page.getByRole("textbox", { name: "Email address" })).toBeVisible();

    const header = page.getByRole("heading", { name: "Create an account" }).element().parentElement;
    expect(header?.getAnimations()).toEqual([]);
    // An entrance that already ran is in no list of animations by now, so
    // only its class (tw-animate-css's `animate-in`) shows there was one.
    expect(header?.className).not.toContain("animate-in");
  });

  it("say when registration is closed", async () => {
    await open("/register", registration({ open: false }));

    await expect
      .element(page.getByRole("heading", { name: "Registration is closed" }))
      .toHaveFocus();
  });
});
