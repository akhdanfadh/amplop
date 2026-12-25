/**
 * names joins names in a sentence: "A, B, and C". The tag is American
 * English, unlike the dates': British English leaves out the comma before
 * "and".
 */
export const names = new Intl.ListFormat("en-US", { type: "conjunction" });
