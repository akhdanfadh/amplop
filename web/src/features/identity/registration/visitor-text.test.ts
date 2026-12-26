import { describe, expect, it } from "vite-plus/test";
import type { ProblemType } from "@/api/generated/model";
import { ApiError } from "@/api/transport";
import {
  completeEnd,
  completeErrorMessage,
  endOf,
  registrationClosed,
  requested,
  requestErrorMessage,
} from "./visitor-text";

/**
 * refusal returns a received problem of type with status.
 */
function refusal(method: string, status: number, type: ProblemType, detail: string): ApiError {
  return new ApiError("http", { method, status, problem: { type, detail } });
}

describe("requested", () => {
  // The same answer whether or not the email has an account.
  it("points to the inbox without saying what was sent", () => {
    expect(requested).toEqual({
      lead: "Look for a message at this address.",
      body: "A sign-up link expires in 24 hours. If nothing arrives in a few minutes, check your spam folder.",
      limit:
        "amplop sends only a few messages a day to one address. If you've asked several times today, try again tomorrow or ask an administrator.",
    });
  });
});

describe("registrationClosed", () => {
  it("finds a refusal because registration is not open", () => {
    const err = refusal(
      "POST",
      409,
      "/api/v0/problems/registration-closed",
      "Registration is not open right now.",
    );

    expect(registrationClosed(err)).toBe(true);
  });

  it("ignores other conflicts", () => {
    const err = refusal(
      "POST",
      409,
      "/api/v0/problems/registration-account-exists",
      "This email already has an account. Sign in instead.",
    );

    expect(registrationClosed(err)).toBe(false);
  });
});

describe("requestErrorMessage", () => {
  it("keeps the server's text for a refusal", () => {
    const err = refusal(
      "POST",
      409,
      "/api/v0/problems/registration-closed",
      "Registration is not open right now.",
    );

    expect(requestErrorMessage(err)).toBe("Registration is not open right now.");
  });

  // Go saves the link before sending it, so a failed send may still deliver.
  it("says a link from a failed send still works", () => {
    const err = refusal(
      "POST",
      502,
      "/api/v0/problems/email-not-sent",
      "The email could not be sent. Try again later.",
    );

    expect(requestErrorMessage(err)).toBe(
      "The email could not be sent. Try again later. If an email still arrives, its link works.",
    );
  });

  it.each([
    ["no answer", new ApiError("network", { method: "POST" })],
    [
      "a 502 that a proxy explains",
      new ApiError("http", {
        method: "POST",
        status: 502,
        problem: { title: "Bad Gateway" },
      }),
    ],
    [
      "a failure of another status, whatever its problem says",
      new ApiError("http", {
        method: "POST",
        status: 500,
        problem: { type: "/api/v0/problems/email-not-sent" },
      }),
    ],
  ])("offers another try after %s", (_, err) => {
    // Given err, a send whose outcome is unknown.

    // When
    const said = requestErrorMessage(err);

    // Then
    expect(said).toContain(
      "The email might not have been sent. If nothing arrives in a few minutes, try again.",
    );
    expect(said).not.toContain("still arrives");
  });
});

describe("completeEnd", () => {
  it.each([
    [
      404,
      "/api/v0/problems/registration-link-invalid",
      "This link has expired or is not valid. Ask for a new one.",
      "link-invalid",
    ],
    [
      409,
      "/api/v0/problems/registration-account-exists",
      "This email already has an account. Sign in instead.",
      "account-exists",
    ],
  ] as const)("ends the page on %i %s", (status, type, detail, end) => {
    expect(completeEnd(refusal("POST", status, type, detail))).toBe(end);
  });

  // Closing deletes every link, so the same link cannot work again.
  it("ends the page when registration is closed", () => {
    const err = refusal(
      "POST",
      409,
      "/api/v0/problems/registration-closed",
      "Registration is closed, and links sent before it closed no longer work.",
    );

    expect(completeEnd(err)).toBe("closed");
  });
});

describe("completeErrorMessage", () => {
  it("keeps the server's text for a refusal", () => {
    const err = refusal(
      "POST",
      404,
      "/api/v0/problems/registration-link-invalid",
      "This link has expired or is not valid. Ask for a new one.",
    );

    expect(completeErrorMessage(err)).toBe(
      "This link has expired or is not valid. Ask for a new one.",
    );
  });

  // A try after the account was created answers that it exists.
  it("asks for another try when the account might not have been created", () => {
    expect(completeErrorMessage(new ApiError("network", { method: "POST" }))).toBe(
      "Can't reach amplop. Your account might not have been created. Try again.",
    );
  });
});

describe("endOf", () => {
  const spent = refusal(
    "POST",
    404,
    "/api/v0/problems/registration-link-invalid",
    "This link has expired or is not valid. Ask for a new one.",
  );

  it("offers a new link for a link that no longer works", () => {
    expect(endOf(spent, "link-invalid", "refused")).toEqual({
      title: "This link no longer works",
      message: "This link has expired or is not valid. Ask for a new one.",
      links: ["new-link", "sign-in"],
    });
  });

  const exists = refusal(
    "POST",
    409,
    "/api/v0/problems/registration-account-exists",
    "This email already has an account. Sign in instead.",
  );

  // After a try whose answer was lost, that try most likely made the account.
  it("points to sign-in after a try with an unknown outcome", () => {
    expect(endOf(exists, "account-exists", "unknown")).toEqual({
      title: "Your account was probably created",
      message:
        "An earlier try probably created your account. Sign in with the password you sent then. If you're not sure which one that was, reset your password from the sign-in page.",
      links: ["sign-in"],
    });
  });

  it("points to sign-in for an email with an account", () => {
    expect(endOf(exists, "account-exists", "refused")).toEqual({
      title: "You already have an account",
      message: "This email already has an account. Sign in instead.",
      links: ["sign-in"],
    });
  });

  it("asks for an administrator when registration is closed", () => {
    const closed = refusal(
      "POST",
      409,
      "/api/v0/problems/registration-closed",
      "Registration is closed, and links sent before it closed no longer work.",
    );

    expect(endOf(closed, "closed", "refused")).toEqual({
      title: "Registration is closed",
      message:
        "Registration is closed, and links sent before it closed no longer work. Ask an administrator to open it again.",
      links: ["sign-in"],
    });
  });

  it("says an earlier try may have made the account when a close or an expiry ends the page", () => {
    const closed = refusal(
      "POST",
      409,
      "/api/v0/problems/registration-closed",
      "Registration is closed, and links sent before it closed no longer work.",
    );
    const expired = refusal(
      "POST",
      404,
      "/api/v0/problems/registration-link-invalid",
      "This link has expired or is not valid. Ask for a new one.",
    );
    const maybeCreated =
      " An earlier try may have created your account: sign in with the password you sent then.";

    expect(endOf(closed, "closed", "unknown").message).toBe(
      `Registration is closed, and links sent before it closed no longer work. Ask an administrator to open it again.${maybeCreated}`,
    );
    expect(endOf(expired, "link-invalid", "unknown").message).toBe(
      `This link has expired or is not valid. Ask for a new one.${maybeCreated}`,
    );
  });
});
