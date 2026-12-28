import type { ReactElement, ReactNode } from "react";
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

/**
 * Failure is why a confirmed change failed: the message, and a request
 * reference for a fault.
 */
export type Failure = { message: string; requestId?: string };

/**
 * ConfirmDialog asks before a change, then holds it until the server answers
 * (DESIGN.md "Feedback"): action names the confirming button, working
 * its label while pending, and tone "destructive" colours it for a change
 * that takes something away. cancel names the button that keeps things as they
 * are, "Cancel" when left out. children follow the description, e.g. a list
 * of what else the change takes. onConfirm starts the change; the caller closes
 * the dialog through onOpenChange once it is saved, or on a failure it says
 * elsewhere; or it passes failure, shown inside, where pressing again retries.
 * While pending, Cancel and Escape wait.
 */
export function ConfirmDialog({
  isOpen,
  onOpenChange,
  title,
  description,
  action,
  working,
  tone = "default",
  cancel = "Cancel",
  pending,
  failure,
  onConfirm,
  children,
}: {
  isOpen: boolean;
  onOpenChange: (isOpen: boolean) => void;
  title: ReactNode;
  description: string;
  action: string;
  working: string;
  tone?: "default" | "destructive";
  cancel?: string;
  pending: boolean;
  failure: Failure | undefined;
  onConfirm: () => void;
  children?: ReactNode;
}): ReactElement {
  return (
    <AlertDialog
      isOpen={isOpen}
      // A change already sent can't be called back, so the dialog stays
      // until its answer says what happened.
      isKeyboardDismissDisabled={pending}
      onOpenChange={(open) => {
        if (!open && pending) return;
        onOpenChange(open);
      }}
    >
      <AlertDialogHeader>
        <AlertDialogTitle className="wrap-anywhere">{title}</AlertDialogTitle>
        {/* It can name what it acts on, e.g. a label, which wraps. */}
        <AlertDialogDescription className="wrap-anywhere">{description}</AlertDialogDescription>
      </AlertDialogHeader>
      {children}
      <RequestError
        errors={failure ? [{ message: failure.message }] : []}
        requestId={failure?.requestId}
      />
      {/* Side by side, a short Cancel keeps its height beside an action
          whose long label wraps. */}
      <AlertDialogFooter className="sm:items-center">
        <AlertDialogCancel isDisabled={pending}>{cancel}</AlertDialogCancel>
        <AlertDialogAction
          type="button"
          closes="by-caller"
          variant={tone}
          // Its label can name what it acts on, e.g. a long account name,
          // which breaks rather than leave the dialog: a button keeps its
          // width by default.
          className="min-w-0 shrink wrap-anywhere"
          isPending={pending}
          working={working}
          onPress={onConfirm}
        >
          {action}
        </AlertDialogAction>
      </AlertDialogFooter>
    </AlertDialog>
  );
}
