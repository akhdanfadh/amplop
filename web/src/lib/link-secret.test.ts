import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { captureLinkSecret, forgetLinkSecret, linkSecret, secretIn } from "./link-secret";

/**
 * openPage stubs window at url, with a history that records replacements.
 */
function openPage(url: string) {
  const { pathname, search, hash } = new URL(url, "https://amplop.example");
  const history = { state: { key: "entry" }, replaceState: vi.fn<History["replaceState"]>() };
  vi.stubGlobal("window", { location: { pathname, search, hash }, history });
  return history;
}

afterEach(() => {
  forgetLinkSecret();
});

describe("secretIn", () => {
  it.each([
    ["secret=abc_123", "abc_123"],
    ["secret=abc_123&from=mail", "abc_123"],
    ["", ""],
    ["abc_123", ""],
    ["part-two", ""],
    ["secret=", ""],
  ])("finds the secret in %j", (fragment, secret) => {
    expect(secretIn(fragment)).toBe(secret);
  });
});

describe("captureLinkSecret", () => {
  // Any page: the secret is known by its name, not by where it was sent.
  it.each(["/confirm", "/some/page"])(
    "keeps the secret of %s and removes it from the address",
    (path) => {
      const history = openPage(`${path}#secret=abc_123`);

      captureLinkSecret();

      expect(linkSecret(path)).toBe("abc_123");
      expect(history.replaceState).toHaveBeenCalledExactlyOnceWith(history.state, "", path);
    },
  );

  it("keeps the query string", () => {
    const history = openPage("/confirm?from=mail#secret=abc_123");

    captureLinkSecret();

    expect(history.replaceState).toHaveBeenCalledWith(history.state, "", "/confirm?from=mail");
  });

  it.each(["/confirm", "/confirm#", "/confirm#secret=", "/confirm#part-two"])(
    "leaves %s alone",
    (url) => {
      const history = openPage(url);

      captureLinkSecret();

      expect(linkSecret("/confirm")).toBe("");
      expect(history.replaceState).not.toHaveBeenCalled();
    },
  );

  // Tests run in node, which has no window, like the build's prerender.
  it("does nothing during the prerender", () => {
    captureLinkSecret();

    expect(linkSecret("/confirm")).toBe("");
  });
});

describe("linkSecret", () => {
  // One kind of link's secret must never be sent as another kind's.
  it("keeps one page's secret from another", () => {
    openPage("/finish#secret=abc_123");
    captureLinkSecret();

    expect(linkSecret("/confirm")).toBe("");
  });
});

describe("forgetLinkSecret", () => {
  it("drops the kept secret", () => {
    openPage("/confirm#secret=abc_123");
    captureLinkSecret();

    forgetLinkSecret();

    expect(linkSecret("/confirm")).toBe("");
  });
});
