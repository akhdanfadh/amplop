import type { ReactElement, ReactNode } from "react";
import { cn } from "@/lib/cn";

/**
 * KeptPlace keeps the room of box, which nobody sees or hears, for what stands
 * there now, so that nothing around it moves as that changes: a button that
 * grows while it runs (WaitingBox), or result, which takes the button's place
 * once there is one. Where one can come, result is false until then, not left
 * out, or a screen reader may miss it. They stand at the start of that room,
 * unless className says otherwise; in a SettingsRow's actions the row decides.
 */
export function KeptPlace({
  box,
  result,
  className,
  children,
}: {
  box: ReactNode;
  result?: ReactNode;
  className?: string;
  children: ReactNode;
}): ReactElement {
  return (
    <div
      className={cn("grid items-center justify-items-start *:col-start-1 *:row-start-1", className)}
    >
      {/* There from the start, not only once the button goes: Safari on an
          iPhone can lay the page out between the two, and a page at its end
          that is shorter for that moment is scrolled up. flex: in a line of
          text the box would take a pixel more than the button. */}
      <div className="invisible flex">{box}</div>
      {/* Taken out, not only hidden, so it lets go of focus, which the home
          around it takes (useFocusHome). */}
      {!result && children}
      {/* Present from the start where one can come, so a screen reader announces what comes into it. */}
      {result !== undefined && <output>{result}</output>}
    </div>
  );
}
