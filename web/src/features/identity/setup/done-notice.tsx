import type { ReactElement } from "react";
import { useSetup } from "./gate";
import { setupDone } from "./text";

/**
 * SetupDoneNotice tells the operator who just created the first
 * administrator, in this browser, to remove the setup token. It is the
 * first page after setup: the two-factor setup card, or sign-in when setup's
 * sign-in failed. It reports a result, so it looks like a settings page's
 * notice (SettingsPage).
 */
export function SetupDoneNotice(): ReactElement | null {
  const { completedHere } = useSetup();
  if (!completedHere) return null;
  return (
    <output className="block rounded-md bg-success/8 px-3 py-2 text-sm text-success dark:bg-success/12">
      <strong className="font-semibold">{setupDone.result}</strong> {setupDone.before}{" "}
      <code>{setupDone.setting}</code> {setupDone.after}
    </output>
  );
}
