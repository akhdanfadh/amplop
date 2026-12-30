import { useEffect, useRef, type ReactElement } from "react";
import { useSelector } from "@tanstack/react-form";
import { CodeField } from "@/components/form/fields";
import { useFormContext } from "@/components/form/form-context";
import { smallTargetClass } from "@/components/link-style";
import { Button } from "@/components/ui/button";
import { FieldGroup } from "@/components/ui/field";
import { cn } from "@/lib/cn";
import { arriveAt } from "@/lib/focus-home";
import { codeFormats, type CodeKind } from "./code-schema";

/**
 * EitherCodeField is a form's current field as a code of kind, from the
 * member's authenticator app or a backup code, with a button as its label's
 * action for the other kind, which onSwitch receives. description is the hint
 * under the label. It takes focus as it shows, so typing the code at once
 * works. The caller keys the field by kind: another kind is a new field, with
 * nothing typed for the old one.
 */
export function EitherCodeField({
  kind,
  description,
  onSwitch,
}: {
  kind: CodeKind;
  description?: string;
  onSwitch: (kind: CodeKind) => void;
}): ReactElement {
  const ref = useRef<HTMLDivElement>(null);
  const form = useFormContext();
  const sending = useSelector(form.store, (state) => state.isSubmitting);

  // This effect runs after a signed-out page's title takes focus.
  useEffect(() => {
    arriveAt(ref.current?.querySelector("input") ?? null);
  }, []);

  return (
    <FieldGroup ref={ref}>
      <CodeField
        {...codeFormats[kind]}
        description={description}
        labelAction={
          <Button
            type="button"
            variant="link"
            className={cn(smallTargetClass, "p-0 text-left font-normal")}
            isDisabled={sending}
            onPress={() => onSwitch(kind === "authenticator" ? "backup" : "authenticator")}
          >
            {kind === "authenticator" ? "Use a backup code" : "Use authenticator app"}
          </Button>
        }
      />
    </FieldGroup>
  );
}
