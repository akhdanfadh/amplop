import { useRef, useState, type ReactElement } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { CircleAlertIcon, DoorClosedIcon, DoorOpenIcon } from "lucide-react";
import { failureMessage, writeFailure } from "@/api/problem";
import {
  getGetRegistrationSettingsQueryKey,
  useSaveRegistrationSettings,
} from "@/api/generated/amplop";
import { useLiveSession } from "@/api/session";
import type { RegistrationSettings } from "@/api/generated/model";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { StatusBadge } from "@/components/status-badge";
import { Button, buttonVariants } from "@/components/ui/button";
import { SettingsSection } from "@/components/settings-page";

/**
 * RegistrationAction is a change an administrator can ask of registration,
 * as the API names it in allowedActions.
 */
type RegistrationAction = RegistrationSettings["allowedActions"][number];

/**
 * Words is how the page names one action.
 */
type Words = {
  /**
   * The button and the dialog's confirming button.
   */
  action: string;
  /**
   * The verb, for a failure: "Couldn't open registration."
   */
  verb: string;
  /**
   * The confirming button while the change is saved.
   */
  working: string;
  /**
   * The dialog's question.
   */
  title: string;
  /**
   * What the change means, under the question.
   */
  description: string;
  /**
   * Its past participle.
   */
  done: string;
};

/**
 * How the page names each action. Every action the contract lists has its
 * words, so a new one fails the build until the page can offer it.
 */
const actionWords: Record<RegistrationAction, Words> = {
  open: {
    action: "Open registration",
    verb: "open",
    working: "Opening...",
    title: "Open registration?",
    description:
      "Anyone who can reach this amplop can create a member account. Each member adds storage and sync work to this server.",
    done: "opened",
  },
  close: {
    action: "Close registration",
    verb: "close",
    working: "Closing...",
    title: "Close registration?",
    description:
      "Sign-up links already sent stop working. Existing members keep their member accounts.",
    done: "closed",
  },
};

/**
 * What each status means for visitors.
 */
const statuses: Record<RegistrationSettings["status"], string> = {
  closed: "Closed. Visitors can't create a member account.",
  open: "Open. Anyone who can reach this amplop can create a member account.",
  // A save, a failed test, or an unreadable password clears the tested time,
  // so "changed" would be wrong after a failed test.
  paused:
    "Paused. Registration is open, but visitors can't ask for a sign-up link until a test message passes with the system email settings in use. Links already sent still work.",
};

/**
 * What each status means for visitors during maintenance, where it differs.
 */
const maintenanceStatuses: Partial<Record<RegistrationSettings["status"], string>> = {
  open: "Open, but nobody can create a member account during maintenance.",
  paused:
    "Paused. Nobody can create a member account until maintenance ends and a test message passes with the system email settings in use.",
};

/**
 * What an action means during maintenance, where it differs.
 */
const maintenanceDescriptions: Partial<Record<RegistrationAction, string>> = {
  open: "Once maintenance ends, anyone who can reach this amplop can create a member account. Each member adds storage and sync work to this server.",
};

/**
 * Each status's words on the badge.
 */
const badgeText: Record<RegistrationSettings["status"], string> = {
  closed: "Closed",
  open: "Open",
  paused: "Paused",
};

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
  const underMaintenance = useLiveSession()?.underMaintenance ?? false;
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
      title="Sign-up"
      about="Visitors give an email address, then choose a password from a link emailed to them."
      // Closing a paused registration whose email is untested leaves no
      // Close button: the way to System email is what remains.
      home={() => actionsRef.current?.querySelector<HTMLElement>("button, a") ?? null}
    >
      <p>
        {(underMaintenance ? maintenanceStatuses[settings.status] : undefined) ??
          statuses[settings.status]}
      </p>
      {/* While no settings are saved there is nothing to test, so this names both
          steps. It explains why Open is missing; the server's allowedActions
          decides that. */}
      {blocked && (
        <p className="text-muted-foreground">
          Opening registration needs system email that passed a test: visitors get their sign-up
          link by email.
        </p>
      )}
      {(action || linkShown) && (
        <div ref={actionsRef} className="flex flex-wrap gap-3">
          {linkShown && (
            <Link
              to="/settings/system-email"
              // A passing test is what opens or resumes registration.
              className={buttonVariants({ variant: "default" })}
            >
              Go to System email
            </Link>
          )}
          {action && (
            <Button
              type="button"
              variant={action === "open" ? "default" : "outline"}
              onPress={() => choose(action)}
            >
              {actionWords[action].action}
            </Button>
          )}
        </div>
      )}
      <ConfirmDialog
        question={
          asked && {
            ...actionWords[asked],
            description:
              (underMaintenance ? maintenanceDescriptions[asked] : undefined) ??
              actionWords[asked].description,
            tone: asked === "close" ? "destructive" : "default",
            failure: writeFailure(save.error, (err) =>
              failureMessage(
                err,
                // Repeating an action changes nothing the second time.
                `Registration might not have been ${actionWords[asked].done}. Try again.`,
                `Couldn't ${actionWords[asked].verb} registration.`,
              ),
            ),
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

/**
 * offeredAction returns the action that changes status, when the server
 * allows it, else none.
 */
function offeredAction(settings: RegistrationSettings): RegistrationAction | undefined {
  const next: RegistrationAction = settings.status === "closed" ? "open" : "close";
  return settings.allowedActions.includes(next) ? next : undefined;
}
