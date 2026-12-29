import type { SystemEmailSettings } from "@/api/generated/model";

/**
 * SystemEmailState is whether amplop can send its own email, as far as the
 * saved settings tell: "tested" when they passed a test message, "untested"
 * when saved without one, or once a failed test or an unreadable password
 * cleared the time, "none" when nothing is saved.
 */
export type SystemEmailState = "tested" | "untested" | "none";

/**
 * systemEmailState returns the state of settings, the saved settings or
 * undefined when none are saved. It reflects the last test, or a password
 * found unreadable since, not whether mail sent since then arrived.
 */
export function systemEmailState(settings: SystemEmailSettings | undefined): SystemEmailState {
  if (!settings) return "none";
  return settings.testedAt ? "tested" : "untested";
}
