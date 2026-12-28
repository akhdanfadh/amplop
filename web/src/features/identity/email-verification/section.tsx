import type { ReactElement } from "react";
import { CircleCheckIcon, CircleDashedIcon } from "lucide-react";
import { useQueryClient } from "@tanstack/react-query";
import { getGetCurrentSessionQueryKey, useRequestEmailVerification } from "@/api/generated/amplop";
import { faultReference } from "@/api/problem";
import { StatusBadge } from "@/components/status-badge";
import { RequestError } from "@/components/request-error";
import { SettingsSection } from "@/components/settings-page";
import { Button } from "@/components/ui/button";
import { alreadyVerified, emailAbout, emailTitle, sendErrorMessage, sentMessage } from "./text";

/**
 * EmailVerificationSection shows the account's address and whether it is
 * verified, and sends a verification link while it is not. locked disables
 * sending; onWritingChange receives whether a send is running.
 */
export function EmailVerificationSection({
  email,
  verified,
  locked,
  onWritingChange,
}: {
  email: string;
  verified: boolean;
  locked: boolean;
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
      ? sentMessage(send.data.data.address)
      : send.error && alreadyVerified(send.error) && verified
        ? "Your email address is already verified."
        : "";

  return (
    <SettingsSection title={emailTitle} about={emailAbout}>
      <p className="flex flex-wrap items-center gap-2">
        <span className="font-medium">{email}</span>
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
            We&apos;ll email you a link. Open it to confirm this address is yours. Until you do, a
            forgotten password can&apos;t be reset by email.
          </p>
          <Button
            type="button"
            variant="outline"
            // Pending, not disabled: focus stays on the button while it
            // sends, and presses do nothing.
            isDisabled={locked}
            isPending={send.isPending}
            working="Sending verification link..."
            onPress={() => {
              if (locked || send.isPending) return;
              send.mutate();
            }}
          >
            Send verification link
          </Button>
          {send.error && (
            <RequestError
              errors={[{ message: sendErrorMessage(send.error) }]}
              requestId={faultReference(send.error)}
            />
          )}
        </>
      )}
      {/* Stay mounted so screen readers announce changed text. */}
      <output aria-atomic="true" className={notice ? undefined : "sr-only"}>
        {notice}
      </output>
    </SettingsSection>
  );
}
