import { useRef, type ReactElement } from "react";
import { revalidateLogic, type StandardSchemaV1 } from "@tanstack/react-form";
import { uncertainOutcome } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import { useAppForm } from "@/components/form/app-form";
import { useFormRequest } from "@/components/form/request";
import { RequestError } from "@/components/request-error";
import { FieldGroup } from "@/components/ui/field";
import type { EarlierTries, Ended } from "./end";

const fieldNames = ["email", "password", "confirmPassword"] as const;

/**
 * What the visitor types: the address the link was sent to, which the
 * server checks, and the password they choose, twice.
 */
type Typed = { email: string; password: string; confirmPassword: string };

/**
 * The part of a generated mutation hook's result the form uses, for an
 * operation that redeems an emailed link with a password, e.g.
 * useRedeemRegistrationLink()'s. It answers with the account's email.
 */
type Redeem = {
  mutateAsync: (variables: {
    data: { secret: string; email: string; password: string };
  }) => Promise<{ data: { email: string } }>;
  error: ApiError | null;
  reset: () => void;
};

/**
 * What the form says that differs between the links: the hint under the
 * email, the two password fields' labels, what the second one's show button
 * calls it, and the button's words, at rest and while it sends.
 */
export type FormWords = {
  emailHint: string;
  password: string;
  confirmPassword: string;
  confirmToggle: string;
  submit: string;
  submitting: string;
};

/**
 * What the operation behind one kind of link brings to the form: redeem,
 * its mutation, made with gcTime 0 so the chosen password goes with the
 * page; schema, the check of what the visitor typed; passwordLength, the
 * contract's limits; endOf, which returns the page's end for a refusal that
 * no retry with the link can change, else undefined; and errorMessage,
 * which words any other failure.
 */
export type LinkOperation = {
  redeem: Redeem;
  schema: StandardSchemaV1<Typed, unknown>;
  passwordLength: { min: number; max: number };
  endOf: (err: ApiError, earlier: EarlierTries) => Ended | undefined;
  errorMessage: (err: ApiError) => string;
};

/**
 * PasswordFromLinkForm redeems secret, from an emailed link, with the
 * email the visitor types, which must be the one the link was sent to, and
 * the password they choose. label is the form's name. onDone receives the
 * account's email, for signing in, and resolves once the next page shows;
 * onEnded receives the page's end once no try with this link can work.
 */
export function PasswordFromLinkForm({
  secret,
  operation: { redeem, schema, passwordLength, endOf, errorMessage },
  label,
  words,
  onDone,
  onEnded,
}: {
  secret: string;
  operation: LinkOperation;
  label: string;
  words: FormWords;
  onDone: (email: string) => Promise<void>;
  onEnded: (ended: Ended) => void;
}): ReactElement {
  // A try whose outcome is unknown may have done its work.
  const earlier = useRef<EarlierTries>("refused");
  const request = useFormRequest(redeem, fieldNames);
  const form = useAppForm({
    defaultValues: { email: "", password: "", confirmPassword: "" },
    validationLogic: revalidateLogic(),
    validators: { onDynamic: request.check(schema) },
    onSubmit: async ({ value, formApi }) => {
      const sent = await request.send(formApi, value, {
        data: { secret, email: value.email, password: value.password },
      });
      if (sent.outcome === "done") {
        // Still sending until the next page shows, so the button keeps its
        // waiting words and nothing sends the used link again.
        await onDone(sent.data.data.email);
        return;
      }
      if (sent.outcome !== "refused") return;

      // 1. A refusal no retry with this link can change ends the page; the
      // end needs neither the password nor the secret.
      const ended = endOf(sent.error, earlier.current);
      if (ended) {
        redeem.reset();
        onEnded(ended);
        return;
      }
      // 2. Remember a try that may have worked, for the end's wording.
      if (uncertainOutcome(sent.error)) earlier.current = "unknown";
    },
    // An idle reset still re-renders the whole form, so only clear an error.
    listeners: {
      onChange: () => {
        if (redeem.error) redeem.reset();
      },
    },
  });

  return (
    <form.AppForm>
      <form.Form label={label}>
        <FieldGroup>
          <form.AppField name="email">
            {(field) => (
              <field.EmailField
                label="Email address"
                description={words.emailHint}
                // "username" lets a password manager save it with the new
                // password as one login.
                autoComplete="username"
              />
            )}
          </form.AppField>
          <form.AppField name="password">
            {(field) => (
              <field.PasswordField
                label={words.password}
                description={`Use ${passwordLength.min} to ${passwordLength.max} characters.`}
                autoComplete="new-password"
              />
            )}
          </form.AppField>
          <form.AppField name="confirmPassword">
            {(field) => (
              <field.PasswordField
                label={words.confirmPassword}
                description="Enter the same password again."
                autoComplete="new-password"
                toggle={words.confirmToggle}
              />
            )}
          </form.AppField>
        </FieldGroup>
        <form.SubmitButton working={words.submitting}>{words.submit}</form.SubmitButton>
        <RequestError errors={request.summary(errorMessage)} requestId={request.reference} />
      </form.Form>
    </form.AppForm>
  );
}
