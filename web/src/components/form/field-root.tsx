import { useId, type ReactElement, type ReactNode } from "react";
import { useSelector } from "@tanstack/react-form";
import type { Field } from "@/components/ui/field";
import { cn } from "@/lib/cn";
import { useFieldContext, useFormContext } from "./form-context";

/**
 * The props of the current field's control: they tie it to its label,
 * description, and errors, carry its value, and lock it while the form
 * sends. A control that is no text input takes readOnly as its own lock,
 * e.g. React Aria's isReadOnly.
 */
export type ControlProps<T> = {
  id: string;
  name: string;
  value: T;
  readOnly: boolean;
  "aria-invalid": boolean;
  "aria-describedby": string | undefined;
  onBlur: () => void;
};

/**
 * What FieldRoot hands its children to draw the current field from.
 */
type FieldParts<T> = {
  /**
   * control is what the field's control takes.
   */
  control: ControlProps<T>;
  /**
   * change sets the field's value. It does nothing while the form sends.
   */
  change: (value: T) => void;
  /**
   * descriptionId is the id the description's element takes, when the
   * field has one.
   */
  descriptionId: string;
  /**
   * errorId is the id the errors' element takes, when errors has any.
   */
  errorId: string;
  /**
   * errors are the field's errors, as messages.
   */
  errors: { message: string }[];
};

/**
 * How a field looks while its form sends: its words go grey, on its root,
 * which its label and value inherit from.
 *
 * DESIGN: grey, not half strength: the field where Enter was pressed keeps
 * focus, and opacity would fade its focus ring below 3:1 (WCAG 2.2, 1.4.11).
 */
const sendingClass = "text-muted-foreground";

/**
 * FieldRoot is the element around the whole current field, label to error:
 * children draws the field in it from its parts. description is the
 * field's own, when it has one; describedBy is the id of an element
 * outside the field, read before it and the errors. as is the element, and
 * className its own classes.
 *
 * DESIGN: the only way to a control's props, so no field can leave out what
 * the form needs of it: the mark and the room Form scrolls a refused field
 * in by, and the grey while the form sends.
 *
 * DESIGN: change refuses while the form sends, so the lock holds whatever
 * a control lets through: a script that sets an input's value and sends
 * `input`, as an extension fills a field, reaches a read-only one, and
 * input-otp writes a paste into its value itself.
 */
export function FieldRoot<T>({
  as: Root = "div",
  className,
  description,
  describedBy,
  children,
}: {
  as?: "div" | typeof Field;
  className?: string | undefined;
  description?: string | undefined;
  describedBy?: string | undefined;
  children: (parts: FieldParts<T>) => ReactNode;
}): ReactElement {
  const field = useFieldContext<T>();
  const form = useFormContext();
  const sending = useSelector(form.store, (state) => state.isSubmitting);
  const id = useId();
  const descriptionId = `${id}-description`;
  const errorId = `${id}-error`;
  const errors = messages(field.state.meta.errors);
  const invalid = errors.length > 0;
  const described = [describedBy, description && descriptionId, invalid && errorId]
    .filter(Boolean)
    .join(" ");

  return (
    <Root data-invalid={invalid} className={cn(className, "scroll-room", sending && sendingClass)}>
      {children({
        control: {
          id,
          name: field.name,
          value: field.state.value,
          readOnly: sending,
          "aria-invalid": invalid,
          "aria-describedby": described || undefined,
          onBlur: field.handleBlur,
        },
        change: (value) => {
          if (!form.state.isSubmitting) field.handleChange(value);
        },
        descriptionId,
        errorId,
        errors,
      })}
    </Root>
  );
}

/**
 * messages returns a field's errors as messages: Zod's issues and the
 * server's refusals carry one; a check returning text gives it whole.
 */
function messages(errors: readonly unknown[]): { message: string }[] {
  return errors.flatMap((error) => {
    if (typeof error === "string") return [{ message: error }];
    if (typeof error === "object" && error !== null && "message" in error) {
      if (typeof error.message === "string") return [{ message: error.message }];
    }
    return [];
  });
}
