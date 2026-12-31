import { useState, type ReactElement } from "react";
import { useGetMaintenance, useRedeemRegistrationLink } from "@/api/generated/amplop";
import {
  redeemRegistrationLinkBodyPasswordMax,
  redeemRegistrationLinkBodyPasswordMin,
} from "@/api/generated/model";
import { failureMessage } from "@/api/problem";
import { askMaintenanceMs } from "@/api/updating";
import { LoadingLine } from "@/components/loading-line";
import { SignedOutPage } from "@/components/signed-out-page";
import { PasswordFromLinkPage } from "@/features/identity/password-from-link/page";
import { CompleteSchema } from "./complete-schema";
import { completeEnd } from "./text";

const title = "Create your account";
const lead = "Choose the password you'll sign in with.";

/**
 * CompleteRegistrationPage creates a member account from secret, from a
 * sign-up link, the email the visitor types, and the password they choose;
 * an empty secret shows how to get a link. While amplop is under maintenance
 * as the page opens, it shows no form, and the form comes by itself once
 * maintenance ends.
 */
export function CompleteRegistrationPage({ secret }: { secret: string }): ReactElement {
  const redeem = useRedeemRegistrationLink({
    // Do not keep the chosen password after the page unmounts.
    mutation: { gcTime: 0 },
  });
  // Asked before anyone types a password that would be refused, then as often
  // as a kept-out member's tab asks, and when the tab shows. Once the form is
  // there it stays, or what was typed into it would be lost: the refusal says
  // the rest.
  const [offered, setOffered] = useState(false);
  const maintenance = useGetMaintenance({
    query: {
      enabled: secret !== "" && !offered,
      refetchInterval: askMaintenanceMs,
      // Offline still asks, so the page never waits without saying why.
      networkMode: "always",
    },
  });
  // A failed read offers the form too, whose refusal then says it.
  const underMaintenance = !maintenance.isError && maintenance.data?.data.underMaintenance;
  // An answer kept from another page does not count: the form would stay on it.
  const answered = maintenance.isFetchedAfterMount;
  if (!offered && answered && !underMaintenance) setOffered(true);

  let instead: ReactElement | undefined;
  if (!offered) {
    instead = answered ? (
      <SignedOutPage
        title="You can't create an account during maintenance"
        lead="Keep this tab open, and the form to create your account appears once maintenance ends."
        step="maintenance"
      />
    ) : (
      <SignedOutPage title={title} lead={lead} step="checking">
        <LoadingLine>Checking whether you can create an account...</LoadingLine>
      </SignedOutPage>
    );
  }

  return (
    <PasswordFromLinkPage
      secret={secret}
      instead={instead}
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
        title,
        lead,
        note: "If you didn't ask to create an account, close this page.",
        noLinkLead: "This page needs the link from your sign-up email.",
        form: {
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
