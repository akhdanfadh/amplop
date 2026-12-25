import { expect, it } from "vite-plus/test";
import { names } from "./names";

// DESIGN.md "Wording": "A, B, and C", with the comma before "and".
it.each([
  [["Work"], "Work"],
  [["Work", "Studio"], "Work and Studio"],
  [["Work", "Studio", "Home"], "Work, Studio, and Home"],
])("joins %j", (list, words) => {
  // Given list, the names.
  // When they are joined.
  const said = names.format(list);

  // Then they read as one phrase.
  expect(said).toBe(words);
});
