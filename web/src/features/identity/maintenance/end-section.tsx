import { useState, type ReactElement } from "react";
import { useQueryClient } from "@tanstack/react-query";
import {
  getGetCurrentSessionQueryKey,
  getGetMaintenanceQueryKey,
  getGetRegistrationQueryKey,
  useSaveMaintenance,
} from "@/api/generated/amplop";
import { useLiveSession } from "@/api/session";
import type { ResponseCurrentSession } from "@/api/generated/model";
import { SettingsSection } from "@/components/settings-page";
import { Button } from "@/components/ui/button";
import { PasswordDialog } from "@/features/identity/password-proof/dialog";
import { endErrorMessage } from "./text";

/**
 * What the dialog that ends maintenance asks.
 */
const endQuestion = {
  title: "End maintenance?",
  label: "End maintenance?",
  text: "Everyone who is active in Members can sign in again. That includes anyone deactivated after the backup was made, unless you deactivated them again. Visitors can create member accounts if registration is open. You can't turn maintenance back on afterwards.",
  reason: "this lets members back in",
  button: "End maintenance",
  working: "Ending...",
  message: endErrorMessage,
};

/**
 * EndSection is the section that ends maintenance, asked first, with the
 * administrator's password, in a dialog that stays until the server answers.
 * Once it has ended, by its button or elsewhere, its heading says so and the
 * button goes.
 */
export function EndSection(): ReactElement {
  const signedIn = useLiveSession();
  const underMaintenance = signedIn?.underMaintenance ?? false;

  const client = useQueryClient();
  const [asking, setAsking] = useState(false);
  // Do not keep the typed password after the dialog closes.
  const end = useSaveMaintenance({
    mutation: {
      gcTime: 0,
      onSuccess: () =>
        client.setQueryData<ResponseCurrentSession>(
          getGetCurrentSessionQueryKey(),
          (session) =>
            session && { ...session, data: { ...session.data, underMaintenance: false } },
        ),
      // Every outcome, a lost answer included, is settled by the server's
      // reads. This also drops a session read that started before the write,
      // which would show maintenance still on.
      onSettled: () => {
        void client.invalidateQueries({ queryKey: getGetCurrentSessionQueryKey() });
        void client.invalidateQueries({ queryKey: getGetMaintenanceQueryKey() });
        void client.invalidateQueries({ queryKey: getGetRegistrationQueryKey() });
      },
    },
  });
  // Its end elsewhere closes the dialog too, for good: only the button opens
  // it again, also when maintenance comes back.
  if (asking && !underMaintenance) setAsking(false);

  return (
    <SettingsSection
      // The heading says the result: focus lands on it as the button goes.
      title={underMaintenance ? "End maintenance" : "Maintenance has ended"}
      about={
        underMaintenance
          ? "Once the checks above are done, end maintenance so everyone can sign in again."
          : "Everyone can sign in again."
      }
    >
      {underMaintenance && (
        <Button type="button" onPress={() => setAsking(true)}>
          End maintenance
        </Button>
      )}
      <PasswordDialog
        question={
          asking
            ? {
                ...endQuestion,
                variables: (currentPassword) => ({
                  // Literal, since the field takes only false.
                  data: { underMaintenance: false as const, currentPassword },
                }),
                onDone: () => setAsking(false),
              }
            : undefined
        }
        email={signedIn?.email ?? ""}
        mutation={end}
        onClose={() => setAsking(false)}
      />
    </SettingsSection>
  );
}
