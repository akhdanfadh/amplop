import { describe, expect, it } from "vite-plus/test";
import { actionConsequence } from "./text";

describe("actionConsequence", () => {
  it.each([
    {
      name: "a reactivated member can sign in at once without maintenance",
      action: "reactivate",
      underMaintenance: false,
      says: /^They will be able to sign in as before, and /,
    },
    {
      name: "a reactivated member waits for the end of maintenance to sign in",
      action: "reactivate",
      underMaintenance: true,
      says: /they will be able to sign in as before once maintenance ends\./,
    },
    {
      name: "a deactivated member is signed out, also during maintenance",
      action: "deactivate",
      underMaintenance: true,
      says: /^They will be signed out of every browser/,
    },
  ] as const)("$name", ({ action, underMaintenance, says }) => {
    // When
    const said = actionConsequence(action, underMaintenance);

    // Then
    expect(said).toMatch(says);
  });
});
