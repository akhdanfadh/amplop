import { onlineManager } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import {
  redeemPasswordResetLinkBodyPasswordMax,
  redeemPasswordResetLinkBodyPasswordMin,
  type PasswordResetRequestResult,
} from "@/api/generated/model";
import { expectSignInForm } from "@/features/identity/test/helpers";
import { appRouter } from "@/test/app-router";
import { fakeClock } from "@/test/clock";
import { focusRingCut } from "@/test/focus-ring";
import { data, fakeServer, held, lose, memberSession, problem, type Server } from "@/test/server";
import { twoFrames } from "@/test/wait";

// The tests of a visitor's password reset pages, /forgot-password and
// /reset-password, through the app's own routes.

const accepted = 202;
const forbidden = 403;
const notFound = 404;
const unprocessable = 422;
const serverError = 500;

const requested: PasswordResetRequestResult = { status: "requested" };

const redeemPath = "/api/v0/password-reset/links/redeem";

/**
 * open shows the app at address, e.g. "/reset-password#secret=abc" for a
 * link with a secret, over server, a visitor's when left out, and returns
 * the router.
 */
async function open(address: string, server?: Server) {
  const router = await appRouter(address, server);
  await render(<RouterProvider router={router} />);
  return router;
}

/**
 * requesting returns a visitor's server that accepts a request for a
 * reset link.
 */
function requesting(): Server {
  const server = fakeServer();
  server.on("POST", "/api/v0/password-reset/links", () => data(requested, accepted));
  return server;
}

/**
 * linkGone returns a visitor's server that refuses every redeem: its link
 * no longer works.
 */
function linkGone(): Server {
  const server = fakeServer();
  server.on("POST", redeemPath, () =>
    problem(notFound, "/api/v0/problems/password-reset-link-invalid", {
      detail: "This link has expired, was already used, or is not valid. Ask for a new one.",
    }),
  );
  return server;
}

/**
 * resetting returns a visitor's server that changes the password with a
 * reset link.
 */
function resetting(): Server {
  const server = fakeServer();
  server.on("POST", redeemPath, () => data({ email: "ana@example.com" }));
  return server;
}

/**
 * resetWith fills the reset form, for the account of address, and sends it.
 */
async function resetWith(password: string, address = "ana@example.com") {
  await userEvent.type(page.getByRole("textbox", { name: "Email address" }), address);
  await userEvent.type(page.getByLabelText("New password", { exact: true }), password);
  await userEvent.type(page.getByLabelText("Confirm new password", { exact: true }), password);
  await userEvent.click(page.getByRole("button", { name: "Change password" }));
}

describe("password reset pages", () => {
  it("show an outcome as the title, which takes focus", async () => {
    await open("/forgot-password", requesting());
    await userEvent.type(page.getByRole("textbox", { name: "Email address" }), "ana@example.com");

    await userEvent.keyboard("{Enter}");

    const title = page.getByRole("heading", { name: "Check your email" });
    await expect.element(title).toHaveFocus();
    expect(focusRingCut(title.element())).toBeUndefined();
    // The address the link went to, on a line of its own.
    await expect.element(page.getByText("ana@example.com", { exact: true })).toBeVisible();
  });

  it("ask for an address, with nothing filled in, when opened by themselves", async () => {
    // When
    await open("/forgot-password");

    // Then
    await expect.element(page.getByText("Enter the email address you sign in with.")).toBeVisible();
    await expect.element(page.getByRole("textbox", { name: "Email address" })).toHaveValue("");
  });

  it("say what to expect after the first request, with nothing of a limit yet", async () => {
    // Given
    await open("/forgot-password", requesting());
    await userEvent.type(page.getByRole("textbox", { name: "Email address" }), "ana@example.com");

    // When
    await userEvent.click(page.getByRole("button", { name: "Send reset link" }));

    // Then
    await expect.element(page.getByRole("heading", { name: "Check your email" })).toBeVisible();
    await expect
      .element(
        page.getByText(
          "If this is the verified address of an active account, a reset link is on its way.",
          { exact: true },
        ),
      )
      .toBeVisible();
    await expect
      .element(
        page.getByText(
          "It can take a few minutes to arrive and expires in 1 hour. If nothing arrives, check your spam folder, then ask again.",
          { exact: true },
        ),
      )
      .toBeVisible();
    expect(page.getByText(/a few links a day/u).query()).toBeNull();
  });

  it("say that links a day are limited once one was asked for again", async () => {
    // Given
    await open("/forgot-password", requesting());
    await userEvent.type(page.getByRole("textbox", { name: "Email address" }), "ana@example.com");
    await userEvent.click(page.getByRole("button", { name: "Send reset link" }));
    await userEvent.click(page.getByRole("button", { name: "Ask again or change the address" }));

    // When
    await userEvent.click(page.getByRole("button", { name: "Send reset link" }));

    // Then
    await expect
      .element(
        page.getByText(
          "amplop sends only a few links a day to one address. If you've already asked several times, wait a day or ask your administrator.",
          { exact: true },
        ),
      )
      .toBeVisible();
  });

  it("offer another try when the answer to a request for a link is lost", async () => {
    // Given
    const server = fakeServer();
    server.on("POST", "/api/v0/password-reset/links", () => lose());
    await open("/forgot-password", server);
    await userEvent.type(page.getByRole("textbox", { name: "Email address" }), "ana@example.com");

    // When
    await userEvent.click(page.getByRole("button", { name: "Send reset link" }));

    // Then
    await expect
      .element(page.getByRole("alert"))
      .toHaveTextContent(
        "Can't reach amplop. The email might not have been sent. If nothing arrives in a few minutes, try again.",
      );
  });

  it("return to the form with the last address and focus in its field", async () => {
    await open("/forgot-password", requesting());
    await userEvent.type(page.getByRole("textbox", { name: "Email address" }), "ana@example.com");
    await userEvent.click(page.getByRole("button", { name: "Send reset link" }));

    await userEvent.click(page.getByRole("button", { name: "Ask again or change the address" }));

    const email = page.getByRole("textbox", { name: "Email address" });
    await expect.element(email).toHaveFocus();
    await expect.element(email).toHaveValue("ana@example.com");
  });

  it("end a page whose link no longer works, with a way to a new one", async () => {
    await open("/reset-password#secret=secret", linkGone());

    await resetWith("a long new password");

    await expect
      .element(page.getByRole("heading", { name: "This link no longer works" }))
      .toHaveFocus();
    await expect
      .element(page.getByRole("link", { name: "Ask for a new link" }))
      .toHaveAttribute("href", "/forgot-password");
  });

  it("start afresh with a new link pasted after one ended", async () => {
    const server = linkGone();
    const router = await open("/reset-password#secret=old", server);
    await resetWith("a long new password");
    await expect
      .element(page.getByRole("heading", { name: "This link no longer works" }))
      .toBeVisible();

    await router.navigate({ to: "/reset-password", hash: "secret=fresh" });
    await expect
      .element(page.getByRole("heading", { name: "Choose a new password" }))
      .toBeVisible();
    await resetWith("another long password");

    const redeems = () => server.requests.filter((asked) => asked.path === redeemPath);
    await expect.poll(() => redeems()).toHaveLength(2);
    expect(redeems().at(-1)?.body).toMatchObject({ secret: "fresh" });
  });

  it("say how to get a link when opened without one", async () => {
    // When
    await open("/reset-password");

    // Then
    await expect
      .element(page.getByRole("heading", { name: "Open the link from your email" }))
      .toBeVisible();
    await expect
      .element(page.getByRole("link", { name: "Ask for a new link" }))
      .toHaveAttribute("href", "/forgot-password");
  });

  it("land on sign-in with the account's email once its password is changed", async () => {
    // Given
    await open("/reset-password#secret=abc", resetting());

    // When
    await resetWith("a long new password");

    // Then
    await expect.element(page.getByRole("heading", { name: "Sign in to amplop" })).toBeVisible();
    await expect.element(page.getByText(/Your password is changed\./u)).toBeVisible();
    await expect
      .element(page.getByRole("textbox", { name: "Email address" }))
      .toHaveValue("ana@example.com");
  });

  it("do not open again on Back from sign-in, once the link is spent", async () => {
    // Given a reset whose link was opened after another page.
    const router = await open("/forgot-password", resetting());
    await router.navigate({ to: "/reset-password", hash: "secret=abc" });
    await expect
      .element(page.getByRole("heading", { name: "Choose a new password" }))
      .toBeVisible();
    await resetWith("a long new password");
    await expect.element(page.getByRole("heading", { name: "Sign in to amplop" })).toBeVisible();

    // When
    router.history.back();

    // Then
    await expect.element(page.getByRole("heading", { name: "Reset your password" })).toBeVisible();
  });

  it("keep what was typed when the answer to a reset is lost", async () => {
    // Given
    const server = resetting();
    server.once("POST", redeemPath, () => lose());
    await open("/reset-password#secret=abc", server);

    // When
    await resetWith("a long new password");

    // Then
    await expect
      .element(page.getByText(/Your password might not have been changed\. Try again\./u))
      .toBeVisible();
    await expect
      .element(page.getByRole("textbox", { name: "Email address" }))
      .toHaveValue("ana@example.com");
    await expect
      .element(page.getByLabelText("New password", { exact: true }))
      .toHaveValue("a long new password");
    await expect
      .element(page.getByLabelText("Confirm new password", { exact: true }))
      .toHaveValue("a long new password");
  });

  it("say an earlier try probably changed the password when a retry finds the link used", async () => {
    // Given a first try that changes the password, whose answer is lost.
    const server = linkGone();
    server.once("POST", redeemPath, () => lose());
    await open("/reset-password#secret=abc", server);
    await resetWith("a long new password");
    await expect
      .element(page.getByText(/Your password might not have been changed/u))
      .toBeVisible();

    // When
    await userEvent.click(page.getByRole("button", { name: "Change password" }));

    // Then
    await expect
      .element(page.getByRole("heading", { name: "Your password was probably changed" }))
      .toBeVisible();
  });

  it("ask for what is missing before anything is sent", async () => {
    // Given
    const server = resetting();
    await open("/reset-password#secret=abc", server);

    // When
    await userEvent.click(page.getByRole("button", { name: "Change password" }));

    // Then
    await expect.element(page.getByText("Confirm your new password.")).toBeVisible();
    expect(server.requests.filter((asked) => asked.path === redeemPath)).toHaveLength(0);
  });

  it("let a password manager fill in the address the account signs in with", async () => {
    // When
    await open("/forgot-password");

    // Then
    await expect
      .element(page.getByRole("textbox", { name: "Email address" }))
      .toHaveAttribute("autocomplete", "username");
  });

  it("take a failure away once the visitor edits the form", async () => {
    // Given
    const server = resetting();
    server.once("POST", redeemPath, () => lose());
    await open("/reset-password#secret=abc", server);
    await resetWith("a long new password");
    const failure = page.getByText(/Your password might not have been changed/u);
    await expect.element(failure).toBeVisible();

    // When
    await userEvent.type(page.getByRole("textbox", { name: "Email address" }), "x");

    // Then
    await expect.element(failure).not.toBeInTheDocument();
  });

  // Nothing on the page shows what is still in memory.
  it("drop the request, which holds the password, once the link no longer works", async () => {
    // Given
    const router = await open("/reset-password#secret=abc", linkGone());

    // When
    await resetWith("a long new password");

    // Then
    await expect
      .element(page.getByRole("heading", { name: "This link no longer works" }))
      .toBeVisible();
    const sent = router.options.context.queryClient.getMutationCache();
    await expect.poll(() => sent.getAll()).toHaveLength(0);
  });

  it("say how long the new password must be", async () => {
    // When
    await open("/reset-password#secret=abc");

    // Then
    await expect
      .element(page.getByLabelText("New password", { exact: true }))
      .toHaveAccessibleDescription(
        `Use ${redeemPasswordResetLinkBodyPasswordMin} to ${redeemPasswordResetLinkBodyPasswordMax} characters.`,
      );
  });

  it("keep waiting after a reset until sign-in opens, and send nothing again", async () => {
    // Given a reset that worked, and sign-in's page not here yet: its guard
    // asks nothing then, so no answer of the server's can hold it back. The
    // clock stands still, so the router's loading view never takes the form's
    // place.
    const clock = fakeClock();
    const server = resetting();
    const router = await open("/reset-password#secret=abc", server);
    const guard = vi
      .spyOn(router.routesById["/_auth/sign-in"].options, "beforeLoad")
      .mockImplementation(() => new Promise<void>(() => {}));
    await resetWith("a long new password");
    await expect.poll(() => guard.mock.calls.length).toBe(1);

    // When the visitor presses Enter in the form: a second click on the
    // button could count as a double click, which does nothing.
    const email = page.getByRole("textbox", { name: "Email address" });
    await userEvent.click(email);
    await userEvent.keyboard("{Enter}");

    // Then the count comes first: while the button waits, Enter submits
    // nothing, so after it the count could not fail.
    await clock.advance(100);
    expect(server.requests.filter((asked) => asked.path === redeemPath)).toHaveLength(1);
    await expect.element(page.getByRole("button", { name: "Changing..." })).toBeVisible();
    await expect.element(email).toHaveValue("ana@example.com");
  });

  it("give a fault's code for reporting it", async () => {
    // Given
    const server = resetting();
    server.once("POST", redeemPath, () => {
      const answer = problem(serverError);
      answer.headers.set("X-Request-ID", "req-7");
      return answer;
    });
    await open("/reset-password#secret=abc", server);

    // When
    await resetWith("a long new password");

    // Then
    await expect.element(page.getByText("Code for reporting this problem: req-7")).toBeVisible();
  });

  it("show why the server refused a password at its field", async () => {
    // Given
    const server = resetting();
    server.on("POST", redeemPath, () =>
      problem(unprocessable, "/api/v0/problems/validation-error", {
        errors: [{ location: "body.password", message: "Choose another password." }],
      }),
    );
    await open("/reset-password#secret=abc", server);

    // When
    await resetWith("a long new password");

    // Then
    await expect
      .element(page.getByLabelText("New password", { exact: true }))
      .toHaveAccessibleDescription(/Choose another password\./u);
  });

  it("name the form and tell its two show buttons apart", async () => {
    // When
    await open("/reset-password#secret=abc");

    // Then
    const form = page.getByRole("form", { name: "Choose a new password" });
    for (const name of ["Show new password", "Show new password confirmation"])
      // oxlint-disable-next-line no-await-in-loop -- one button at a time.
      await expect.element(form.getByRole("button", { name, exact: true })).toBeVisible();
  });

  it("let a password manager save the address with the new password", async () => {
    // When
    await open("/reset-password#secret=abc");

    // Then
    await expect
      .element(page.getByRole("textbox", { name: "Email address" }))
      .toHaveAttribute("autocomplete", "username");
    for (const name of ["New password", "Confirm new password"])
      // oxlint-disable-next-line no-await-in-loop -- one field at a time.
      await expect
        .element(page.getByLabelText(name, { exact: true }))
        .toHaveAttribute("autocomplete", "new-password");
  });

  it("lead from the end of a link to sign-in", async () => {
    // Given
    await open("/reset-password#secret=abc", linkGone());

    // When
    await resetWith("a long new password");

    // Then
    await expect
      .element(page.getByRole("link", { name: "Sign in" }))
      .toHaveAttribute("href", "/sign-in?prompt=login");
  });
});

/**
 * inAnasBrowser signs Ana in on server, and returns it.
 */
function inAnasBrowser(server: Server): Server {
  server.session = memberSession;
  return server;
}

describe("the password reset pages in a browser signed in to another account", () => {
  it("open sign-in for the account whose password changed", async () => {
    // Given
    const server = inAnasBrowser(resetting());
    server.on("POST", redeemPath, () => data({ email: "ben@example.com" }));
    await open("/reset-password#secret=abc", server);

    // When
    await resetWith("a long new password", "ben@example.com");

    // Then
    await expectSignInForm();
    await expect.element(page.getByText(/Your password is changed\./u)).toBeVisible();
    await expect
      .element(page.getByRole("textbox", { name: "Email address" }))
      .toHaveValue("ben@example.com");
  });

  it("lead from the end of a link to a new one", async () => {
    // Given
    await open("/reset-password#secret=abc", inAnasBrowser(linkGone()));
    await resetWith("a long new password", "ben@example.com");

    // When
    await userEvent.click(page.getByRole("link", { name: "Ask for a new link" }));

    // Then
    await expect.element(page.getByRole("heading", { name: "Reset your password" })).toBeVisible();
  });

  it("lead from the end of a link to sign-in", async () => {
    // Given
    await open("/reset-password#secret=abc", inAnasBrowser(linkGone()));
    await resetWith("a long new password", "ben@example.com");

    // When
    await userEvent.click(page.getByRole("link", { name: "Sign in" }));

    // Then
    await expectSignInForm();
  });

  it("lead from Forgot password back to sign-in", async () => {
    // Given
    await open("/forgot-password", inAnasBrowser(requesting()));

    // When
    await userEvent.click(page.getByRole("link", { name: "Back to sign in" }));

    // Then
    await expectSignInForm();
  });

  it("lead Back from sign-in through Forgot password to the form it was pressed on", async () => {
    // Given
    const router = await open("/sign-in?prompt=login", inAnasBrowser(requesting()));
    await userEvent.click(page.getByRole("link", { name: "Forgot password?" }));
    const forgot = page.getByRole("heading", { name: "Reset your password" });
    await expect.element(forgot).toBeVisible();
    await userEvent.click(page.getByRole("link", { name: "Back to sign in" }));
    await expectSignInForm();

    // When Back is pressed twice.
    router.history.back();
    await expect.element(forgot).toBeVisible();
    router.history.back();

    // Then
    await expectSignInForm();
  });
});

const emailField = () => page.getByRole("textbox", { name: "Email address" });
const checkingWords = () => page.getByText("Checking whether password resets are on...");
const resetsOff = () =>
  page.getByRole("heading", { name: "Password resets are off during maintenance" });

describe("the page that asks for a reset link, during maintenance", () => {
  it("shows no form, and says where an administrator finds the way in", async () => {
    // Given
    const server = requesting();
    server.on("GET", "/api/v0/maintenance", () => data({ underMaintenance: true }));

    // When
    await open("/forgot-password", server);

    // Then
    await expect.element(resetsOff()).toBeVisible();
    await expect.element(page.getByText("Try again later.", { exact: true })).toBeVisible();
    await expect
      .element(
        page.getByText(
          "If you're an administrator and can't sign in, see \"Administrator recovery\" in amplop's self-hosting guide.",
          { exact: true },
        ),
      )
      .toBeVisible();
    await expect.element(page.getByRole("link", { name: "Back to sign in" })).toBeVisible();
    expect(emailField().query()).toBeNull();
  });

  it("waits for the answer before it shows the form", async () => {
    // Given
    const server = requesting();
    const answer = held();
    server.on("GET", "/api/v0/maintenance", async () => {
      await answer.promise;
      return data({ underMaintenance: false });
    });
    await open("/forgot-password", server);
    await expect.element(checkingWords()).toBeVisible();
    expect(emailField().query()).toBeNull();

    // When
    answer.resolve();

    // Then
    await expect.element(emailField()).toBeVisible();
    expect(checkingWords().query()).toBeNull();
  });

  it("starts at the title once the answer says that resets are off", async () => {
    // Given
    const server = requesting();
    const answer = held();
    server.on("GET", "/api/v0/maintenance", async () => {
      await answer.promise;
      return data({ underMaintenance: true });
    });
    await open("/forgot-password", server);
    await expect.element(checkingWords()).toBeVisible();

    // When
    answer.resolve();

    // Then
    await expect.element(resetsOff()).toHaveFocus();
  });

  // React Query holds back a read while the browser says it is offline, unless
  // told otherwise, and the page would wait without a word.
  it("shows the form offline, whose failure says so", async () => {
    // Given
    const server = requesting();
    server.on("GET", "/api/v0/maintenance", () => lose());
    onTestFinished(() => onlineManager.setOnline(true));
    onlineManager.setOnline(false);

    // When
    await open("/forgot-password", server);

    // Then
    await expect.element(emailField()).toBeVisible();
  });

  it("shows the form when it can't tell, and keeps what was typed while it asks again", async () => {
    // Given
    const server = requesting();
    server.on("GET", "/api/v0/maintenance", () => problem(serverError));
    const router = await open("/forgot-password", server);
    await userEvent.type(emailField(), "ana@example.com");
    const asked = held();
    const answer = held();
    server.on("GET", "/api/v0/maintenance", async () => {
      asked.resolve();
      await answer.promise;
      return problem(serverError);
    });

    // When
    const reread = router.options.context.queryClient.invalidateQueries();
    await asked.promise;
    await twoFrames();

    // Then
    expect(emailField().element()).toHaveValue("ana@example.com");
    expect(emailField().element()).toHaveFocus();
    answer.resolve();
    await reread;
    await expect.element(emailField()).toHaveValue("ana@example.com");
  });

  it("says that resets are off once a request is refused for it", async () => {
    // Given
    const server = fakeServer();
    server.on("GET", "/api/v0/maintenance", () => problem(serverError));
    server.on("POST", "/api/v0/password-reset/links", () =>
      problem(forbidden, "/api/v0/problems/under-maintenance", {
        detail: "Password resets are off during maintenance. Try again later.",
      }),
    );
    await open("/forgot-password", server);

    // When
    await userEvent.type(emailField(), "ana@example.com");
    await userEvent.keyboard("{Enter}");

    // Then
    await expect
      .element(page.getByRole("alert"))
      .toHaveTextContent("Password resets are off during maintenance. Try again later.");
  });

  it("keeps the answer to a request sent before maintenance began", async () => {
    // Given
    const server = requesting();
    const router = await open("/forgot-password", server);
    await userEvent.type(emailField(), "ana@example.com");
    await userEvent.keyboard("{Enter}");
    const sent = page.getByRole("heading", { name: "Check your email" });
    await expect.element(sent).toBeVisible();
    server.on("GET", "/api/v0/maintenance", () => data({ underMaintenance: true }));

    // When
    await router.options.context.queryClient.invalidateQueries();
    await twoFrames();

    // Then
    expect(sent.query()).not.toBeNull();
  });
});
