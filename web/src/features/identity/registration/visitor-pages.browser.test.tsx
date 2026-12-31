import { onlineManager } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import {
  redeemRegistrationLinkBodyPasswordMax,
  redeemRegistrationLinkBodyPasswordMin,
  type RegistrationAvailability,
} from "@/api/generated/model";
import { expectSignInForm } from "@/features/identity/test/helpers";
import { appRouter } from "@/test/app-router";
import { askMaintenanceMs } from "@/api/updating";
import { fakeClock } from "@/test/clock";
import { data, fakeServer, held, lose, memberSession, problem, type Server } from "@/test/server";

// The tests of a visitor's registration pages, /register and
// /register/complete, through the app's own routes.

const forbidden = 403;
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
 * checking returns a visitor's server on which registration is open, and
 * answer, which lets it say so: until then it doesn't answer.
 */
function checking(): { server: Server; answer: () => void } {
  const check = held();
  const server = registration({ open: true });
  server.on("GET", "/api/v0/registration", async (_, earlier) => {
    await check.promise;
    return earlier();
  });
  return { server, answer: check.resolve };
}

const checkingWords = () => page.getByText("Checking whether registration is open...");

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
  it("say that they check whether registration is open", async () => {
    // Given
    const { server } = checking();

    // When
    await open("/register", server);

    // Then
    await expect.element(checkingWords()).toBeVisible();
  });

  it("have the form in place of the words on the check once registration is known to be open", async () => {
    // Given
    const { server, answer } = checking();
    await open("/register", server);
    await expect.element(checkingWords()).toBeVisible();

    // When
    answer();

    // Then
    await expect.element(page.getByRole("textbox", { name: "Email address" })).toBeVisible();
    expect(checkingWords().query()).toBeNull();
  });

  it("say that the password comes after the email", async () => {
    // When
    await open("/register", registration({ open: true }));

    // Then
    await expect
      .element(
        page.getByText("You'll get an email with a link to choose your password.", { exact: true }),
      )
      .toBeVisible();
  });

  it("send a sign-up link and say to check the inbox, with nothing of a limit yet", async () => {
    // Given
    const server = registration({ open: true });
    server.on("POST", linksPath, () => data({ status: "requested" }));
    await open("/register", server);

    // When
    await sendLinkRequest("ana@example.com");

    // Then
    await expect.element(page.getByRole("heading", { name: "Check your email" })).toBeVisible();
    await expect.element(page.getByText("ana@example.com")).toBeVisible();
    await expect.element(page.getByText("Look for a message at this address.")).toBeVisible();
    await expect
      .element(
        page.getByText(
          "A sign-up link expires in 24 hours. If nothing arrives in a few minutes, check the address above and your spam folder, then ask again.",
          { exact: true },
        ),
      )
      .toBeVisible();
    expect(page.getByText(/a few messages a day/u).query()).toBeNull();
  });

  it("say that messages a day are limited once a link was asked for again", async () => {
    // Given
    const server = registration({ open: true });
    server.on("POST", linksPath, () => data({ status: "requested" }));
    await open("/register", server);
    await sendLinkRequest("ana@example.com");
    await userEvent.click(page.getByRole("button", { name: "Ask again or change the address" }));

    // When
    await userEvent.click(page.getByRole("button", { name: "Send sign-up link" }));

    // Then
    await expect
      .element(
        page.getByText(
          "amplop sends only a few messages a day to one address. If you've already asked several times, wait a day or ask an administrator.",
          { exact: true },
        ),
      )
      .toBeVisible();
  });

  it("return to the form with the last address and focus in its field", async () => {
    // Given
    const server = registration({ open: true });
    server.on("POST", linksPath, () => data({ status: "requested" }));
    await open("/register", server);
    await sendLinkRequest("ana@example.com");

    // When
    await userEvent.click(page.getByRole("button", { name: "Ask again or change the address" }));

    // Then
    const email = page.getByRole("textbox", { name: "Email address" });
    await expect.element(email).toHaveFocus();
    await expect.element(email).toHaveValue("ana@example.com");
  });

  it("let the browser fill in the visitor's email address on the sign-up form", async () => {
    // When
    await open("/register", registration({ open: true }));

    // Then
    await expect
      .element(page.getByRole("textbox", { name: "Email address" }))
      .toHaveAttribute("autocomplete", "email");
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

  it("say nothing of an earlier refusal once registration opens again", async () => {
    // Given: a request that found registration closed.
    const availability = { open: true };
    const server = registration(availability);
    const refusal = "Registration is not open right now.";
    server.on("POST", linksPath, () => {
      availability.open = false;
      return problem(conflict, "/api/v0/problems/registration-closed", { detail: refusal });
    });
    const router = await open("/register", server);
    await sendLinkRequest("ana@example.com");
    await expect
      .element(page.getByRole("heading", { name: "Registration is closed" }))
      .toBeVisible();

    // When
    availability.open = true;
    await router.options.context.queryClient.invalidateQueries();

    // Then
    await expect.element(page.getByRole("button", { name: "Send sign-up link" })).toBeVisible();
    expect(page.getByText(refusal).elements()).toHaveLength(0);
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
    await expect
      .element(page.getByText(/Your account might not have been created\. Try again\./))
      .toBeVisible();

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
          "Registration is closed, and links sent before it closed no longer work. You'll need a new link once registration is open again.",
        ),
      )
      .toBeVisible();
  });

  it("keep a title still when a check finds the form under it", async () => {
    await open("/register", registration({ open: true }));

    await expect.element(page.getByRole("textbox", { name: "Email address" })).toBeVisible();

    // The computed name outlasts the entrance itself.
    const header = page.getByRole("heading", { name: "Create an account" }).element().parentElement;
    expect(header).toHaveStyle("animation-name: none");
  });

  it("say when registration is closed", async () => {
    await open("/register", registration({ open: false }));

    await expect
      .element(page.getByRole("heading", { name: "Registration is closed" }))
      .toHaveFocus();
  });

  it("say how to get a link when /register/complete opens without one", async () => {
    // When
    await open("/register/complete", fakeServer());

    // Then
    await expect
      .element(page.getByRole("heading", { name: "Open the link from your email" }))
      .toBeVisible();
    await expect
      .element(page.getByRole("link", { name: "Ask for a new link" }))
      .toHaveAttribute("href", "/register");
  });

  // Its address, /register, begins the page's own, /register/complete.
  it("offer a new link beside the form as another page, not the current one", async () => {
    // When
    await open("/register/complete#secret=abc", fakeServer());

    // Then
    const newLink = page.getByRole("link", { name: "Ask for a new link" });
    await expect.element(newLink).toHaveAttribute("href", "/register");
    await expect.element(newLink).not.toHaveAttribute("aria-current");
  });

  it("ask for what is missing before a completion is sent", async () => {
    // Given
    const server = fakeServer();
    await open("/register/complete#secret=abc", server);

    // When
    await userEvent.click(page.getByRole("button", { name: "Create account" }));

    // Then
    await expect.element(page.getByText("Confirm your password.")).toBeVisible();
    expect(server.requests.filter((asked) => asked.path === redeemPath)).toHaveLength(0);
  });

  // Nothing on the page shows what is still in memory.
  it("drop the request, which holds the password, once the account is created", async () => {
    // Given
    const server = fakeServer();
    server.on("POST", redeemPath, () => data({ id: 7, email: "ana@example.com" }, 201));
    const router = await open("/register/complete#secret=abc", server);
    await fillCompleteForm("ana@example.com");

    // When
    await userEvent.click(page.getByRole("button", { name: "Create account" }));

    // Then
    await expect.element(page.getByRole("heading", { name: "Sign in to amplop" })).toBeVisible();
    const sent = router.options.context.queryClient.getMutationCache();
    await expect.poll(() => sent.getAll()).toHaveLength(0);
  });

  it("say which address and password a new member enters", async () => {
    // When
    await open("/register/complete#secret=abc", fakeServer());

    // Then
    await expect
      .element(page.getByText("Choose the password you'll sign in with.", { exact: true }))
      .toBeVisible();
    await expect
      .element(page.getByRole("textbox", { name: "Email address" }))
      .toHaveAccessibleDescription("The address this link was sent to.");
    await expect
      .element(page.getByLabelText("Password", { exact: true }))
      .toHaveAccessibleDescription(
        `Use ${redeemRegistrationLinkBodyPasswordMin} to ${redeemRegistrationLinkBodyPasswordMax} characters.`,
      );
  });

  it("remember a lost try through a refusal after it", async () => {
    // Given a lost try that created the account, then a mistyped address.
    const server = fakeServer();
    server.on("POST", redeemPath, () =>
      problem(conflict, "/api/v0/problems/registration-account-exists", { detail: "Exists." }),
    );
    // Of two routes alike the later answers first.
    server.once("POST", redeemPath, () =>
      problem(unprocessable, "/api/v0/problems/validation-error", {
        errors: [
          { location: "body.email", message: "Enter the email address this link was sent to." },
        ],
      }),
    );
    server.once("POST", redeemPath, () => lose());
    await open("/register/complete#secret=abc", server);
    await fillCompleteForm("ana@example.com");
    const send = page.getByRole("button", { name: "Create account" });
    await userEvent.click(send);
    await expect.element(page.getByText(/might not have been created/)).toBeVisible();
    const email = page.getByRole("textbox", { name: "Email address" });
    await userEvent.fill(email, "anna@example.com");
    await userEvent.click(send);
    await expect
      .element(email)
      .toHaveAccessibleDescription(/Enter the email address this link was sent to\./);
    await userEvent.fill(email, "ana@example.com");

    // When
    await userEvent.click(send);

    // Then
    await expect
      .element(page.getByRole("heading", { name: "Your account was probably created" }))
      .toBeVisible();
  });

  it("lead only to sign-in once the email has an account", async () => {
    // Given
    const server = fakeServer();
    server.on("POST", redeemPath, () =>
      problem(conflict, "/api/v0/problems/registration-account-exists"),
    );
    await open("/register/complete#secret=abc", server);
    await fillCompleteForm("ana@example.com");

    // When
    await userEvent.click(page.getByRole("button", { name: "Create account" }));

    // Then
    await expect
      .element(page.getByRole("link", { name: "Sign in" }))
      .toHaveAttribute("href", "/sign-in?prompt=login");
    expect(page.getByRole("link", { name: "Ask for a new link" }).query()).toBeNull();
  });
});

describe("the registration pages in a browser signed in to another account", () => {
  it("open sign-in for the account just created", async () => {
    // Given
    const server = fakeServer(memberSession);
    server.on("POST", redeemPath, () => data({ id: 7, email: "ben@example.com" }, 201));
    await open("/register/complete#secret=abc", server);
    await fillCompleteForm("ben@example.com");

    // When
    await userEvent.click(page.getByRole("button", { name: "Create account" }));

    // Then
    await expectSignInForm();
    await expect.element(page.getByText(/Your account is created\./)).toBeVisible();
    await expect
      .element(page.getByRole("textbox", { name: "Email address" }))
      .toHaveValue("ben@example.com");
  });

  it("lead from the end of a sign-up link to sign-in", async () => {
    // Given
    const server = fakeServer(memberSession);
    server.on("POST", redeemPath, () =>
      problem(conflict, "/api/v0/problems/registration-account-exists"),
    );
    await open("/register/complete#secret=abc", server);
    await fillCompleteForm("ben@example.com");
    await userEvent.click(page.getByRole("button", { name: "Create account" }));

    // When
    await userEvent.click(page.getByRole("link", { name: "Sign in" }));

    // Then
    await expectSignInForm();
  });

  it("lead from Register to sign-in", async () => {
    // Given
    const server = registration({ open: true });
    server.session = memberSession;
    await open("/register", server);

    // When
    await userEvent.click(page.getByRole("link", { name: "Sign in" }));

    // Then
    await expectSignInForm();
  });
});

const signUpLink = "/register/complete#secret=abc";
const offDuringMaintenance = () =>
  page.getByRole("heading", { name: "You can't create an account during maintenance" });
const createAccount = () => page.getByRole("button", { name: "Create account" });

/**
 * maintained returns a visitor's server, under maintenance until the test
 * says otherwise.
 */
function maintained() {
  const server = fakeServer();
  const state = { server, under: true };
  server.on("GET", "/api/v0/maintenance", () => data({ underMaintenance: state.under }));
  return state;
}

/**
 * heldBack is maintained whose answers wait until answer is resolved.
 */
function heldBack() {
  const answer = held();
  const { server } = maintained();
  server.on("GET", "/api/v0/maintenance", async (_, earlier) => {
    await answer.promise;
    return earlier();
  });
  return { server, answer };
}

describe("the page of a sign-up link, during maintenance", () => {
  it("shows no form, and the form by itself once maintenance ends", async () => {
    // Given
    const clock = fakeClock();
    const state = maintained();
    await open(signUpLink, state.server);
    await expect.element(offDuringMaintenance()).toBeVisible();
    await expect
      .element(
        page.getByText(
          "Keep this tab open, and the form to create your account appears once maintenance ends.",
        ),
      )
      .toBeVisible();
    expect(createAccount().query()).toBeNull();

    // When
    state.under = false;
    await clock.advance(askMaintenanceMs);

    // Then
    await expect.element(createAccount()).toBeVisible();
    await expect.element(offDuringMaintenance()).not.toBeInTheDocument();
  });

  it("asks at once whether maintenance has ended as the tab shows", async () => {
    // Given
    const clock = fakeClock();
    const state = maintained();
    await open(signUpLink, state.server);
    await expect.element(offDuringMaintenance()).toBeVisible();
    state.under = false;

    // When
    window.dispatchEvent(new Event("visibilitychange"));
    await clock.advance(0);

    // Then
    await expect.element(createAccount()).toBeVisible();
  });

  it("says that it checks until the first answer comes", async () => {
    // Given
    const { server } = heldBack();

    // When
    await open(signUpLink, server);

    // Then
    await expect
      .element(page.getByText("Checking whether you can create an account..."))
      .toBeVisible();
    expect(createAccount().query()).toBeNull();
  });

  it("starts at the title once the first answer comes", async () => {
    // Given
    const { server, answer } = heldBack();
    await open(signUpLink, server);
    await expect
      .element(page.getByText("Checking whether you can create an account..."))
      .toBeVisible();

    // When
    answer.resolve();

    // Then
    await expect.element(offDuringMaintenance()).toHaveFocus();
  });

  // React Query holds back a read while the browser says it is offline, unless
  // told otherwise, and the page would wait without a word.
  it("shows the form offline, whose failure says so", async () => {
    // Given
    const { server } = maintained();
    server.on("GET", "/api/v0/maintenance", () => lose());
    onlineManager.setOnline(false);

    // When
    await open(signUpLink, server);

    // Then
    await expect.element(createAccount()).toBeVisible();
  });

  it("shows the form when it can't tell", async () => {
    // Given
    const { server } = maintained();
    server.on("GET", "/api/v0/maintenance", () => problem(badGateway));

    // When
    await open(signUpLink, server);

    // Then
    await expect.element(createAccount()).toBeVisible();
  });

  it("asks again when an earlier page of the tab read that there is none", async () => {
    // Given
    const state = maintained();
    state.under = false;
    const router = await open("/sign-in", state.server);
    await expect.element(page.getByRole("button", { name: "Sign in" })).toBeVisible();

    // When
    state.under = true;
    await router.navigate({ to: "/register/complete", hash: "secret=abc" });

    // Then
    await expect.element(offDuringMaintenance()).toBeVisible();
  });

  it("keeps the form and what was typed when maintenance starts after it shows, and says why it is refused", async () => {
    // Given
    const clock = fakeClock();
    const state = maintained();
    state.under = false;
    const detail = "You can't create an account during maintenance. Try again afterwards.";
    state.server.on("POST", redeemPath, () =>
      problem(forbidden, "/api/v0/problems/under-maintenance", { detail }),
    );
    await open(signUpLink, state.server);
    await fillCompleteForm("ana@example.com");

    // When
    state.under = true;
    await clock.advance(askMaintenanceMs);
    await userEvent.click(createAccount());

    // Then
    await expect.element(page.getByText(new RegExp(detail.replaceAll(".", "\\.")))).toBeVisible();
    await expect
      .element(page.getByRole("textbox", { name: "Email address" }))
      .toHaveValue("ana@example.com");
  });
});
