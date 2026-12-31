import {
  useEffect,
  useEffectEvent,
  useRef,
  useState,
  type ReactElement,
  type ReactNode,
} from "react";
import { useKeptSignedOut } from "@/api/session-end";
import type { ApiError } from "@/api/transport";
import type { FormMutation } from "@/components/form/request";
import { Button } from "@/components/ui/button";
import { Dialog, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { useAndroidBack } from "@/hooks/use-android-back";
import { PasswordForm } from "./form";

/**
 * What a PasswordDialog asks before a write that needs the account's password:
 * title over the dialog, label to name its form, since the title can be an
 * element, and text to say what the write does; a blank line in text starts a
 * paragraph. reason ends the sentence under the field's name: "Enter the
 * password you sign in with, since this lets members back in.", here "this
 * lets members back in". button names the write and working what it does while
 * it sends. message words a failure, which stays in the dialog, and can name
 * whom it is about. variables makes the write's variables of the password, and
 * onDone gets its answer.
 */
export type PasswordQuestion<TData, TVariables> = {
  title: ReactNode;
  label: string;
  text: string;
  reason: string;
  button: string;
  working: string;
  message: (err: ApiError) => string;
  variables: (currentPassword: string) => TVariables;
  onDone: (data: TData) => void;
};

/**
 * What PasswordDialog and its content both take.
 */
type Common<TData, TVariables> = {
  email: string;
  mutation: FormMutation<TData, TVariables> & { isPending: boolean };
  onClose: () => void;
};

/**
 * PasswordDialog asks question over the page and sends mutation with the
 * password of the account with email; without a question it is closed, and
 * while it fades it shows no new error and sends nothing. onClose runs on
 * Cancel, Escape, and Android's Back, which send nothing and wait while it
 * sends, and when a session ends while the page is kept (useKeptSignedOut).
 * The caller takes question away on onClose and onDone: the dialog never
 * closes itself. A failure shows in the dialog, and its button sends the
 * password again. Closing resets mutation, once the dialog has left the page or
 * opens again. The caller gives mutation a gcTime of 0, or the password stays
 * in memory even so.
 */
export function PasswordDialog<TData, TVariables>({
  question,
  ...common
}: Common<TData, TVariables> & {
  question: PasswordQuestion<TData, TVariables> | undefined;
}): ReactElement | null {
  const { mutation, onClose } = common;
  // The last question, so its words stay while the dialog fades out. Set
  // during render, React's way to keep what an earlier render saw
  // (react.dev, "Storing information from previous renders").
  const [last, setLast] = useState(question);
  if (question && question !== last) setLast(question);
  const asked = question ?? last;

  const asks = question !== undefined;
  // Counts openings: one that comes while the last still fades starts empty too.
  const [opening, setOpening] = useState({ asks, count: 0 });
  if (asks !== opening.asks) setOpening({ asks, count: opening.count + (asks ? 1 : 0) });
  const sending = mutation.isPending;
  // A page kept signed out says so in a banner, which must not lie under the
  // dialog. A send on its way first gets its own answer.
  const signedOut = useKeptSignedOut();
  const shown = asks && (!signedOut || sending);
  const close = useEffectEvent(() => onClose());
  useEffect(() => {
    if (asks && !shown) close();
  }, [asks, shown]);
  useAndroidBack(shown, () => {
    if (!sending) onClose();
  });
  if (!asked) return null;

  return (
    <Dialog
      isOpen={shown}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      isKeyboardDismissDisabled={sending}
    >
      {/* Keyed by opening, so each starts empty, also one that comes while
          the last still fades. */}
      <Ask key={opening.count} {...common} question={asked} isClosing={!shown} />
    </Dialog>
  );
}

/**
 * Ask is PasswordDialog's content, asking question; isClosing while it fades.
 */
function Ask<TData, TVariables>({
  question,
  isClosing,
  email,
  mutation,
  onClose,
}: Common<TData, TVariables> & {
  question: PasswordQuestion<TData, TVariables>;
  isClosing: boolean;
}): ReactElement {
  const ref = useRef<HTMLDivElement>(null);
  const { reset, isPending } = mutation;
  // The mutation holds the password it sent.
  const closed = useEffectEvent(() => reset());

  useEffect(() => {
    ref.current?.querySelector<HTMLInputElement>("input[type=password]")?.focus();
    return () => closed();
  }, []);

  return (
    <div
      className="contents"
      // A fading dialog keeps focus and takes presses, and must send nothing.
      // Not inert: that drops focus, which goes back to the button behind at
      // once, where Enter opens the dialog again with the password still in it.
      onSubmitCapture={(event) => {
        if (!isClosing) return;
        event.preventDefault();
        event.stopPropagation();
      }}
    >
      <DialogHeader>
        <DialogTitle className="wrap-anywhere">{question.title}</DialogTitle>
      </DialogHeader>
      <PasswordForm
        email={email}
        label={question.label}
        // "amplop", since the page behind can have another password, e.g. a mail
        // server's.
        fieldLabel="Your amplop password"
        lead={`Enter the password you sign in with, since ${question.reason}.`}
        notice={question.text}
        button={question.button}
        working={question.working}
        fieldsRef={ref}
        beside={
          <Button type="button" variant="outline" isDisabled={isPending} onPress={onClose}>
            Cancel
          </Button>
        }
        // A closing dialog must not show what its caller now says elsewhere.
        mutation={isClosing ? { ...mutation, error: null } : mutation}
        variables={question.variables}
        message={question.message}
        onDone={question.onDone}
      />
    </div>
  );
}
