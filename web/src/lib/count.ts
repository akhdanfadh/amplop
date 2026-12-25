/**
 * Counts take a comma, e.g. 1,284.
 */
const counts = new Intl.NumberFormat("en-US");

/**
 * formatCount returns count as the app shows a number of things, e.g.
 * unread conversations: "12,847".
 */
export function formatCount(count: number): string {
  return counts.format(count);
}

/**
 * countOf returns n things in words: one names a single thing, many any
 * other number, e.g. "1 message", "2,140 messages".
 */
export function countOf(n: number, one: string, many: string): string {
  return `${formatCount(n)} ${n === 1 ? one : many}`;
}
