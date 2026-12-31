import { useEffect, useEffectEvent, type ReactElement } from "react";
import { useBlocker, useRouter } from "@tanstack/react-router";
import { pagesGone } from "@/api/presence";
import { ChoiceDialog, type ChoiceText } from "@/components/choice-dialog";
// oxlint-disable-next-line no-restricted-imports -- useUnsentWork wraps it.
import { useHeldWork } from "@/api/session-end";

/**
 * The words of one leave warning, as a ChoiceDialog asks them.
 */
export type LeaveWarningText = ChoiceText;

/**
 * What Sign out asks about each piece of unsent work the page holds, one entry
 * per useUnsentWork that is active. Nothing draws from it: a Sign out reads it
 * at the press.
 */
const unsent = new Map<symbol, ChoiceText>();

/**
 * What Sign out asks about two or more pieces; its description is theirs,
 * joined, so each sentence must stand alone.
 */
const severalText = {
  title: "Sign out with unfinished work?",
  stay: "Stay",
  leave: "Sign out",
} as const;

/**
 * useUnsentWork tells, while signOutText is given, that the page holds work
 * that is not saved or sent. Every Sign out then asks signOutText first, and
 * onSessionEnd says what a session that ends meanwhile does: "stay" keeps the
 * page, signed out, so the member can copy what it holds, e.g. a typed reply;
 * "leave" opens sign-in, for what would be no use once the session is gone,
 * e.g. backup codes that only a signed-in Finish makes work.
 *
 * DESIGN: one call for both, so work that Sign out asks about cannot be left
 * out of what an ended session does. A page that also asks before the member
 * leaves it draws a LeaveWarning, which calls this.
 */
export function useUnsentWork(
  signOutText: ChoiceText | null,
  onSessionEnd: "stay" | "leave",
): void {
  useHeldWork(signOutText !== null && onSessionEnd === "stay");
  useEffect(() => {
    if (!signOutText) return undefined;
    const work = Symbol("unsent work");
    unsent.set(work, signOutText);
    return () => void unsent.delete(work);
  }, [signOutText]);
}

/**
 * signOutQuestion returns what Sign out asks about the unsent work the page
 * holds now, or undefined when it holds none.
 */
export function signOutQuestion(): ChoiceText | undefined {
  const held = [...unsent.values()];
  if (held.length < 2) return held[0];
  return {
    ...severalText,
    description: held.map((text) => text.description).join(" "),
    leaveVariant: held.some((text) => text.leaveVariant === "destructive")
      ? "destructive"
      : "default",
  };
}

/**
 * A place in the app as a blocker sees it: its path and its search.
 */
type Address = { pathname: string; search: unknown };

/**
 * sameAddress reports whether a and b are the same address.
 */
function sameAddress(a: Address, b: Address): boolean {
  return a.pathname === b.pathname && JSON.stringify(a.search) === JSON.stringify(b.search);
}

/**
 * LeaveWarning asks before the member leaves the page while active, e.g.
 * while a form holds typed input: a link, Back, or Forward opens a dialog
 * with text, and closing or reloading the tab asks with the browser's own
 * words; a step to the same address asks nothing. A question still open as
 * active ends, or as this goes with its form, closes, and the member stays,
 * unless the page is already being left. Navigate with ignoreBlocker to leave
 * without asking, e.g. after a save. signOutText is what Sign out asks
 * meanwhile, and onSessionEnd what a session that ends does (useUnsentWork).
 */
export function LeaveWarning({
  active,
  text,
  signOutText,
  onSessionEnd,
}: {
  active: boolean;
  text: LeaveWarningText;
  signOutText: LeaveWarningText;
  onSessionEnd: "stay" | "leave";
}): ReactElement {
  useUnsentWork(active ? signOutText : null, onSessionEnd);
  const blocker = useBlocker({
    // Only leaving the page's address leaves it: a step that keeps it, e.g.
    // the history entry the compose window adds on a phone, keeps the page.
    shouldBlockFn: ({ current, next }) => active && !sameAddress(current, next),
    // Browsers show only their own text before unloading a page.
    enableBeforeUnload: active,
    withResolver: true,
  });

  // What the question was about is saved or gone: it closes, and the step it
  // held is dropped. Back has moved the address already, and only an answer moves
  // it back; the question would also ask again once the page holds new work.
  const { history } = useRouter();
  const { status, reset, current } = blocker;
  const stay = useEffectEvent(() => {
    if (status !== "blocked") return;
    // Asked once the other effects of this commit have run, since one of them may
    // leave the page.
    queueMicrotask(() => {
      // Not where the root took the page away: the step back would stop the start
      // page, a new document, from loading. Nor once the page is being left, e.g.
      // for Security after a finish: undoing a Back would then move the browser
      // off the page that opens.
      if (!pagesGone() && history.location.pathname === current.pathname) reset();
    });
  });
  // A cleanup, since it runs both as active ends and as this goes.
  useEffect(() => () => stay(), [active]);

  return (
    <ChoiceDialog
      isOpen={active && status === "blocked"}
      text={text}
      // Cancel or Escape: stay on the page. An alert dialog does not close
      // on a click outside it.
      onStay={() => blocker.reset?.()}
      onLeave={() => blocker.proceed?.()}
    />
  );
}
