import { useLayoutEffect, useRef, useState, type ReactElement, type ReactNode } from "react";
import type { Failure } from "@/api/problem";
import { RequestError } from "@/components/request-error";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { arriveAt } from "@/lib/focus-home";

/**
 * What a ConfirmDialog asks: the question and its description, action for the
 * confirming button and working for its label while pending. tone
 * "destructive" colours that button for a change that takes something away.
 * cancel names the button that keeps things as they are, "Cancel" when left
 * out. details follow the description, e.g. a list of what else the change
 * takes. failure is why the change failed, shown inside, where pressing again
 * retries. onConfirm starts the change.
 */
export type Question = {
  title: ReactNode;
  description: string;
  action: string;
  working: string;
  tone?: "default" | "destructive";
  cancel?: string;
  details?: ReactNode;
  failure?: Failure;
  onConfirm: () => void;
};

/**
 * ConfirmDialog asks question before a change, then holds it until the server
 * answers (DESIGN.md "Feedback"); without a question it is closed, and a press
 * while it fades starts nothing. onClose is Cancel or Escape. The caller takes
 * question away on either, and once the change is saved or its failure is said
 * elsewhere. While pending, Cancel and Escape wait. The change can also start by
 * itself, with focus on Cancel: focus then goes to the confirming button, which
 * says what runs.
 */
export function ConfirmDialog({
  question,
  pending,
  onClose,
}: {
  question: Question | undefined;
  pending: boolean;
  onClose: () => void;
}): ReactElement | null {
  // The last question, so its words stay while the dialog fades out. Set
  // during render, React's way to keep what an earlier render saw
  // (react.dev, "Storing information from previous renders").
  const [last, setLast] = useState(question);
  if (question && question !== last) setLast(question);
  const shown = question ?? last;

  const action = useRef<HTMLButtonElement>(null);
  const runs = pending && question !== undefined;
  // Cancel is disabled then, and would leave focus nowhere. After the member's
  // own press the button has focus already, and this does nothing. arriveAt, not
  // giveFocus: a toast over the dialog can still be in use.
  useLayoutEffect(() => {
    if (runs) arriveAt(action.current);
  }, [runs]);
  if (!shown) return null;

  return (
    <AlertDialog
      isOpen={question !== undefined}
      // A change already sent can't be called back, so the dialog stays
      // until its answer says what happened.
      isKeyboardDismissDisabled={pending}
      onOpenChange={(open) => {
        if (!open && !pending) onClose();
      }}
    >
      <AlertDialogHeader>
        <AlertDialogTitle className="wrap-anywhere">{shown.title}</AlertDialogTitle>
        {/* It can name what it acts on, e.g. a label, which wraps. */}
        <AlertDialogDescription className="wrap-anywhere">
          {shown.description}
        </AlertDialogDescription>
      </AlertDialogHeader>
      {shown.details}
      {shown.failure && <RequestError {...shown.failure} />}
      {/* Side by side, a short Cancel keeps its height beside an action
          whose long label wraps. */}
      <AlertDialogFooter className="sm:items-center">
        <AlertDialogCancel isDisabled={pending}>{shown.cancel ?? "Cancel"}</AlertDialogCancel>
        <AlertDialogAction
          ref={action}
          type="button"
          closes="by-caller"
          variant={shown.tone ?? "default"}
          // Its label can name what it acts on, e.g. a long account name,
          // which breaks rather than leave the dialog: a button keeps its
          // width by default.
          className="min-w-0 shrink wrap-anywhere"
          isPending={pending}
          working={shown.working}
          // Not the shown question's: fading, that is the last one, which the
          // caller has dropped.
          onPress={() => question?.onConfirm()}
        >
          {shown.action}
        </AlertDialogAction>
      </AlertDialogFooter>
    </AlertDialog>
  );
}
