import type { ComponentProps, ReactElement } from "react";
import { Button } from "@/components/ui/button";

export const tryAgainText = "Try again";
export const tryingAgainText = "Trying again...";

/**
 * RetryButton is the Try again beside a failure: it runs onRetry, and says
 * that it waits while retrying, keeping focus.
 */
export function RetryButton({
  retrying,
  onRetry,
  ...props
}: {
  retrying: boolean;
  onRetry: () => void;
} & Pick<
  ComponentProps<typeof Button>,
  "size" | "variant" | "className" | "isDisabled"
>): ReactElement {
  return (
    <Button type="button" variant="outline" {...props} isPending={retrying} onPress={onRetry}>
      {retrying ? tryingAgainText : tryAgainText}
    </Button>
  );
}
