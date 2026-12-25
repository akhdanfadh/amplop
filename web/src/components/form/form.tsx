import {
  createContext,
  useContext,
  useEffect,
  useRef,
  useState,
  type ReactElement,
  type ReactNode,
  type Ref,
} from "react";
import { useSelector } from "@tanstack/react-form";
import { cn } from "@/lib/cn";
import { Button } from "@/components/ui/button";
import { Spinner } from "@/components/ui/spinner";
import { useFormContext } from "./form-context";

/**
 * The action of the submit button that started the current submit, e.g.
 * "test" for "Save and send test"; undefined for a form's only button.
 */
const SubmitAction = createContext<string | undefined>(undefined);

/**
 * Form is the current form's `<form>` element, named label for screen
 * readers. It submits through TanStack Form and ignores a submit while
 * one is sending. An Enter held down submits once: outside a text area,
 * where each repeat is a new line, its repeats do nothing. Focus stays in
 * a text field or a choice through a submit, e.g. where Enter sent it,
 * and from anything else moves to the button pressed, if one was, unless
 * the form's own onSubmit moves it; after each submit, it moves to the
 * first invalid field, if any, which also scrolls into the window. A
 * submit that throws shows the app's crash screen. A form with several
 * submit buttons passes the pressed one's action to onSubmit as its meta,
 * { action }: Enter in a field presses the first.
 */
export function Form({
  label,
  className,
  children,
}: {
  label: string;
  className?: string;
  children: ReactNode;
}): ReactElement {
  const form = useFormContext();
  const ref = useRef<HTMLFormElement>(null);
  const sending = useSelector(form.store, (state) => state.isSubmitting);
  // Counts finished submits; each moves focus once its errors render.
  const [finished, setFinished] = useState(0);
  const [crash, setCrash] = useState<{ error: unknown }>();
  const [action, setAction] = useState<string>();

  useEffect(() => {
    if (finished > 0 && ref.current) focusFirstInvalid(ref.current);
  }, [finished]);

  // A form catches the failures of its own request, so a submit that throws
  // is a fault in the code. Error boundaries see only what a render throws
  // (react.dev, "Catching rendering errors with an error boundary"), so the
  // error comes back through one.
  if (crash) throw crash.error;

  return (
    // oxlint-disable-next-line react/forbid-elements -- the form kit's own <form>.
    <form
      ref={ref}
      className={cn("flex flex-col gap-6", className)}
      // The form's own checks speak in the app's words, not the browser's.
      noValidate
      aria-label={label}
      aria-busy={sending}
      // On the way down to the field: React Aria's Button stops a repeat on
      // its way up, and lets the browser submit with it.
      onKeyDownCapture={(event) => {
        const { key, repeat, target } = event.nativeEvent;
        if (key === "Enter" && repeat && !(target instanceof HTMLTextAreaElement))
          event.preventDefault();
      }}
      onSubmit={(event) => {
        event.preventDefault();
        // Enter in a field submits even while the button is pending.
        if (form.state.isSubmitting) return;
        // Enter in a field submits with the form's first submit button
        // (HTML, "Implicit submission").
        const { submitter } = event.nativeEvent;
        const pressed = submitter instanceof HTMLElement ? submitter : null;
        const name = pressed?.dataset.action;
        setAction(name);
        // Enter submits from an input, and a text area keeps focus too, so
        // with focus elsewhere this is a press that moved none, e.g. a
        // script's click(). Focus follows it, as after any press: the submit
        // disables other buttons, a select's too, which would leave focus
        // nowhere until the answer, and takes a failure's link away, which
        // would send it to a home (useFocusHome), e.g. the page's title.
        if (!document.activeElement?.matches("input, textarea")) pressed?.focus();
        form.handleSubmit(name === undefined ? undefined : { action: name }).then(
          () => setFinished((count) => count + 1),
          (error: unknown) => setCrash({ error }),
        );
      }}
    >
      <SubmitAction value={action}>{children}</SubmitAction>
    </form>
  );
}

/**
 * focusFirstInvalid moves focus to form's first invalid field, which reads
 * its error with it, and scrolls the whole field, label to error, into the
 * window. Without one, it does nothing.
 */
function focusFirstInvalid(form: HTMLFormElement): void {
  const invalid = form.querySelector<HTMLElement>(
    '[aria-invalid="true"], [data-slot="select"][data-invalid]',
  );
  if (!invalid) return;

  focusTarget(invalid)?.focus();
  // Focus scrolls nothing when the field has it already, e.g. where Enter
  // sent the form, and otherwise may show the control without its label or
  // its error. React Aria marks the control itself with data-invalid too,
  // so the field's frame is looked for around it.
  invalid.parentElement?.closest('[data-invalid="true"]')?.scrollIntoView({ block: "nearest" });
}

/**
 * focusTarget returns the element that takes focus for invalid, the one an
 * invalid field is marked on.
 */
function focusTarget(invalid: HTMLElement): HTMLElement | null {
  // React Aria marks an invalid select on its box, not on the button that
  // takes focus.
  if (invalid.dataset.slot === "select")
    return invalid.querySelector<HTMLElement>('[data-slot="select-trigger"]');
  if (invalid.getAttribute("role") !== "radiogroup") return invalid;
  // A radio group is invalid as a whole, but takes no focus itself: its
  // checked radio does, as Tab would reach it, else its first.
  return (
    invalid.querySelector<HTMLElement>('input[type="radio"]:checked') ??
    invalid.querySelector<HTMLElement>('input[type="radio"]')
  );
}

/**
 * SubmitButton submits the current form: children name what it does, e.g.
 * "Sign in", and working what it is doing while the form sends, e.g.
 * "Signing in...". isDisabled also blocks it, e.g. while a test waits for
 * saved settings. variant "destructive" marks a submit that removes
 * something, e.g. turning off two-factor authentication, and "outline" a
 * second submit beside the main one. action names this button's submit
 * in a form with several, e.g. "test"; while one sends, the others wait.
 * ref is its button, for a form that moves focus there.
 */
export function SubmitButton({
  children,
  working,
  isDisabled,
  variant = "default",
  action,
  ref,
}: {
  children: ReactNode;
  working: string;
  isDisabled?: boolean;
  variant?: "default" | "destructive" | "outline";
  action?: string;
  ref?: Ref<HTMLButtonElement>;
}): ReactElement {
  const form = useFormContext();
  const submitting = useSelector(form.store, (state) => state.isSubmitting);
  const pressed = useContext(SubmitAction);
  const sending = submitting && pressed === action;

  return (
    // Pending, unlike disabled, keeps focus on the button and tells a screen
    // reader that it is working, while presses do nothing.
    <Button
      ref={ref}
      type="submit"
      variant={variant}
      className="whitespace-normal"
      isPending={sending}
      isDisabled={isDisabled || (submitting && !sending)}
      data-action={action}
    >
      {sending ? (
        <>
          {/* Turns while the request runs; the words say what runs. */}
          <Spinner />
          {working}
        </>
      ) : (
        children
      )}
    </Button>
  );
}
