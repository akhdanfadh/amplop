import type { ReactElement } from "react";
import type { ApiError } from "@/api/transport";
import { RequestReference } from "@/components/request-reference";
import { Button } from "@/components/ui/button";

const buttonClass = "w-fit whitespace-normal";

/**
 * ReadError says that a read the page needs failed, with message, the
 * error's request reference when the API answered, and Try again, which
 * runs onRetry and waits, keeping focus, while retrying. placement says
 * where it shows: "in-page", the default, as an alert, which a screen
 * reader reads at once; or as the "whole-page" state, whose focused heading
 * already announces it.
 */
export function ReadError({
  message,
  error,
  retrying,
  onRetry,
  placement = "in-page",
}: {
  message: string;
  error: ApiError | undefined;
  retrying: boolean;
  onRetry: () => void;
  placement?: "in-page" | "whole-page";
}): ReactElement {
  return (
    <div className="flex flex-col gap-3" role={placement === "in-page" ? "alert" : undefined}>
      <p>{message}</p>
      <RequestReference id={error?.requestId} />
      <Button
        type="button"
        variant="outline"
        className={buttonClass}
        isPending={retrying}
        onPress={onRetry}
      >
        {retrying ? "Trying again..." : "Try again"}
      </Button>
    </div>
  );
}
