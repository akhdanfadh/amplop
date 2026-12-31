import { useId, type ReactElement, type ReactNode, type Ref } from "react";
import { userMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import { useAppForm } from "@/components/form/app-form";
import { useFormRequest, type FormMutation } from "@/components/form/request";
import { RequestError } from "@/components/request-error";
import { DialogFooter } from "@/components/ui/dialog";
import { FieldGroup } from "@/components/ui/field";
import { PasswordSchema } from "./schema";

const passwordFields = ["currentPassword"] as const;

/**
 * PasswordForm is a form named label that asks for the account's password,
 * its field named fieldLabel and described by lead. notice, where given, is
 * shown above the field and read with it, before lead; a blank line in it
 * starts a paragraph. mutation sends what variables makes of the password. The
 * form resets it after a success, so only onDone has the answer; without a
 * gcTime of 0 the password stays in memory even so. A failure stays in it, with
 * the password, until an edit or a reset, also when the form leaves the page: a
 * later form on the same mutation still says it, unless it stood on the field.
 * onDone receives its answer, and onRefused a failure, after a wrong password
 * shows on the field. message words a failure the field doesn't show. button
 * names the submit button, red when tone is destructive, which says working
 * while it sends; beside, e.g. a dialog's Cancel, stands with it at the foot
 * of a dialog. email fills a hidden username, so a password manager offers the
 * password saved for this account. fieldsRef is what holds the field.
 */
export function PasswordForm<TData, TVariables>({
  email,
  label,
  fieldLabel,
  lead,
  notice,
  button,
  working,
  tone = "default",
  beside,
  fieldsRef,
  mutation,
  variables,
  message = userMessage,
  onDone,
  onRefused,
}: {
  email: string;
  label: string;
  fieldLabel: string;
  lead?: string;
  notice?: ReactNode;
  button: string;
  working: string;
  tone?: "default" | "destructive" | undefined;
  beside?: ReactNode;
  fieldsRef?: Ref<HTMLDivElement>;
  mutation: FormMutation<TData, TVariables>;
  variables: (currentPassword: string) => TVariables;
  message?: (err: ApiError) => string;
  onDone: (data: TData) => void;
  onRefused?: ((err: ApiError) => void) | undefined;
}): ReactElement {
  const noticeId = useId();
  const request = useFormRequest(mutation, passwordFields);
  const form = useAppForm({
    defaultValues: { currentPassword: "" },
    ...request.options(PasswordSchema),
    onSubmit: async ({ value, formApi }) => {
      const { currentPassword } = PasswordSchema.parse(value);
      const sent = await request.send(formApi, value, variables(currentPassword));
      if (sent.outcome === "refused") onRefused?.(sent.error);
      if (sent.outcome !== "done") return;
      formApi.reset();
      // The mutation holds the password it sent for as long as its owner shows,
      // which can be long after this form.
      mutation.reset();
      onDone(sent.data);
    },
  });

  const submit = (
    <form.SubmitButton working={working} variant={tone}>
      {button}
    </form.SubmitButton>
  );
  const failure = <RequestError errors={request.summary(message)} requestId={request.reference} />;

  return (
    <form.AppForm>
      <form.Form label={label} className="w-full max-w-sm">
        {/* Chrome and password managers match a password to its account by
            a username field in the same form (Chrome, "Create amazing
            password forms"). */}
        <input type="email" name="username" autoComplete="username" value={email} readOnly hidden />
        {notice && (
          <p id={noticeId} className="text-sm whitespace-pre-line">
            {notice}
          </p>
        )}
        <FieldGroup ref={fieldsRef}>
          <form.AppField name="currentPassword">
            {(field) => (
              <field.PasswordField
                label={fieldLabel}
                description={lead}
                // The notice comes with the form, and a live region reads
                // only what changes after it is there.
                describedBy={notice ? noticeId : undefined}
                autoComplete="current-password"
              />
            )}
          </form.AppField>
        </FieldGroup>
        {/* A failure stands above a dialog's bar of buttons, and under a
            page's button (DESIGN.md "Forms"). */}
        {beside ? (
          <>
            {failure}
            <DialogFooter>
              {beside}
              {submit}
            </DialogFooter>
          </>
        ) : (
          <>
            {/* A wrapper keeps the button its own width in the column, but for
                a signed-out card, whose width it takes. */}
            <div className="in-data-[slot=card]:grid">{submit}</div>
            {failure}
          </>
        )}
      </form.Form>
    </form.AppForm>
  );
}
