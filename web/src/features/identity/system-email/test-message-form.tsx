import { useEffect, useRef, type ReactElement } from "react";
import { useQueryClient } from "@tanstack/react-query";
import {
  getGetMaintenanceSettingsQueryKey,
  getGetRegistrationSettingsQueryKey,
  getGetSystemEmailQueryKey,
  getListRestoreEmailsQueryKey,
  useSendSystemEmailTestMessage,
} from "@/api/generated/amplop";
import { SystemEmailTestMessageRecipient, type SystemEmailSettings } from "@/api/generated/model";
import { failureMessage } from "@/api/problem";
import { emailAddress } from "@/api/validation";
import { useAppForm } from "@/components/form/app-form";
import { useFormRequest } from "@/components/form/request";
import { ResultLine } from "@/components/result-line";
import { When } from "@/components/when";
import { RequestError } from "@/components/request-error";
import { testResultMessage } from "./text";

/**
 * What a test whose answer was lost says, after the cause. The lost response
 * may hide a sent message, but sending another only sends another test, so no
 * check is needed first.
 */
const lostResult = "The test message might not have been sent. Send another one.";

const recipientFields = ["recipient"] as const;
const recipientSchema = SystemEmailTestMessageRecipient.extend({
  recipient: emailAddress(SystemEmailTestMessageRecipient.shape.recipient),
});

/**
 * TestMessageForm sends a test message with the saved settings, absent
 * while none are saved. recipient is the address to start with. editing
 * says the settings form is open: the test waits, since it would test the
 * saved settings, not the ones shown. writtenAt is when a save last may have
 * replaced the settings, in milliseconds by the browser's clock, which hides
 * an older result.
 * sendRequests counts the times "Save and send test" asked for a test:
 * each new count sends one, as pressing Send test message would. onSend runs
 * as either sends one.
 */
export function TestMessageForm({
  settings,
  recipient,
  editing,
  writtenAt,
  sendRequests,
  onSend,
}: {
  settings: SystemEmailSettings | undefined;
  recipient: string;
  editing: boolean;
  writtenAt: number;
  sendRequests: number;
  onSend: () => void;
}): ReactElement {
  const client = useQueryClient();
  const ref = useRef<HTMLDivElement>(null);
  const send = useSendSystemEmailTestMessage({
    mutation: {
      // A pass records the tested time and a failure clears it; a lost
      // response may have done either. Either resumes or pauses an open
      // registration, changes how maintenance can end, and holds or frees the
      // emails about a restore, so all three read again.
      onSettled: () => {
        void client.invalidateQueries({ queryKey: getGetRegistrationSettingsQueryKey() });
        void client.invalidateQueries({ queryKey: getGetMaintenanceSettingsQueryKey() });
        void client.invalidateQueries({ queryKey: getListRestoreEmailsQueryKey() });
        return client.invalidateQueries({ queryKey: getGetSystemEmailQueryKey() });
      },
    },
  });
  const request = useFormRequest(send, recipientFields);
  const form = useAppForm({
    defaultValues: { recipient },
    ...request.options(recipientSchema),
    onSubmit: async ({ value, formApi }) => {
      onSend();
      await request.send(formApi, value, { data: value });
    },
  });
  // A result describes the settings it tested, so a later save hides it.
  const current = send.submittedAt > writtenAt;
  const result =
    current && send.data && send.variables
      ? { ...send.data.data, recipient: send.variables.data.recipient }
      : undefined;
  const failed = result?.status === "failed";

  // "Save and send test" asks once the settings form has closed. It submits
  // as pressing the button does, through the kit's form, which moves focus
  // to an invalid recipient afterwards; until then the button has it and
  // says it is sending.
  useEffect(() => {
    if (sendRequests === 0) return;
    const button = ref.current?.querySelector<HTMLButtonElement>('[type="submit"]');
    button?.focus();
    button?.form?.requestSubmit(button);
  }, [sendRequests]);

  return (
    <div ref={ref} className="w-full">
      <form.AppForm>
        <form.Form label="Send a test message">
          <div className="flex flex-col gap-1">
            <p className="text-sm font-medium">
              <TestedStatus settings={settings} />
            </p>
            {settings && editing && (
              <p className="text-sm text-muted-foreground">
                Save or cancel your changes to send a test.
              </p>
            )}
          </div>
          <form.AppField name="recipient">
            {(field) => (
              <field.EmailField
                label="Recipient"
                description="Where to send the test message."
                autoComplete="email"
              />
            )}
          </form.AppField>
          <div>
            <form.SubmitButton working="Sending..." isDisabled={!settings || editing}>
              Send test message
            </form.SubmitButton>
          </div>
          <RequestError
            errors={current ? request.summary((err) => failureMessage(err, lostResult)) : []}
            requestId={current ? request.reference : undefined}
          />
          <ResultLine tone={failed ? "problem" : "success"}>
            {result && (
              <span ref={showResult} className="block scroll-room">
                {testResultMessage(result, result.recipient)}
              </span>
            )}
          </ResultLine>
        </form.Form>
      </form.AppForm>
    </div>
  );
}

/**
 * showResult scrolls a test's result into the window as it appears, as far as
 * needed, as RequestError does a failure: after "Save and send test" focus
 * goes to the button, and the result comes below it, on a phone past the edge.
 */
function showResult(result: HTMLElement | null): void {
  // Only while focus is still in this form: the answer can come while the
  // administrator edits the settings, and must not take the field they type in
  // out of sight.
  if (!result?.closest("form")?.contains(document.activeElement)) return;
  result.scrollIntoView({ block: "nearest" });
}

/**
 * TestedStatus says whether the saved settings have passed a test.
 */
function TestedStatus({ settings }: { settings: SystemEmailSettings | undefined }): ReactElement {
  if (!settings) return <>Save the settings before sending a test message.</>;
  if (!settings.testedAt) return <>These settings haven&apos;t passed a test yet.</>;
  return (
    <>
      Last test passed <When iso={settings.testedAt} show="day-and-time" />.
    </>
  );
}
