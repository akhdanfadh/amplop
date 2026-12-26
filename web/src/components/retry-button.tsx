import type { ComponentProps, ReactElement } from "react";
import type { Retrying } from "@/api/read-failure";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";

export const tryAgainText = "Try again";
const tryingAgainText = "Trying again...";
const waitsForConnectionText = "Tries again when you're back online.";

/**
 * retryText returns what Try again says, given how the read goes.
 */
export function retryText(retrying: Retrying): string {
  if (retrying === "paused") return waitsForConnectionText;
  return retrying === "running" ? tryingAgainText : tryAgainText;
}

/**
 * RetryButton is the Try again beside a failure: it runs onRetry, and says
 * that it waits while retrying, keeping focus. While the read waits for the
 * connection, plain text in its place says so. ownLine is for one with
 * nothing beside it: that text then has room for one line, and the button is
 * as wide as its words, also in a column that would stretch it.
 */
export function RetryButton({
  retrying,
  onRetry,
  ownLine = false,
  className,
  ...props
}: {
  retrying: Retrying;
  onRetry: () => void;
  ownLine?: boolean;
} & Pick<
  ComponentProps<typeof Button>,
  "size" | "variant" | "className" | "isDisabled"
>): ReactElement {
  return (
    <Button
      type="button"
      variant="outline"
      {...props}
      className={cn(ownLine && "w-fit", className)}
      isPending={retrying !== false}
      paused={
        retrying === "paused"
          ? { says: retryText("paused"), fits: ownLine ? "words" : "button" }
          : undefined
      }
      working={retryText("running")}
      onPress={onRetry}
    >
      {retryText(false)}
    </Button>
  );
}
