import { useRef, useState, type ReactElement, type ReactNode } from "react";
import { useIsMutating, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { loadedFreshMs } from "@/api/cached-read";
import { userMessage } from "@/api/problem";
import {
  getSaveMaintenanceSettingsMutationKey,
  useGetMaintenanceSettings,
  useGetSystemEmail,
  useSaveMaintenance,
} from "@/api/generated/amplop";
import { useReadFailure } from "@/api/read-failure";
import { isSessionEnded, useLiveSession } from "@/api/session";
import { LoadingLine } from "@/components/loading-line";
import { ReadError } from "@/components/read-error";
import { SettingsSection } from "@/components/settings-page";
import { Button, buttonVariants } from "@/components/ui/button";
import { PasswordDialog } from "@/features/identity/password-proof/dialog";
import { maintenanceWrite } from "./change";
import { offersPasswordChoice } from "./password-choice";
import { restoredEndQuestion } from "./text";

/**
 * EndSection is the section that ends a restore's maintenance, asked first,
 * with the administrator's password, in a dialog that stays until the server
 * answers. The dialog says first what becomes of members' passwords, which
 * PasswordsSection chooses, and whether members are emailed about the restore.
 * The server's allowedActions decides whether ending is offered; where it isn't
 * and systemEmailTestedSinceRestore explains why, a way to System email stands
 * in its place. Once maintenance has ended, by the button or elsewhere, its
 * heading says so and children, e.g. what to do next, take the button's place.
 * It shows nothing when it has seen no restore's maintenance since it appeared,
 * or while one started by hand since then runs.
 */
export function EndSection({ children }: { children?: ReactNode }): ReactElement | null {
  const signedIn = useLiveSession();
  const reason = signedIn?.maintenanceReason;
  const afterRestore = reason === "restore";
  // Whenever it is seen, not only as the page opens: amplop can be restored
  // again under a page that opened after the end.
  const [seen, setSeen] = useState(afterRestore);
  if (afterRestore && !seen) setSeen(true);

  const client = useQueryClient();
  const actionsRef = useRef<HTMLDivElement>(null);
  const [asking, setAsking] = useState(false);
  // Do not keep the typed password after the dialog closes.
  const end = useSaveMaintenance({ mutation: { gcTime: 0, ...maintenanceWrite(client) } });
  // Its end elsewhere closes the dialog too, for good: only the button opens
  // it again, also when maintenance comes back.
  if (asking && !afterRestore) setAsking(false);
  const read = useGetMaintenanceSettings();
  const failure = useReadFailure(read);
  const settings = read.data?.data;
  // Best effort: when the read fails, the dialog says that people are emailed if
  // system email has passed a test.
  const systemEmail = useGetSystemEmail({
    query: { enabled: afterRestore, staleTime: loadedFreshMs },
  }).data?.data;
  // The end carries out what is saved. While a choice is on its way, or the read
  // after it failed, nobody knows what that is.
  const saving = useIsMutating({ mutationKey: getSaveMaintenanceSettingsMutationKey() }) > 0;
  const unsure = saving || read.isRefetchError;
  const canEnd = settings?.allowedActions.includes("end");
  const blocked = !canEnd && settings?.systemEmailTestedSinceRestore === false;
  // The page Maintenance ends the one started by hand.
  if (!seen || reason === "by-hand") return null;
  const question =
    settings &&
    restoredEndQuestion(
      // No choice to make means no member.
      !offersPasswordChoice(settings) ? undefined : settings.keepPasswords ? "keep" : "expire",
      systemEmail && (systemEmail.settings?.testedAt ?? null),
    );

  return (
    <SettingsSection
      // The heading says the result: focus lands on it as the button goes.
      title={afterRestore ? "End maintenance" : "Maintenance has ended"}
      about={
        afterRestore
          ? "Once the checks above are done, end maintenance to open amplop to everyone again."
          : "amplop is open to everyone again."
      }
      // A refusal can take the pressed button away, e.g. the settings changed.
      home={() => actionsRef.current?.querySelector<HTMLElement>("button, a") ?? null}
    >
      {!afterRestore && children}
      {afterRestore && !settings && !failure.error && (
        <LoadingLine>Checking how maintenance can end...</LoadingLine>
      )}
      {/* A failed read leaves the button off. PasswordsSection says so where
          it shows. */}
      {afterRestore &&
        failure.error &&
        !isSessionEnded(failure.error) &&
        !offersPasswordChoice(settings) && (
          <ReadError
            message={`Couldn't check how maintenance can end. ${userMessage(failure.error)}`}
            failure={failure}
          />
        )}
      {afterRestore && settings && (
        <>
          {blocked && (
            <p className="text-muted-foreground">
              Members choose a new password through an emailed link, so ending maintenance needs a
              test message that has passed since the restore.
            </p>
          )}
          <div ref={actionsRef} className="flex flex-wrap gap-3">
            {canEnd && (
              <Button
                type="button"
                isDisabled={unsure}
                onPress={() => {
                  setAsking(true);
                  // Another administrator, or a test, may have changed the
                  // settings since the last read.
                  void read.refetch();
                }}
              >
                End maintenance
              </Button>
            )}
            {blocked && (
              <Link
                to="/settings/system-email"
                // A passing test is what lets maintenance end.
                className={buttonVariants({ variant: "default" })}
              >
                Go to System email
              </Link>
            )}
          </div>
        </>
      )}
      <PasswordDialog
        question={
          asking && question
            ? {
                ...question,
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
