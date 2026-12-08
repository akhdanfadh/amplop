import type { ReactElement } from "react";
import { cn } from "@/lib/cn";
// A copy of brand/logo.svg. Always a file, never a data: URL: the
// Content-Security-Policy refuses data: images, and <use> needs a file.
import logoUrl from "./logo.svg?url&no-inline";

/**
 * Logo draws amplop's logo from logo.svg in the theme's colours: the
 * icon in primary, the letters in logo-ink. A height class sizes it. The
 * drawing is hidden from screen readers, which read "amplop" instead.
 */
export function Logo({ className }: { className?: string }): ReactElement {
  return (
    <>
      {/* logo.svg's viewBox: <use> brings only its paths. They have no
          fill, so each takes its <use>'s. */}
      <svg viewBox="0 0 698 189" aria-hidden="true" className={cn("w-auto shrink-0", className)}>
        <use href={`${logoUrl}#logo-icon`} className="fill-primary" />
        <use href={`${logoUrl}#logo-letters`} className="fill-logo-ink" />
      </svg>
      <span className="sr-only">amplop</span>
    </>
  );
}
