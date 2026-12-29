import { useRef, useState, type ReactElement, type ReactNode } from "react";
import type { ProblemType, WaitingBackupCodes } from "@/api/generated/model";
import { faultReference } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import { LeaveWarning } from "@/components/leave-warning";
import type { NoticeTone } from "@/components/notice-box";
import { RequestError } from "@/components/request-error";
import { ResultLine } from "@/components/result-line";
import { Button } from "@/components/ui/button";
import { useStepFocus } from "./use-step-focus";
import { codesText, downloadingMessage, leaveText, savedErrorMessage, signOutText } from "./text";

const fileName = "amplop-backup-codes.txt";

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
 * request runs; error is its failure. Leaving while the step shows asks
 * first, and inDoubt says a press of the saved button may have made the codes
 * active, which the page can't tell. children follow the saved button, e.g.
 * Cancel setup.
 */
export function CodesStep({
  codes,
  kind,
  headingLevel,
  saving,
  error,
  inDoubt,
  onSaved,
  children,
}: {
  codes: WaitingBackupCodes;
  kind: "setup" | "replace";
  headingLevel: 2 | 3;
  saving: boolean;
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
      setAnswer({ tone: "success", text: codesText.copied });
    } catch {
      setAnswer({ tone: "problem", text: codesText.copyFailed });
    }
  }

  function downloadCodes(): void {
    const file = new Blob([codesText.fileHeader, codes.backupCodes.join("\n"), "\n"], {
      type: "text/plain;charset=utf-8",
    });
    const url = URL.createObjectURL(file);
    const link = document.createElement("a");
    link.href = url;
    link.download = fileName;
    link.click();
    // Leave time for the browser to start reading the download.
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    // Not a success: whether the file is kept is the browser's to say.
    setAnswer({ tone: "neutral", text: downloadingMessage(fileName) });
  }

  return (
    <div className="flex w-full flex-col items-start gap-4" aria-busy={saving}>
      <LeaveWarning
        active
        text={leaveText(kind, inDoubt, codes.expiresAt)}
        signOutText={signOutText(kind, inDoubt)}
        // The codes work only once a signed-in Finish makes them active.
        // Once the session is gone a setup's codes are no use, since the next
        // session starts a new setup, and a replacement's old codes still
        // work (the API's Finish operations). After a press whose answer was
        // lost they may be active, but the member has said they saved them.
        onSessionEnd="leave"
      />
      <Heading ref={headingRef} tabIndex={-1} className="font-medium">
        {kind === "setup" ? codesText.setupHeading : codesText.replaceHeading}
      </Heading>
      {/* A replacement sits under the section that already says what a code
          is for. */}
      <p className="text-sm text-muted-foreground">
        {kind === "setup" ? codesText.setupLead : codesText.replaceLead}
      </p>
      <ul
        aria-label={codesText.list}
        className="grid w-full max-w-md grid-cols-2 gap-x-6 gap-y-2 rounded-md border bg-muted/50 p-4 font-mono text-sm tabular-nums"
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
            {codesText.copy}
          </Button>
          <Button type="button" variant="outline" onPress={downloadCodes}>
            {codesText.download}
          </Button>
        </div>
        <ResultLine tone={answer?.tone} className="block not-empty:mt-2">
          {answer?.text}
        </ResultLine>
      </div>
      <div className="flex w-full flex-col items-start gap-3">
        <Button
          type="button"
          isPending={saving}
          working={kind === "setup" ? codesText.turningOn : codesText.replacing}
          className="in-data-[slot=card]:w-full"
          onPress={onSaved}
        >
          {codesText.saved}
        </Button>
        {error && (
          <RequestError
            errors={[{ message: savedErrorMessage(error, kind) }]}
            requestId={faultReference(error)}
            className="w-full"
          />
        )}
        {children}
      </div>
    </div>
  );
}
