import { beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { offerSearch } from "./search";

describe("offerSearch", () => {
  // Unit tests run in Node, which has no location.
  beforeEach(() => {
    vi.stubGlobal("location", new URL("https://amplop.example/two-factor-setup"));
  });

  it.each([
    ["a page is kept", "/mail/inbox?account=a#top", "/mail/inbox?account=a#top"],
    ["another host is dropped", "//evil.example/mail", undefined],
    ["the offer is where that one leads", "/two-factor-setup?redirect=%2Fcompose", "/compose"],
    ["the offer in capitals too", "/Two-Factor-Setup?redirect=%2Fcompose", "/compose"],
    ["the offer with a last slash too", "/two-factor-setup/?redirect=%2Fcompose", "/compose"],
    [
      "an offer inside an offer too",
      "/two-factor-setup?redirect=%2Ftwo-factor-setup%3Fredirect%3D%252Fcompose",
      "/compose",
    ],
    ["an offer that leads nowhere is dropped", "/two-factor-setup", undefined],
    [
      "an offer that leads to another host is dropped",
      "/two-factor-setup?redirect=%2F%2Fevil.example",
      undefined,
    ],
  ])("%s", (_name, redirect, want) => {
    expect(offerSearch.parse({ redirect })).toEqual({ redirect: want });
  });
});
