import { useRef, useState, type ReactElement } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { CircleAlertIcon, DoorClosedIcon, DoorOpenIcon } from "lucide-react";
import { writeFailure } from "@/api/problem";
import {
  getGetRegistrationSettingsQueryKey,
  useSaveRegistrationSettings,
} from "@/api/generated/amplop";
import type { RegistrationSettings } from "@/api/generated/model";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { StatusBadge } from "@/components/status-badge";
import { Button, buttonVariants } from "@/components/ui/button";
import { SettingsSection } from "@/components/settings-page";
import {
  actionWords,
  badgeText,
  offeredAction,
  saveErrorMessage,
  signUpAbout,
  signUpTitle,
  statusMessage,
  systemEmailLink,
  untestedNote,
  type RegistrationAction,
} from "./text";

/**
 * RegistrationSection says whether visitors can create accounts and offers
 * the one change that fits: Open, or Close, each confirmed and held in a
 * dialog until the server answers. settings is the last read; the server's
 * allowedActions decides what is offered, and systemEmailTested explains a
 * missing Open with a way to System email.
 */
export function RegistrationSection({
  settings,
}: {
  settings: RegistrationSettings;
}): ReactElement {
  const client = useQueryClient();
  const actionsRef = useRef<HTMLDivElement>(null);
  const [asked, setAsked] = useState<RegistrationAction>();
  const save = useSaveRegistrationSettings({
    mutation: {
      // A read that started before the save could land after it and show the
      // old status.
      onMutate: () =>
        client.cancelQueries({ queryKey: getGetRegistrationSettingsQueryKey(), exact: true }),
      onSuccess: (result) => client.setQueryData(getGetRegistrationSettingsQueryKey(), result),
      // Every outcome, a lost answer included, is settled by the server's
      // settings; a refusal also means this page was out of date, e.g.
      // system email changed in another tab.
      onSettled: () =>
        void client.invalidateQueries({ queryKey: getGetRegistrationSettingsQueryKey() }),
    },
  });
  const action = offeredAction(settings);
  const blocked = settings.status === "closed" && !action && !settings.systemEmailTested;
  const linkShown = blocked || settings.status === "paused";

  // choose opens the dialog that confirms next.
  function choose(next: RegistrationAction): void {
    save.reset();
    setAsked(next);
  }

  // confirm saves next, the change the dialog asks about.
  function confirm(next: RegistrationAction): void {
    if (save.isPending) return;
    save.mutate({ data: { open: next === "open" } }, { onSuccess: () => setAsked(undefined) });
  }

  return (
    <SettingsSection
      title={signUpTitle}
      about={signUpAbout}
      // Closing a paused registration whose email is untested leaves no
      // Close button: the way to System email is what remains.
      home={() => actionsRef.current?.querySelector<HTMLElement>("button, a") ?? null}
    >
      <p>{statusMessage(settings.status)}</p>
      {blocked && <p className="text-muted-foreground">{untestedNote}</p>}
      {(action || linkShown) && (
        <div ref={actionsRef} className="flex flex-wrap gap-3">
          {action && (
            <Button
              type="button"
              variant={action === "open" ? "default" : "outline"}
              onPress={() => choose(action)}
            >
              {actionWords(action).action}
            </Button>
          )}
          {linkShown && (
            <Link
              to="/settings/system-email"
              // A passing test is what opens or resumes registration.
              className={buttonVariants({ variant: "default" })}
            >
              {systemEmailLink}
            </Link>
          )}
        </div>
      )}
      <ConfirmDialog
        question={
          asked && {
            ...actionWords(asked),
            tone: asked === "close" ? "destructive" : "default",
            failure: writeFailure(save.error, (err) => saveErrorMessage(err, asked)),
            onConfirm: () => confirm(asked),
          }
        }
        pending={save.isPending}
        onClose={() => setAsked(undefined)}
      />
    </SettingsSection>
  );
}

/**
 * RegistrationBadge says whether visitors can register: Open and Closed are
 * the administrator's choice, so neutral; Paused asks for a look.
 */
export function RegistrationBadge({
  status,
}: {
  status: RegistrationSettings["status"];
}): ReactElement {
  if (status === "paused")
    return (
      <StatusBadge tone="warning" icon={CircleAlertIcon}>
        {badgeText.paused}
      </StatusBadge>
    );
  return (
    <StatusBadge tone="neutral" icon={status === "open" ? DoorOpenIcon : DoorClosedIcon}>
      {badgeText[status]}
    </StatusBadge>
  );
}
