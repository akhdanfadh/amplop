import { describe, expect, it } from "vite-plus/test";
import type { ProblemType } from "@/api/generated/model";
import { ApiError } from "@/api/transport";
import { completeEnd } from "./text";

const linkInvalidType: ProblemType = "/api/v0/problems/password-reset-link-invalid";
const linkInvalidDetail =
  "This link has expired, was already used, or is not valid. Ask for a new one.";

/**
 * refusal returns a received problem of type with status.
 */
function refusal(status: number, type: ProblemType, detail?: string): ApiError {
  return new ApiError("http", { method: "POST", status, problem: { type, detail } });
}

describe("completeEnd", () => {
  const spent = refusal(404, linkInvalidType, linkInvalidDetail);

  it("offers a new link for a link that no longer works", () => {
    expect(completeEnd(spent, "refused")).toEqual({
      title: "This link no longer works",
      message: linkInvalidDetail,
      links: ["new-link", "sign-in"],
    });
  });

  it("words a refusal without detail", () => {
    expect(completeEnd(refusal(404, linkInvalidType), "refused")?.message).toBe(
      "This link no longer works. Ask for a new one.",
    );
  });

  // A reset deletes its link, so the unknown try likely worked.
  it("points to sign-in after a try with an unknown outcome", () => {
    expect(completeEnd(spent, "unknown")).toEqual({
      title: "Your password was probably changed",
      message:
        "This link no longer works, so an earlier try probably changed your password. Sign in with the password you sent then. If you're not sure which one that was, ask for a new link.",
      links: ["sign-in", "new-link"],
    });
  });

  it("goes on after other refusals", () => {
    expect(completeEnd(refusal(404, "/api/v0/problems/not-found"), "refused")).toBeUndefined();
    expect(
      completeEnd(refusal(422, "/api/v0/problems/validation-error"), "refused"),
    ).toBeUndefined();
  });

  // The actual status decides, so a failure that may have reset is not
  // taken for a spent link.
  it("goes on after the type under another status", () => {
    expect(
      completeEnd(refusal(500, linkInvalidType, linkInvalidDetail), "refused"),
    ).toBeUndefined();
    const misstated = new ApiError("http", {
      method: "POST",
      status: 500,
      problem: { type: linkInvalidType, status: 404 },
    });
    expect(completeEnd(misstated, "refused")).toBeUndefined();
  });

  it("goes on after a 404 without a problem", () => {
    const bare = new ApiError("http", { method: "POST", status: 404 });
    expect(completeEnd(bare, "refused")).toBeUndefined();
  });
});
