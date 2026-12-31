import { useEffect, useMemo, useRef, useState, type ReactElement, type ReactNode } from "react";
import { useSelector } from "@tanstack/react-form";
import { useIsMutating, useQueryClient } from "@tanstack/react-query";
import {
  getGetMaintenanceSettingsQueryKey,
  getGetRegistrationSettingsQueryKey,
  getGetSystemEmailQueryKey,
  getListRestoreEmailsQueryKey,
  getSendSystemEmailTestMessageMutationKey,
  useSaveSystemEmail,
} from "@/api/generated/amplop";
import type { NewSystemEmailSettings, SystemEmailSettings } from "@/api/generated/model";
import { failureMessage, uncertainOutcome, userMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import { useAppForm } from "@/components/form/app-form";
import { focusFirstInvalid } from "@/components/form/form";
import { useFormRequest } from "@/components/form/request";
import { LeaveWarning, type LeaveWarningText } from "@/components/leave-warning";
import { RequestError } from "@/components/request-error";
import { Button } from "@/components/ui/button";
import { FieldDescription, FieldGroup, FieldLegend, FieldSet } from "@/components/ui/field";
import { isSessionEnded } from "@/api/session";
import { PasswordDialog } from "@/features/identity/password-proof/dialog";
import {
  changesNothing,
  followedPort,
  settingsSchema,
  settingsValues,
  usualPort,
  type SettingsValues,
} from "./settings-schema";
import { portHint, securityNames } from "./text";

/**
 * The security modes, as the Security choice offers them.
 */
const securityOptions = [
  { value: "tls", label: securityNames.tls, description: "Encrypted from the start." },
  {
    value: "starttls",
    label: securityNames.starttls,
    description: "Switches to an encrypted connection before signing in.",
  },
  {
    value: "none",
    label: securityNames.none,
    description: "Not encrypted, so it can't sign in. For a local test server only.",
  },
] as const satisfies {
  value: SystemEmailSettings["security"];
  label: string;
  description: string;
}[];

/**
 * The save buttons' names, which the dialog's button repeats.
 */
const saveNames = { test: "Save and send test", save: "Save only" } as const;

/**
 * What a save asks before it sends.
 */
const askSaveTitle = "Save the system email settings?";

/**
 * Why it asks, which ends the sentence its dialog writes under the field's
 * name (PasswordQuestion).
 */
const askSaveReason = "password reset links go through this mail server";

/**
 * What the dialog's button says while it sends the save. The form's own two
 * buttons take it too, since SubmitButton requires such words, but they send
 * nothing, so they never show it.
 */
const saving = "Saving...";

/**
 * What a save whose answer was lost says in the dialog, after the cause.
 * Saving replaces every setting, so saving the same values again is safe, and
 * the dialog stays open to do it.
 */
const lostSave = "The settings might not have been saved. Save them again.";

/**
 * Leaving with changes in the open form loses them.
 */
const leaveText: LeaveWarningText = {
  title: "Discard your changes?",
  description: "Your changes to the system email settings aren't saved.",
  stay: "Keep editing",
  leave: "Discard changes",
  leaveVariant: "destructive",
};

/**
 * What Sign out asks with changes in the open form.
 */
const signOutText: LeaveWarningText = {
  title: "Sign out and discard your changes?",
  description: "Your changes to the system email settings aren't saved, and they will be lost.",
  stay: "Keep editing",
  leave: "Sign out",
  leaveVariant: "destructive",
};

/**
 * The inputs this form renders; a refusal of another goes in the summary.
 */
const settingsFields = [
  "host",
  "security",
  "port",
  "username",
  "password",
  "fromAddress",
  "fromName",
] as const;

// What a submit does after saving: send a test message, or nothing more.
// The pressed button says which (its action); Save only's is the default.

export type SaveAction = "test" | "save";
type SubmitMeta = { action: SaveAction };
const saveOnly: SubmitMeta = { action: "save" };

/**
 * What a press asked to save: the form's values, the request body made from
 * them, and the pressed button.
 */
type Asked = {
  value: SettingsValues;
  body: Omit<NewSystemEmailSettings, "currentPassword">;
  action: SaveAction;
};

/**
 * SettingsForm edits the system email settings, and asks for the password of
 * the account with email before it saves them. saved is the last read,
 * absent while none are saved; focusFirst gives its first field focus when
 * it opens, as Edit settings opens it. onSaved runs after a save the server
 * confirmed, with the pressed button's action: "test" asks for a test too.
 * onUnchanged runs with it instead, sending nothing, when the form holds what
 * is saved. onWrite runs after every save that may have replaced the
 * settings, confirmed or not; onCancel, absent while none are saved, closes
 * it without saving.
 */
export function SettingsForm({
  email,
  saved,
  focusFirst,
  onSaved,
  onUnchanged,
  onWrite,
  onCancel,
}: {
  email: string;
  saved: SystemEmailSettings | undefined;
  focusFirst: boolean;
  onSaved: (action: SaveAction) => void;
  onUnchanged: (action: SaveAction) => void;
  onWrite: () => void;
  onCancel?: () => void;
}): ReactElement {
  const client = useQueryClient();
  const ref = useRef<HTMLDivElement>(null);
  // The port Security last moved the field to, which it says while the
  // field still holds it.
  const [followedTo, setFollowedTo] = useState<string>();
  // What the form opened with: leaving after changing it asks first.
  const [start] = useState(() => settingsValues(saved));
  const save = useSaveSystemEmail({
    mutation: {
      // The request carries the passwords; do not keep them after the form closes.
      gcTime: 0,
      // A read that started before the save could land after it and replace
      // the saved settings with older ones.
      onMutate: () => client.cancelQueries({ queryKey: getGetSystemEmailQueryKey(), exact: true }),
      // Here, not in the form, so the cache is updated even if the page closes.
      onSuccess: (result) => {
        client.setQueryData(getGetSystemEmailQueryKey(), result);
        onWrite();
      },
      onError: (err) => {
        if (isSessionEnded(err)) return;
        // The settings may have been replaced.
        if (uncertainOutcome(err)) onWrite();
        // Read what is saved now, after a refusal too: onMutate cancelled a
        // read that ran, e.g. the one after a save whose answer was lost.
        void client.invalidateQueries({ queryKey: getGetSystemEmailQueryKey() });
      },
      // A save clears the tested time, which pauses an open registration and
      // blocks an end of maintenance that expires passwords, and holds the
      // emails about a restore, so Registration reads again before it next
      // draws, and that end and the list of those emails as they open.
      onSettled: () => {
        void client.invalidateQueries({ queryKey: getGetRegistrationSettingsQueryKey() });
        void client.invalidateQueries({ queryKey: getGetMaintenanceSettingsQueryKey() });
        void client.invalidateQueries({ queryKey: getListRestoreEmailsQueryKey() });
      },
    },
  });
  // The dialog sends the save, and hands over what neither the password nor
  // another press can mend, e.g. a refused setting: the form shows that alone.
  const [refused, setRefused] = useState<ApiError | null>(null);
  const request = useFormRequest(
    { ...save, error: refused, isIdle: refused === null, reset: () => setRefused(null) },
    settingsFields,
  );
  // The save the password is asked for, while its dialog is open.
  const [asked, setAsked] = useState<Asked>();
  // A test reads the saved settings, so a save waits for one to finish:
  // its result would otherwise describe settings no longer saved, and
  // "Save and send test" could not start another while it sends.
  const testing = useIsMutating({ mutationKey: getSendSystemEmailTestMessageMutationKey() }) > 0;
  const schema = useMemo(() => settingsSchema(saved), [saved]);
  const form = useAppForm({
    defaultValues: start,
    ...request.options(schema),
    onSubmitMeta: saveOnly,
    onSubmit: ({ value, meta }) => {
      setRefused(null);
      const body = schema.parse(value);
      // A save that changes nothing would only clear the passed test. A read
      // marked out of date, e.g. after a lost answer, may not say what is
      // saved now.
      const outdated = client.getQueryState(getGetSystemEmailQueryKey())?.isInvalidated;
      if (saved && !outdated && changesNothing(saved, body)) {
        onUnchanged(meta.action);
        return;
      }
      setAsked({ value, body, action: meta.action });
    },
  });
  const security = useSelector(form.store, (state) => state.values.security);
  const port = useSelector(form.store, (state) => state.values.port);
  // Typing back what the form opened with counts as no change.
  const changed = useSelector(form.store, (state) => !state.isDefaultValue);

  useEffect(() => {
    if (focusFirst) ref.current?.querySelector<HTMLElement>("input")?.focus();
    // oxlint-disable-next-line react-hooks/exhaustive-deps -- only as the form opens.
  }, []);

  return (
    <div ref={ref} className="w-full">
      <LeaveWarning
        active={changed}
        text={leaveText}
        signOutText={signOutText}
        onSessionEnd="stay"
      />
      <form.AppForm>
        <form.Form label="System email settings">
          <FieldGroup className="gap-8">
            <Group title="Connection" about="From your email provider's SMTP settings.">
              <form.AppField name="host">
                {(field) => (
                  <field.TextField
                    label="Server"
                    description="The SMTP host name, like smtp.example.com."
                    autoComplete="off"
                    text="literal"
                  />
                )}
              </form.AppField>
              <form.AppField
                name="security"
                listeners={{
                  onChange: ({ value }) => {
                    const current = form.getFieldValue("port");
                    const next = followedPort(value, current);
                    if (next === current) return;
                    setFollowedTo(next);
                    form.setFieldValue("port", next);
                  },
                }}
              >
                {(field) => <field.ChoiceField label="Security" options={securityOptions} />}
              </form.AppField>
              <form.AppField name="port">
                {(field) => (
                  <field.TextField
                    label="Port"
                    description={portHint(
                      security,
                      usualPort[security],
                      port === followedTo ? "changed" : "kept",
                    )}
                    autoComplete="off"
                    text="literal"
                    inputMode="numeric"
                    width="short"
                  />
                )}
              </form.AppField>
            </Group>
            <Group title="Sign-in" about="The account amplop signs in to the mail server with.">
              <form.AppField name="username">
                {(field) => (
                  <field.TextField
                    label="Username"
                    description="Leave empty if the mail server doesn't need a sign-in."
                    optional
                    autoComplete="off"
                    text="literal"
                  />
                )}
              </form.AppField>
              <form.AppField name="password">
                {(field) => (
                  <field.PasswordField
                    label="Password"
                    toggle="mail server password"
                    description={
                      saved?.hasPassword
                        ? "Leave empty to keep the saved password. Changing the server, port, or username needs it again."
                        : "The password for this username. Some providers call it an app password."
                    }
                    autoComplete="off"
                  />
                )}
              </form.AppField>
            </Group>
            <Group title="Sender" about="Who amplop's messages come from.">
              <form.AppField name="fromAddress">
                {(field) => (
                  <field.EmailField
                    label="From address"
                    description="The address amplop sends from. Your provider must allow this account to use it."
                    autoComplete="off"
                  />
                )}
              </form.AppField>
              <form.AppField name="fromName">
                {(field) => (
                  <field.TextField
                    label="From name"
                    description="The sender name recipients see."
                    autoComplete="off"
                  />
                )}
              </form.AppField>
            </Group>
          </FieldGroup>
          {/* Only tested settings have a test to lose. */}
          {saved?.testedAt && (
            <p className="text-sm text-muted-foreground">
              Saving marks the settings as untested until a test message passes again. Until then,
              registration is paused if it&apos;s open.
            </p>
          )}
          <div className="flex flex-wrap gap-3">
            <form.SubmitButton action="test" working={saving} isDisabled={testing}>
              {saveNames.test}
            </form.SubmitButton>
            <form.SubmitButton
              action="save"
              variant="outline"
              working={saving}
              isDisabled={testing}
            >
              {saveNames.save}
            </form.SubmitButton>
            {onCancel && (
              <Button type="button" variant="outline" onPress={onCancel}>
                Cancel
              </Button>
            )}
          </div>
          <RequestError errors={request.summary(userMessage)} />
        </form.Form>
      </form.AppForm>
      <PasswordDialog
        question={
          asked && {
            title: askSaveTitle,
            label: askSaveTitle,
            reason: askSaveReason,
            button: saveNames[asked.action],
            working: saving,
            message: (err) => failureMessage(err, lostSave),
            variables: (currentPassword) => ({ data: { ...asked.body, currentPassword } }),
            onDone: () => {
              setAsked(undefined);
              onSaved(asked.action);
            },
            onRefused: (err) => {
              setAsked(undefined);
              setRefused(err);
              request.take(form, asked.value, err);
            },
          }
        }
        email={email}
        mutation={save}
        onClose={() => setAsked(undefined)}
        // A refused setting's field takes focus, as after any other submit.
        onClosed={() => {
          const settings = ref.current?.querySelector("form");
          if (settings) focusFirstInvalid(settings);
        }}
      />
    </div>
  );
}

/**
 * Group is a titled group of the form's fields, e.g. Connection.
 */
function Group({
  title,
  about,
  children,
}: {
  title: string;
  about: string;
  children: ReactNode;
}): ReactElement {
  return (
    <FieldSet>
      <FieldLegend>{title}</FieldLegend>
      <FieldDescription>{about}</FieldDescription>
      <FieldGroup>{children}</FieldGroup>
    </FieldSet>
  );
}
