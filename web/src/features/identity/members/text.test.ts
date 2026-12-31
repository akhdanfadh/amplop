import { describe, expect, it } from "vite-plus/test";
import { reactivationWords } from "./text";

describe("reactivationWords", () => {
  it.each([
    {
      name: "a reactivated member can sign in at once without maintenance",
      underMaintenance: false,
      consequence: /^They will be able to sign in as before, and /,
      reason: "this lets them back in",
    },
    {
      name: "a reactivated member waits for the end of maintenance to sign in",
      underMaintenance: true,
      consequence: /they will be able to sign in as before once maintenance ends\./,
      reason: "this lets them back in once maintenance ends",
    },
  ])("$name", ({ underMaintenance, consequence, reason }) => {
    // When
    const said = reactivationWords(underMaintenance);

    // Then
    expect(said.consequence).toMatch(consequence);
    expect(said.reason).toBe(reason);
  });
});
