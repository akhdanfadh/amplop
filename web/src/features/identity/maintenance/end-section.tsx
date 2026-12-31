import { useState, type ReactElement } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useSaveMaintenance } from "@/api/generated/amplop";
import { useLiveSession } from "@/api/session";
import { SettingsSection } from "@/components/settings-page";
import { Button } from "@/components/ui/button";
import { PasswordDialog } from "@/features/identity/password-proof/dialog";
import { maintenanceWrite } from "./change";
import { endQuestion } from "./text";

/**
 * EndSection is the section that ends a restore's maintenance, asked first,
 * with the administrator's password, in a dialog that stays until the server
 * answers. Once it has ended, by its button or elsewhere, its heading says so
 * and the button goes. It shows nothing while a maintenance started by hand
 * since then runs.
 */
export function EndSection(): ReactElement | null {
  const signedIn = useLiveSession();
  const reason = signedIn?.maintenanceReason;
  const afterRestore = reason === "restore";

  const client = useQueryClient();
  const [asking, setAsking] = useState(false);
  // Do not keep the typed password after the dialog closes.
  const end = useSaveMaintenance({ mutation: { gcTime: 0, ...maintenanceWrite(client) } });
  // Its end elsewhere closes the dialog too, for good: only the button opens
  // it again, also when maintenance comes back.
  if (asking && !afterRestore) setAsking(false);
  // The page Maintenance ends that one.
  if (reason === "by-hand") return null;

  return (
    <SettingsSection
      // The heading says the result: focus lands on it as the button goes.
      title={afterRestore ? "End maintenance" : "Maintenance has ended"}
      about={
        afterRestore
          ? "Once the checks above are done, end maintenance so everyone can sign in again."
          : "Everyone can sign in again."
      }
    >
      {afterRestore && (
        <Button type="button" onPress={() => setAsking(true)}>
          End maintenance
        </Button>
      )}
      <PasswordDialog
        question={
          asking
            ? {
                ...endQuestion("restore"),
                variables: (currentPassword) => ({
                  data: { underMaintenance: false, currentPassword },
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
