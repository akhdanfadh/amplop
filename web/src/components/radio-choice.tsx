import { useId, type ComponentProps, type ReactElement } from "react";
import { RadioGroupItem } from "@/components/ui/radio-group";

/**
 * RadioChoice is one radio of a RadioGroup with its label and a line about it.
 * The line sits in its row, so a press on it chooses it, but only the label
 * names it. errorId is the group's error while it has one.
 */
export function RadioChoice({
  label,
  description,
  errorId,
  ...props
}: Pick<ComponentProps<typeof RadioGroupItem>, "value" | "onBlur"> & {
  label: string;
  description: string;
  errorId?: string;
}): ReactElement {
  const id = useId();
  return (
    <RadioGroupItem
      {...props}
      aria-labelledby={`${id}-label`}
      // Focus lands on a radio, not the group, so each names the error.
      aria-describedby={[`${id}-line`, errorId].filter(Boolean).join(" ")}
      className="items-start py-1 *:data-[slot=radio-group-indicator]:mt-0.5"
    >
      <span className="flex flex-col gap-0.5">
        <span id={`${id}-label`}>{label}</span>
        <span id={`${id}-line`} className="text-muted-foreground">
          {description}
        </span>
      </span>
    </RadioGroupItem>
  );
}
