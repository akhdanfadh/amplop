import { Fragment, type ReactElement, type ReactNode } from "react";

/**
 * Address shows email, wrapping at its seams: first before the "@", so the
 * local part and the domain each stay whole while they fit, then before a
 * dot or a hyphen. Never after a hyphen, but one right before the "@" or
 * inside a run of more than eight: "dubois-" at a line's end reads like a
 * split word, whose hyphen is not part of the address. A piece too long for
 * its line still breaks anywhere but inside those eight, rather than
 * spilling under the next column.
 * after, e.g. "?" in a question, stays on the address's last line.
 */
export function Address({ email, after }: { email: string; after?: string }): ReactElement {
  const at = email.lastIndexOf("@");
  const split = at < 0 ? email.length : at;
  // A whole half moves to the next line before it breaks inside. It is never
  // wider than its line, or beside a character that is, e.g. Korean
  // consonants in a row, the rest of the half would not wrap.
  const halfClass = "inline-block max-w-full";
  return (
    <span translate="no" className="wrap-anywhere">
      <span className={halfClass}>{seamed(email.slice(0, split))}</span>
      <wbr />
      <span className={halfClass}>
        {seamed(email.slice(split))}
        {after}
      </span>
    </span>
  );
}

/**
 * Splits text into what a reader sees as single characters, e.g. a letter
 * with its accent, or an emoji: Safari draws one as two marks when it is
 * cut between two elements.
 */
const graphemes = new Intl.Segmenter("en", { granularity: "grapheme" });

/**
 * seamed returns text with a break opportunity before each run of dots and
 * hyphens, and none inside or right after it. A run of more than eight
 * counts as several.
 */
function seamed(text: string): ReactNode[] {
  // Runs of dots and hyphens sit at the odd places, each before its word.
  // Eight is amplop's own choice: more than an ordinary address has in a
  // row, and narrower than any column. A run held whole at any length would
  // spill over what stands beside the address, e.g. a button.
  const parts = text.split(/([.-]{1,8})/);
  const shown: ReactNode[] = [parts[0]];
  for (let at = 1; at < parts.length; at += 2) {
    const word = parts[at + 1];
    const next = graphemes.segment(word).containing(0)?.segment ?? "";
    shown.push(
      <Fragment key={at}>
        {/* Hidden: Chromium puts a space for a <wbr> into the name a screen
            reader reads. Hiding the one before the "@" changes nothing: the
            two inline blocks around it bring a space of their own. */}
        <wbr aria-hidden="true" />
        {/* Held to the character after it: a browser may otherwise break
            right after a hyphen. */}
        <span className="whitespace-nowrap">{parts[at] + next}</span>
        {word.slice(next.length)}
      </Fragment>,
    );
  }
  return shown;
}
