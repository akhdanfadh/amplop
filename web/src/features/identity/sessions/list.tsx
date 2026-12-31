import { useRef, useState, type ReactElement, type ReactNode } from "react";
import { LogOutIcon, MonitorIcon } from "lucide-react";
import { useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { isSessionEnded } from "@/api/session";
import {
  getListSessionsQueryKey,
  useDeleteOtherSessions,
  useDeleteSession,
  useListSessions,
} from "@/api/generated/amplop";
import type { ListedSession, ProblemType } from "@/api/generated/model";
import type { ApiError } from "@/api/transport";
import { uncertainOutcome, userMessage, writeFailure, type Failure } from "@/api/problem";
import { useReadFailure } from "@/api/read-failure";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { KeptPlace } from "@/components/kept-place";
import { textLinkClass } from "@/components/link-style";
import { NoticeBox } from "@/components/notice-box";
import { ReadError } from "@/components/read-error";
import { RequestError } from "@/components/request-error";
import { SettingsList, SettingsRow } from "@/components/settings-list";
import { SettingsSection } from "@/components/settings-page";
import { StatusBadge } from "@/components/status-badge";
import { Button, WaitingBox, buttonVariants, type ButtonProps } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { When } from "@/components/when";
import { SignOutError } from "@/features/identity/auth/sign-out-error";
import type { SignOut } from "@/features/identity/auth/use-sign-out";
import { useFocusHome } from "@/lib/focus-home";
import { browserName, endMessage, fullMessage, recentlyActive } from "./text";

const notFound = 404;
const sessionNotFoundType: ProblemType = "/api/v0/problems/session-not-found";

const endOthersLabel = "Sign out of all other browsers";
const signingOutText = "Signing out...";
const noOthersMessage = "No other browsers are signed in.";

/**
 * Tried is a browser whose own Sign out was pressed, when it last was, and why
 * that try failed: null until its answer comes, and once that says it worked.
 * After a lost answer it is set while the press still runs, until the list is
 * read, and it can have worked all the same, which only the list tells.
 */
type Tried = { session: ListedSession; at: number; error: ApiError | null };

/**
 * SessionList is Security's signed-in browsers section: each browser with a
 * session, and a way to sign each other one out, or all of them. One signed out
 * in its row stays there, marked, until the page is left. signOut, of this
 * browser, stands in its row, or below the list where no row names it, and
 * holds the section's reads and writes while it runs. sending says that another
 * section's write runs, which holds that Sign out. verified says that a password
 * reset's email reaches the member.
 */
export function SessionList({
  signOut,
  sending,
  verified,
}: {
  signOut: SignOut;
  sending: boolean;
  verified: boolean;
}): ReactElement {
  const signingOut = signOut.isPending;
  const client = useQueryClient();
  const listRef = useRef<HTMLUListElement>(null);
  // Every browser whose own Sign out was pressed, not only the last one: what
  // came of each stays in its row as the next one is pressed.
  const [tried, setTried] = useState<readonly Tried[]>([]);
  const [confirming, setConfirming] = useState(false);
  const end = useDeleteSession({
    mutation: {
      onMutate: prepareWrite,
      onSuccess: (_, { id }) => keepOnly((session) => session.id !== id),
      onError: (err, { id }) => {
        if (alreadyEnded(err)) keepOnly((session) => session.id !== id);
        else
          setTried((all) =>
            all.map((one) => (one.session.id === id ? { ...one, error: err } : one)),
          );
      },
      onSettled: finishWrite,
    },
  });
  const endOthers = useDeleteOtherSessions({
    mutation: {
      onMutate: prepareWrite,
      onSuccess: () => {
        keepOnly((session) => session.current);
        setTried([]);
      },
      onSettled: finishWrite,
    },
  });
  const pending = end.isPending || endOthers.isPending;
  const list = useListSessions({
    // Not beside a write or a Sign out, which may end this session or replace
    // its cookie: a read sent then could get a 401. finishWrite alone reads
    // then, after a lost answer. A 401 beside a Sign out is left to that Sign
    // out (watchSessionEnd), so once one fails, this read finds out whether the
    // session has ended: the page's own does not while its last one counts as
    // fresh (sessionFreshMs). A write's hold ends as the page is left, though it
    // still runs: this section then forgets it.
    query: { enabled: !signingOut && !pending, networkMode: "always" },
  });
  const failure = useReadFailure(list);
  // An ended session, which the session-end rule answers (watchSessionEnd).
  const ended = isSessionEnded(failure.error);
  const readError = ended ? null : failure.error;
  const listed = list.data?.data;
  const sessions = listed?.sessions;
  // One the list no longer names is signed out, also where the press failed or
  // its answer was lost. Its row stays and says so, so no other row moves.
  const signedOut = sessions
    ? tried
        .map(({ session }) => session)
        .filter(({ id }) => !sessions.some((session) => session.id === id))
    : [];
  // This browser first, where a member looks for it, then newest sign-in first,
  // as the server lists them, so one signed out keeps its place.
  // oxlint-disable-next-line unicorn/no-array-sort -- a new array; tsconfig's lib has no toSorted.
  const rows = [...(sessions ?? []), ...signedOut].sort(
    (a, b) =>
      Number(b.current) - Number(a.current) || Date.parse(b.signedInAt) - Date.parse(a.signedInAt),
  );
  const full = listed && listed.sessions.length >= listed.maxSessions;
  const others = sessions?.filter((session) => !session.current).length ?? 0;
  // After a failed read nobody knows: someone may have signed in since the last
  // one that worked. Unless all others were signed out since it.
  const endedOthers = endOthers.isSuccess && list.dataUpdatedAt <= endOthers.submittedAt;
  // Not from the failure shown: signing out a browser clears it (keepOnly), and
  // an ended session shows none.
  const lastReadWorked = list.dataUpdatedAt >= list.errorUpdatedAt;
  const alone = others === 0 && (endedOthers || lastReadWorked);
  // The question goes with the last other browser, and stays closed as the next
  // one signs in.
  if (confirming && alone) setConfirming(false);

  async function prepareWrite(): Promise<void> {
    await client.cancelQueries({ queryKey: getListSessionsQueryKey(), exact: true });
  }

  // At the answer, not at the next read, which can fail: a browser that is
  // signed out would then keep its Sign out. The rest is as old as it was, and
  // each row's last activity is worded from the time of that read.
  function keepOnly(stays: (session: ListedSession) => boolean): void {
    client.setQueryData(
      getListSessionsQueryKey(),
      (shown) =>
        shown && { ...shown, data: { ...shown.data, sessions: shown.data.sessions.filter(stays) } },
      { updatedAt: list.dataUpdatedAt },
    );
  }

  // rowAt returns the row at index, or the last one where none is left there.
  function rowAt(index: number): HTMLElement | null {
    const shown = listRef.current?.querySelectorAll<HTMLLIElement>(":scope > li");
    return shown?.[index] ?? shown?.[shown.length - 1] ?? null;
  }

  // Every outcome is settled by the server's list. After a lost answer only the
  // list tells what the press did, so the press runs on until it is read, or
  // until amplop's update shows or maintenance holds that read (writeOptions).
  async function finishWrite(_: unknown, err: ApiError | null): Promise<void> {
    if (err && uncertainOutcome(err)) await list.refetch();
    else void client.invalidateQueries({ queryKey: getListSessionsQueryKey() });
  }

  function endSession(session: ListedSession): void {
    setTried((all) => [
      ...all.filter((one) => one.session.id !== session.id),
      { session, at: Date.now(), error: null },
    ]);
    end.mutate({ id: session.id });
  }

  function endOtherSessions(): void {
    // The question's button does not wait for a Sign out of this browser, which
    // Try again in the toast of a failed one can start over it.
    if (signingOut) return;
    endOthers.mutate();
  }

  return (
    <SettingsSection title="Signed-in browsers" about="The browsers signed in to your account.">
      <p className="text-muted-foreground">
        If you don't recognise a browser, sign it out
        {verified ? (
          <>
            {" "}
            and{" "}
            <Link to="/forgot-password" className={textLinkClass}>
              reset your password
            </Link>
            : someone else might know it.
          </>
        ) : (
          // No reset link reaches an address that isn't verified.
          ". Someone else might know your password, which you can reset once your email address is verified."
        )}
      </p>
      {/* No live region: it states a condition of the list, and reports no
          result. */}
      {full && (
        <p>
          <NoticeBox tone="neutral">{fullMessage(listed.maxSessions)}</NoticeBox>
        </p>
      )}
      {/* Before the list, which can be a hundred browsers long. An open question
          stays also where the session ended and no list was ever read, or why it
          failed would go with it. */}
      {(sessions || readError || confirming) && (
        <>
          <KeptPlace
            // Else the button, also while nobody knows whether another is signed in.
            result={alone && noOthersMessage}
            box={<span className={buttonVariants({ variant: "outline" })}>{endOthersLabel}</span>}
          >
            <Button
              type="button"
              variant="outline"
              isDisabled={signingOut || pending}
              onPress={() => {
                endOthers.reset();
                setConfirming(true);
              }}
            >
              {endOthersLabel}
            </Button>
          </KeptPlace>
          <ConfirmDialog
            question={
              confirming
                ? {
                    title: "Sign out of all other browsers?",
                    description: "Every browser except this one will need to sign in again.",
                    action: "Sign out of other browsers",
                    working: signingOutText,
                    failure: writeFailure(endOthers.error, (err) =>
                      endMessage(err, {
                        stillListed: list.dataUpdatedAt > endOthers.submittedAt,
                      }),
                    ),
                    onConfirm: endOtherSessions,
                  }
                : undefined
            }
            pending={endOthers.isPending}
            onClose={() => setConfirming(false)}
          />
        </>
      )}
      {/* Also after an ended session, whose failure shows nothing here. */}
      {list.isPending && (!failure.error || ended) && <ListPlaceholder />}
      {readError && (
        <ReadError
          message={`Couldn't load signed-in browsers. ${userMessage(readError)}`}
          failure={failure}
          isDisabled={signingOut || pending}
        />
      )}
      {sessions && (
        <SettingsList ref={listRef}>
          {rows.map((session, index) => {
            const last = tried.find((one) => one.session.id === session.id);
            return (
              <SessionRow
                key={session.id}
                session={session}
                now={list.dataUpdatedAt}
                delaySeconds={listed.lastActiveDelaySeconds}
                ending={
                  session.current ? signingOut : end.isPending && end.variables.id === session.id
                }
                disabled={signingOut || pending || (session.current && sending)}
                failure={
                  last &&
                  writeFailure(last.error, (err) =>
                    endMessage(err, {
                      stillListed: list.dataUpdatedAt > last.at,
                      name: browserName(session),
                    }),
                  )
                }
                signedOut={signedOut.includes(session)}
                placeTaken={() => rowAt(index)}
                onEnd={() => (session.current ? void signOut.press() : endSession(session))}
              >
                {session.current && <SignOutError failure={signOut.failure} />}
              </SessionRow>
            );
          })}
        </SettingsList>
      )}
      {/* Where no row holds it: the list failed, or does not name this browser.
          Not while it loads, or it would move as the list comes. */}
      {(sessions ? !sessions.some((session) => session.current) : failure.error) && (
        <>
          <Button
            type="button"
            variant="outline"
            isDisabled={pending || sending}
            isPending={signingOut}
            working={signingOutText}
            onPress={() => void signOut.press()}
          >
            Sign out of this browser
          </Button>
          <SignOutError failure={signOut.failure} />
        </>
      )}
      {signOut.question}
    </SettingsSection>
  );
}

/**
 * alreadyEnded reports whether signing out one browser failed because its
 * session is gone. Only the API's own 404 says so; a missing route says nothing.
 */
function alreadyEnded(err: ApiError): boolean {
  return err.status === notFound && err.problem?.type === sessionNotFoundType;
}

/**
 * ListPlaceholder stands for the button and the list while they load for the
 * first time, and tells a screen reader so. One row, for this browser: nobody
 * knows yet whether another is signed in.
 */
function ListPlaceholder(): ReactElement {
  return (
    <>
      <output className="sr-only">Loading signed-in browsers...</output>
      <div aria-hidden="true" className="flex w-full pending-delay flex-col gap-4">
        <Skeleton className="h-9 w-56 max-w-full pointer-coarse:h-11" />
        <div className="flex items-center gap-4 border-t pt-3">
          <div className="flex flex-1 flex-col gap-3 py-1">
            <Skeleton className="h-3 w-1/2" />
            <Skeleton className="h-3 w-3/4" />
            <Skeleton className="h-3 w-2/3" />
          </div>
          <Skeleton className="h-9 w-20 pointer-coarse:h-11" />
        </div>
      </div>
    </>
  );
}

function SessionRow({
  session,
  now,
  delaySeconds,
  ending,
  disabled,
  failure,
  signedOut,
  placeTaken,
  onEnd,
  children,
}: {
  session: ListedSession;
  now: number;
  delaySeconds: number;
  ending: boolean;
  disabled: boolean;
  failure: Failure | undefined;
  signedOut: boolean;
  placeTaken: () => HTMLElement | null;
  onEnd: () => void;
  children?: ReactNode;
}) {
  const name = browserName(session);
  const nameId = `session-${session.id}`;
  const detailsId = `${nameId}-details`;
  const row = useRef<HTMLLIElement>(null);
  // The row itself once its browser is signed out: a second Enter then signs out
  // no other. Where the row went, e.g. signed out elsewhere, the one that took
  // its place. The page stays, also where the window's edge cuts the row.
  useFocusHome(row, () => row.current ?? placeTaken(), { preventScroll: true });

  return (
    <SettingsRow
      ref={row}
      tabIndex={-1}
      actions={
        <RowSignOut
          // Which browser, "This browser" with it, then when it signed in.
          aria-describedby={`${nameId} ${detailsId}`}
          isDisabled={disabled && !ending}
          isPending={ending}
          signedOut={signedOut}
          onPress={onEnd}
        />
      }
      below={
        <>
          {children}
          {failure && !signedOut && !ending && <RequestError {...failure} />}
        </>
      }
    >
      <p id={nameId} className="flex flex-wrap items-center gap-2 font-medium">
        {name}
        {session.current && (
          <StatusBadge tone="neutral" icon={MonitorIcon}>
            This browser
          </StatusBadge>
        )}
      </p>
      <p id={detailsId} className="text-muted-foreground">
        Signed in <When iso={session.signedInAt} show="day-and-time" />
        {session.signedInFrom && ` from ${session.signedInFrom}`}
      </p>
      <p className="text-muted-foreground">
        {recentlyActive(session.lastActiveAt, now, delaySeconds) ?? (
          <>
            Last active <When iso={session.lastActiveAt} show="day-and-time" />
          </>
        )}
      </p>
    </SettingsRow>
  );
}

/**
 * RowSignOut is a row's Sign out, whose place the row's status takes once the
 * browser is signed out. The place has room for the button's longer words, so
 * the text beside it stays as it is.
 */
function RowSignOut({
  signedOut,
  ...button
}: Pick<ButtonProps, "aria-describedby" | "isDisabled" | "onPress"> & {
  isPending: boolean;
  signedOut: boolean;
}): ReactElement {
  return (
    <KeptPlace
      box={<WaitingBox variant="outline" working={signingOutText} />}
      result={
        signedOut && (
          <StatusBadge tone="neutral" icon={LogOutIcon}>
            Signed out
          </StatusBadge>
        )
      }
    >
      <Button {...button} type="button" variant="outline" working={signingOutText}>
        Sign out
      </Button>
    </KeptPlace>
  );
}
