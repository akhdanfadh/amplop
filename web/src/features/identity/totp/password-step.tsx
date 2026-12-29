import { useId, useRef, type ReactElement } from "react";
import { revalidateLogic } from "@tanstack/react-form";
import type { PasswordProof } from "@/api/generated/model";
import { userMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import { useAppForm } from "@/components/form/app-form";
import { useFormRequest } from "@/components/form/request";
import { RequestError } from "@/components/request-error";
import { FieldGroup } from "@/components/ui/field";
import { PasswordSchema } from "./schema";
import { useStepFocus } from "./use-step-focus";
import { checkingLabel, continueLabel, passwordLabel } from "./text";

const passwordFields = ["password"] as const;

/**
 * The part of a generated mutation hook's result the step sends with, e.g.
 * useStartTOTPEnrollment()'s.
 */
type PasswordMutation<TData> = {
  mutateAsync: (variables: { data: PasswordProof }) => Promise<TData>;
  error: ApiError | null;
  reset: () => void;
};

/**
 * PasswordStep asks for the account's password before something secret
 * shows, e.g. the setup's QR code: a session cookie alone must not reveal
 * it. lead says why, as the field's description, so a screen reader reads
 * it with the field that takes focus. notice, where given, is what happened
 * before, shown above the field and read before lead. later says that the page
 * showed something before it (useStepFocus). mutation sends the password;
 * onDone receives its answer, and onRefused a failure, after a wrong password
 * shows on the field. email fills a hidden username, so a password manager
 * offers the password saved for this account.
 */
export function PasswordStep<TData>({
  email,
  label,
  notice,
  lead,
  later,
  mutation,
  onDone,
  onRefused,
}: {
  email: string;
  label: string;
  notice?: string | undefined;
  lead: string;
  later: boolean;
  mutation: PasswordMutation<TData>;
  onDone: (data: TData) => void;
  onRefused?: (err: ApiError) => void;
}): ReactElement {
  const fieldsRef = useRef<HTMLDivElement>(null);
  const noticeId = useId();
  const request = useFormRequest(mutation, passwordFields);
  const form = useAppForm({
    defaultValues: { password: "" },
    validationLogic: revalidateLogic(),
    validators: { onDynamic: request.check(PasswordSchema) },
    onSubmit: async ({ value, formApi }) => {
      const sent = await request.send(formApi, value, { data: PasswordSchema.parse(value) });
      if (sent.outcome === "refused") onRefused?.(sent.error);
      if (sent.outcome !== "done") return;
      formApi.reset();
      onDone(sent.data);
    },
    listeners: { onChange: () => mutation.reset() },
  });

  // The password is what the step wants, so typing it works at once.
  useStepFocus(() => fieldsRef.current?.querySelector("input"), { later });

  return (
    <form.AppForm>
      <form.Form label={label} className="w-full max-w-sm">
        {/* Chrome and password managers match a password to its account by
            a username field in the same form (Chrome, "Create amazing
            password forms"). */}
        <input type="email" name="username" autoComplete="username" value={email} readOnly hidden />
        {notice && (
          <p id={noticeId} className="text-sm">
            {notice}
          </p>
        )}
        <FieldGroup ref={fieldsRef}>
          <form.AppField name="password">
            {(field) => (
              <field.PasswordField
                label={passwordLabel}
                description={lead}
                // The notice comes with the step, and a live region reads
                // only what changes after it is there.
                describedBy={notice && noticeId}
                autoComplete="current-password"
              />
            )}
          </form.AppField>
        </FieldGroup>
        {/* A wrapper keeps the button its own width in the column, but for a
            signed-out card, whose width it takes. */}
        <div className="in-data-[slot=card]:grid">
          <form.SubmitButton working={checkingLabel}>{continueLabel}</form.SubmitButton>
        </div>
        <RequestError errors={request.summary(userMessage)} requestId={request.reference} />
      </form.Form>
    </form.AppForm>
  );
}
