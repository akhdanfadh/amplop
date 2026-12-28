import { useEffect, useRef, useState, type ReactElement } from "react";
import { revalidateLogic, useSelector } from "@tanstack/react-form";
import { useQueryClient } from "@tanstack/react-query";
import { useCreateSessionWithCode } from "@/api/generated/amplop";
import { uncertainOutcome } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import { cn } from "@/lib/cn";
import { useAppForm } from "@/components/form/app-form";
import { useFormRequest } from "@/components/form/request";
import { smallTargetClass } from "@/components/link-style";
import { RequestError } from "@/components/request-error";
import { Button } from "@/components/ui/button";
import { FieldGroup } from "@/components/ui/field";
import { useMounted } from "@/hooks/use-mounted";
import { clearAccountData } from "@/api/account-data";
import { signedInAs } from "./look-up";
import { challengeEnded, sessionMessage } from "./session-error";
import { codeFormats, codePaste, codeSchema, type CodeKind } from "./code-schema";

const codeFields = ["code"] as const;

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
  const fieldsRef = useRef<HTMLDivElement>(null);
  const mounted = useMounted();
  const [kind, setKind] = useState<CodeKind>("authenticator");
  const format = codeFormats[kind];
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
    validationLogic: revalidateLogic(),
    validators: { onDynamic: request.check(schema) },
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
    listeners: {
      onChange: () => create.reset(),
    },
  });
  // The mutation has failed while the look still runs: its failure waits.
  const submitting = useSelector(form.store, (state) => state.isSubmitting);
  const summary = submitting ? [] : request.summary(sessionMessage);

  // The code goes in the field: on arrival, a step the member is in the
  // middle of, so typing the code at once works, and after a switch to the
  // other kind. This effect runs after the page's title takes focus.
  useEffect(() => {
    fieldsRef.current?.querySelector("input")?.focus();
  }, [kind]);

  function changeKind(): void {
    create.reset();
    form.reset();
    setKind(kind === "authenticator" ? "backup" : "authenticator");
  }

  return (
    <form.AppForm>
      <form.Form label="Verify sign-in">
        <FieldGroup ref={fieldsRef}>
          {/* A new kind is a new field, with nothing typed for the old one. */}
          <form.AppField key={kind} name="code">
            {(field) => (
              <field.CodeField
                label={format.label}
                description="Enter the current code from your authenticator app, or an unused backup code."
                length={format.length}
                pattern={format.pattern}
                inputMode={format.inputMode}
                paste={codePaste}
                labelAction={
                  <Button
                    type="button"
                    variant="link"
                    className={cn(smallTargetClass, "p-0 font-normal whitespace-normal")}
                    isDisabled={submitting}
                    onPress={changeKind}
                  >
                    {kind === "authenticator" ? "Use a backup code" : "Use authenticator app"}
                  </Button>
                }
              />
            )}
          </form.AppField>
        </FieldGroup>

        <form.SubmitButton working="Verifying...">Verify and sign in</form.SubmitButton>

        <RequestError errors={summary} requestId={request.reference} />
        <Button
          type="button"
          variant="outline"
          className="whitespace-normal"
          isDisabled={submitting}
          onPress={onRestart}
        >
          Start sign-in again
        </Button>
      </form.Form>
    </form.AppForm>
  );
}
