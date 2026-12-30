import { useRef, useState, type ReactElement } from "react";
import { useQueryClient } from "@tanstack/react-query";
import {
  getGetCurrentSessionQueryKey,
  getGetTOTPStatusQueryKey,
  useDisableTOTP,
  useFinishTOTPBackupCodeReplacement,
  useGetTOTPStatus,
  useReplaceTOTPBackupCodes,
} from "@/api/generated/amplop";
import type { CurrentSession, TotpStatus, WaitingBackupCodes } from "@/api/generated/model";
import { uncertainOutcome, userMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import { useAppForm } from "@/components/form/app-form";
import { useFormRequest } from "@/components/form/request";
import { RequestError } from "@/components/request-error";
import { ResultLine } from "@/components/result-line";
import { Button } from "@/components/ui/button";
import type { CodeKind } from "@/features/identity/auth/code-schema";
import { EitherCodeField } from "@/features/identity/auth/either-code-field";
import { SettingsSection } from "@/components/settings-page";
import { CodeStep } from "./code-step";
import { CodesStep, notWaitingType } from "./codes-step";
import { useShowStatus } from "./show-status";
import { ReplacementCodeSchema, turnOffSchema } from "./schema";
import { checkingStatus, codesLeft } from "./text";

const conflict = 409;
const forbidden = 403;
const codeFields = ["code"] as const;

// Each names a button and the form it opens.

const replaceName = "Replace backup codes";
const turnOffName = "Turn off two-factor authentication";

/**
 * The title of the section for turning it off, which an administrator sees too,
 * with why they can't.
 */
const turnOffTitle = "Turn off";

/**
 * Which of the page's sections is open; one at a time is.
 */
export type OpenSection = "none" | "backup" | "turnOff";

/**
 * What the backup codes section shows: the count, the form for a fresh
 * code, or the new codes.
 */
type Replacing = "idle" | "code" | "codes";

/**
 * BackupCodesSection shows how many backup codes are left and replaces
 * them: a fresh authenticator code makes a new set, which waits, while the
 * old one still works, until "I've saved these codes". The new codes show
 * only in that answer; leaving them unsaved means making another set.
 * status is the read status, and onStale asks for it again; open says
 * which section is open, onOpen opens or closes this one. Once the new set is
 * active it says so, until a section opens.
 */
export function BackupCodesSection({
  status,
  open,
  onOpen,
  onStale,
}: {
  status: TotpStatus;
  open: OpenSection;
  onOpen: (open: OpenSection) => void;
  onStale: () => void;
}): ReactElement {
  const client = useQueryClient();
  const showStatus = useShowStatus();
  const openerRef = useRef<HTMLButtonElement>(null);
  const [replacing, setReplacing] = useState<Replacing>("idle");
  const [codes, setCodes] = useState<WaitingBackupCodes>();
  const [replaced, setReplaced] = useState(false);
  // Set while rendering, as React's "Adjusting some state when a prop changes"
  // does.
  if (replaced && open !== "none") setReplaced(false);
  const replace = useReplaceTOTPBackupCodes({ mutation: { gcTime: 0 } });
  const finish = useFinishTOTPBackupCodeReplacement({
    mutation: {
      gcTime: 0,
      // Here, not on mutate(): the member may leave while it runs, and the
      // status they then see must not still speak of codes that wait. Read
      // again, not written from the answer: by then the status may be newer
      // than it, or another member's. cancelRefetch cancels a read from before
      // the finish, whose answer would be the old one.
      onSuccess: () =>
        void client.invalidateQueries(
          { queryKey: getGetTOTPStatusQueryKey() },
          { cancelRefetch: true },
        ),
      onError: recheck,
    },
  });
  // The page says which section is open; this one's step counts only then.
  const step = open === "backup" ? replacing : "idle";

  function go(next: Replacing): void {
    setReplacing(next);
    onOpen(next === "idle" ? "none" : "backup");
  }

  function close(): void {
    go("idle");
    setCodes(undefined);
    replace.reset();
    finish.reset();
  }

  function recheck(err: ApiError): void {
    if (err.status === conflict || uncertainOutcome(err)) onStale();
  }

  function showCodes(next: WaitingBackupCodes): void {
    // An earlier set's failure says nothing about these.
    finish.reset();
    setCodes(next);
    go("codes");
    void showStatus({ ...status, backupCodesWaiting: true });
  }

  return (
    <SettingsSection
      title="Backup codes"
      about="Each one signs you in once if you lose your authenticator."
      layout={step === "idle" ? "columns" : "stacked"}
      home={() => openerRef.current}
    >
      {step === "idle" && (
        <>
          <p className="text-muted-foreground">{codesLeft(status)}</p>
          <Button
            ref={openerRef}
            type="button"
            variant="outline"
            isDisabled={open === "turnOff"}
            onPress={() => go("code")}
          >
            {replaceName}
          </Button>
        </>
      )}
      {step === "code" && (
        <>
          <p className="text-sm text-muted-foreground">
            Enter a fresh code from your authenticator app; a backup code can&apos;t do this. Any
            old codes you have left keep working until you&apos;ve saved the new ones.
          </p>
          <CodeStep
            label={replaceName}
            action="Continue"
            working="Checking..."
            schema={ReplacementCodeSchema}
            mutation={replace}
            focusOnShow
            onDone={(result) => showCodes(result.data)}
            onRefused={recheck}
          >
            <Button type="button" variant="outline" isDisabled={replace.isPending} onPress={close}>
              Keep the current codes
            </Button>
          </CodeStep>
        </>
      )}
      {step === "codes" && codes && (
        <CodesStep
          kind="replace"
          // Under this section's heading.
          headingLevel={3}
          codes={codes}
          saving={finish.isPending}
          error={finish.error}
          // In doubt after a refusal too: it may follow a press whose answer
          // was lost. No status read is used to end it: codes that no longer
          // wait may be active, or gone, e.g. replaced from another tab, and
          // while they still wait the careful question is true too.
          inDoubt={finish.isPending || finish.isError}
          onSaved={() => {
            finish.mutate(
              { data: { token: codes.token } },
              {
                onSuccess: (result) => {
                  // Before that read answers, or the section would show the
                  // old count until then. Not with showStatus, which would
                  // cancel that read too: the hook has just cancelled any from
                  // before the finish.
                  client.setQueryData(getGetTOTPStatusQueryKey(), result);
                  close();
                  setReplaced(true);
                },
                onError: (err) => {
                  // Another tab made new codes, which replaced this token.
                  if (err.status === conflict && err.problem?.type === notWaitingType) {
                    setCodes(undefined);
                    go("idle");
                  }
                },
              },
            );
          }}
        />
      )}
      <ResultLine>
        {replaced && "New backup codes are active. The old ones no longer work."}
      </ResultLine>
    </SettingsSection>
  );
}

/**
 * TurnOffSection turns two-factor authentication off with a code, which
 * confirms it: no dialog asks again (DESIGN.md "Feedback"). Once off, the
 * status the answer holds takes the page back to Security. An administrator
 * sees a line in its place. That is the app's choice alone: the server refuses
 * them nothing, and this branch goes with #293's second part. open and onOpen
 * are as for [BackupCodesSection].
 */
export function TurnOffSection({
  role,
  open,
  onOpen,
}: {
  role: CurrentSession["role"];
  open: OpenSection;
  onOpen: (open: OpenSection) => void;
}): ReactElement {
  const client = useQueryClient();
  const openerRef = useRef<HTMLButtonElement>(null);

  if (role !== "member")
    return (
      // Why it stays on, in place of what turning off does.
      <SettingsSection
        title={turnOffTitle}
        about="Administrators must keep two-factor authentication on."
      >
        {null}
      </SettingsSection>
    );

  return (
    <SettingsSection
      title={turnOffTitle}
      about="Removes your authenticator and every backup code; your browsers stay signed in."
      layout={open === "turnOff" ? "stacked" : "columns"}
      home={() => openerRef.current}
    >
      {open === "turnOff" ? (
        <TurnOffForm
          onClose={() => onOpen("none")}
          onRefused={(err) => {
            // The role may have changed since this page read the session;
            // the page reads it live.
            if (err.status === forbidden)
              void client.invalidateQueries({ queryKey: getGetCurrentSessionQueryKey() });
          }}
        />
      ) : (
        <Button
          ref={openerRef}
          type="button"
          variant="destructive"
          isDisabled={open === "backup"}
          onPress={() => onOpen("turnOff")}
        >
          {turnOffName}
        </Button>
      )}
    </SettingsSection>
  );
}

/**
 * TurnOffForm asks for an authenticator code, or a backup code, and turns
 * two-factor authentication off with it, putting the answer's status in the
 * cache. onRefused receives a failure the form shows.
 */
function TurnOffForm({
  onClose,
  onRefused,
}: {
  onClose: () => void;
  onRefused: (err: ApiError) => void;
}): ReactElement {
  const client = useQueryClient();
  const [kind, setKind] = useState<CodeKind>("authenticator");
  const schema = turnOffSchema(kind);
  const disable = useDisableTOTP({
    mutation: {
      gcTime: 0,
      // Here, not in onSubmit: the member may leave while it runs, and Security
      // must not go on saying that it is on. After a failure too: a lost answer
      // may have turned it off, and so may another tab before a refusal.
      // cancelRefetch as in BackupCodesSection.
      onSettled: () =>
        void client.invalidateQueries(
          { queryKey: getGetTOTPStatusQueryKey() },
          { cancelRefetch: true },
        ),
    },
  });
  const request = useFormRequest(disable, codeFields);
  const status = useGetTOTPStatus({ query: { networkMode: "always" } });
  const form = useAppForm({
    defaultValues: { code: "" },
    ...request.options(schema),
    onSubmit: async ({ value, formApi }) => {
      const sent = await request.send(formApi, value, { data: schema.parse(value) });
      if (sent.outcome === "done") {
        formApi.reset();
        // Before that read answers, so the page goes back to Security at once.
        client.setQueryData(getGetTOTPStatusQueryKey(), sent.data);
      }
      if (sent.outcome === "refused") onRefused(sent.error);
    },
  });

  function changeKind(next: CodeKind): void {
    disable.reset();
    form.reset();
    setKind(next);
  }

  return (
    <form.AppForm>
      <form.Form label={turnOffName} className="w-full max-w-sm">
        <p className="text-sm">Signing in will need only your password.</p>
        <form.AppField key={kind} name="code">
          {() => <EitherCodeField kind={kind} onSwitch={changeKind} />}
        </form.AppField>
        <div className="flex flex-wrap gap-3">
          <form.SubmitButton working="Turning off..." variant="destructive">
            {turnOffName}
          </form.SubmitButton>
          <Button type="button" variant="outline" isDisabled={disable.isPending} onPress={onClose}>
            Keep two-factor authentication
          </Button>
        </div>
        <RequestError errors={request.summary(message)} requestId={request.reference} />
      </form.Form>
    </form.AppForm>
  );

  // message words err. A lost answer makes the page reread the status, and
  // this form shows only while it reads on, so after the reread the answer
  // is known: still on. A failed reread leaves it unknown.
  function message(err: ApiError): string {
    if (!uncertainOutcome(err) || status.error) return userMessage(err);
    return status.isFetching
      ? checkingStatus
      : "Two-factor authentication is still on. Try again with a new code.";
  }
}
