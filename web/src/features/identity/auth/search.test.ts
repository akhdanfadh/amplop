import { describe, expect, it } from "vite-plus/test";
import { signInSearch } from "./search";

describe("signInSearch", () => {
  it("keeps a path on this site", () => {
    expect(signInSearch.parse({ redirect: "/mail/inbox?account=a#top" })).toEqual({
      redirect: "/mail/inbox?account=a#top",
    });
  });

  it.each([
    ["another host", "//evil.example/mail"],
    ["a backslash host", "/\\evil.example"],
    ["an absolute address", "https://evil.example/"],
    ["a script address", "javascript:alert(1)"],
    ["a relative path", "mail/inbox"],
    ["a number", 5],
  ])("drops %s", (_name, redirect) => {
    expect(signInSearch.parse({ redirect })).toEqual({ redirect: undefined });
  });

  it("allows no redirect", () => {
    expect(signInSearch.parse({})).toEqual({ redirect: undefined });
  });

  it("keeps a prompt to sign in", () => {
    expect(signInSearch.parse({ prompt: "login" })).toEqual({ prompt: "login" });
  });

  it.each([
    ["another of OpenID Connect's", "consent"],
    ["an empty one", ""],
    ["a number", 1],
  ])("drops a prompt that is %s", (_name, prompt) => {
    expect(signInSearch.parse({ prompt })).toEqual({ prompt: undefined });
  });
});
