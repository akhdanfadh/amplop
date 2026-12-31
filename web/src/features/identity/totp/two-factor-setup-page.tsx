import { useCallback, useEffect, useId, useState, type ReactElement } from "react";
import { useNavigate } from "@tanstack/react-router";
import type { CurrentSession } from "@/api/generated/model";
import { userMessage, writeFailure } from "@/api/problem";
import { RequestError } from "@/components/request-error";
import { LoadingLine } from "@/components/loading-line";
import { ResultLine } from "@/components/result-line";
import { SignedOutPage } from "@/components/signed-out-page";
import { Button } from "@/components/ui/button";
import { SetupDoneNotice } from "@/features/identity/setup/done-notice";
import { useSetupFlow } from "./setup";
import { useStopOffer } from "./show-status";
import { changeNotice, turnOnName, twoFactorAbout, withoutTwoFactor } from "./text";

/**
 * The size of the two links under the card: 24 px for a mouse, the least WCAG
 * 2.2 allows (2.5.8); a finger gets the 44 px of any button.
 */
const answerClass = "min-h-6 p-0 font-normal";

/**
 * TwoFactorSetupPage is the two-factor offer: what the account risks without
 * it, the setup's steps in a card, and under it the two ways to go on without,
 * "Not now" and, until the card shows a setup's QR code or its backup codes,
 * "Don't ask again". session is the signed-in member's; redirect is the address
 * both open, a path on this site that offerSearch has checked, or none for the
 * start page. Finishing, here or elsewhere, opens Security, which says
 * two-factor is on.
 */
export function TwoFactorSetupPage({
  session,
  redirect,
}: {
  session: CurrentSession;
  redirect: string | undefined;
}): ReactElement {
  const navigate = useNavigate();
  const [canceled, setCanceled] = useState(false);

  const toSecurity = useCallback(
    () =>
      void navigate({
        to: "/settings/security",
        state: { twoFactorChange: "on" },
        replace: true,
        ignoreBlocker: true,
      }),
    [navigate],
  );
  const stop = useStopOffer();
  const riskId = useId();
  const canceledId = useId();
  const { stage, step, content, isOff, finished, news } = useSetupFlow({
    email: session.email,
    verified: session.emailVerified,
    // Whoever goes on with a setup stays: an earlier "Don't ask again" still
    // saves, but what its press would do next, going on, is dropped.
    onStep: stop.reset,
    onFinished: toSecurity,
    onCanceled: () => setCanceled(true),
    // It is a question first, also after a setup that ended: the title, read
    // with what happened or else the risk, comes before the field, whose
    // keyboard would cover half the card on a phone.
    opensAtTitle: true,
  });
  // A setup shown after a cancel, started here or in another tab, makes the
  // cancel old news. Set while rendering, as React's "Adjusting some state
  // when a prop changes" does.
  if (canceled && (stage === "qr" || stage === "codes")) setCanceled(false);

  // Turned on elsewhere, e.g. in another tab, or by a finish whose answer was
  // lost.
  useEffect(() => {
    if (stage === "done") toSecurity();
  }, [stage, toSecurity]);

  // Until the card shows a setup's QR code or its backup codes, it offers one.
  // After that the risk is no news, and "Don't ask again" would contradict it.
  const offers = stage !== "qr" && stage !== "codes" && stage !== "done";
  const saysCanceled = canceled && isOff;
  // Replaced, so Back does not lead to the offer again.
  const goOn = () => navigate({ href: redirect ?? "/", replace: true });

  return (
    <SignedOutPage
      // A non-breaking hyphen keeps "two-factor" whole where the title
      // wraps in the narrow card.
      title={turnOnName.replace("-", "\u2011")}
      // The account signed in, which the offer is about.
      address={session.email}
      lead={twoFactorAbout}
      // Not stage alone: the password asked anew, e.g. for a setup from another
      // tab, is a new form, and the title takes the keyboard its old one had.
      step={step}
      // What happened alone: the risk's "it" would mean the app's entry after it.
      // Once a setup runs none of them is there, and the title reads alone.
      describedBy={saysCanceled ? canceledId : (news ?? riskId)}
      after={
        stage !== "done" && (
          <div className="flex flex-col items-center gap-3 text-center text-sm">
            <div className="flex flex-wrap justify-center gap-x-8 gap-y-1">
              <Button
                type="button"
                variant="link"
                className={answerClass}
                // Security is opening, and says that it is on.
                isDisabled={finished}
                onPress={() => void goOn()}
              >
                Not now
              </Button>
              {offers && (
                <Button
                  type="button"
                  variant="link"
                  className={answerClass}
                  isPending={stop.isPending}
                  working="Saving..."
                  // Only while the card is there: "Not now", pressed meanwhile,
                  // has gone on already.
                  onPress={() => stop.mutate(undefined, { onSuccess: () => void goOn() })}
                >
                  Don&apos;t ask again
                </Button>
              )}
            </div>
            {offers && (
              <>
                <RequestError {...writeFailure(stop.error, userMessage)} className="text-left" />
                <p className="text-muted-foreground">
                  You can still turn it on in Security at any time.
                </p>
              </>
            )}
          </div>
        )
      }
    >
      {/* First, since the "it" of both is two-factor authentication, as in the
          lead. */}
      {offers && (
        <div id={riskId} className="flex flex-col gap-2 text-sm">
          {/* Before the risk: whoever set it up a week ago would not know why
              it is offered again. */}
          {session.restoreNotice?.dismissedAt === null && (
            <p>
              amplop was restored from a backup. If you had two-factor authentication on, the
              restore might have turned it off.
            </p>
          )}
          <p>{withoutTwoFactor(session.role)}</p>
        </div>
      )}
      <SetupDoneNotice />
      {/* Not while a setup from another tab runs: the authenticator app
          must keep that one's entry. */}
      <ResultLine tone={changeNotice.canceled.tone}>
        {saysCanceled && <span id={canceledId}>{changeNotice.canceled.text}</span>}
      </ResultLine>
      {stage === "done" ? (
        <div className="text-sm">
          <LoadingLine isNews>Two-factor authentication is on. Opening Security...</LoadingLine>
        </div>
      ) : (
        content
      )}
    </SignedOutPage>
  );
}
