import type { ReactElement } from "react";
import { cn } from "@/lib/cn";

/**
 * AccountColor is one of the eight account colours (DESIGN.md "Colour"),
 * as the API numbers them, 1 to 8.
 */
export type AccountColor = number;

// The class names below are built from a number; styles.css lists them for
// Tailwind (`@source inline`).

/**
 * accountBorder returns the class that colours a border in color, e.g. the
 * ring a picked row's box keeps in the avatar's place.
 */
export function accountBorder(color: AccountColor): string {
  return `border-account-${color}`;
}

/**
 * accountDot returns the class that fills an account's dot in color.
 */
export function accountDot(color: AccountColor): string {
  return `bg-account-${color}`;
}

/**
 * accountRing returns the class that colours an avatar's ring, the border
 * it draws over its own edge, in color.
 */
export function accountRing(color: AccountColor): string {
  return `after:border-account-${color}`;
}

/**
 * AccountMark names an account the way DESIGN.md marks it everywhere: a
 * dot in its color, never alone, and name, its member-chosen name or
 * address, cut short with an ellipsis when the space ends.
 */
export function AccountMark({
  color,
  name,
  className,
}: {
  color: AccountColor;
  name: string;
  className?: string;
}): ReactElement {
  // The name gives the mark its baseline, so beside other text, e.g. a
  // heading, it sits on the same line; the dot, which has none, is
  // centred on the name.
  return (
    <span className={cn("inline-flex min-w-0 items-baseline gap-1.5", className)}>
      <span
        aria-hidden="true"
        className={cn("size-2 shrink-0 self-center rounded-full", accountDot(color))}
      />
      <span className="truncate">{name}</span>
    </span>
  );
}

/**
 * accountName returns what the app calls an account: its member-chosen
 * name, or its address until it has one.
 */
export function accountName(account: { name: string | null; email: string }): string {
  return account.name ?? account.email;
}
