import type { ComponentProps, ReactElement } from "react";
import type { Retrying } from "@/api/read-failure";
import { KeptPlace } from "@/components/kept-place";
import { Button, WaitingBox } from "@/components/ui/button";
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
 * as wide as its words, also in a column that would stretch it. besideText is
 * for one at the end of a line of text; a row that puts it under the text where
 * it is narrow sets it at the start there, by className. The place of both keeps
 * the room the button grows into, so nothing beside or below it moves, and takes
 * className.
 */
export function RetryButton({
  retrying,
  onRetry,
  ownLine = false,
  besideText = false,
  className,
  ...props
}: {
  retrying: Retrying;
  onRetry: () => void;
  ownLine?: boolean;
  besideText?: boolean;
} & Pick<
  ComponentProps<typeof Button>,
  "size" | "variant" | "className" | "isDisabled"
>): ReactElement {
  // Without a place it stands alone in what holds it, e.g. a card, and nothing
  // beside or below it moves.
  const kept = ownLine || besideText;
  const button = (
    <Button
      type="button"
      variant="outline"
      {...props}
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
  if (!kept) return button;
  return (
    <KeptPlace
      className={cn(ownLine && "w-full", besideText && "justify-items-end", className)}
      box={<WaitingBox size={props.size} working={retryText("running")} />}
    >
      {button}
    </KeptPlace>
  );
}
