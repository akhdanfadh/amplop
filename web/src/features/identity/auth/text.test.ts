import { describe, expect, it } from "vite-plus/test";
import { ApiError } from "@/api/transport";
import { signOutFailure, stillChanging } from "./text";

const forbidden = 403;
const fault = 500;

/**
 * A Sign out amplop failed at, whose answer had a code.
 */
const failed = new ApiError("http", { method: "DELETE", status: fault, requestId: "req-7" });

describe("signOutFailure", () => {
  it.each([
    {
      name: "says it failed while the session lives",
      err: failed,
      found: "signed-in",
      online: true,
      words: {
        title: "You're still signed in",
        description:
          "amplop couldn't sign you out. On a shared computer, try again before you leave.",
        requestId: "req-7",
      },
    },
    {
      name: "gives amplop's reason after a fault",
      err: new ApiError("http", {
        method: "DELETE",
        status: fault,
        requestId: "req-7",
        problem: { detail: "Something went wrong on our side." },
      }),
      found: "unknown",
      online: true,
      words: {
        title: "You might still be signed in",
        description:
          "Something went wrong on our side. On a shared computer, try again before you leave.",
        requestId: "req-7",
      },
    },
    {
      name: "says amplop can't be reached",
      err: new ApiError("network", { method: "DELETE" }),
      found: "unknown",
      online: true,
      words: {
        title: "You might still be signed in",
        description: "Can't reach amplop. On a shared computer, try again before you leave.",
        requestId: undefined,
      },
    },
    {
      name: "gives the advice alone for a bare fault",
      err: failed,
      found: "unknown",
      online: true,
      words: {
        title: "You might still be signed in",
        description: "On a shared computer, try again before you leave.",
        requestId: "req-7",
      },
    },
    {
      name: "leaves a proxy's refusal unexplained",
      err: new ApiError("http", { method: "DELETE", status: forbidden, requestId: "req-8" }),
      found: "unknown",
      online: true,
      words: {
        title: "You might still be signed in",
        description: "On a shared computer, try again before you leave.",
        requestId: undefined,
      },
    },
    {
      name: "gives a fault's code while offline",
      err: failed,
      found: "unknown",
      online: false,
      words: {
        title: "You might still be signed in",
        description: "You're offline. On a shared computer, sign out before you leave.",
        requestId: "req-7",
      },
    },
    {
      name: "says the browser is offline",
      err: new ApiError("network", { method: "DELETE" }),
      found: "unknown",
      online: false,
      words: {
        title: "You might still be signed in",
        description: "You're offline. On a shared computer, sign out before you leave.",
        requestId: undefined,
      },
    },
    {
      name: "gives a refusal's reason alone",
      err: new ApiError("http", {
        method: "DELETE",
        status: forbidden,
        requestId: "req-8",
        problem: { detail: "Not now." },
      }),
      found: undefined,
      online: true,
      words: { title: "You're still signed in", description: "Not now." },
    },
  ] as const)("$name", ({ err, found, online, words }) => {
    // Given a Sign out that failed with err.
    // When
    const said = signOutFailure(err, found, online);

    // Then
    expect(said).toEqual(words);
  });
});

describe("stillChanging", () => {
  it.each([
    { left: 1, says: /in 1 second\.$/ },
    { left: 17, says: /in 17 seconds\.$/ },
  ])("says how long is left to answer, with $left left", ({ left, says }) => {
    // When
    const { description } = stillChanging(left);

    // Then
    expect(description).toMatch(says);
  });
});
