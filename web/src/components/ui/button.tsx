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
const buttonVariants = cva(
  "group/button inline-flex shrink-0 items-center justify-center rounded-lg border border-transparent bg-clip-padding text-sm font-medium whitespace-nowrap transition-[color,background-color,border-color,scale] outline-none select-none not-data-rac:focus-visible:focus-ring aria-invalid:border-destructive data-focus-visible:focus-ring data-pending:cursor-progress data-disabled:pointer-events-none data-disabled:opacity-50 [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4",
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
        // A minimum, not a height, so a page can let a long label wrap
        // with whitespace-normal.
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

type ButtonProps = Omit<ButtonPrimitiveProps, "className" | "children"> &
  React.RefAttributes<HTMLButtonElement> &
  VariantProps<typeof buttonVariants> & {
    className?: string;
    children?: React.ReactNode;
    working?: string;
  };

/**
 * Button is React Aria's button: isDisabled takes it out of the tab order,
 * isPending keeps it focusable while it blocks presses and is announced.
 * Given working, what runs, e.g. "Signing in...", it then says that beside
 * a spinner, at the width it has at rest.
 *
 * DESIGN: shadcn's LinkButton is left out: a link that looks like a button
 * takes buttonVariants itself, since most are TanStack Router's Link, which
 * LinkButton is not.
 */
function Button({
  className,
  variant = "default",
  size = "default",
  working,
  children,
  ...props
}: ButtonProps) {
  const waits = props.isPending === true;
  return (
    <ButtonPrimitive
      data-slot="button"
      data-variant={variant}
      data-size={size}
      className={cn(buttonVariants({ variant, size, className }))}
      {...props}
    >
      {working === undefined ? (
        children
      ) : (
        // Both share one cell, as wide as the wider one, so nothing moves as
        // the words change; the hidden one is out of the accessible name.
        // Each is a row with the button's own gap, for an icon in children.
        <span className="grid justify-items-center gap-[inherit] *:col-start-1 *:row-start-1 *:flex *:items-center *:gap-[inherit]">
          <span className={cn(waits && "invisible")}>{children}</span>
          <span className={cn(!waits && "invisible")}>
            <Spinner />
            {working}
          </span>
        </span>
      )}
    </ButtonPrimitive>
  );
}

export { Button, buttonVariants, type ButtonProps };
