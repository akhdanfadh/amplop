import type { ReactElement } from "react";
import { useRedeemRegistrationLink } from "@/api/generated/amplop";
import {
  redeemRegistrationLinkBodyPasswordMax,
  redeemRegistrationLinkBodyPasswordMin,
} from "@/api/generated/model";
import { failureMessage } from "@/api/problem";
import { PasswordFromLinkPage } from "@/features/identity/password-from-link/page";
import { CompleteSchema } from "./complete-schema";
import { completeEnd } from "./text";

/**
 * CompleteRegistrationPage creates a member account from secret, from a
 * sign-up link, the email the visitor types, and the password they choose;
 * an empty secret shows how to get a link.
 */
export function CompleteRegistrationPage({ secret }: { secret: string }): ReactElement {
  const redeem = useRedeemRegistrationLink({
    // Do not keep the chosen password after the page unmounts.
    mutation: { gcTime: 0 },
  });

  return (
    <PasswordFromLinkPage
      secret={secret}
      operation={{
        redeem,
        schema: CompleteSchema,
        passwordLength: {
          min: redeemRegistrationLinkBodyPasswordMin,
          max: redeemRegistrationLinkBodyPasswordMax,
        },
        endOf: completeEnd,
        // A try after the account was created answers that it exists, so
        // another try is safe and tells.
        errorMessage: (err) =>
          failureMessage(err, "Your account might not have been created. Try again."),
      }}
      newLinkPage="/register"
      signInState={(email) => ({ registeredEmail: email })}
      words={{
        title: "Create your account",
        lead: "Enter the address this link was sent to and choose a password.",
        note: "If you didn't ask to create an account, close this page.",
        noLinkLead: "This page needs the link from your sign-up email.",
        form: {
          emailHint: "The address you asked to sign up with.",
          password: "Password",
          confirmPassword: "Confirm password",
          confirmToggle: "password confirmation",
          submit: "Create account",
          submitting: "Creating...",
        },
      }}
    />
  );
}
