import { useState, type ReactElement } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { isSessionEnded } from "@/api/session";
import {
  getGetCurrentSessionQueryKey,
  useGetCurrentSession,
  useRedeemEmailVerification,
} from "@/api/generated/amplop";
import type { CurrentSession, ProblemType } from "@/api/generated/model";
import { failureMessage, userMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import { useAppForm } from "@/components/form/app-form";
import { useFormRequest } from "@/components/form/request";
import { OutcomeLinks, type OutcomeLink } from "@/components/outcome-links";
import { RequestError } from "@/components/request-error";
import { SignedOutPage } from "@/components/signed-out-page";
import { signInAsked } from "@/features/identity/auth/search";

const notFound = 404;
const linkInvalidType: ProblemType = "/api/v0/problems/email-verification-link-invalid";

/**
 * VerifyEmailPage is the page that verifies an email address with secret, from
 * an emailed link, when the visitor selects Verify email; an empty secret
 * shows how to get a link instead. It works signed in or out, and reads the
 * session only to choose where its ways on lead.
 *
 * DESIGN: The link may be of another account than the one signed in here. So
 * the page says the same to everyone, but for "Go to home" once the answer
 * shows that the link was that account's own. Nobody counts as signed in before
 * a read of the session names someone, nor while the last one says that nobody
 * is. After a read that failed for another reason the member last read counts,
 * also after one that said nobody is: the guards behind the links ask again.
 */
export function VerifyEmailPage({ secret }: { secret: string }): ReactElement {
  const client = useQueryClient();
  // Also tried offline: a verified address waits for this read, and one whose
  // connection dropped would else wait for its return, at "Verifying...".
  const current = useGetCurrentSession({ query: { networkMode: "always" } });
  // Signed out is a normal state here: amplop's own 401 only means no account.
  const account = isSessionEnded(current.error) ? undefined : current.data?.data;
  const redeem = useRedeemEmailVerification({
    mutation: {
      gcTime: 0,
      // Awaited before the answer reaches the form, so the result shows once
      // the session says whose browser this is, which decides where it leads.
      // While amplop updates, only until the page says so (writeOptions): "Go
      // to home" then replaces "Sign in" once the read is answered.
      onSuccess: () => client.invalidateQueries({ queryKey: getGetCurrentSessionQueryKey() }),
      // Read again too, since a lost answer may have verified the address, but
      // not awaited: a failure says the same whoever is signed in.
      onError: () => {
        void client.invalidateQueries({ queryKey: getGetCurrentSessionQueryKey() });
      },
    },
  });
  const request = useFormRequest(redeem, []);
  // A redeem that ended the page: verified, with the link's address, or refused
  // for good.
  const [done, setDone] = useState<
    { outcome: "verified"; email: string } | { outcome: "refused"; error: ApiError }
  >();
  const form = useAppForm({
    defaultValues: {},
    onSubmit: async ({ value, formApi }) => {
      const sent = await request.send(formApi, value, { data: { secret } });
      if (sent.outcome === "done") setDone({ outcome: "verified", email: sent.data.data.email });
      // A refused link stays refused, so it gets no retry.
      if (sent.outcome === "refused" && linkInvalid(sent.error))
        setDone({ outcome: "refused", error: sent.error });
    },
  });

  if (!secret)
    return (
      <SignedOutPage
        title="Open the link from your email"
        lead="This page needs the link from your verification email."
        step="no-link"
      >
        <p>
          You can ask for a new one in Security, once you&apos;re signed in. If your email address
          is already verified, you don&apos;t need one.
        </p>
        <OutcomeLinks links={[askForLink(account)]} />
      </SignedOutPage>
    );

  if (done?.outcome === "refused")
    return (
      <SignedOutPage title="This link no longer works" step="ended">
        <p>{userMessage(done.error)}</p>
        <p>
          You do that in Security, once you&apos;re signed in. If your email address is already
          verified, you don&apos;t need one.
        </p>
        <OutcomeLinks links={[askForLink(account)]} />
      </SignedOutPage>
    );

  if (done)
    return (
      <SignedOutPage title="Your email address is verified" address={done.email} step="done">
        <OutcomeLinks links={[wayOn(done.email, account)]} />
      </SignedOutPage>
    );

  return (
    <SignedOutPage
      title="Verify your email address"
      lead="Select Verify email to finish."
      step="form"
    >
      <p className="text-muted-foreground">
        If you didn&apos;t ask for this link, close this page.
      </p>
      <form.AppForm>
        <form.Form label="Verify email">
          <form.SubmitButton working="Verifying...">Verify email</form.SubmitButton>
          <RequestError
            errors={request.summary((err) =>
              failureMessage(err, "Your email address might not have been verified. Try again."),
            )}
            requestId={request.reference}
          />
        </form.Form>
      </form.AppForm>
    </SignedOutPage>
  );
}

/**
 * wayOn leads on once email, the link's address, is verified: home for account,
 * signed in here, when it is that address's, and else to sign-in.
 */
function wayOn(email: string, account: CurrentSession | undefined): OutcomeLink {
  if (account?.email === email) return { to: "/", label: "Go to home" };
  return { ...signInAsked, label: "Sign in" };
}

/**
 * askForLink leads to Security, where a new link is sent: at once for account,
 * signed in here, when it is not verified, and else by way of sign-in.
 */
function askForLink(account: CurrentSession | undefined): OutcomeLink {
  // The same words either way: others would tell a stranger that someone is
  // signed in here.
  const label = "Ask for a new link";
  // Only an account that is not verified can ask.
  if (account && !account.emailVerified) return { to: "/settings/security", label };
  return {
    ...signInAsked,
    search: { ...signInAsked.search, redirect: "/settings/security" },
    label,
  };
}

/**
 * linkInvalid reports whether the API refused a link as expired or unknown.
 */
function linkInvalid(err: ApiError): boolean {
  return err.status === notFound && err.problem?.type === linkInvalidType;
}
