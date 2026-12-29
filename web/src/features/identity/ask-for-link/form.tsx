import { useEffect, useRef, type ReactElement } from "react";
import type { StandardSchemaV1 } from "@tanstack/react-form";
import type { ApiError } from "@/api/transport";
import { useAppForm } from "@/components/form/app-form";
import { useFormRequest, type FormMutation } from "@/components/form/request";
import { RequestError } from "@/components/request-error";

const fieldNames = ["email"] as const;

type Typed = { email: string };

/**
 * AskForLinkForm asks for an emailed link, e.g. to reset a password, to an
 * address, starting from email, and reports the address onSent once the
 * request is accepted. ask is the operation's mutation, schema the check of
 * the address, and errorMessage words a failure. label is the form's name and
 * action its button; autoComplete says what the address is to a password
 * manager. shown is "again" for a form shown again to fix a typo, which puts
 * focus in the field; "first" leaves focus to the page.
 */
export function AskForLinkForm({
  ask,
  schema,
  errorMessage,
  label,
  action,
  autoComplete,
  email,
  shown,
  onSent,
}: {
  ask: FormMutation<unknown, { data: Typed }>;
  schema: StandardSchemaV1<Typed, unknown>;
  errorMessage: (err: ApiError) => string;
  label: string;
  action: string;
  autoComplete: "email" | "username";
  email: string;
  shown: "first" | "again";
  onSent: (email: string) => void;
}): ReactElement {
  const fieldRef = useRef<HTMLDivElement>(null);
  const request = useFormRequest(ask, fieldNames);
  const form = useAppForm({
    defaultValues: { email },
    ...request.options(schema),
    onSubmit: async ({ value, formApi }) => {
      const sent = await request.send(formApi, value, { data: value });
      if (sent.outcome === "done") onSent(value.email);
    },
  });

  // The page holds ask, so its failure would come back with the next form, e.g.
  // once registration opens again.
  const { reset } = ask;
  useEffect(() => reset, [reset]);

  // Shown again, the last address stays, so a typo takes one edit.
  useEffect(() => {
    if (shown === "again") fieldRef.current?.querySelector("input")?.focus();
  }, [shown]);

  return (
    <form.AppForm>
      <form.Form label={label}>
        <div ref={fieldRef}>
          <form.AppField name="email">
            {(field) => <field.EmailField label="Email address" autoComplete={autoComplete} />}
          </form.AppField>
        </div>
        <form.SubmitButton working="Sending...">{action}</form.SubmitButton>
        <RequestError errors={request.summary(errorMessage)} requestId={request.reference} />
      </form.Form>
    </form.AppForm>
  );
}
