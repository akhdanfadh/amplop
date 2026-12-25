import { describe, expect, it } from "vite-plus/test";
import { countOf } from "./count";

describe("countOf", () => {
  // DESIGN.md "Wording": digits, with a comma for thousands.
  it.each([
    [0, "0 messages"],
    [1, "1 message"],
    [2, "2 messages"],
    [2140, "2,140 messages"],
  ])("words %s things", (count, words) => {
    // Given count, a number of messages.
    // When it is worded.
    const said = countOf(count, "message", "messages");

    // Then the noun fits the number.
    expect(said).toBe(words);
  });
});
