import type { ComponentProps, ReactElement } from "react";
import { CircleAlertIcon } from "lucide-react";
import { FieldError } from "@/components/ui/field";

/**
 * ErrorLine shows errors in place, under what they are about, with an icon,
 * so the error does not rely on colour alone. A long word, e.g. an address it
 * names, breaks rather than run out of the box around it. props go on its
 * element, e.g. the id that a field's aria-describedby names, or role "alert".
 */
export function ErrorLine({
  errors,
  ...props
}: Omit<ComponentProps<"div">, "children" | "className"> & {
  errors: readonly { message: string }[];
}): ReactElement {
  return (
    <div className="flex gap-1.5 text-destructive" {...props}>
      <CircleAlertIcon aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
      <FieldError errors={errors} className="min-w-0 wrap-anywhere" />
    </div>
  );
}
