import { useEffect, useMemo, useRef, useState, type ReactElement, type ReactNode } from "react";
import { useSelector } from "@tanstack/react-form";
import { useIsMutating, useQueryClient } from "@tanstack/react-query";
import {
  getGetRegistrationSettingsQueryKey,
  getGetSystemEmailQueryKey,
  getSendSystemEmailTestMessageMutationKey,
  useSaveSystemEmail,
} from "@/api/generated/amplop";
import type { SystemEmailSettings } from "@/api/generated/model";
import { failureMessage, uncertainOutcome } from "@/api/problem";
import { useAppForm } from "@/components/form/app-form";
import { useFormContext } from "@/components/form/form-context";
import { useFormRequest } from "@/components/form/request";
import { LeaveWarning, type LeaveWarningText } from "@/components/leave-warning";
import { RequestError } from "@/components/request-error";
import { Button } from "@/components/ui/button";
import { FieldDescription, FieldGroup, FieldLegend, FieldSet } from "@/components/ui/field";
import { isSessionEnded } from "@/api/session";
import { followedPort, settingsSchema, settingsValues, usualPort } from "./settings-schema";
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
 * The two save buttons' words while a save sends.
 */
const saving = "Saving...";

/**
 * What a save whose answer was lost says, after the cause. Saving replaces
 * every setting, so saving the same values again is safe, and the form stays
 * open and editable to do it.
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
 * SettingsForm edits the system email settings. saved is the last read,
 * absent before the first save; focusFirst gives its first field focus when
 * it opens, as Edit settings opens it. onSaved runs after a save the server
 * confirmed, with the pressed button's action: "test" asks for a test too; onWrite after
 * every save that may have replaced the settings, confirmed or not;
 * onCancel, absent before the first save, closes it without saving.
 */
export function SettingsForm({
  saved,
  focusFirst,
  onSaved,
  onWrite,
  onCancel,
}: {
  saved: SystemEmailSettings | undefined;
  focusFirst: boolean;
  onSaved: (action: SaveAction) => void;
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
      // The request carries the password; do not keep it after the form closes.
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
        if (isSessionEnded(err) || !uncertainOutcome(err)) return;
        // The settings may have been replaced: read what is saved now.
        onWrite();
        void client.invalidateQueries({ queryKey: getGetSystemEmailQueryKey() });
      },
      // A save clears the tested time, which pauses an open registration, so
      // Registration reads its status again before it next draws.
      onSettled: () =>
        void client.invalidateQueries({ queryKey: getGetRegistrationSettingsQueryKey() }),
    },
  });
  const request = useFormRequest(save, settingsFields);
  // A test reads the saved settings, so a save waits for one to finish:
  // its result would otherwise describe settings no longer saved, and
  // "Save and send test" could not start another while it sends.
  const testing = useIsMutating({ mutationKey: getSendSystemEmailTestMessageMutationKey() }) > 0;
  const schema = useMemo(() => settingsSchema(saved), [saved]);
  const form = useAppForm({
    defaultValues: start,
    ...request.options(schema),
    onSubmitMeta: saveOnly,
    onSubmit: async ({ value, formApi, meta }) => {
      const sent = await request.send(formApi, value, { data: schema.parse(value) });
      if (sent.outcome === "done") onSaved(meta.action);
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
              Save and send test
            </form.SubmitButton>
            <form.SubmitButton
              action="save"
              variant="outline"
              working={saving}
              isDisabled={testing}
            >
              Save only
            </form.SubmitButton>
            {onCancel && <CancelButton onCancel={onCancel} />}
          </div>
          <RequestError
            errors={request.summary((err) => failureMessage(err, lostSave))}
            requestId={request.reference}
          />
        </form.Form>
      </form.AppForm>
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

/**
 * CancelButton closes the form without saving; it waits while a save sends.
 */
function CancelButton({ onCancel }: { onCancel: () => void }): ReactElement {
  const form = useFormContext();
  const sending = useSelector(form.store, (state) => state.isSubmitting);
  return (
    <Button type="button" variant="outline" isDisabled={sending} onPress={onCancel}>
      Cancel
    </Button>
  );
}
