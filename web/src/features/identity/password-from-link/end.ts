/**
 * EarlierTries is what earlier tries on the page showed: all "refused", or
 * at least one "unknown" outcome, which may have worked.
 */
export type EarlierTries = "refused" | "unknown";

/**
 * EndLink is where the end of the page leads: a new link, or sign-in.
 */
type EndLink = "new-link" | "sign-in";

/**
 * Ended is what the page shows once no retry with its link can work: a
 * title, a message, then links, most useful first.
 */
export type Ended = { title: string; message: string; links: readonly EndLink[] };
