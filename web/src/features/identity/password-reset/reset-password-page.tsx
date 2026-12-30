import type { ReactElement } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { clearAccountData } from "@/api/account-data";
import { useRedeemPasswordResetLink } from "@/api/generated/amplop";
import {
  redeemPasswordResetLinkBodyPasswordMax,
  redeemPasswordResetLinkBodyPasswordMin,
} from "@/api/generated/model";
import { failureMessage, uncertainOutcome } from "@/api/problem";
import { PasswordFromLinkPage } from "@/features/identity/password-from-link/page";
import { ResetSchema } from "./reset-schema";
import { completeEnd } from "./text";

/**
 * ResetPasswordPage sets a new password from secret, from a reset link,
 * the email the visitor types, and the password they choose; an empty
 * secret shows how to get a link.
 */
export function ResetPasswordPage({ secret }: { secret: string }): ReactElement {
  const queryClient = useQueryClient();
  const redeem = useRedeemPasswordResetLink({
    mutation: {
      // Do not keep the chosen password after the page unmounts.
      gcTime: 0,
      // A reset signs the account out everywhere, this browser too, so its
      // cached data goes, even when the answer arrives after the page
      // unmounted. A result that may have reset counts as one.
      onSuccess: () => clearAccountData(queryClient),
      onError: (err) => {
        if (uncertainOutcome(err)) clearAccountData(queryClient);
      },
    },
  });

  return (
    <PasswordFromLinkPage
      secret={secret}
      operation={{
        redeem,
        schema: ResetSchema,
        passwordLength: {
          min: redeemPasswordResetLinkBodyPasswordMin,
          max: redeemPasswordResetLinkBodyPasswordMax,
        },
        endOf: completeEnd,
        // A reset deletes every reset link of the account, so after one that
        // worked the next try is refused, and the page's end says so
        // (completeEnd).
        errorMessage: (err) =>
          failureMessage(err, "Your password might not have been changed. Try again."),
      }}
      newLinkPage="/forgot-password"
      signInState={(email) => ({ passwordResetEmail: email })}
      words={{
        title: "Choose a new password",
        lead: "Changing it signs your account out on every browser.",
        note: "If you sign in with an authenticator app, you'll still need its code.",
        noLinkLead: "This page needs the link from your password reset email.",
        form: {
          emailHint: "The address this link was sent to.",
          password: "New password",
          confirmPassword: "Confirm new password",
          confirmToggle: "new password confirmation",
          submit: "Change password",
          submitting: "Changing...",
        },
      }}
    />
  );
}
