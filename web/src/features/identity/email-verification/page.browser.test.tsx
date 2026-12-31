import { onlineManager } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { getGetCurrentSessionQueryKey } from "@/api/generated/amplop";
import type { CurrentSession, EmailVerificationResult } from "@/api/generated/model";
import { retryDelay, retryOptions } from "@/api/retry";
import { sessionFreshMs } from "@/api/session";
import { appRouter } from "@/test/app-router";
import { fakeClock } from "@/test/clock";
import { data, fakeServer, held, lose, memberSession, problem, type Server } from "@/test/server";
import { repeatUntil, twoFrames } from "@/test/wait";
import { wordsShown } from "@/test/words-shown";

// The tests of /verify-email, the page a verification email's link opens,
// through the app's own routes.

const notFound = 404;
const conflict = 409;
const fault = 500;

const created = 201;

const redeemPath = "/api/v0/email-verifications/redeem";
const current = "/api/v0/sessions/current";
const linkAddress = "/verify-email#secret=abc";

/**
 * The member before their address is verified.
 */
const unverified: CurrentSession = { ...memberSession, emailVerified: false };

/**
 * open shows the app at address, e.g. "/verify-email#secret=abc" for a link
 * with a secret, over server, a visitor's when left out, and returns the
 * router.
 */
async function open(address: string, server?: Server) {
  const router = await appRouter(address, server);
  await render(<RouterProvider router={router} />);
  return router;
}

/**
 * brokenSessionRead returns a server whose session read fails with a
 * server fault, so the page cannot tell whether anyone is signed in.
 */
function brokenSessionRead(): Server {
  // With a session: without one the server answers the read a 401 itself.
  const server = fakeServer(memberSession);
  server.on("GET", "/api/v0/sessions/current", () =>
    problem(fault, "/api/v0/problems/internal-error", {
      detail: "Something went wrong on our side.",
    }),
  );
  return server;
}

/**
 * The server of each kind of person who opens the page: nobody signed in, a
 * member whose address is verified or not yet, or one whose session can't be
 * read.
 */
const serverOf = {
  "a visitor": () => fakeServer(),
  "a member": () => fakeServer(memberSession),
  "a member not verified yet": () => fakeServer(unverified),
  "a member whose session read fails": brokenSessionRead,
};

const everyone = [
  "a visitor",
  "a member",
  "a member not verified yet",
  "a member whose session read fails",
] as const;

/**
 * verifies has server verify email, the address of the link.
 */
function verifies(server: Server, email: string): void {
  const verified: EmailVerificationResult = { status: "verified", email };
  server.on("POST", redeemPath, () => {
    if (server.session?.email === email) server.session = memberSession;
    return data(verified);
  });
}

/**
 * openRefused opens the page over server with a link that no longer works, and
 * presses Verify email. It returns the router.
 */
async function openRefused(server: Server) {
  server.on("POST", redeemPath, () =>
    problem(notFound, "/api/v0/problems/email-verification-link-invalid", {
      detail: "This link has expired or is not valid. Ask for a new one.",
    }),
  );
  const router = await open(linkAddress, server);
  await userEvent.click(verify());
  await expect.element(title("This link no longer works")).toHaveFocus();
  return router;
}

const verify = () => page.getByRole("button", { name: "Verify email" });
const title = (name: string) => page.getByRole("heading", { level: 1, name });
const link = (name: string) => page.getByRole("link", { name, exact: true });

const security = "/settings/security";
const signInForSecurity = "/sign-in?prompt=login&redirect=%2Fsettings%2Fsecurity";

/**
 * How one gets to the two pages that say how to get a new link, and all that
 * each says.
 */
const withoutLink = [
  {
    opened: "without a link",
    show: (server: Server) => open("/verify-email", server),
    words:
      "Open the link from your email" +
      "This page needs the link from your verification email." +
      "You can ask for a new one in Security, once you're signed in. If your email address is already verified, you don't need one." +
      "Ask for a new link",
  },
  {
    opened: "with a link that no longer works",
    show: openRefused,
    words:
      "This link no longer works" +
      "This link has expired or is not valid. Ask for a new one." +
      "You do that in Security, once you're signed in. If your email address is already verified, you don't need one." +
      "Ask for a new link",
  },
];

describe("the verify-email page", () => {
  it.each(["a member", "a member not verified yet"] as const)(
    "leads %s home, and never to sign-in, once their address is verified",
    async (who) => {
      // Given
      const server = serverOf[who]();
      verifies(server, memberSession.email);
      await open(linkAddress, server);
      await expect.element(verify()).toBeVisible();
      const words = wordsShown();

      // When
      await userEvent.click(verify());

      // Then
      await expect.element(title("Your email address is verified")).toHaveFocus();
      await expect.element(page.getByText(memberSession.email)).toBeVisible();
      await expect.element(link("Go to home")).toHaveAttribute("href", "/");
      expect(words.filter((seen) => seen.includes("Sign in"))).toEqual([]);
    },
  );

  it.each(["since the page opened", "after the press"])(
    "says that the address is verified once amplop says who is signed in, asked %s",
    async (since) => {
      // Given a link that has worked, and a read of the session with no answer
      // yet.
      const server = fakeServer(unverified);
      const asked = held();
      const answered = held();
      const holdRead = () =>
        server.on("GET", current, async () => {
          asked.resolve();
          await answered.promise;
          return data(server.session);
        });
      server.on("POST", redeemPath, () => {
        if (since === "after the press") holdRead();
        server.session = memberSession;
        return data({ status: "verified", email: memberSession.email });
      });
      if (since === "since the page opened") holdRead();
      await open(linkAddress, server);
      await userEvent.click(verify());
      await asked.promise;
      await expect.poll(() => server.requests.map((sent) => sent.path)).toContain(redeemPath);
      await twoFrames();
      await expect.element(page.getByRole("button", { name: "Verifying..." })).toBeVisible();

      // When
      answered.resolve();

      // Then
      await expect.element(link("Go to home")).toBeVisible();
    },
  );

  it("leads home also when the read of the session after the press fails", async () => {
    // Given a member whose session the page has read.
    const server = fakeServer(unverified);
    server.on("POST", redeemPath, () => {
      server.on("GET", current, () => problem(fault, "/api/v0/problems/internal-error"));
      return data({ status: "verified", email: memberSession.email });
    });
    const router = await open(linkAddress, server);
    const { queryClient } = router.options.context;
    await expect.poll(() => queryClient.getQueryData(getGetCurrentSessionQueryKey())).toBeDefined();

    // When
    await userEvent.click(verify());

    // Then
    await expect.element(link("Go to home")).toBeVisible();
  });

  it("says that the address is verified also when the connection drops right after", async () => {
    // Given a member whose session the page has read, and a failed read that is
    // tried again, as in the app.
    const clock = fakeClock();
    const server = fakeServer(unverified);
    server.on("POST", redeemPath, () => {
      server.on("GET", current, () => {
        onlineManager.setOnline(false);
        return lose();
      });
      return data({ status: "verified", email: memberSession.email });
    });
    const router = await appRouter(linkAddress, server, (client) =>
      client.setDefaultOptions(retryOptions),
    );
    await render(<RouterProvider router={router} />);
    const { queryClient } = router.options.context;
    await expect.poll(() => queryClient.getQueryData(getGetCurrentSessionQueryKey())).toBeDefined();

    // When
    await userEvent.click(verify());

    // Then, once the read has used up its tries, still offline.
    await repeatUntil(
      () => clock.advance(retryDelay(0, undefined)),
      () => expect(title("Your email address is verified").query()).not.toBeNull(),
    );
    await expect.element(link("Go to home")).toBeVisible();
    expect(onlineManager.isOnline()).toBe(false);
  });

  it.each([
    { refusal: "a 404 that is not amplop's", answer: () => problem(notFound) },
    {
      refusal: "a 409 that says the link is invalid",
      answer: () => problem(conflict, "/api/v0/problems/email-verification-link-invalid"),
    },
  ])("keeps the form after $refusal", async ({ answer }) => {
    // Given
    const server = fakeServer(unverified);
    server.on("POST", redeemPath, answer);
    await open(linkAddress, server);

    // When
    await userEvent.click(verify());

    // Then
    await expect.element(page.getByRole("alert")).toHaveTextContent("It failed.");
    await expect.element(verify()).toBeVisible();
  });

  it.each([
    {
      failure: "the answer is lost",
      answer: () => lose(),
      words: () =>
        page
          .getByRole("alert")
          .getByText(
            "Can't reach amplop. Your email address might not have been verified. Try again.",
          ),
    },
    {
      failure: "the link no longer works",
      answer: () => problem(notFound, "/api/v0/problems/email-verification-link-invalid"),
      words: () => title("This link no longer works"),
    },
  ])(
    "says that $failure while amplop is still asked again who is signed in",
    async ({ answer, words }) => {
      // Given a read of the session that gets no answer after the press.
      const server = fakeServer(unverified);
      const asked = held();
      server.on("POST", redeemPath, () => {
        server.on("GET", current, () => {
          asked.resolve();
          return new Promise<Response>(() => {});
        });
        return answer();
      });
      await open(linkAddress, server);

      // When
      await userEvent.click(verify());

      // Then
      await asked.promise;
      await expect.element(words()).toBeVisible();
    },
  );

  it.each(everyone)(
    "leads %s to sign-in once another address is verified, and says nothing of who is signed in",
    async (who) => {
      // Given
      const server = serverOf[who]();
      verifies(server, "ben@example.com");
      await open(linkAddress, server);

      // When
      await userEvent.click(verify());

      // Then
      await expect.element(title("Your email address is verified")).toHaveFocus();
      await expect.element(link("Sign in")).toHaveAttribute("href", "/sign-in?prompt=login");
      expect(page.getByRole("main").element().textContent).toBe(
        "Your email address is verifiedben@example.comSign in",
      );
    },
  );

  it.each(
    withoutLink.flatMap((how) =>
      everyone.map((who) => ({
        how,
        who,
        to: who === "a member not verified yet" ? security : signInForSecurity,
      })),
    ),
  )("opened $how.opened tells $who the same, and leads to $to", async ({ how, who, to }) => {
    // When
    await how.show(serverOf[who]());

    // Then
    await expect.element(link("Ask for a new link")).toHaveAttribute("href", to);
    expect(page.getByRole("main").element().textContent).toBe(how.words);
  });

  it("says how to get a link before amplop says who is signed in", async () => {
    // Given
    const server = fakeServer(unverified);
    server.on("GET", current, () => new Promise<Response>(() => {}));

    // When
    await open("/verify-email", server);

    // Then
    await expect.element(title("Open the link from your email")).toBeVisible();
    await expect.element(link("Ask for a new link")).toHaveAttribute("href", signInForSecurity);
  });

  it("counts nobody as signed in once the session read earlier has ended", async () => {
    // Given the session of a member who may ask for a link, read too long ago
    // to count, whose cookie another tab signed out since.
    const router = await appRouter("/verify-email", fakeServer(), (client) =>
      client.setQueryData(
        getGetCurrentSessionQueryKey(),
        { data: unverified },
        { updatedAt: Date.now() - sessionFreshMs - 1 },
      ),
    );

    // When
    await render(<RouterProvider router={router} />);

    // Then
    await expect.element(link("Ask for a new link")).toHaveAttribute("href", signInForSecurity);
  });

  it("leads to Security through sign-in, also in a browser signed in to another account", async () => {
    // Given
    const server = fakeServer(memberSession);
    server.on("GET", "/api/v0/totp", () =>
      data({ status: "off", backupCodesLeft: 0, backupCodesWaiting: false, offered: false }),
    );
    server.on("GET", "/api/v0/sessions", () =>
      data({ sessions: [], maxSessions: 100, lastActiveDelaySeconds: 3600 }),
    );
    const router = await openRefused(server);
    await userEvent.click(link("Ask for a new link"));
    await expect.element(title("Sign in to amplop")).toBeVisible();
    server.on("POST", "/api/v0/sessions", () => {
      server.session = { ...unverified, email: "ben@example.com" };
      return data({ step: "complete" }, created);
    });
    await userEvent.fill(page.getByRole("textbox", { name: "Email address" }), "ben@example.com");
    await userEvent.fill(page.getByLabelText("Password", { exact: true }), "a long password");

    // When
    await userEvent.click(page.getByRole("button", { name: "Sign in" }));

    // Then
    await expect.element(title("Security")).toBeVisible();
    expect(router.state.location.pathname).toBe(security);
  });

  it("says how to get a link when Back leads to it from sign-in, since the page has forgotten its link", async () => {
    // Given
    const server = fakeServer(memberSession);
    verifies(server, "ben@example.com");
    const router = await open(linkAddress, server);
    await userEvent.click(verify());
    await userEvent.click(link("Sign in"));
    await expect.element(title("Sign in to amplop")).toBeVisible();

    // When
    router.history.back();

    // Then
    await expect.element(title("Open the link from your email")).toBeVisible();
  });
});
