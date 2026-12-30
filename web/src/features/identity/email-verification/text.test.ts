import { describe, expect, it } from "vite-plus/test";
import { ApiError } from "@/api/transport";
import { sendErrorMessage } from "./text";
import { clockTime } from "@/lib/datetime";

const alreadyVerifiedProblem = {
  type: "/api/v0/problems/email-already-verified",
  detail: "Your email address is already verified.",
};
const notConfiguredProblem = {
  type: "/api/v0/problems/system-email-not-configured",
  detail: "Email can't be sent until an administrator sets up system email.",
};

describe("sendErrorMessage", () => {
  it.each([
    ["no response", new ApiError("network", { method: "POST" })],
    ["a timeout", new ApiError("timeout", { method: "POST" })],
    ["an unreadable result", new ApiError("response", { method: "POST", status: 200 })],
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
  ])("offers another link after %s", (_, err) => {
    // Given err, a send whose outcome is unknown.

    // When
    const said = sendErrorMessage(err);

    // Then
    expect(said).toContain(
      "The link might not have been sent. If no email arrives in a few minutes, send another.",
    );
    expect(said).not.toContain("still arrives");
  });

  // Go saves the link before sending, so even a failed send may deliver it.
  it("says a link from a failed send still works", () => {
    const err = new ApiError("http", {
      method: "POST",
      status: 502,
      problem: {
        type: "/api/v0/problems/email-not-sent",
        detail: "The email could not be sent. Try again later.",
      },
    });
    expect(sendErrorMessage(err)).toBe(
      "The email could not be sent. Try again later. If an email still arrives, its link works.",
    );
  });

  it("says when another link can be sent", () => {
    const err = new ApiError("http", {
      method: "POST",
      status: 429,
      retryAfter: "840",
      receivedAt: new Date(2026, 10, 1, 14, 30).getTime(),
      problem: { detail: "Too many verification links were sent recently." },
    });
    const at = clockTime.format(new Date(2026, 10, 1, 14, 44));
    expect(sendErrorMessage(err)).toBe(
      `Too many verification links were sent recently. Try again after ${at}.`,
    );
  });

  it.each([
    ["no system email", 409, notConfiguredProblem],
    ["an already verified address", 409, alreadyVerifiedProblem],
  ])("keeps the server's text for %s", (_, status, problem) => {
    const err = new ApiError("http", { method: "POST", status, problem });
    expect(sendErrorMessage(err)).toBe(problem.detail);
  });
});
