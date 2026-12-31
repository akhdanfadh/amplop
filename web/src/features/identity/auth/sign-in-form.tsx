import { useEffect, useRef, type ReactElement } from "react";
import { useSelector } from "@tanstack/react-form";
import { useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useCreateSession } from "@/api/generated/amplop";
import type { ProblemType } from "@/api/generated/model";
import { failureMessage, uncertainOutcome } from "@/api/problem";
import { signedInAs } from "./look-up";
import { clearAccountData } from "@/api/account-data";
import { SignInSchema } from "./sign-in-schema";
import { signInUncertain } from "./text";
import { useAppForm } from "@/components/form/app-form";
import { useFormRequest } from "@/components/form/request";
import { smallLinkClass } from "@/components/link-style";
import { RequestError } from "@/components/request-error";
import { FieldGroup } from "@/components/ui/field";
import { useMounted } from "@/hooks/use-mounted";

const signInFields = ["email", "password"] as const;
const passwordExpiredType: ProblemType = "/api/v0/problems/password-expired";

/**
 * SignInForm submits credentials and reports the completed sign-in step.
 * email fills in the email field, e.g. for an account just created. shown is
 * "again" for a form shown again after the code step, with the address typed
 * before as email, which puts focus in the password field; "first" leaves focus
 * to the page. onDone opens the next page and returns once it shows; the form
 * waits until then. onCodeRequired gets the address typed, and so does
 * onPasswordExpired, for a password that has expired, which opens the page
 * that replaces it and returns as onDone does. "Forgot password?" hands on
 * whatever the email field holds, so it isn't typed twice.
 */
export function SignInForm({
  email = "",
  shown = "first",
  onDone,
  onCodeRequired,
  onPasswordExpired,
}: {
  email?: string;
  shown?: "first" | "again";
  onDone: () => Promise<void>;
  onCodeRequired: (address: string) => void;
  onPasswordExpired: (address: string) => Promise<void>;
}): ReactElement {
  const queryClient = useQueryClient();
  const fieldsRef = useRef<HTMLDivElement>(null);
  const mounted = useMounted();
  // Release credentials from the mutation cache when the form unmounts.
  const create = useCreateSession({
    mutation: {
      gcTime: 0,
      // The response may change the cookie even after this form unmounts. While
      // a code is still to come, the session here is the one of before.
      onSuccess: ({ data: { step } }) => {
        if (step === "complete") clearAccountData(queryClient);
      },
      onError: (err) => {
        // A refusal changes no session.
        if (uncertainOutcome(err)) clearAccountData(queryClient);
      },
    },
  });
  const request = useFormRequest(create, signInFields);
  const form = useAppForm({
    defaultValues: { email, password: "" },
    ...request.options(SignInSchema),
    onSubmit: async ({ value, formApi }) => {
      // Still submitting until the next page shows, so the button says so. The
      // form is there after that only when the browser holds no session.
      const enter = async () => {
        await onDone();
        create.reset();
        formApi.reset();
      };
      const sent = await request.send(formApi, value, { data: SignInSchema.parse(value) });
      if (sent.outcome === "refused" && uncertainOutcome(sent.error)) {
        if (!(await signedInAs(value.email)) || !mounted()) return;
        await enter();
        return;
      }
      if (sent.outcome === "refused" && sent.error.problem?.type === passwordExpiredType) {
        await onPasswordExpired(value.email);
        return;
      }
      if (sent.outcome !== "done") return;
      switch (sent.data.data.step) {
        case "complete":
          await enter();
          break;
        case "totp":
          onCodeRequired(value.email);
          break;
      }
    },
  });
  // The mutation has failed while the look still runs: its failure waits.
  const submitting = useSelector(form.store, (state) => state.isSubmitting);
  const summary = submitting ? [] : request.summary((err) => failureMessage(err, signInUncertain));

  // Shown again, the address stays and the password is gone, so that is typed
  // next. This effect runs after the page's title takes focus.
  useEffect(() => {
    if (shown === "again")
      fieldsRef.current?.querySelector<HTMLInputElement>("input[type=password]")?.focus();
  }, [shown]);

  return (
    <form.AppForm>
      <form.Form label="Sign in">
        <FieldGroup ref={fieldsRef}>
          <form.AppField name="email">
            {(field) => <field.EmailField label="Email address" autoComplete="username" />}
          </form.AppField>
          <form.AppField name="password">
            {(field) => (
              <field.PasswordField
                label="Password"
                autoComplete="current-password"
                labelAction={
                  <Link
                    to="/forgot-password"
                    // A function, so the field is read as the link is pressed.
                    state={() => ({ forgotPasswordEmail: form.state.values.email })}
                    className={smallLinkClass}
                  >
                    Forgot password?
                  </Link>
                }
              />
            )}
          </form.AppField>
        </FieldGroup>

        <form.SubmitButton working="Signing in...">Sign in</form.SubmitButton>

        <RequestError errors={summary} requestId={request.reference} />
      </form.Form>
    </form.AppForm>
  );
}
