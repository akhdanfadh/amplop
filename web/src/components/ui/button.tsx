import type * as React from "react";
import { cva, type VariantProps } from "class-variance-authority";
import { cn } from "@/lib/cn";
import { Spinner } from "@/components/ui/spinner";
import {
  Button as ButtonPrimitive,
  type ButtonProps as ButtonPrimitiveProps,
} from "react-aria-components";

/**
 * pressedClass scales a button to 97% while it is pressed, React Aria's on
 * data-pressed and a router link's on :active, unless motion is reduced; a
 * text link does not scale. A keyboard press scales it too, as a pointer's
 * does. React Aria also marks a trigger pressed while the menu, dialog, or
 * sheet it opened is open (isPressed: state.isOpen), so an expanded one
 * stays full size.
 *
 * DESIGN: the scale shows a tap landed before any answer comes. No button
 * here is pressed often enough for it to slow a keyboard's presses.
 */
const pressedClass =
  "motion-safe:not-aria-expanded:data-pressed:scale-97 motion-safe:not-data-rac:active:scale-97";

/**
 * Heights follow DESIGN.md "Control height": 36 px for a fine pointer,
 * 44 px for a coarse one. The focus ring follows React Aria's
 * data-focus-visible, which stays off after a mouse press (shadcn-ui/ui#11258);
 * the same classes style a router link (no data-rac) by :focus-visible.
 * Tailwind's hover: applies only where a pointer can hover. Every variant
 * but a text link scales when pressed. The transition lists scale, which
 * Tailwind's scale-* sets, not transform.
 */
const buttonLooks = cva(
  "group/button inline-flex max-w-full shrink-0 items-center justify-center rounded-lg border border-transparent bg-clip-padding text-sm font-medium transition-[color,background-color,border-color,scale] outline-none select-none not-data-rac:focus-visible:focus-ring aria-invalid:border-destructive data-focus-visible:focus-ring data-pending:cursor-progress data-disabled:pointer-events-none data-disabled:opacity-50 [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4",
  {
    variants: {
      variant: {
        default: `bg-primary text-primary-foreground hover:bg-primary-hover ${pressedClass}`,
        outline: `border-input bg-card hover:bg-accent aria-expanded:bg-accent dark:bg-transparent ${pressedClass}`,
        ghost: `hover:bg-accent aria-expanded:bg-accent ${pressedClass}`,
        destructive: `bg-destructive-tint text-destructive hover:bg-destructive-tint-hover ${pressedClass}`,
        link: "text-primary underline underline-offset-4 hover:decoration-2",
      },
      size: {
        // A minimum, not a height: a label too long for its line wraps, e.g.
        // on a phone with large text.
        default:
          "min-h-9 gap-1.5 px-3 py-1.5 has-data-[icon=inline-end]:pr-2.5 has-data-[icon=inline-start]:pl-2.5 pointer-coarse:min-h-11",
        sm: "min-h-8 gap-1 px-2.5 py-1 has-data-[icon=inline-end]:pr-2 has-data-[icon=inline-start]:pl-2 pointer-coarse:min-h-11",
        icon: "size-9 pointer-coarse:size-11",
        "icon-sm": "size-8 pointer-coarse:size-11",
      },
    },
    defaultVariants: {
      variant: "default",
      size: "default",
    },
  },
);

/**
 * buttonVariants returns the classes of a Button of that variant and size, for
 * a link that looks like one. They are merged here (cn), since a variant's
 * class can clash with the base's, e.g. border-input with border-transparent,
 * and the browser would not pick the variant's.
 */
function buttonVariants(looks?: VariantProps<typeof buttonLooks>): string {
  return cn(buttonLooks(looks));
}

/**
 * Waiting is how a button waits: isPending comes with working, what runs,
 * or null on one with no words of its own to change, e.g. an icon button.
 * paused is for while what runs has stopped for now, e.g. a read that waits
 * for the connection: says is said instead, and fits says where, in the
 * button's own box, for one in a row, or in a box as wide as the words, for
 * one with nothing beside it.
 */
export type Waiting =
  | { isPending?: undefined; working?: undefined; paused?: undefined }
  | { isPending: boolean | undefined; working: null; paused?: undefined }
  | {
      isPending: boolean | undefined;
      working: string;
      paused?: { says: string; fits: "button" | "words" } | undefined;
    };

type ButtonProps = Omit<ButtonPrimitiveProps, "className" | "children" | "isPending"> &
  React.RefAttributes<HTMLButtonElement> &
  VariantProps<typeof buttonVariants> & {
    className?: string;
    children?: React.ReactNode;
  } & Waiting;

/**
 * Button is React Aria's button: isDisabled takes it out of the tab order,
 * isPending keeps it focusable while it blocks presses and is announced.
 * Given working, what runs, e.g. "Signing in...", it then says that beside
 * a spinner, and grows where that needs more room than its words at rest,
 * which it never gets narrower than. Given paused too, its words stand there
 * as plain text, since nothing runs and a press does nothing.
 *
 * DESIGN: at rest it keeps no room for what it says while it waits: a button
 * half empty for good costs more than one that grows at the press. Where
 * growing would move text or other rows, KeptPlace keeps the room around it.
 *
 * DESIGN: shadcn's LinkButton is left out: a link that looks like a button
 * takes buttonVariants itself, since most are TanStack Router's Link, which
 * LinkButton is not.
 */
function Button({
  className,
  variant = "default",
  size = "default",
  working = null,
  paused,
  children,
  ...props
}: ButtonProps) {
  const waits = props.isPending === true;
  const isPaused = waits && paused !== undefined;
  return (
    <ButtonPrimitive
      data-slot="button"
      data-variant={variant}
      data-size={size}
      className={cn(
        buttonVariants({ variant, size }),
        isPaused &&
          "relative border-transparent bg-transparent text-muted-foreground hover:bg-transparent data-pending:cursor-default",
        // The same padding at both sizes, so the words stand as far inside.
        // Never a shorter one: the hidden words could then fit one line
        // fewer, and the box would shrink.
        isPaused && paused.fits === "words" && "-mx-1.5 px-3",
        className,
      )}
      {...props}
    >
      {working === null || !waits ? (
        children
      ) : (
        // The words at rest and what runs share one cell, as wide as the
        // wider, so the button only grows; what is hidden is out of the
        // accessible name.
        // Each is a row with the button's own gap, for an icon in children.
        <span className="grid justify-items-center gap-[inherit] *:col-start-1 *:row-start-1 *:flex *:items-center *:gap-[inherit]">
          <span className="invisible">{children}</span>
          {/* The spinner stands above the words only where their longest word
              has no room beside it, and would leave the button's box. So the
              words ask for that word's width (basis), not for a line of all
              of them, and then take the room there is (grow). Where the page
              breaks any word (wrap-anywhere), a letter counts as the longest
              word, so the spinner stays beside them. */}
          <span className={cn("flex-wrap justify-center", isPaused && "invisible")}>
            {/* Unseen, it also stands still, with reduced motion too. */}
            <Spinner className={cn(isPaused && "animate-none!")} />
            <span className="grow basis-[min-content]">{working}</span>
          </span>
          {/* Two lines of it make no row taller: it is laid over the button's
              box, or has no height of its own. */}
          {isPaused && (
            <span
              className={cn(
                "pl-1.5 text-left font-normal",
                paused.fits === "words" ? "-mr-1.5 -ml-3 h-0 self-center" : "absolute inset-0",
              )}
            >
              {paused.says}
            </span>
          )}
        </span>
      )}
    </ButtonPrimitive>
  );
}

/**
 * WaitingBox is as large as a Button of that look while it waits saying
 * working, for KeptPlace to keep the room of.
 */
function WaitingBox({
  variant,
  size,
  working,
  className,
}: VariantProps<typeof buttonVariants> & { working: string; className?: string }) {
  return (
    <span className={cn(buttonVariants({ variant, size }), className)}>
      <Spinner className="animate-none!" />
      {working}
    </span>
  );
}

export { Button, WaitingBox, buttonVariants, type ButtonProps };
