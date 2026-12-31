import { useId, useRef, useState, type ReactElement } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { userMessage, writeFailure } from "@/api/problem";
import {
  getGetCurrentSessionQueryKey,
  getGetMaintenanceSettingsQueryKey,
  useGetMaintenanceSettings,
  useSaveMaintenanceSettings,
} from "@/api/generated/amplop";
import { useReadFailure } from "@/api/read-failure";
import { isSessionEnded, useLiveSession } from "@/api/session";
import { ReadError } from "@/components/read-error";
import { RequestError } from "@/components/request-error";
import { RadioChoice } from "@/components/radio-choice";
import { SettingsSection } from "@/components/settings-page";
import { FieldTitle } from "@/components/ui/field";
import { RadioGroup } from "@/components/ui/radio-group";
import { offersPasswordChoice } from "./password-choice";
import { choiceErrorMessage } from "./text";

/**
 * The two choices, the one a restore starts with first, each with what it does.
 * The second carries its warning, so choosing it asks nothing more.
 */
const passwordChoices = [
  {
    value: "expire",
    label: "Old passwords stop working",
    description:
      "When members sign in, amplop offers to email them a link to choose a new one. A member who can't open their mailbox can't get back in. Your own password stays as it is.",
  },
  {
    value: "keep",
    label: "Old passwords keep working",
    description:
      "Choose this only if the backup has everyone's newest password, e.g. amplop ran as usual until you stopped it, made the backup, and moved it to a new server. Otherwise a password that someone replaced works again, also for anyone else who knows it.",
  },
] as const;

/**
 * PasswordsSection is the choice of what the end of a restore's maintenance does
 * with members' passwords, saved as it is made and carried out by EndSection,
 * whose dialog says it again. It shows nothing unless the server's
 * allowedActions offers the choice, e.g. not with no member, and nothing until
 * the settings are read: EndSection reads them too, and says how that goes.
 */
export function PasswordsSection(): ReactElement | null {
  const afterRestore = useLiveSession()?.maintenanceReason === "restore";
  const client = useQueryClient();
  const id = useId();
  const choicesRef = useRef<HTMLDivElement>(null);
  // The latest press, until its save has its answer and the read after it has
  // ended. Not from save, which tells of a press a moment later: a second key
  // pressed meanwhile would find the old choice still marked, and going back to
  // it would do nothing.
  const [pressed, setPressed] = useState<boolean>();
  // When the latest failed save got its answer. Not save's submittedAt, the time
  // of the press: a second save waits for the first one's reread, whose failure
  // is then no news of the second.
  const [failedAt, setFailedAt] = useState(0);
  const save = useSaveMaintenanceSettings({
    mutation: {
      // Saves go one after another, so the last choice made is the one saved.
      scope: { id: "maintenance-settings" },
      onSuccess: (result) => client.setQueryData(getGetMaintenanceSettingsQueryKey(), result),
      onError: () => setFailedAt(Date.now()),
      // Every outcome, a lost answer included, is settled by the server's
      // reads; a refusal means maintenance changed elsewhere. The read is
      // returned, so the save counts as on its way, and EndSection waits, until
      // the choice and what the end accepts are known again.
      onSettled: () => {
        void client.invalidateQueries({ queryKey: getGetCurrentSessionQueryKey() });
        return client.invalidateQueries({ queryKey: getGetMaintenanceSettingsQueryKey() });
      },
    },
  });
  const read = useGetMaintenanceSettings();
  const failure = useReadFailure(read);
  const settings = read.data?.data;
  if (!afterRestore || !settings || !offersPasswordChoice(settings)) return null;

  const kept = pressed ?? settings.keepPasswords;
  // A reread that failed after the save did says so itself, with Try again: the
  // save's failure goes, also once that reread works.
  const rereadFailed = read.errorUpdatedAt >= failedAt;
  const failed = writeFailure(rereadFailed ? null : save.error, choiceErrorMessage);

  return (
    <SettingsSection
      title="Passwords"
      about="Members' passwords are again what they were when the backup was made. You can change this choice until maintenance ends."
      home={() => choicesRef.current?.querySelector<HTMLElement>("input:checked") ?? null}
    >
      <div ref={choicesRef} className="flex flex-col gap-2">
        {/* Each choice's label finishes it. */}
        <FieldTitle id={`${id}-label`}>When maintenance ends</FieldTitle>
        <RadioGroup
          value={kept ? "keep" : "expire"}
          aria-labelledby={`${id}-label`}
          onChange={(value) => {
            const keepPasswords = value === "keep";
            setPressed(keepPasswords);
            // Runs for the latest save alone, also while earlier ones wait.
            save.mutate({ data: { keepPasswords } }, { onSettled: () => setPressed(undefined) });
          }}
        >
          {passwordChoices.map((choice) => (
            <RadioChoice
              key={choice.value}
              value={choice.value}
              label={choice.label}
              description={choice.description}
            />
          ))}
        </RadioGroup>
      </div>
      {failed && <RequestError {...failed} />}
      {/* A reread that failed leaves the mark unsure, and EndSection waits for
          one that works. */}
      {failure.error && !isSessionEnded(failure.error) && (
        <ReadError
          message={`Couldn't check what happens to passwords. ${userMessage(failure.error)}`}
          failure={failure}
        />
      )}
    </SettingsSection>
  );
}
