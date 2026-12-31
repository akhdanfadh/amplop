import { describe, expect, it } from "vite-plus/test";
import { changedBy, portHint, testResultMessage } from "./text";

describe("portHint", () => {
  it.each([
    [
      "a port Security just changed",
      "starttls",
      "587",
      "changed",
      "Changed to 587, the usual port for STARTTLS.",
    ],
    ["a port the member kept", "tls", "465", "kept", "The usual port for TLS is 465."],
    [
      "a mode without a usual port",
      "none",
      undefined,
      "kept",
      "The port your test server listens on.",
    ],
    // Security just changed to a mode that has no port to change to.
    [
      "no port after a change",
      "none",
      undefined,
      "changed",
      "The port your test server listens on.",
    ],
  ] as const)("words %s", (_, security, port, state, hint) => {
    expect(portHint(security, port, state)).toBe(hint);
  });
});

describe("changedBy", () => {
  it("names another administrator's account", () => {
    expect(changedBy("sam@example.com", "ana@example.com")).toEqual({
      address: "sam@example.com",
      advice: "If you didn't expect this,",
      onPage:
        'If nobody you trust made this change, someone else might be using that member account. Ask whoever runs this amplop to follow "When system email changes" in amplop\'s guide.',
    });
  });

  it("names no address when the account is the reader's own", () => {
    expect(changedBy("ana@example.com", "ana@example.com")).toEqual({
      address: undefined,
      advice: "If this wasn't you,",
      onPage:
        "If this wasn't you, someone else might be using your account. Ask whoever runs this amplop to follow \"When system email changes\" in amplop's guide.",
    });
  });
});

describe("testResultMessage", () => {
  it("names the recipient of an accepted message", () => {
    expect(testResultMessage({ status: "accepted" }, "admin@example.com")).toBe(
      "The mail server accepted the test message. Check the inbox of admin@example.com.",
    );
  });

  it.each([
    ["connect", "Couldn't connect to the mail server. Check the server and port."],
    ["tls", "Check the security setting and port."],
    [
      "auth",
      "Check the username and password, and that your provider lets apps sign in with a password.",
    ],
    ["sender", "Check the From address."],
    ["recipient", "Check the recipient address."],
    ["timeout", "The mail server stopped responding. Check the server and port, then try again."],
  ] as const)("points a %s failure at its settings", (reason, advice) => {
    expect(testResultMessage({ status: "failed", reason }, "admin@example.com")).toContain(advice);
  });

  it("words a failure without a reason", () => {
    expect(testResultMessage({ status: "failed" }, "admin@example.com")).toBe(
      "The test message failed. Check the settings and try again.",
    );
  });
});
