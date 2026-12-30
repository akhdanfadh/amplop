import { useState, type ReactElement } from "react";
import { useSelector } from "@tanstack/react-form";
import { useQueryClient } from "@tanstack/react-query";
import { useCreateSessionWithCode } from "@/api/generated/amplop";
import type { ProblemType } from "@/api/generated/model";
import { failureMessage, uncertainOutcome } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import { useAppForm } from "@/components/form/app-form";
import { useFormRequest } from "@/components/form/request";
import { RequestError } from "@/components/request-error";
import { Button } from "@/components/ui/button";
import { useMounted } from "@/hooks/use-mounted";
import { clearAccountData } from "@/api/account-data";
import { EitherCodeField } from "./either-code-field";
import { signedInAs } from "./look-up";
import { codeSchema, type CodeKind } from "./code-schema";
import { signInUncertain } from "./text";

const forbidden = 403;
const challengeInvalidType: ProblemType = "/api/v0/problems/sign-in-challenge-invalid";
const codeFields = ["code"] as const;

/**
 * Which code to enter for each kind: at sign-in someone may meet one for the
 * first time.
 */
const codeHints: Record<CodeKind, string> = {
  authenticator: "Enter the code from your authenticator app.",
  backup: "Enter a backup code you haven't used yet.",
};

/**
 * CodeForm finishes a sign-in with the code from the member's authenticator
 * app, or a backup code. address is the account's, as typed. onDone opens the
 * next page once the session is made and returns once it shows; the form waits
 * until then. onEnded reports a refusal that ends the sign-in attempt, after
 * which only starting again can continue; onRestart goes back to the password
 * step. The challenge stays in its HttpOnly cookie; this form only submits the
 * proof.
 */
export function CodeForm({
  address,
  onDone,
  onEnded,
  onRestart,
}: {
  address: string;
  onDone: () => Promise<void>;
  onEnded: (err: ApiError) => void;
  onRestart: () => void;
}): ReactElement {
  const queryClient = useQueryClient();
  const mounted = useMounted();
  const [kind, setKind] = useState<CodeKind>("authenticator");
  const schema = codeSchema(kind);
  const create = useCreateSessionWithCode({
    mutation: {
      gcTime: 0,
      // Cookie changes still require cleanup if the page closes mid-request.
      onSuccess: () => clearAccountData(queryClient),
      onError: (err) => {
        // A refusal changes no session.
        if (uncertainOutcome(err)) clearAccountData(queryClient);
      },
    },
  });
  const request = useFormRequest(create, codeFields);
  const form = useAppForm({
    defaultValues: { code: "" },
    ...request.options(schema),
    onSubmit: async ({ value, formApi }) => {
      // Still submitting until the next page shows, so the button says so. The
      // form is there after that only when the browser holds no session.
      const enter = async () => {
        await onDone();
        create.reset();
        formApi.reset();
      };
      const sent = await request.send(formApi, value, { data: schema.parse(value) });
      if (sent.outcome === "refused" && uncertainOutcome(sent.error)) {
        if (!(await signedInAs(address)) || !mounted()) return;
        await enter();
        return;
      }
      if (sent.outcome === "done") {
        await enter();
        return;
      }
      // No code can finish an ended attempt: the page ends, and the code
      // typed has no further use.
      if (sent.outcome === "refused" && challengeEnded(sent.error)) {
        formApi.reset();
        onEnded(sent.error);
      }
    },
  });
  // The mutation has failed while the look still runs: its failure waits.
  const submitting = useSelector(form.store, (state) => state.isSubmitting);
  const summary = submitting ? [] : request.summary((err) => failureMessage(err, signInUncertain));

  function changeKind(next: CodeKind): void {
    create.reset();
    form.reset();
    setKind(next);
  }

  return (
    <form.AppForm>
      <form.Form label="Verify sign-in">
        <form.AppField key={kind} name="code">
          {() => (
            <EitherCodeField kind={kind} description={codeHints[kind]} onSwitch={changeKind} />
          )}
        </form.AppField>

        <form.SubmitButton working="Verifying...">Verify and sign in</form.SubmitButton>

        <RequestError errors={summary} requestId={request.reference} />
        <Button type="button" variant="outline" isDisabled={submitting} onPress={onRestart}>
          Start sign-in again
        </Button>
      </form.Form>
    </form.AppForm>
  );
}

/**
 * challengeEnded reports whether err from the code step ends the sign-in
 * attempt, so that only starting again can continue: the challenge is no
 * longer valid, or a 403.
 */
function challengeEnded(err: ApiError): boolean {
  // The type is an expired or used challenge, and needs no status beside it:
  // only this step's 401 has it. A 403 is mostly an account deactivated after
  // its password was accepted, but a refused request source is one too;
  // starting again is the way on from any of them.
  return err.problem?.type === challengeInvalidType || err.status === forbidden;
}
