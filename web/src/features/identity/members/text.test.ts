import { describe, expect, it } from "vite-plus/test";
import { changeWords } from "./text";

describe("changeWords", () => {
  it.each([
    {
      name: "without maintenance, a deactivated member is signed out",
      action: "deactivate",
      underMaintenance: false,
      consequence: /^They will be signed out of every browser/,
      reason: "this takes away their access",
    },
    {
      name: "under maintenance, a deactivated member is signed out too",
      action: "deactivate",
      underMaintenance: true,
      consequence: /^They will be signed out of every browser/,
      reason: "this takes away their access",
    },
    {
      name: "a reactivated member can sign in at once without maintenance",
      action: "reactivate",
      underMaintenance: false,
      consequence: /^They will be able to sign in as before, and /,
      reason: "this lets them back in",
    },
    {
      name: "a reactivated member waits for the end of maintenance to sign in",
      action: "reactivate",
      underMaintenance: true,
      consequence: /they will be able to sign in as before once maintenance ends\./,
      reason: "this lets them back in once maintenance ends",
    },
  ] as const)("$name", ({ action, underMaintenance, consequence, reason }) => {
    // When
    const said = changeWords(action, underMaintenance);

    // Then
    expect(said.consequence).toMatch(consequence);
    expect(said.reason).toBe(reason);
  });
});
