import { useId, useRef, useState, type ReactElement, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { QRCodeSVG } from "qrcode.react";
import {
  getGetTOTPStatusQueryKey,
  useCancelTOTPEnrollment,
  useCheckTOTPEnrollmentCode,
  useFinishTOTPEnrollment,
  useGetTOTPStatus,
  useShowWaitingTOTPBackupCodes,
  useStartTOTPEnrollment,
} from "@/api/generated/amplop";
import type { TotpEnrollment, TotpStatus, WaitingBackupCodes } from "@/api/generated/model";
import { uncertainOutcome, userMessage, writeFailure, type Failure } from "@/api/problem";
import { loadedFreshMs } from "@/api/cached-read";
import { useReadFailure } from "@/api/read-failure";
import type { ApiError } from "@/api/transport";
import { isShown, useReadiness } from "@/api/updating";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { lineLinkClass, textLinkClass } from "@/components/link-style";
import { LoadingLine } from "@/components/loading-line";
import type { NoticeTone } from "@/components/notice-box";
import { ReadError } from "@/components/read-error";
import { ResultLine } from "@/components/result-line";
import { Button } from "@/components/ui/button";
import { resetSession } from "@/api/session";
import { cn } from "@/lib/cn";
import { CodeStep } from "./code-step";
import { CodesStep, notWaitingType } from "./codes-step";
import { PasswordStep } from "./password-step";
import { EnrollmentCodeSchema } from "./schema";
import { useShowStatus } from "./show-status";
import { useStepFocus } from "./use-step-focus";
import { checkingStatus, statusReadFailed } from "./text";

const conflict = 409;
/**
 * QR codes need a clear border of four modules for scanners (ISO/IEC 18004).
 */
const qrQuietZone = 4;

/**
 * What the password step says above its field before a setup starts. Naming
 * apps helps someone who has none yet.
 */
const appNeeded =
  "You need an authenticator app on your phone, such as Google Authenticator, Microsoft Authenticator, 1Password, or Aegis.";

/**
 * The password step's words before a setup starts.
 */
const startLead = "Enter your password to start.";

/**
 * What the password step says above its field when the setup this page
 * showed can't go on here: another browser started or canceled one, another
 * tab canceled this one, or the member signed in again in another tab, since
 * only the session that started a setup may finish it. verified says whether a
 * reset link can reach the account's address.
 */
function endedNotice(verified: boolean): ReactNode {
  return (
    <>
      This two-factor setup ended because you signed in again, or because one was started or
      cancelled in another browser or tab. If that wasn't you,{" "}
      {verified ? (
        <>
          <Link to="/forgot-password" className={textLinkClass}>
            reset your password
          </Link>
          .
        </>
      ) : (
        "someone else might know your password, which you can reset once your email address is verified."
      )}
    </>
  );
}

/**
 * The password step's words under endedNotice, in place of startLead. That
 * notice stands in place of appNeeded: a member who was setting up has an app.
 */
const endedLead = "Enter your password to start again here.";

/**
 * The name of the button that asks to cancel, and of the one that does.
 */
const cancelName = "Cancel setup";

/**
 * Where a setup stands, as this page shows it: reading the status first,
 * the password before a secret shows, the QR code and the code check, the
 * backup codes waiting for "I've saved these codes", or done.
 */
type SetupStage = "loading" | "error" | "password" | "qr" | "codes" | "done";

/**
 * What this page holds that the server shows only after the password: the
 * setup's secret, or the codes waiting with their one-time token. "ended"
 * means it held one that no longer finishes a setup.
 */
type Shown =
  | { kind: "secret"; enrollment: TotpEnrollment }
  | { kind: "codes"; codes: WaitingBackupCodes }
  | { kind: "ended" }
  | undefined;

/**
 * useSetupFlow sets up two-factor authentication for email's account, whose
 * address is verified or not: the password, the QR code and its first code,
 * then the backup codes, until "I've saved these codes" turns it on. It follows
 * the server's status, so a reload, or another tab, lands on the step the setup
 * is at; while the password or the first code is sent, what its answer may
 * bring waits for that answer. Only what the server shows after the password is
 * held here.
 * It returns the stage and its content, for the page to place, e.g. in a
 * settings page; step, which names what content shows and is undefined until
 * the status is read; later, whether the page showed something before it, e.g.
 * that it reads the status; and isOff, whether the status it goes by is off.
 * onStep runs as the password or the first code is sent; onFinished once
 * two-factor is on here, after the session cookie it replaced is cleared from
 * the cache; onCanceled once the setup is canceled. finished says that the
 * setup worked here and the page is about to leave. opensAtTitle leaves the
 * keyboard on the page's title whenever the password is asked, for a page that
 * asks whether to set it up at all; the steps after take it. news is then the
 * id of what became of an earlier setup, where this page can tell, for the title
 * to be read with; only the password step says it.
 */
export function useSetupFlow({
  email,
  verified,
  onStep,
  onFinished,
  onCanceled,
  opensAtTitle = false,
}: {
  email: string;
  verified: boolean;
  onStep?: () => void;
  onFinished: () => void;
  onCanceled: () => void;
  opensAtTitle?: boolean;
}): {
  stage: SetupStage;
  step: string | undefined;
  later: boolean;
  content: ReactNode;
  isOff: boolean;
  finished: boolean;
  news: string | undefined;
} {
  const client = useQueryClient();
  const showStatus = useShowStatus();
  const newsId = useId();
  const [shown, setShown] = useState<Shown>();
  // While the answer to a cancel here stays lost, when the status then held
  // was written: that cancel may be what ends the setup.
  const [lostCancel, setLostCancel] = useState<number>();
  // Options on the hooks, not on mutate(): TanStack Query runs mutate()'s
  // callbacks only while this page is mounted, and a member may leave
  // while a request runs.
  const start = useStartTOTPEnrollment({ mutation: { gcTime: 0, onMutate: onStep } });
  const reveal = useShowWaitingTOTPBackupCodes({ mutation: { gcTime: 0, onMutate: onStep } });
  const check = useCheckTOTPEnrollmentCode({ mutation: { gcTime: 0, onMutate: onStep } });
  const finish = useFinishTOTPEnrollment({
    mutation: {
      gcTime: 0,
      // Finishing replaces this session's cookie: a read sent with the old
      // one now would find it ended.
      onMutate: () => client.cancelQueries(),
      // What the app read about the old session ended with it. Reset, not
      // removed as clearAccountData does: a page already open, e.g.
      // Security after leaving mid-request, still watches its queries,
      // which then read afresh; a removed one would leave it waiting.
      onSuccess: () => void resetSession(client),
    },
  });
  const cancel = useCancelTOTPEnrollment({ mutation: { gcTime: 0 } });
  const status = useGetTOTPStatus({
    query: {
      // As TwoFactorPage reads it, whose route's loader read it first.
      staleTime: loadedFreshMs,
      refetchOnWindowFocus: "always",
      networkMode: "always",
    },
  });
  // The status a step's own answer brought, which counts for as long as the
  // cache still holds the one it replaces: React draws what the answer
  // changed here before useShowStatus has written the status. The step the
  // answer opens, held against the old status, would be the password again.
  const [answered, setAnswered] = useState<{ status: TotpStatus; replaces: unknown }>();
  const [seen, setSeen] = useState(status.data);
  // While a step sends, a read may already see what its answer brings, e.g. codes
  // that wait. The step then stays until the answer: its form, which takes the
  // answer, would be gone. A read no answer of the step can bring counts at
  // once: "on", and, during the code's check, that the setup ended. A finish that
  // worked drops the old status (resetSession): the codes then stay until the
  // page leaves (onFinished).
  const latest = status.data?.data.status;
  const holds =
    finish.isSuccess ||
    (start.isPending ? latest !== "on" : check.isPending && latest === "pending");
  const read = holds ? seen : status.data;
  const current = answered && answered.replaces === status.data ? answered.status : read?.data;
  const failure = useReadFailure(status);
  const stage = setupStage(current, failure.error, shown);
  // A status that changes to one asking for the password, e.g. the setup
  // expired, makes what this page holds stale: drop it. One that reads off
  // means the setup can't go on here, which the password step then says
  // (endedNotice), unless a cancel here may be what ended it. Only a change
  // counts: the password step that says so stays until the next one. Set
  // while rendering, as React's "Adjusting some state when a prop changes"
  // does, so no render shows it.
  const canceling = cancel.isPending || lostCancel !== undefined;
  if (read !== seen) {
    setSeen(read);
    if (shown && stage === "password")
      setShown(current?.status === "off" && !canceling ? { kind: "ended" } : undefined);
  }
  // The first status written since a cancel was lost settles what it did.
  // This render has just read that status above, still with the doubt; one
  // that ends the setup later has another cause. One that a step holds back
  // says that the setup is still there.
  if (lostCancel !== undefined && status.dataUpdatedAt > lostCancel) setLostCancel(undefined);

  // What the page opened with is there at once; what comes after it comes with
  // an answer, also the first step where the page read the status before it.
  // Kept once something came: Cancel setup goes back to a step like the first.
  // Set while rendering, as above.
  const step =
    stage === "loading" || stage === "error"
      ? undefined
      : `${stage} ${current?.status} ${current?.backupCodesWaiting}`;
  const [first] = useState(step);
  const [later, setLater] = useState(false);
  if (!later && step !== first) setLater(true);

  // recheck reads the status after a refusal that says the setup moved,
  // e.g. it expired, or after an answer that never came, which may have
  // changed it. A refused password or code, or a wait, changed nothing.
  function recheck(err: ApiError): void {
    if (err.status === conflict || uncertainOutcome(err)) void status.refetch();
  }

  // showAnswered goes on with the status a step's own answer brought. Call it
  // with the setShown that goes with it, so one render shows both.
  function showAnswered(next: TotpStatus): void {
    // Read here: the last render may be older than what the cache now holds.
    setAnswered({ status: next, replaces: client.getQueryData(getGetTOTPStatusQueryKey()) });
    void showStatus(next);
  }

  // showPending goes on with a setup that runs, with its codes waiting or not.
  function showPending({ backupCodesWaiting }: { backupCodesWaiting: boolean }): void {
    // Read here: the offer may have been stopped while the step's request ran.
    const held = client.getQueryData(getGetTOTPStatusQueryKey());
    showAnswered({
      status: "pending",
      backupCodesLeft: 0,
      backupCodesWaiting,
      offered: held?.data.offered === true,
    });
  }

  function showCodes(codes: WaitingBackupCodes): void {
    // An earlier press's failure says nothing about these.
    finish.reset();
    setShown({ kind: "codes", codes });
  }

  function cancelSetup(): void {
    cancel.mutate(undefined, {
      onSuccess: (result) => {
        setShown(undefined);
        showAnswered(result.data);
        onCanceled();
      },
      onError: (err) => {
        if (uncertainOutcome(err))
          setLostCancel(client.getQueryState(getGetTOTPStatusQueryKey())?.dataUpdatedAt ?? 0);
        recheck(err);
      },
    });
  }

  // After a lost answer the status read next tells, so it counts as running
  // until then. Not while the page says that amplop updates: that read then
  // waits for as long as the update does, and the question must be left.
  const updating = isShown(useReadiness());
  const cancelRuns =
    cancel.isPending ||
    (cancel.isError && lostCancel !== undefined && status.isFetching && !updating);

  // It must not race a code check or a finish, which need the setup it ends:
  // while one of them runs, this button waits; a finished setup has nothing left
  // to cancel.
  const cancelButton = (
    <CancelSetup
      isDisabled={finish.isPending || finish.isSuccess || check.isPending}
      pending={cancelRuns}
      failure={writeFailure(cancelRuns ? null : cancel.error, (err) =>
        // This step still shows, so a status read since says that the setup is
        // still there.
        uncertainOutcome(err) && lostCancel === undefined
          ? "Your setup wasn't cancelled. Try again."
          : userMessage(err),
      )}
      onOpen={() => cancel.reset()}
      onConfirm={cancelSetup}
    />
  );

  let content: ReactNode = null;
  // The password step's words: what became of an earlier setup, if this page
  // can tell, what the member needs to start, and the field's own.
  let happened: ReactNode;
  let needs = "";
  let lead = startLead;
  if (current?.status === "expired") {
    happened =
      "This setup expired. Remove the amplop entry from your authenticator app, then start again.";
    needs = ` ${appNeeded}`;
  } else if (current?.backupCodesWaiting) {
    happened = "Your setup isn't finished: you haven't saved its backup codes yet.";
    lead = "Enter your password to see them.";
  } else if (shown?.kind === "ended") {
    happened = endedNotice(verified);
    lead = endedLead;
  } else needs = appNeeded;
  // What happened goes where a screen reader reads it with what takes focus:
  // the field, which PasswordStep ties to its notice, or the page's title.
  const news = happened ? newsId : undefined;
  const notice = (
    <>
      {happened && <span id={newsId}>{happened}</span>}
      {needs}
    </>
  );
  if (stage === "loading")
    content = (
      <div className="text-sm">
        <LoadingLine>{checkingStatus}</LoadingLine>
      </div>
    );
  if (stage === "error" && failure.error)
    content = (
      <ReadError message={`${statusReadFailed} ${userMessage(failure.error)}`} failure={failure} />
    );
  if (stage === "password" && current?.backupCodesWaiting)
    content = (
      <PasswordStep
        email={email}
        label="Show your backup codes"
        notice={notice}
        lead={lead}
        later={later}
        focusStays={opensAtTitle}
        mutation={reveal}
        onDone={(result) => {
          // Another tab may have started this setup after a Cancel here, whose
          // answer, if still on its way, must not close it.
          cancel.reset();
          showCodes(result.data);
        }}
        onRefused={recheck}
      />
    );
  else if (current && stage === "password")
    content = (
      <PasswordStep
        // A new form after a setup that is gone: nothing typed carries over.
        key={current?.status}
        email={email}
        label="Start setup"
        notice={notice}
        lead={lead}
        later={later}
        focusStays={opensAtTitle}
        mutation={start}
        onDone={(result) => {
          // Nor may the answer to an earlier setup's Cancel close this one.
          cancel.reset();
          setShown({ kind: "secret", enrollment: result.data });
          showPending({ backupCodesWaiting: false });
        }}
        onRefused={recheck}
      />
    );
  if (current && stage === "qr" && shown?.kind === "secret")
    content = (
      <QrStep enrollment={shown.enrollment}>
        <CodeStep
          label="Check the code"
          action="Continue"
          working="Checking..."
          schema={EnrollmentCodeSchema}
          mutation={check}
          onDone={(result) => {
            showCodes(result.data);
            showPending({ backupCodesWaiting: true });
          }}
          onRefused={recheck}
        />
        {cancelButton}
      </QrStep>
    );
  if (stage === "codes" && shown?.kind === "codes")
    content = (
      <CodesStep
        kind="setup"
        // The steps sit straight under the page's title.
        headingLevel={2}
        codes={shown.codes}
        saving={finish.isPending}
        saved={finish.isSuccess}
        error={finish.error}
        // In doubt after a refusal too: it may follow a press whose answer
        // was lost. A status read since the press that still shows this step
        // ends the doubt, since two-factor is then not on. A press the server
        // still works on could turn it on later, which no read can tell.
        inDoubt={finish.isPending || (finish.isError && status.dataUpdatedAt <= finish.submittedAt)}
        onSaved={() => {
          finish.mutate(
            { data: { token: shown.codes.token } },
            {
              onSuccess: onFinished,
              onError: (err) => {
                // Another tab showed the codes again, which replaced this
                // token: show them again here too, after the password. Or the
                // setup is gone, which the status read next tells.
                if (err.status === conflict && err.problem?.type === notWaitingType)
                  setShown({ kind: "ended" });
                recheck(err);
              },
            },
          );
        }}
      >
        {cancelButton}
      </CodesStep>
    );

  return {
    stage,
    step,
    later,
    content,
    isOff: current?.status === "off",
    finished: finish.isSuccess,
    news,
  };
}

/**
 * setupStage returns where the setup stands: the status it goes by, and what
 * this page was shown after the password, which reaches a step only while
 * the status still allows it.
 */
function setupStage(
  current: TotpStatus | undefined,
  error: ApiError | null,
  shown: Shown,
): SetupStage {
  if (!current) return error ? "error" : "loading";
  if (current.status === "on") return "done";
  if (current.status !== "pending") return "password";
  if (current.backupCodesWaiting) return shown?.kind === "codes" ? "codes" : "password";
  return shown?.kind === "secret" ? "qr" : "password";
}

/**
 * CancelSetup is the button that cancels the setup. Canceling throws away a
 * secret the app may already hold, so it asks first (DESIGN.md "Feedback"):
 * onOpen runs as the question opens, and onConfirm once the member says yes.
 * The question stays until the step around it goes with the setup, or says
 * failure.
 */
function CancelSetup({
  isDisabled,
  pending,
  failure,
  onOpen,
  onConfirm,
}: {
  isDisabled: boolean;
  pending: boolean;
  failure: Failure;
  onOpen: () => void;
  onConfirm: () => void;
}): ReactElement {
  const [asking, setAsking] = useState(false);
  return (
    <>
      <Button
        type="button"
        variant="outline"
        className="in-data-[slot=card]:w-full"
        isDisabled={isDisabled}
        onPress={() => {
          onOpen();
          setAsking(true);
        }}
      >
        {cancelName}
      </Button>
      <ConfirmDialog
        question={
          asking
            ? {
                title: "Cancel setup?",
                description:
                  "Once it's cancelled, remove the amplop entry from your authenticator app. You can start again at any time.",
                action: cancelName,
                working: "Cancelling...",
                tone: "destructive",
                cancel: "Keep setting up",
                failure,
                onConfirm,
              }
            : undefined
        }
        pending={pending}
        onClose={() => setAsking(false)}
      />
    </>
  );
}

/**
 * QrStep shows the setup's QR code and setup key, then children, the form
 * for the first code from the app. Checking it leaves two-factor off.
 */
function QrStep({
  enrollment,
  children,
}: {
  enrollment: TotpEnrollment;
  children: ReactNode;
}): ReactElement {
  const headingRef = useRef<HTMLHeadingElement>(null);
  const [answer, setAnswer] = useState<{ tone: NoticeTone; text: string }>();

  // A new step: a screen reader starts from its first instruction. The code
  // field waits until the member has scanned.
  useStepFocus(() => headingRef.current, { later: true });

  async function copySecret(): Promise<void> {
    try {
      await navigator.clipboard.writeText(enrollment.secret);
      setAnswer({ tone: "success", text: "Setup key copied." });
    } catch {
      setAnswer({
        tone: "problem",
        text: "Couldn't copy. Select the setup key and copy it yourself.",
      });
    }
  }

  return (
    <div className="flex w-full flex-col items-start gap-8">
      <div className="flex w-full flex-col items-start gap-3">
        {/* The steps sit straight under the page's title. */}
        <h2 ref={headingRef} tabIndex={-1} className="font-medium">
          1. Scan this QR code with your authenticator app
        </h2>
        {/* Centred under a signed-out card's centred title, and on a narrow
            settings page, where it nearly fills the width (@max-lg, below
            512 px of page, as sections stack). A wide settings page keeps
            the left edge of the text around it. */}
        <div className="w-fit rounded-md border bg-qr p-1 in-data-[slot=card]:self-center @max-lg:self-center">
          <QRCodeSVG
            value={enrollment.uri}
            title="QR code that adds amplop to an authenticator app"
            size={176}
            marginSize={qrQuietZone}
          />
        </div>
        {/* A phone cannot scan its own screen: its authenticator app opens the
            code's address instead. Only where the page is narrow or the
            pointer a finger, as on the phone that holds the app. Narrow is
            the width below which settings sections stack (@lg, 512 px of the
            settings page or the signed-out layout): the settings page caps at
            720 px, so a wider breakpoint would never hide it there. */}
        <a href={enrollment.uri} className={cn(lineLinkClass, "@lg:pointer-fine:hidden")}>
          Add to authenticator app
        </a>
        <p className="text-sm text-muted-foreground">
          Can&apos;t scan it? Enter the setup key instead:
        </p>
        {/* Groups of four are easier to type; authenticator apps ignore the
            spaces. Copy gives the key without them. */}
        <code className="w-full rounded-md bg-muted px-2 py-1 font-mono text-sm wrap-break-word select-all">
          {enrollment.secret.match(/.{1,4}/g)?.join(" ")}
        </code>
        <div>
          <Button type="button" variant="outline" onPress={() => void copySecret()}>
            Copy setup key
          </Button>
          <ResultLine tone={answer?.tone} className="block not-empty:mt-2">
            {answer?.text}
          </ResultLine>
        </div>
      </div>
      <div className="flex w-full flex-col items-start gap-3">
        <h2 className="font-medium">2. Enter the code the app shows</h2>
        {children}
      </div>
    </div>
  );
}
