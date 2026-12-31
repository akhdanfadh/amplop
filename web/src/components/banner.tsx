import type { ComponentProps, ReactElement, ReactNode } from "react";
import type { LucideIcon } from "lucide-react";
import { cn } from "@/lib/cn";

/**
 * Banner is one line across the top of the content for a condition that
 * lasts (DESIGN.md "Feedback"): icon, then children, a sentence and, where
 * something fixes it, a link to it, tinted by tone, "warning" for what stops
 * working now or "info" for what the member still owes or should know.
 */
export function Banner({
  tone,
  icon: Icon,
  children,
}: {
  tone: "warning" | "info";
  icon: LucideIcon;
  children: ReactNode;
}): ReactElement {
  return (
    <p
      className={cn(
        // The line under it, in its tone, keeps stacked banners of one tone
        // apart; it only separates, so it needs no contrast.
        "flex shrink-0 items-start gap-2 border-b px-4 py-2 text-sm",
        tone === "warning"
          ? "border-warning/35 bg-warning-tint text-warning"
          : "border-info/35 bg-info-tint text-info",
      )}
    >
      {/* On the first line's centre, however many lines the text takes. */}
      <Icon aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
      <span>{children}</span>
    </p>
  );
}

/**
 * ConditionBanner is a Banner that comes and goes with its condition: it is
 * there while children is not empty, as a landmark named label. children is one
 * expression, e.g. `{!online && "You're offline."}`: two make a list, which is
 * never empty.
 */
export function ConditionBanner({
  label,
  ...banner
}: ComponentProps<typeof Banner> & { label: string }): ReactElement {
  return (
    // Stays mounted, so a screen reader announces the text as it appears.
    <output className="contents">
      {banner.children && (
        // A landmark while it shows, so a screen reader that missed the
        // announcement finds it again (WAI-ARIA APG, "Landmark Regions").
        <section aria-label={label} className="shrink-0">
          <Banner {...banner} />
        </section>
      )}
    </output>
  );
}
