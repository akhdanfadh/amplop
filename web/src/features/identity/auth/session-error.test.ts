import { describe, expect, it } from "vite-plus/test";
import { ApiError } from "@/api/transport";
import { challengeEnded, sessionMessage } from "./session-error";

const httpStatus = {
  created: 201,
  unauthorized: 401,
  forbidden: 403,
  unprocessable: 422,
  internalServerError: 500,
};

describe("session request errors", () => {
  it.each([
    new ApiError("network", { method: "POST" }),
    new ApiError("timeout", { method: "POST" }),
    new ApiError("http", { method: "POST", status: httpStatus.internalServerError }),
    new ApiError("response", { method: "POST", status: httpStatus.created }),
  ])("says what might be, and the next step, when the outcome is unknown", (err) => {
    expect(sessionMessage(err, "sign-in")).toContain(
      "Signing in might not have worked. Check if you're signed in before trying again.",
    );
    expect(sessionMessage(err, "sign-out")).toContain("You might still be signed in. Try again.");
  });

  it("keeps a received rejection separate from an unknown outcome", () => {
    const err = new ApiError("network", {
      method: "POST",
      status: httpStatus.unauthorized,
      problem: { detail: "The email or password is incorrect." },
    });

    expect(sessionMessage(err, "sign-in")).toBe("The email or password is incorrect.");
  });

  it("puts the API's explanation before the next step", () => {
    const err = new ApiError("http", {
      method: "DELETE",
      status: httpStatus.internalServerError,
      problem: { title: "Internal error", detail: "Something went wrong on our side." },
    });

    expect(sessionMessage(err, "sign-out")).toBe(
      "Something went wrong on our side. You might still be signed in. Try again.",
    );
  });

  it("shows why a deactivated account cannot sign in", () => {
    const err = new ApiError("http", {
      method: "POST",
      status: httpStatus.forbidden,
      problem: {
        type: "/api/v0/problems/account-deactivated",
        detail: "This account is deactivated. Ask your administrator.",
      },
    });

    expect(sessionMessage(err, "sign-in")).toBe(
      "This account is deactivated. Ask your administrator.",
    );
  });
});

describe("code step errors", () => {
  const challengeInvalid = "/api/v0/problems/sign-in-challenge-invalid";

  it.each([
    ["a challenge no longer valid", httpStatus.unauthorized, challengeInvalid],
    ["a 403", httpStatus.forbidden, undefined],
  ])("ends the sign-in attempt on %s", (_, status, type) => {
    // Given the code step's refusal.
    const err = new ApiError("http", { method: "POST", status, problem: { type } });

    // When it is asked whether it ends the attempt.
    const ended = challengeEnded(err);

    // Then only starting again can go on.
    expect(ended).toBe(true);
  });

  it.each([
    ["a rejected code", new ApiError("http", { method: "POST", status: httpStatus.unprocessable })],
    ["a 5xx", new ApiError("http", { method: "POST", status: httpStatus.internalServerError })],
    ["no answer", new ApiError("network", { method: "POST" })],
    [
      "a 401 that is not amplop's",
      new ApiError("http", { method: "POST", status: httpStatus.unauthorized }),
    ],
  ])("keeps the sign-in attempt after %s", (_, err) => {
    // Given err, the code step's failure.
    // When it is asked whether it ends the attempt.
    const ended = challengeEnded(err);

    // Then another try may still work.
    expect(ended).toBe(false);
  });
});
