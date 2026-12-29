import { useState, type ReactNode } from "react";
import { MonitorIcon } from "lucide-react";
import { useQueryClient } from "@tanstack/react-query";
import { isSessionEnded } from "@/api/session";
import {
  getListSessionsQueryKey,
  useDeleteOtherSessions,
  useDeleteSession,
  useListSessions,
} from "@/api/generated/amplop";
import type { ListedSession } from "@/api/generated/model";
import { faultReference, userMessage } from "@/api/problem";
import { useReadFailure } from "@/api/read-failure";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
import { StatusBadge } from "@/components/status-badge";
import { RetryButton } from "@/components/retry-button";
import { KeptPlace } from "@/components/kept-place";
import { NoticeBox } from "@/components/notice-box";
import { RequestError } from "@/components/request-error";
import { RequestReference } from "@/components/request-reference";
import { SettingsSection } from "@/components/settings-page";
import { Button, WaitingBox } from "@/components/ui/button";
import { When } from "@/components/when";
import {
  browserName,
  endedOthersMessage,
  endMessage,
  fullMessage,
  recentlyActive,
  sessionsAbout,
  sessionsTitle,
  signOutLimit,
} from "./text";

const signingOutText = "Signing out...";

/**
 * SessionList is Security's signed-in browsers section: each browser with a
 * session, a way to sign each other one out, or all of them, then children,
 * e.g. signing out of this one. locked disables the writes; paused stops
 * reads while another write may replace or end this session's cookie;
 * onWritingChange receives whether a write runs.
 */
export function SessionList({
  locked,
  paused,
  onWritingChange,
  children,
}: {
  locked: boolean;
  /**
   * Another write may replace or end this session's cookie; a read sent now could see a 401.
   */
  paused: boolean;
  onWritingChange: (pending: boolean) => void;
  children?: ReactNode;
}) {
  const client = useQueryClient();
  const [endedName, setEndedName] = useState("");
  const [confirming, setConfirming] = useState(false);
  const end = useDeleteSession({ mutation: { onMutate: prepareWrite, onSettled: finishWrite } });
  const endOthers = useDeleteOtherSessions({
    mutation: { onMutate: prepareWrite, onSettled: finishWrite },
  });
  const pending = end.isPending || endOthers.isPending;
  const list = useListSessions({
    query: { enabled: !paused && !pending, networkMode: "always" },
  });
  const failure = useReadFailure(list);
  // An ended session, which the session-end rule answers (watchSessionEnd).
  const ended = isSessionEnded(failure.error);
  const listed = list.data?.data;
  const sessions = listed?.sessions;
  const full = listed && listed.sessions.length >= listed.maxSessions;
  const others = sessions?.filter((session) => !session.current).length ?? 0;
  const notice = end.isSuccess
    ? `${endedName} was signed out.`
    : endOthers.isSuccess
      ? endedOthersMessage(endOthers.data.data.ended)
      : "";

  async function prepareWrite(): Promise<void> {
    onWritingChange(true);
    await client.cancelQueries({ queryKey: getListSessionsQueryKey(), exact: true });
  }

  function finishWrite(): void {
    onWritingChange(false);
    // Either outcome, including a lost response, is settled by the server's list.
    void client.invalidateQueries({ queryKey: getListSessionsQueryKey() });
  }

  function startWrite(): void {
    end.reset();
    endOthers.reset();
  }

  function endSession(session: ListedSession): void {
    if (locked || pending) return;
    const name = browserName(session);
    startWrite();
    setEndedName(name);
    end.mutate({ id: session.id });
  }

  function endOtherSessions(): void {
    setConfirming(false);
    if (locked || pending) return;
    startWrite();
    endOthers.mutate();
  }

  return (
    <SettingsSection title={sessionsTitle} about={sessionsAbout}>
      {/* Stay mounted so screen readers announce changed text. */}
      <output className={notice ? undefined : "sr-only"}>{notice}</output>
      {end.error && (
        <RequestError
          errors={[{ message: endMessage(end.error, endedName) }]}
          requestId={faultReference(end.error)}
        />
      )}
      {endOthers.error && (
        <RequestError
          errors={[{ message: endMessage(endOthers.error) }]}
          requestId={faultReference(endOthers.error)}
        />
      )}
      {/* Also after an ended session, whose failure shows nothing here. */}
      {list.isPending && (!failure.error || ended) && (
        <output>Loading signed-in browsers...</output>
      )}
      {failure.error && !ended && (
        <div className="flex flex-col items-start gap-3" role="alert">
          <p>Couldn't load signed-in browsers. {userMessage(failure.error)}</p>
          <RequestReference id={failure.error.requestId} />
          <RetryButton
            isDisabled={locked || pending}
            retrying={failure.retrying}
            onRetry={failure.retry}
          />
        </div>
      )}
      {/* No live region: it states a condition of the list, and reports no
          result. */}
      {full && (
        <p>
          <NoticeBox tone="neutral">{fullMessage(listed.maxSessions)}</NoticeBox>
        </p>
      )}
      {sessions && (
        <ul className="@container/sessions flex w-full flex-col divide-y">
          {sessions.map((session) => (
            <SessionRow
              key={session.id}
              session={session}
              now={list.dataUpdatedAt}
              delaySeconds={listed.lastActiveDelaySeconds}
              ending={end.isPending && end.variables?.id === session.id}
              disabled={locked || pending}
              onEnd={() => endSession(session)}
            />
          ))}
        </ul>
      )}
      <p className="text-sm text-muted-foreground">{signOutLimit}</p>
      {others > 0 && (
        <AlertDialogTrigger isOpen={confirming && others > 0} onOpenChange={setConfirming}>
          <Button
            type="button"
            variant="outline"
            // Pending, not disabled: focus comes back here when the dialog
            // closes, and stays while the write runs.
            isDisabled={locked || (pending && !endOthers.isPending)}
            isPending={endOthers.isPending}
            working={signingOutText}
          >
            Sign out of all other browsers
          </Button>
          <AlertDialog>
            <AlertDialogHeader>
              <AlertDialogTitle>Sign out of all other browsers?</AlertDialogTitle>
              <AlertDialogDescription>
                Every browser except this one will need to sign in again.
              </AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <AlertDialogCancel>Cancel</AlertDialogCancel>
              <AlertDialogAction type="button" onPress={endOtherSessions}>
                Sign out of other browsers
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialog>
        </AlertDialogTrigger>
      )}
      {children}
    </SettingsSection>
  );
}

function SessionRow({
  session,
  now,
  delaySeconds,
  ending,
  disabled,
  onEnd,
}: {
  session: ListedSession;
  now: number;
  delaySeconds: number;
  ending: boolean;
  disabled: boolean;
  onEnd: () => void;
}) {
  const name = browserName(session);
  const detailsId = `session-${session.id}`;

  return (
    // The button stands under the details where they would keep less than
    // 8rem beside it as it runs. That rests on the row's width and the text's
    // size, never on the name, whose long words the page breaks
    // (SettingsPage), nor on whether it runs, so every row does the same.
    <li className="flex flex-wrap items-center gap-x-4 gap-y-3 py-3 first:pt-0">
      <div className="flex flex-1 basis-full flex-col gap-1 @[17.5rem]/sessions:basis-0">
        <p className="flex flex-wrap items-center gap-2 font-medium">
          {name}
          {session.current && (
            <StatusBadge tone="neutral" icon={MonitorIcon}>
              This browser
            </StatusBadge>
          )}
        </p>
        <p id={detailsId} className="text-sm text-muted-foreground">
          Signed in <When iso={session.signedInAt} show="day-and-time" />
          {session.signedInFrom && ` from ${session.signedInFrom}`}
        </p>
        <p className="text-sm text-muted-foreground">
          {recentlyActive(session.lastActiveAt, now, delaySeconds) ?? (
            <>
              Last active <When iso={session.lastActiveAt} show="day-and-time" />
            </>
          )}
        </p>
      </div>
      {!session.current && (
        <KeptPlace
          className="@[17.5rem]/sessions:justify-items-end"
          box={<WaitingBox working={signingOutText} />}
        >
          <Button
            type="button"
            variant="outline"
            aria-describedby={detailsId}
            isDisabled={disabled && !ending}
            isPending={ending}
            working={signingOutText}
            onPress={onEnd}
          >
            Sign out
          </Button>
        </KeptPlace>
      )}
    </li>
  );
}
