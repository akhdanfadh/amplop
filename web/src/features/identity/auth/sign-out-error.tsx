import type { ReactElement } from "react";
import { RequestError } from "@/components/request-error";
import type { SignOutFailure } from "./text";

/**
 * SignOutError says on the page why its Sign out failed, in the words of the
 * toast (showSignOutFailed) and with the request's code after a fault. The
 * button beside it tries again. Without a failure it shows nothing.
 */
export function SignOutError({ failure }: { failure: SignOutFailure | undefined }): ReactElement {
  return (
    <RequestError
      // Beside its icon, also in the setup card, which centres its words.
      className="text-left"
      errors={failure ? [{ message: `${failure.title}. ${failure.description}` }] : []}
      requestId={failure?.requestId}
    />
  );
}
