import type { MaintenanceSettings } from "@/api/generated/model";

/**
 * offersPasswordChoice reports whether settings let an administrator choose what
 * the end of a restore's maintenance does with members' passwords: false while
 * settings are not read, and with no member, who would have one.
 */
export function offersPasswordChoice(settings: MaintenanceSettings | undefined): boolean {
  return settings?.allowedActions.includes("choose-passwords") ?? false;
}
