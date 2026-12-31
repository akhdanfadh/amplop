import { useRef, type ReactElement } from "react";
import type { PasswordProof } from "@/api/generated/model";
import type { ApiError } from "@/api/transport";
import type { FormMutation } from "@/components/form/request";
import { PasswordForm } from "@/features/identity/password-proof/form";
import { useStepFocus } from "./use-step-focus";

/**
 * PasswordStep asks for the account's password before something secret
 * shows, e.g. the setup's QR code: a session cookie alone must not reveal
 * it. lead says why, as the field's description, so a screen reader reads
 * it with the field that takes focus. later says that the page showed
 * something before it (useStepFocus). The other props are as PasswordForm
 * takes them.
 */
export function PasswordStep<TData>({
  email,
  label,
  notice,
  lead,
  later,
  mutation,
  onDone,
  onRefused,
}: {
  email: string;
  label: string;
  notice?: string | undefined;
  lead: string;
  later: boolean;
  mutation: FormMutation<TData, { data: PasswordProof }>;
  onDone: (data: TData) => void;
  onRefused?: (err: ApiError) => void;
}): ReactElement {
  const fieldsRef = useRef<HTMLDivElement>(null);

  // The password is what the step wants, so typing it works at once.
  useStepFocus(() => fieldsRef.current?.querySelector("input"), { later });

  return (
    <PasswordForm
      email={email}
      label={label}
      fieldLabel="Password"
      lead={lead}
      notice={notice}
      button="Continue"
      working="Checking..."
      fieldsRef={fieldsRef}
      mutation={mutation}
      variables={(currentPassword) => ({ data: { currentPassword } })}
      onDone={onDone}
      onRefused={onRefused}
    />
  );
}
