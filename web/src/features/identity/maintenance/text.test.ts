import { describe, expect, it } from "vite-plus/test";
import { ApiError } from "@/api/transport";
import { endErrorMessage, endQuestion, startErrorMessage } from "./text";

describe("endQuestion", () => {
  it.each([
    {
      name: "after a restore, who comes back that the backup did not know",
      reason: "restore",
      text: "Everyone who is active in Members can sign in again. That includes anyone deactivated after the backup was made, unless you deactivated them again. Visitors can create member accounts if registration is open.",
    },
    {
      name: "of a maintenance started by hand, that everyone comes back",
      reason: "by-hand",
      text: "Everyone can use amplop again. Visitors can create member accounts if registration is open.",
    },
  ] as const)("says $name", ({ reason, text }) => {
    // When
    const question = endQuestion(reason);

    // Then
    expect(question.text).toBe(text);
  });
});

describe("startErrorMessage", () => {
  it.each([
    {
      name: "a lost answer leaves open whether maintenance started",
      err: new ApiError("network", { method: "PUT" }),
      said: "Can't reach amplop. Maintenance might not have started. Try again.",
    },
    {
      name: "a refusal says that it has not started, and why",
      err: new ApiError("http", {
        method: "PUT",
        status: 403,
        problem: { detail: "Only administrators can do this." },
      }),
      said: "Couldn't start maintenance. Only administrators can do this.",
    },
  ])("$name", ({ err, said }) => {
    // When
    const message = startErrorMessage(err);

    // Then
    expect(message).toBe(said);
  });
});

describe("endErrorMessage", () => {
  it.each([
    {
      name: "a lost answer leaves open whether maintenance ended",
      err: new ApiError("network", { method: "PUT" }),
      said: "Can't reach amplop. Maintenance might not have ended. Try again.",
    },
    {
      name: "a refusal says that it has not ended, and why",
      err: new ApiError("http", {
        method: "PUT",
        status: 403,
        problem: { detail: "Only administrators can do this." },
      }),
      said: "Couldn't end maintenance. Only administrators can do this.",
    },
  ])("$name", ({ err, said }) => {
    // When
    const message = endErrorMessage(err);

    // Then
    expect(message).toBe(said);
  });
});
