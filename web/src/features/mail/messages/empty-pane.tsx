import type { ReactElement } from "react";

/**
 * EmptyPane is the reading pane while nothing is open in it: it shows
 * text, centred and muted.
 */
export function EmptyPane({ text }: { text: string }): ReactElement {
  return (
    <div className="flex h-full items-center justify-center p-6 text-sm text-muted-foreground">
      {text}
    </div>
  );
}
