import { useState, type ReactElement } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { loadedFreshMs } from "@/api/cached-read";
import {
  getListRestoreEmailsQueryKey,
  useListRestoreEmails,
  useSendRestoreEmails,
} from "@/api/generated/amplop";
import type { RestoreEmails } from "@/api/generated/model";
import { failureMessage, writeFailure } from "@/api/problem";
import { useReadFailure } from "@/api/read-failure";
import { useLiveSession } from "@/api/session";
import { Address } from "@/components/address";
import { textLinkClass } from "@/components/link-style";
import { LoadingLine } from "@/components/loading-line";
import { ReadError } from "@/components/read-error";
import { RequestError } from "@/components/request-error";
import { ResultLine } from "@/components/result-line";
import { SettingsSection } from "@/components/settings-page";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";
import { countOf } from "@/lib/count";

/**
 * The section's name, on the page about the restore and on System email.
 */
const title = "Emails about the restore";

/**
 * How often the section reads again while emails are on their way.
 */
export const whileWaitingMs = 15_000;

/**
 * RestoreEmailsSection says whom amplop has not emailed about the last restore,
 * and emails them on a press. It shows while it reads for the first time, and
 * once it had something to say it stays; a page whose route read before that
 * nobody is left shows nothing.
 */
export function RestoreEmailsSection(): ReactElement | null {
  const client = useQueryClient();
  const read = useListRestoreEmails({
    query: {
      staleTime: loadedFreshMs,
      // A failed read stops it, though the list kept from before still has emails
      // on their way: Try again restarts it.
      refetchInterval: ({ state }) =>
        state.status !== "error" && state.data?.data.waiting.length ? whileWaitingMs : false,
    },
  });
  const failure = useReadFailure(read);
  const send = useSendRestoreEmails({
    mutation: {
      onSettled: () => client.invalidateQueries({ queryKey: getListRestoreEmailsQueryKey() }),
    },
  });
  const emails = read.data?.data;
  const waiting = emails?.waiting.length ?? 0;
  const unsent = emails?.unsent.length ?? 0;
  const says = read.isPending || failure.error !== null || waiting + unsent > 0;
  // Kept, so what stands below does not move up while the member reads it.
  const [seen, setSeen] = useState(says);
  if (says && !seen) setSeen(true);
  if (!seen) return null;
  // After a failed read nobody knows whether the list it kept is still empty.
  const isNobodyLeft = emails !== undefined && !failure.error && waiting + unsent === 0;
  // Not that everyone was emailed: the list also ends a while after the restore,
  // and leaves out whoever was deactivated.
  const nobodyLeft = isNobodyLeft && "Nobody is left to email.";
  const progress =
    waiting > 0
      ? `amplop is emailing ${countOf(waiting, "person", "people")}. This can take half an hour. Whoever it can't reach is then listed here.`
      : nobodyLeft;

  return (
    <SettingsSection
      title={title}
      about="amplop emails everyone about the restore, except deactivated members."
    >
      {read.isPending && !failure.error && (
        <LoadingLine>Checking who has been emailed...</LoadingLine>
      )}
      {failure.error && (
        <ReadError message="Couldn't check who has been emailed." failure={failure} />
      )}
      {!send.isSuccess && progress && <p>{progress}</p>}
      {emails && unsent > 0 && (
        <Unsent emails={emails} isPending={send.isPending} onSend={() => send.mutate()} />
      )}
      <ResultLine tone={waiting > 0 ? "neutral" : "success"}>
        {send.isSuccess && progress}
      </ResultLine>
      {/* A second press emails nobody whose email is on its way or sent, so a
          lost answer asks only to try again. */}
      <RequestError
        {...writeFailure(send.error, (err) =>
          failureMessage(
            err,
            "The emails might not have been sent. Try again.",
            "Couldn't email them.",
          ),
        )}
      />
    </SettingsSection>
  );
}

/**
 * RestoreEmailsReminder says, on System email, how many amplop has not emailed
 * about the last restore, with a link to the page that lists and emails them. It
 * shows nothing without a restore, until the maintenance it started ends, which
 * emails them, and once nobody is left.
 *
 * DESIGN: whoever comes to mend system email learns here that the emails about a
 * restore failed too.
 */
export function RestoreEmailsReminder(): ReactElement | null {
  const session = useLiveSession();
  const isOwed = session?.restoreNotice !== undefined && session.maintenanceReason !== "restore";
  // Best effort: the page it leads to says when the read fails.
  const unsent = useListRestoreEmails({ query: { enabled: isOwed } }).data?.data.unsent.length ?? 0;
  if (!isOwed || unsent === 0) return null;

  return (
    <SettingsSection
      title={title}
      about="amplop was restored from a backup and emails everyone about it, except deactivated members."
    >
      <p>
        {countOf(unsent, "person", "people")} {unsent === 1 ? "hasn't" : "haven't"} been emailed
        yet.{" "}
        <Link to="/settings/restore-notice" className={cn(textLinkClass, "inline-block")}>
          See who
        </Link>
      </p>
    </SettingsSection>
  );
}

/**
 * Unsent lists those amplop has not emailed, with the button that does, or, while
 * the server would refuse it, what to do first.
 */
function Unsent({
  emails,
  isPending,
  onSend,
}: {
  emails: RestoreEmails;
  isPending: boolean;
  onSend: () => void;
}): ReactElement {
  return (
    <>
      <div>
        <p>
          {emails.unsent.length === 1
            ? "This person hasn't been emailed yet:"
            : "These people haven't been emailed yet:"}
        </p>
        <ul className="mt-1 list-disc pl-5 text-muted-foreground">
          {emails.unsent.map((address) => (
            <li key={address}>
              <Address email={address} />
            </li>
          ))}
        </ul>
      </div>
      {emails.allowedActions.includes("send") ? (
        <>
          <p>If an address stays here after you email them, tell that person yourself.</p>
          <Button
            type="button"
            variant="outline"
            isPending={isPending}
            working="Emailing..."
            onPress={onSend}
          >
            Email them
          </Button>
        </>
      ) : (
        <p>
          Send a test message that passes in{" "}
          <Link to="/settings/system-email" className={cn(textLinkClass, "inline-block")}>
            System email
          </Link>{" "}
          first. You can then email them here.
        </p>
      )}
    </>
  );
}
