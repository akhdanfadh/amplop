import { describe, expect, it } from "vite-plus/test";
import { ApiError } from "@/api/transport";
import { browserName, endedOthersMessage, endMessage, fullMessage, recentlyActive } from "./text";

const httpStatus = { ok: 200, notFound: 404, conflict: 409, internalServerError: 500 };
const sessionNotFound = {
  type: "/api/v0/problems/session-not-found",
  detail: "Session not found.",
};
const at = (time: string) => Date.parse(`2026-10-30T${time}Z`);

describe("session rows", () => {
  it("names the browser and operating system when known", () => {
    expect(browserName({ browser: "Firefox", os: "Linux" })).toBe("Firefox on Linux");
    expect(browserName({ browser: "Firefox", os: "" })).toBe("Firefox");
    expect(browserName({ browser: "", os: "Android" })).toBe("Unknown browser on Android");
    expect(browserName({ browser: " ", os: "" })).toBe("Unknown browser");
  });

  it.each([
    { delay: 60, words: "minute" },
    // Up, never less than the time the server can be behind.
    { delay: 90, words: "2 minutes" },
    { delay: 2700, words: "45 minutes" },
    { delay: 3600, words: "hour" },
    { delay: 7200, words: "2 hours" },
  ])("words a delay of $delay seconds as $words", ({ delay, words }) => {
    // Given a session used just now.
    const lastActiveAt = "2026-10-30T09:00:00Z";

    // When
    const said = recentlyActive(lastActiveAt, Date.parse(lastActiveAt), delay);

    // Then
    expect(said).toBe(`Active in the last ${words}`);
  });

  it("hides the exact time while activity may be unrecorded", () => {
    const lastActiveAt = "2026-10-30T09:00:00Z";

    expect(recentlyActive(lastActiveAt, at("09:00:00"), 3600)).toBe("Active in the last hour");
    expect(recentlyActive(lastActiveAt, at("09:59:59"), 3600)).toBe("Active in the last hour");
    expect(recentlyActive(lastActiveAt, at("10:00:00"), 3600)).toBeUndefined();
  });
});

describe("the note on a full list", () => {
  it("writes the most an account can have with a comma", () => {
    expect(fullMessage(1284)).toContain("You have 1,284 signed-in browsers,");
  });
});

describe("session end messages", () => {
  it("reports a session the API says is gone", () => {
    const err = new ApiError("http", {
      status: httpStatus.notFound,
      method: "DELETE",
      problem: sessionNotFound,
    });
    expect(endMessage(err, "Firefox on Linux")).toBe("Firefox on Linux was already signed out.");
  });

  it("does not read a 404 from elsewhere as a sign-out", () => {
    const missingRoute = new ApiError("http", { status: httpStatus.notFound, method: "DELETE" });
    expect(endMessage(missingRoute, "Firefox on Linux")).not.toContain("signed out");
    const endAll = new ApiError("http", {
      status: httpStatus.notFound,
      method: "DELETE",
      problem: sessionNotFound,
    });
    expect(endMessage(endAll)).toBe("Session not found.");
  });

  it.each([
    [
      "one browser",
      "Firefox on Linux",
      "Firefox on Linux might still be signed in. If the one you signed out is still in the list, try again.",
    ],
    [
      "all others",
      undefined,
      "Other browsers might still be signed in. If any are still in the list, try again.",
    ],
  ])("says what to look for in the list when signing out %s is uncertain", (_, name, uncertain) => {
    // Given sign-outs whose answers were lost, and one the server explained.
    const lost = [
      new ApiError("network", { method: "DELETE" }),
      new ApiError("timeout", { method: "DELETE" }),
      new ApiError("http", { status: httpStatus.internalServerError, method: "DELETE" }),
      new ApiError("response", { status: httpStatus.ok, method: "DELETE" }),
    ];
    const explained = new ApiError("http", {
      status: httpStatus.internalServerError,
      method: "DELETE",
      problem: { detail: "Sessions are unavailable." },
    });

    // When each is worded.
    const saidLost = lost.map((err) => endMessage(err, name));
    const saidExplained = endMessage(explained, name);

    // Then
    for (const said of saidLost) expect(said).toContain(uncertain);
    expect(saidExplained).toBe(`Sessions are unavailable. ${uncertain}`);
  });

  it("keeps a received rejection's explanation", () => {
    const err = new ApiError("http", {
      status: httpStatus.conflict,
      method: "DELETE",
      problem: { detail: "Sign out to end this browser's session." },
    });
    expect(endMessage(err, "Firefox on Linux")).toBe("Sign out to end this browser's session.");
  });

  it("counts the other browsers signed out", () => {
    expect(endedOthersMessage(0)).toBe("No other browsers were signed in.");
    expect(endedOthersMessage(1)).toBe("Signed out of 1 other browser.");
    expect(endedOthersMessage(3)).toBe("Signed out of 3 other browsers.");
  });
});
