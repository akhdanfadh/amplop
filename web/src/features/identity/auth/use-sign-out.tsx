import { useEffect, useState, type ReactElement } from "react";
import { onlineManager, useIsMutating, useQueryClient } from "@tanstack/react-query";
import { useRouter } from "@tanstack/react-router";
import {
  getDeleteCurrentSessionMutationKey,
  useDeleteCurrentSession,
} from "@/api/generated/amplop";
import { beforeSignOut } from "@/api/account-data";
import { openSignIn } from "@/api/presence";
import { uncertainOutcome } from "@/api/problem";
import { isSessionEnded } from "@/api/session";
import { keptSignedOut, useKeptSignedOut } from "@/api/session-end";
import type { ApiError } from "@/api/transport";
import type { ChoiceText } from "@/components/choice-dialog";
import { ConfirmDialog, type Question } from "@/components/confirm-dialog";
import { signOutQuestion } from "@/components/leave-warning";
import { errorIcon, showNotice, ToastBody } from "@/components/ui/toast";
import { useMounted } from "@/hooks/use-mounted";
import { lookUpSession, type LookedUp } from "./look-up";
import { signOutFailure, stillChanging, type SignOutFailure } from "./text";

/**
 * How long a Sign out waits for what else must be sent (beforeSignOut) before
 * it asks. Quick presses just before it are normally sent within that.
 */
export const asksAfterMs = 4_000;

/**
 * How long the member then has to answer before it signs out by itself: on a
 * shared computer they may have walked away. WCAG 2.2 asks for at least 20
 * seconds to extend a time limit (2.2.1, Timing Adjustable).
 */
export const answerMs = 20_000;

/**
 * toConfirm returns the question of a Sign out in words, whose button runs
 * onConfirm. It has no failure to show: the question closes on one, which the
 * caller says.
 */
function toConfirm(words: ChoiceText, onConfirm: () => void): Question {
  return {
    title: words.title,
    description: words.description,
    cancel: words.stay,
    action: words.leave,
    tone: words.leaveVariant,
    working: "Signing out...",
    onConfirm,
  };
}

/**
 * Stayed ends a Sign out that waited, as the member chose to stay.
 */
class Stayed extends Error {}

/**
 * What useSignOut returns.
 */
export type SignOut = {
  /**
   * Signs out, or first asks about the unsent work the page holds. It resolves
   * once the Sign out has its answer, the member stays, or that question opens,
   * and never rejects.
   */
  press: () => Promise<void>;
  /**
   * Whether any Sign out waits, to be sent or for its answer, also one another
   * part started.
   */
  isPending: boolean;
  /**
   * Why this part's last Sign out failed, until the next one is pressed or
   * the page is kept signed out.
   */
  failure: SignOutFailure | undefined;
  /**
   * The question about unsent work, or about changes still to be sent, which the
   * caller draws.
   */
  question: ReactElement;
  /**
   * Whether that question is open, also while its Sign out waits.
   */
  isAsking: boolean;
};

/**
 * useSignOut is every Sign out of this browser: the member menu's,
 * Security's, the two-factor setup card's, and Try again in the toast of a
 * failed one. A Sign out ends at plain sign-in, past every leave warning, with
 * the member's data cleared and the browser's other tabs told. One whose
 * answer is lost looks the session up: when it has ended, that Sign out ends
 * the same way, also over unsent work; otherwise it failed.
 *
 * onStart runs at the press, before the wait for what else must be sent
 * (beforeSignOut), onAsk as a question opens, onStayed as the member stays
 * after that wait, and onFailed with why the Sign out failed, also once the part
 * that asked has gone. When it has, or another page is already opening, the
 * toast says why too. A part that stays on the page shows failure itself
 * (SignOutError), or says why in onFailed; one that leaves later, as the setup
 * card does, shows the toast itself (showSignOutFailed).
 *
 * DESIGN: the wait has an end, as mail's can last minutes: a large bulk action
 * is many requests, each as slow as the mail provider. Then the member's choice
 * counts, and without one the Sign out goes: what is dropped can be done again,
 * a session left open on a shared computer can't be taken back.
 *
 * DESIGN: no Sign out cancels the reads on their way. Their answers find the
 * data cleared, and a cancel would leave a page whose Sign out then fails
 * waiting for a read that never comes.
 */
export function useSignOut({
  onStart,
  onAsk,
  onStayed,
  onFailed,
}: {
  onStart?: () => void;
  onAsk?: () => void;
  onStayed?: () => void;
  onFailed?: (failure: SignOutFailure) => void;
} = {}): SignOut {
  const client = useQueryClient();
  const router = useRouter();
  const onPage = useMounted();
  const [asked, setAsked] = useState<ChoiceText>();
  // The question of a Sign out that waits: the time it says is left, while it is
  // open, and what answers it, until that Sign out goes.
  const [secondsLeft, setSecondsLeft] = useState<number>();
  const [answer, setAnswer] = useState<{ go: () => void; stay: () => void }>();
  const [failure, setFailure] = useState<SignOutFailure>();
  // Under the banner that says "You're signed out", a failure from before is
  // false. Dropped, not hidden, or it would be back once the member signs in
  // in another tab. Set while rendering, as React's "Adjusting some state when
  // a prop changes" does.
  const kept = useKeptSignedOut();
  if (kept && failure) setFailure(undefined);
  const isPending = useIsMutating({ mutationKey: getDeleteCurrentSessionMutationKey() }) > 0;

  function done(): void {
    void openSignIn(client, router, "signed-out");
  }

  function failed(err: ApiError, found?: Exclude<LookedUp, "signed-out">): void {
    const why = signOutFailure(err, found, onlineManager.isOnline());
    setAsked(undefined);
    setSecondsLeft(undefined);
    setFailure(why);
    onFailed?.(why);
    // Gone, or about to go: a page stays mounted while the next one loads.
    const leaving = router.latestLocation.pathname !== router.state.resolvedLocation?.pathname;
    if (!onPage() || leaving) showSignOutFailed(why);
  }

  /**
   * waitOrAsk returns once a Sign out may go: nothing is left to wait for, the
   * member said so, or their time to answer is over. It throws Stayed when they
   * stay.
   */
  async function waitOrAsk(): Promise<void> {
    const pressedAt = Date.now();
    let tick: ReturnType<typeof setInterval> | undefined;
    const answered = new Promise<void>((go, stay) => {
      let isAsked = false;
      let ticks = 0;
      // By the time of day, not one long timer: that would stop while the
      // computer sleeps, and offer "Stay signed in" to whoever opens its lid.
      // By the timer's own count when that is more: the time of day can be set
      // back meanwhile.
      tick = setInterval(() => {
        ticks += 1;
        const waitedMs = Math.max(Date.now() - pressedAt, ticks * 1_000);
        const left = asksAfterMs + answerMs - waitedMs;
        if (left <= 0) {
          go();
          return;
        }
        if (left > answerMs) return;
        setSecondsLeft(Math.ceil(left / 1_000));
        if (isAsked) return;
        isAsked = true;
        setAnswer({ go, stay: () => stay(new Stayed()) });
        setAsked(undefined);
        onAsk?.();
      }, 1_000);
    });
    try {
      await Promise.race([beforeSignOut(client), answered]);
      setAnswer(undefined);
    } finally {
      clearInterval(tick);
    }
  }

  const { mutateAsync } = useDeleteCurrentSession({
    // Once sent, the request outlives the page: the member may close the tab
    // right after the press, though the browser asks first while a mail change is
    // not sent. One that still waits for mail's changes (beforeSignOut), for a
    // two-factor setup's last step (cookieReplacingPaths), or for amplop to
    // finish updating, is not sent yet, and goes with the tab.
    //
    // NOTE: in Chromium and WebKit it also outlives our deadline, so a late
    // answer can still come (seen, not documented).
    request: { keepalive: true },
    mutation: {
      // Query sends the request once this has resolved, and isPending holds
      // meanwhile.
      onMutate: async () => {
        setFailure(undefined);
        // Sign-in's code, which a tab that never showed sign-in lacks, comes
        // while the member waits anyway, so sign-in opens as the answer comes.
        // Code that fails to load is asked for again then.
        for (const id of ["/_auth", "/_auth/sign-in"] as const)
          router.loadRouteChunk(router.routesById[id])?.catch(() => undefined);
        onStart?.();
        // NOTE: what this throws goes to onError, from Query's source, not its
        // docs.
        await waitOrAsk();
      },
      onSuccess: done,
      // TanStack Query awaits this before the mutation settles, so the look at
      // the session is part of the wait, and the session-end rule leaves the
      // look's 401 to it (watchSessionEnd).
      onError: async (err: ApiError | Stayed) => {
        if (err instanceof Stayed) {
          setSecondsLeft(undefined);
          onStayed?.();
          return;
        }
        // An ended session is signed out all the same, and a page kept signed
        // out knows already that it has ended. What it knows can be old: a
        // sign-in in another tab sends no news when, e.g., that tab closes at
        // once.
        if (isSessionEnded(err) || keptSignedOut()) {
          done();
          return;
        }
        // Only a refusal of amplop's own says that the session still stands: a
        // proxy in front of it can refuse too, with no problem.
        if (!uncertainOutcome(err) && err.problem) {
          failed(err);
          return;
        }
        const found = await lookUpSession();
        if (found === "signed-out") done();
        else failed(err, found);
      },
    },
  });

  async function run(): Promise<void> {
    try {
      await mutateAsync();
    } catch {
      // onError has said what the failure means.
    }
  }

  return {
    press: async () => {
      if (isPending) return;
      const question = signOutQuestion();
      if (!question) {
        await run();
        return;
      }
      setAsked(question);
      onAsk?.();
    },
    isPending,
    failure,
    isAsking: asked !== undefined || secondsLeft !== undefined,
    question: (
      <>
        <ConfirmDialog
          question={asked && toConfirm(asked, () => void run())}
          pending={isPending}
          onClose={() => setAsked(undefined)}
        />
        {/* A dialog of its own: it can follow the one above, and its Cancel
            then has focus, so a second Enter meant for that one can't sign
            out. */}
        <ConfirmDialog
          question={
            secondsLeft === undefined
              ? undefined
              : toConfirm(stillChanging(secondsLeft), () => answer?.go())
          }
          pending={isPending && !answer}
          onClose={() => answer?.stay()}
        />
      </>
    ),
  };
}

/**
 * Closes the toast of the last failed Sign out, if it still shows.
 */
let closeLast: (() => void) | undefined;

/**
 * showSignOutFailed shows failure in a toast with Try again, in place of an
 * earlier one's. It stays until the member closes it, the page is kept signed
 * out, or the member's data is cleared, e.g. by a Sign out that works, which
 * closes every toast.
 */
export function showSignOutFailed(failure: SignOutFailure): void {
  closeLast?.();
  closeLast = showNotice((close) => <SignOutFailed first={failure} close={close} />);
}

/**
 * SignOutFailed is that toast: it says first, then why its own Try again
 * failed. It closes once the page is kept signed out, whose banner says more.
 * It is off the page while its question is open: it stands above every dialog,
 * so it could cover the question's buttons, and its Close would take the
 * question away while that Sign out runs.
 *
 * DESIGN: it signs out itself and draws its own question, rather than call
 * back the menu: a phone unmounts the menu with its drawer, and the frame
 * changes between mail and settings.
 */
function SignOutFailed({
  first,
  close,
}: {
  first: SignOutFailure;
  close: () => void;
}): ReactElement {
  // How often Try again has failed: the words can be the same as before, and
  // the fade then says that something happened.
  const [failures, setFailures] = useState(0);
  const signOut = useSignOut({ onFailed: () => setFailures((count) => count + 1) });
  const kept = useKeptSignedOut();
  useEffect(() => {
    if (kept) close();
  }, [kept, close]);
  const { title, description } = signOut.failure ?? first;

  return (
    <>
      <ToastBody
        icon={errorIcon}
        title={title}
        description={description}
        news={failures}
        hidden={signOut.isAsking}
        actions={[
          { name: "Try again", onPress: signOut.press, working: "Trying again...", stays: true },
        ]}
      />
      {signOut.question}
    </>
  );
}
