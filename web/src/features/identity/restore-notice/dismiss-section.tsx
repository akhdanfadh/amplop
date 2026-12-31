import type { ReactElement } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { getGetCurrentSessionQueryKey, useDismissRestoreNotice } from "@/api/generated/amplop";
import type { ResponseCurrentSession, RestoreNotice } from "@/api/generated/model";
import { failureMessage, writeFailure } from "@/api/problem";
import { RequestError } from "@/components/request-error";
import { SettingsSection } from "@/components/settings-page";
import { Button } from "@/components/ui/button";

/**
 * DismissSection is the section that dismisses the banner about a restore. Once
 * its button did, its heading says so and the button goes. It shows nothing for
 * a notice dismissed before. isAdmin says whether the member is an
 * administrator.
 */
export function DismissSection({
  notice,
  isAdmin,
}: {
  notice: RestoreNotice;
  isAdmin: boolean;
}): ReactElement | null {
  const client = useQueryClient();
  const dismiss = useDismissRestoreNotice({
    mutation: {
      onSuccess: () =>
        client.setQueryData<ResponseCurrentSession>(
          getGetCurrentSessionQueryKey(),
          (session) =>
            session && {
              ...session,
              data: {
                ...session.data,
                // Any time hides the banner; the read below brings the server's.
                restoreNotice: { ...notice, dismissedAt: new Date().toISOString() },
              },
            },
        ),
      // Every outcome, a lost answer included, is settled by the server's read.
      // This also drops a read that started before the write, which would bring
      // the banner back.
      onSettled: () => void client.invalidateQueries({ queryKey: getGetCurrentSessionQueryKey() }),
    },
  });
  // By the notice, not the press alone: a later restore brings a new one.
  const isDismissed = notice.dismissedAt !== null;
  // After any press here, not only one that worked: when its answer was lost, the
  // read after it brings the notice dismissed.
  if (isDismissed && dismiss.isIdle) return null;
  // An administrator's page also ends maintenance, which is for everyone.
  const whom = isAdmin ? ", for you only" : "";

  return (
    <SettingsSection
      // The heading says the result: focus lands on it as the button goes.
      title={isDismissed ? "Notice dismissed" : "Dismiss this notice"}
      about={
        isDismissed
          ? "You can open this page again from Security."
          : `This hides the banner at the top of every page${whom}.`
      }
    >
      {!isDismissed && (
        <Button
          variant="outline"
          isPending={dismiss.isPending}
          working="Dismissing..."
          onPress={() => dismiss.mutate()}
        >
          Dismiss notice
        </Button>
      )}
      {!isDismissed && (
        <RequestError
          {...writeFailure(dismiss.error, (err) =>
            failureMessage(err, "The notice might not have been dismissed. Try again."),
          )}
        />
      )}
    </SettingsSection>
  );
}
