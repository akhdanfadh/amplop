import type { ComponentProps, ReactElement, ReactNode, Ref } from "react";
import { cn } from "@/lib/cn";

/**
 * SettingsList is the list in a SettingsSection, of SettingsRows: a line
 * between two rows, and one against what stands above or below the list in its
 * section, e.g. a button. An empty ResultLine beside it counts too, so the
 * list then draws a line against nothing. It never scrolls by itself: the page
 * does.
 */
export function SettingsList({
  ref,
  children,
}: {
  ref?: Ref<HTMLUListElement>;
  children: ReactNode;
}): ReactElement {
  return (
    <ul
      ref={ref}
      className="@container/settings-list flex w-full flex-col divide-y not-first:border-t not-last:border-b first:[&>li:first-child]:pt-0 last:[&>li:last-child]:pb-0"
    >
      {children}
    </ul>
  );
}

/**
 * SettingsRow is one row of a SettingsList: children, its words, then actions,
 * at their right, then below, under both and as wide as the row, e.g. why an
 * action failed. A row narrower than 17.5rem puts the actions under the words,
 * which so keep 8rem beside the widest of them, "Signing out...". actionsAt
 * "below" puts them there at every width, for a wider button, or for two, so
 * they stay there as one comes and goes.
 */
export function SettingsRow({
  actions,
  actionsAt = "side",
  below,
  children,
  ...props
}: Pick<ComponentProps<"li">, "ref" | "tabIndex"> & {
  actions?: ReactNode;
  actionsAt?: "side" | "below";
  below?: ReactNode;
  children: ReactNode;
}): ReactElement {
  return (
    <li {...props} className="flex flex-col gap-3 py-3">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-3">
        <div
          className={cn(
            "flex min-w-0 flex-1 basis-full flex-col gap-1",
            actionsAt === "side" && "@[17.5rem]/settings-list:basis-0",
          )}
        >
          {children}
        </div>
        {actions && (
          <div
            className={cn(
              "flex flex-wrap gap-2",
              // A button in a KeptPlace ends where the row does, not where the
              // button at rest would, from the start of its room.
              actionsAt === "side" && "@[17.5rem]/settings-list:*:justify-items-end",
            )}
          >
            {actions}
          </div>
        )}
      </div>
      {below}
    </li>
  );
}
