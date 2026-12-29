import * as React from "react";
import { cn } from "@/lib/cn";
import { closesOnOutsidePress } from "@/lib/quick-repeat";
import {
  Dialog,
  DialogTrigger,
  Heading,
  Modal,
  ModalOverlay,
  OverlayTriggerStateContext,
  Text,
  type DialogTriggerProps,
  type ModalOverlayProps,
} from "react-aria-components";

import { Button, type ButtonProps } from "@/components/ui/button";

/**
 * AlertDialogTrigger opens the AlertDialog among its children when the
 * Button among them is pressed, and returns focus to that button on close.
 */
function AlertDialogTrigger(props: DialogTriggerProps) {
  return <DialogTrigger {...props} />;
}

/**
 * AlertDialog is a confirmation over a dimmed page. Control it with isOpen
 * and onOpenChange, or place it in an AlertDialogTrigger. Escape cancels; a
 * press outside does not. On close, focus returns to where it was before.
 *
 * DESIGN: ours differs from shadcn's: one AlertDialog holds the overlay
 * and the dialog, where shadcn's puts an AlertDialogContent inside it;
 * AlertDialogDescription is React Aria's description slot, so the dialog
 * is described by it; there is no AlertDialogMedia, shadcn's place for an
 * icon; Cancel takes focus as the dialog opens; the pointer can press
 * nothing in it until it has shown for a moment (Unread); AlertDialogAction
 * can leave closing to its caller (closes); and one that isDismissable stays
 * open after a double click on its button (closesOnOutsidePress).
 */
function AlertDialog({
  className,
  children,
  isDismissable = false,
  ...props
}: Omit<ModalOverlayProps, "className" | "children"> & {
  className?: string;
  children: React.ReactNode;
}) {
  return (
    <ModalOverlay
      data-slot="alert-dialog-overlay"
      isDismissable={isDismissable}
      shouldCloseOnInteractOutside={closesOnOutsidePress}
      // A tall dialog scrolls here; past the end the page behind stays still,
      // as React Aria's iOS scroll lock would have it: the
      // Content-Security-Policy blocks the <style> that lock adds.
      // transition-none: as in DialogOverlay, and for its reason.
      className="fixed inset-0 isolate z-50 flex overflow-y-auto overscroll-contain bg-scrim p-4 transition-none duration-250 ease-standard data-entering:animate-in data-entering:fade-in-0 data-exiting:animate-out data-exiting:fade-out-0"
      {...props}
    >
      <Modal
        data-slot="alert-dialog-content"
        className={cn(
          // transition-none: as on the overlay.
          "m-auto w-full max-w-sm rounded-2xl bg-popover text-popover-foreground shadow-dialog ring-1 ring-border transition-none duration-250 ease-standard outline-none data-entering:animate-in data-entering:fade-in-0 data-entering:zoom-in-95 data-exiting:animate-out data-exiting:fade-out-0 data-exiting:zoom-out-95",
          className,
        )}
      >
        <Dialog
          data-slot="alert-dialog"
          role="alertdialog"
          className="flex flex-col gap-6 p-6 outline-none"
        >
          <Unread>{children}</Unread>
        </Dialog>
      </Modal>
    </ModalOverlay>
  );
}

/**
 * How long a dialog takes no press once it shows, amplop's own choice, in
 * milliseconds: nobody has read its question before.
 */
export const unreadMs = 500;

/**
 * Unread keeps the pointer from children until the dialog around them has
 * shown for unreadMs, so a press aimed at what it came up over, e.g. an
 * impatient second one on a slow phone, answers nothing. dropQuickRepeats
 * alone would let through a second press that lands farther off or comes
 * later. The keyboard is not held: Cancel has focus, so a second Enter only
 * cancels.
 *
 * DESIGN: by CSS first, not only by ignoring the press, so a browser test's
 * click waits for the button by itself. One opened again while it still
 * closes is not held anew: its question has been read.
 */
function Unread({ children }: { children: React.ReactNode }) {
  // The time, by the page's clock, from which a press counts.
  const [takesFrom, setTakesFrom] = React.useState(Infinity);

  React.useEffect(() => {
    // From the frame that draws it: a busy page can have the dialog long
    // before it shows it. Nothing to stop when the dialog closes sooner: React
    // ignores a state set after that
    // (https://github.com/reactwg/react-18/discussions/82).
    requestAnimationFrame(() => setTimeout(() => setTakesFrom(performance.now()), unreadMs));
  }, []);

  return (
    <div
      className={cn("contents", takesFrom === Infinity && "pointer-events-none")}
      // NOTE: after a page was too busy to answer, Chromium can run the timer
      // above before it hands over a tap made earlier, so the tap's own time
      // counts too.
      onPointerDownCapture={(event) => {
        if (event.timeStamp < takesFrom) event.stopPropagation();
      }}
    >
      {children}
    </div>
  );
}

function AlertDialogHeader({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="alert-dialog-header"
      className={cn("flex flex-col gap-2", className)}
      {...props}
    />
  );
}

function AlertDialogFooter({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="alert-dialog-footer"
      className={cn("flex flex-col-reverse gap-2 sm:flex-row sm:justify-end", className)}
      {...props}
    />
  );
}

/**
 * AlertDialogTitle names the dialog; React Aria points the dialog's
 * aria-labelledby at it.
 */
function AlertDialogTitle({
  className,
  ...props
}: Omit<React.ComponentProps<typeof Heading>, "slot">) {
  return (
    <Heading
      slot="title"
      data-slot="alert-dialog-title"
      className={cn("text-lg font-semibold", className)}
      {...props}
    />
  );
}

/**
 * AlertDialogDescription states the consequence; React Aria points the
 * dialog's aria-describedby at it, so it is read when the dialog opens.
 */
function AlertDialogDescription({
  className,
  ...props
}: Omit<React.ComponentProps<typeof Text>, "slot">) {
  return (
    <Text
      slot="description"
      elementType="p"
      data-slot="alert-dialog-description"
      className={cn("text-sm text-muted-foreground", className)}
      {...props}
    />
  );
}

/**
 * AlertDialogAction is the confirming button; it closes the dialog after
 * onPress, or, with closes "by-caller", leaves that to the caller, e.g. once
 * the change it confirms is saved.
 */
function AlertDialogAction({
  className,
  onPress,
  closes = "on-press",
  ...props
}: ButtonProps & { closes?: "on-press" | "by-caller" }) {
  const dialog = React.use(OverlayTriggerStateContext);
  return (
    <Button
      data-slot="alert-dialog-action"
      className={className}
      onPress={(event) => {
        onPress?.(event);
        if (closes === "on-press") dialog?.close();
      }}
      {...props}
    />
  );
}

/**
 * AlertDialogCancel is the safe choice; it closes the dialog and takes focus
 * when the dialog opens.
 */
function AlertDialogCancel({ className, variant = "outline", ...props }: ButtonProps) {
  return (
    <Button
      slot="close"
      // oxlint-disable-next-line jsx-a11y/no-autofocus -- the WAI-ARIA alert dialog pattern focuses the least destructive action when the dialog opens; the dialog itself asks for it.
      autoFocus
      data-slot="alert-dialog-cancel"
      className={className}
      variant={variant}
      {...props}
    />
  );
}

export {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
};
