import type { ReactElement } from "react";
import { CircleCheckIcon, CircleDashedIcon } from "lucide-react";
import { useQueryClient } from "@tanstack/react-query";
import { getGetCurrentSessionQueryKey, useRequestEmailVerification } from "@/api/generated/amplop";
import type { ProblemType } from "@/api/generated/model";
import { writeFailure } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import { Address } from "@/components/address";
import { StatusBadge } from "@/components/status-badge";
import { ResultLine } from "@/components/result-line";
import { RequestError } from "@/components/request-error";
import { SettingsSection } from "@/components/settings-page";
import { Button } from "@/components/ui/button";
import { sendErrorMessage } from "./text";

const conflict = 409;
const alreadyVerifiedType: ProblemType = "/api/v0/problems/email-already-verified";

/**
 * EmailVerificationSection shows the account's address and whether it is
 * verified, and sends a verification link while it is not. signingOut says
 * that a Sign out of this browser runs, which holds sending; onWritingChange
 * receives whether a send is running.
 */
export function EmailVerificationSection({
  email,
  verified,
  signingOut,
  onWritingChange,
}: {
  email: string;
  verified: boolean;
  signingOut: boolean;
  onWritingChange: (pending: boolean) => void;
}): ReactElement {
  const client = useQueryClient();
  const send = useRequestEmailVerification({
    mutation: {
      gcTime: 0,
      onMutate: () => onWritingChange(true),
      onSettled: (_, err) => {
        onWritingChange(false);
        // The address was verified elsewhere, e.g. from a link in another tab.
        if (err && alreadyVerified(err))
          void client.invalidateQueries({ queryKey: getGetCurrentSessionQueryKey() });
      },
    },
  });
  const notice =
    send.data && !verified
      ? `Check your inbox at ${send.data.data.address}. The link expires in 24 hours.`
      : send.error && alreadyVerified(send.error) && verified
        ? "Your email address is already verified."
        : "";

  return (
    <SettingsSection
      title="Email address"
      about="You sign in with it, and amplop sends your account emails here."
    >
      <p className="flex flex-wrap items-center gap-2">
        <span className="font-medium">
          <Address email={email} />
        </span>
        {verified ? (
          <StatusBadge tone="success" icon={CircleCheckIcon}>
            Verified
          </StatusBadge>
        ) : (
          <StatusBadge tone="neutral" icon={CircleDashedIcon}>
            Not verified
          </StatusBadge>
        )}
      </p>
      {!verified && (
        <>
          <p className="text-sm text-muted-foreground">
            You&apos;ll get an email with a link. Open it to confirm this address is yours. Until
            you do, a forgotten password can&apos;t be reset by email.
          </p>
          <Button
            type="button"
            variant="outline"
            // Pending, not disabled: focus stays on the button while it
            // sends, and presses do nothing.
            isDisabled={signingOut}
            isPending={send.isPending}
            working="Sending..."
            onPress={() => send.mutate()}
          >
            Send verification link
          </Button>
          <RequestError {...writeFailure(send.error, sendErrorMessage)} />
        </>
      )}
      <ResultLine tone="neutral">{notice}</ResultLine>
    </SettingsSection>
  );
}

/**
 * alreadyVerified reports whether a send failed because the address is
 * already verified.
 */
function alreadyVerified(err: ApiError): boolean {
  return err.status === conflict && err.problem?.type === alreadyVerifiedType;
}
