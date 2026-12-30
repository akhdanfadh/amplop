import { describe, expect, it } from "vite-plus/test";
import type { ProblemType } from "@/api/generated/model";
import { ApiError } from "@/api/transport";
import { registrationClosed } from "./closed";

/**
 * refusal returns a received problem of type with status.
 */
function refusal(method: string, status: number, type: ProblemType, detail: string): ApiError {
  return new ApiError("http", { method, status, problem: { type, detail } });
}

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
