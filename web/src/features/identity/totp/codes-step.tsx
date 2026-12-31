import { useRef, useState, type ReactElement, type ReactNode } from "react";
import type { ProblemType, WaitingBackupCodes } from "@/api/generated/model";
import { writeFailure } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import { LeaveWarning } from "@/components/leave-warning";
import type { NoticeTone } from "@/components/notice-box";
import { RequestError } from "@/components/request-error";
import { ResultLine } from "@/components/result-line";
import { Button } from "@/components/ui/button";
import { useStepFocus } from "./use-step-focus";
import { leaveText, savedErrorMessage, signOutText } from "./text";

const fileName = "amplop-backup-codes.txt";
const fileHeader = "amplop backup codes\nEach code signs you in once. Keep them private.\n\n";

/**
 * The step's heading and lead, and what its saved button says while it works,
 * in a setup and in a replacement.
 */
const words = {
  setup: {
    heading: "Save your backup codes",
    lead: "Each code signs you in once if you lose your authenticator. Two-factor authentication turns on when you confirm you've saved them, and your other browsers are signed out.",
    saving: "Turning on...",
  },
  replace: {
    heading: "Save your new backup codes",
    lead: "Any old codes you have left keep working until you confirm you've saved these.",
    saving: "Replacing...",
  },
} as const satisfies Record<"setup" | "replace", { heading: string; lead: string; saving: string }>;

/**
 * notWaitingType answers "I've saved these codes" when the codes no longer
 * wait under that token, e.g. another tab showed them again, or made new ones.
 */
export const notWaitingType: ProblemType = "/api/v0/problems/backup-codes-not-waiting";

/**
 * CodesStep shows a set of backup codes that waits until the member says they
 * saved them: in a setup, saying so turns two-factor authentication on; in
 * a replacement, it swaps the new codes in for the old. headingLevel keeps
 * the step's heading one below the heading it sits under. saving says the
 * request runs, and saved that it worked and the page is about to leave: the
 * button then still says that it runs. error is its failure. Leaving while the
 * step shows asks first, and inDoubt says a press of the saved button may have
 * made the codes active, which the page can't tell. children follow the saved
 * button, e.g. Cancel setup.
 */
export function CodesStep({
  codes,
  kind,
  headingLevel,
  saving,
  saved = false,
  error,
  inDoubt,
  onSaved,
  children,
}: {
  codes: WaitingBackupCodes;
  kind: "setup" | "replace";
  headingLevel: 2 | 3;
  saving: boolean;
  saved?: boolean;
  error: ApiError | null;
  inDoubt: boolean;
  onSaved: () => void;
  children?: ReactNode;
}): ReactElement {
  const headingRef = useRef<HTMLHeadingElement>(null);
  const [answer, setAnswer] = useState<{ tone: NoticeTone; text: string }>();
  const Heading = headingLevel === 2 ? "h2" : "h3";

  // A new step: a screen reader starts from its heading.
  useStepFocus(() => headingRef.current, { later: true });

  async function copyCodes(): Promise<void> {
    try {
      await navigator.clipboard.writeText(codes.backupCodes.join("\n"));
      setAnswer({ tone: "success", text: "Backup codes copied." });
    } catch {
      setAnswer({
        tone: "problem",
        text: "Couldn't copy. Download the codes or select and copy them yourself.",
      });
    }
  }

  function downloadCodes(): void {
    const file = new Blob([fileHeader, codes.backupCodes.join("\n"), "\n"], {
      type: "text/plain;charset=utf-8",
    });
    const url = URL.createObjectURL(file);
    const link = document.createElement("a");
    link.href = url;
    link.download = fileName;
    link.click();
    // Leave time for the browser to start reading the download.
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    // Not a success: the browser may still ask where to save it, or refuse.
    setAnswer({ tone: "neutral", text: `Downloading ${fileName}.` });
  }

  return (
    <div className="flex w-full flex-col items-start gap-4" aria-busy={saving || saved}>
      <LeaveWarning
        active={!saved}
        // Once saved, a question still open closes: until it is gone it must
        // not say that two-factor authentication is not on.
        text={leaveText(kind, inDoubt || saved, codes.expiresAt)}
        signOutText={signOutText(kind, inDoubt)}
        // The codes work only once a signed-in Finish makes them active.
        // Once the session is gone a setup's codes are no use, since the next
        // session starts a new setup, and a replacement's old codes still
        // work (the API's Finish operations). After a press whose answer was
        // lost they may be active, but the member has said they saved them.
        onSessionEnd="leave"
      />
      <Heading ref={headingRef} tabIndex={-1} className="font-medium">
        {words[kind].heading}
      </Heading>
      {/* A replacement sits under the section that already says what a code
          is for. */}
      <p className="text-sm text-muted-foreground">{words[kind].lead}</p>
      {/* No column is narrower than a code, 11 characters, which would break in
          two, and halves side by side read as one. Two columns where two fit,
          else one; 40% of the list leaves no room for a third. Large text in a
          narrow card needs the room at the sides, so that gives way first. */}
      <ul
        aria-label="Backup codes"
        className="grid w-full max-w-md grid-cols-[repeat(auto-fit,minmax(max(11ch,40%),1fr))] gap-x-6 gap-y-2 rounded-md border bg-muted/50 px-[min(1rem,5%)] py-4 font-mono text-sm tabular-nums"
      >
        {codes.backupCodes.map((code) => (
          <li key={code} className="select-all">
            {code}
          </li>
        ))}
      </ul>
      <div>
        <div className="flex flex-wrap gap-3">
          <Button type="button" variant="outline" onPress={() => void copyCodes()}>
            Copy codes
          </Button>
          <Button type="button" variant="outline" onPress={downloadCodes}>
            Download codes
          </Button>
        </div>
        <ResultLine tone={answer?.tone} className="block not-empty:mt-2">
          {answer?.text}
        </ResultLine>
      </div>
      <div className="flex w-full flex-col items-start gap-3">
        <Button
          type="button"
          isPending={saving || saved}
          working={words[kind].saving}
          className="in-data-[slot=card]:w-full"
          onPress={onSaved}
        >
          I&apos;ve saved these codes
        </Button>
        <RequestError
          {...writeFailure(error, (err) => savedErrorMessage(err, kind))}
          className="w-full"
        />
        {children}
      </div>
    </div>
  );
}
