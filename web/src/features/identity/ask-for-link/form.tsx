import { useEffect, useRef, type ReactElement } from "react";
import type { StandardSchemaV1 } from "@tanstack/react-form";
import type { ApiError } from "@/api/transport";
import { useAppForm } from "@/components/form/app-form";
import { useFormRequest, type FormMutation } from "@/components/form/request";
import { RequestError } from "@/components/request-error";

const fieldNames = ["email"] as const;

type Typed = { email: string };

/**
 * What a page that asks for a link shows: the form, or the answer for an
 * address. turn says whether that is for the page's first request, or for one
 * after a request the server accepted.
 *
 * DESIGN: an answer says that amplop limits the links a day only once turn is
 * "again". It says so to everyone then, since the API doesn't say who asked too
 * often. Not after the first request: its email mostly comes, so there is
 * nothing to do about a limit yet. The advice is to wait a day, not until
 * tomorrow, which could be too early: the server counts the last 24 hours.
 */
export type AskForLinkShown = { step: "form" | "sent"; email: string; turn: "first" | "again" };

/**
 * AskForLinkForm asks for an emailed link, e.g. to reset a password, to an
 * address, starting from email, and reports the address onSent once the
 * request is accepted. ask is the operation's mutation, schema the check of
 * the address, and errorMessage words a failure. label is the form's name and
 * action its button; autoComplete says what the address is to a password
 * manager. turn is "again" for a form shown again, to ask once more or to
 * mend the address, which puts focus in the field; "first" leaves focus to
 * the page.
 */
export function AskForLinkForm({
  ask,
  schema,
  errorMessage,
  label,
  action,
  autoComplete,
  email,
  turn,
  onSent,
}: {
  ask: FormMutation<unknown, { data: Typed }>;
  schema: StandardSchemaV1<Typed, unknown>;
  errorMessage: (err: ApiError) => string;
  label: string;
  action: string;
  autoComplete: "email" | "username";
  email: string;
  turn: AskForLinkShown["turn"];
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

  // Shown again, the last address stays: it is sent as it is, or mended with
  // one edit.
  useEffect(() => {
    if (turn === "again") fieldRef.current?.querySelector("input")?.focus();
  }, [turn]);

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
