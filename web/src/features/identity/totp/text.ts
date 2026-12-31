import {
  totpStatusBackupCodesLeftMax,
  type CurrentSession,
  type TotpStatus,
} from "@/api/generated/model";
import { failureMessage, userMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";
import type { LeaveWarningText } from "@/components/leave-warning";
import type { NoticeTone } from "@/components/notice-box";
import { clockTime } from "@/lib/datetime";

/**
 * Two-factor authentication's name: Security's section and its own page.
 */
export const twoFactorTitle = "Two-factor authentication";

/**
 * What two-factor authentication is: under its heading on Security, and the
 * lead of the two-factor page and of the two-factor offer.
 */
export const twoFactorAbout =
  "A code from an authenticator app at each sign-in, after your password.";

/**
 * withoutTwoFactor says what someone who knows the password can do while
 * two-factor authentication is off, to a member with role: on the two-factor
 * offer, on Security, and where it is turned off. An administrator's password
 * opens more than their own mail, since a password reset keeps only two-factor
 * authentication on. True with one member and with many.
 */
export function withoutTwoFactor(role: CurrentSession["role"]): string {
  const own = "Without it, anyone who knows your password can sign in and read your mail.";
  return role === "admin"
    ? `${own} As you're an administrator, they could also send members' password reset links to themselves, and read the mail of every member without two-factor authentication.`
    : own;
}

/**
 * Prompt replacement before the last backup codes run out.
 */
const lowBackupCodes = 2;

/**
 * codesLeft words the backup codes left of the most a set has. New codes
 * made but not saved say so, since only the page that made them can show
 * them; otherwise few or none left nudge to replace them.
 */
export function codesLeft({
  backupCodesLeft: left,
  backupCodesWaiting: waiting,
}: Pick<TotpStatus, "backupCodesLeft" | "backupCodesWaiting">): string {
  const count =
    left === 0
      ? "No backup codes left."
      : `${left} of ${totpStatusBackupCodesLeftMax} backup codes left.`;
  if (waiting)
    return left === 0
      ? `${count} New codes were made but not saved yet.`
      : `${count} New codes were made but not saved yet; your old codes still work.`;
  if (left === 0) return `${count} Make new ones so a lost authenticator doesn't lock you out.`;
  return left <= lowBackupCodes
    ? `${count} Replace them so a lost authenticator doesn't lock you out.`
    : count;
}

// Security's two-factor row while its status is read, and before the reason
// a read failed.

export const checkingStatus = "Checking two-factor authentication...";
export const statusReadFailed = "Couldn't check two-factor authentication.";

/**
 * Turning it on: the row's way in while it is off, the two-factor page's title
 * during the setup, and the title of the two-factor offer and of its tab.
 *
 * NOTE: not "Set up": with those words in the title and a password field, Safari
 * on the iPhone (iOS 27.3) offers to make a password ("Use Strong Password?"),
 * although the field says current-password. It weighs the page's words together,
 * so other words can bring it back. Apple documents only that it guesses
 * ("Automatic strong passwords",
 * https://support.apple.com/guide/security/secc84c811c4/web).
 */
export const turnOnName = "Turn on two-factor authentication";

/**
 * What Security reports after the two-factor page changed something, in its
 * tone. A cancelled setup is neutral: two-factor was off before it, and still
 * is.
 */
export const changeNotice = {
  on: {
    tone: "success",
    text: "Two-factor authentication is on. Your other browsers are signed out.",
  },
  off: {
    tone: "success",
    text: "Two-factor authentication is off. Remove the amplop entry from your authenticator app.",
  },
  canceled: {
    tone: "neutral",
    text: "Setup cancelled. Remove the amplop entry from your authenticator app if you added it.",
  },
} satisfies Record<string, { tone: NoticeTone; text: string }>;

const leaveButtons = { stay: "Stay", leave: "Leave anyway", leaveVariant: "default" } as const;

/**
 * leaveText returns what leaving the backup codes step asks, in a setup or
 * in a replacement (kind). inDoubt says "I've saved these codes" was
 * pressed and may have worked. expiresAt is until when a setup's codes can be
 * shown again.
 */
export function leaveText(
  kind: "setup" | "replace",
  inDoubt: boolean,
  expiresAt: string,
): LeaveWarningText {
  // Neither text says which state holds: each names what to keep to be
  // safe in both.
  if (inDoubt)
    return kind === "setup"
      ? {
          title: "Leave without knowing if two-factor authentication is on?",
          description:
            "It might be on already. Keep your backup codes and the amplop entry in your authenticator app.",
          ...leaveButtons,
        }
      : {
          title: "Leave without knowing if your new codes work?",
          description:
            "They might not work yet, so keep both your new and your old codes. The new codes won't show again.",
          ...leaveButtons,
        };
  // Leaving a setup loses nothing while it lasts and this browser stays
  // signed in, but someone may leave thinking two-factor authentication is
  // already on.
  if (kind === "setup")
    return {
      title: "Leave before two-factor authentication is on?",
      description: `It turns on when you confirm you've saved your backup codes. You can come back in this browser until ${clockTime.format(new Date(expiresAt))}.`,
      ...leaveButtons,
    };
  // Only the answer that made the new codes held them.
  return {
    title: "Leave without activating the new codes?",
    description: "These codes won't show again. Any old codes you have left keep working.",
    ...leaveButtons,
  };
}

const signOutButtons = { stay: "Stay", leave: "Sign out", leaveVariant: "default" } as const;

const signOutSetup: LeaveWarningText = {
  title: "Sign out before two-factor authentication is on?",
  // The next session starts a new setup.
  description:
    "Two-factor authentication turns on when you confirm you've saved your backup codes. After you sign out, you have to start the setup again.",
  ...signOutButtons,
};
const signOutReplace: LeaveWarningText = {
  title: "Sign out without activating the new codes?",
  description:
    "Your new backup codes won't work until you confirm you've saved them, and they won't show again. Any old codes you have left keep working.",
  ...signOutButtons,
};
const signOutSetupInDoubt: LeaveWarningText = {
  title: "Sign out without knowing if two-factor authentication is on?",
  description:
    "Two-factor authentication might be on already. Keep your backup codes and the amplop entry in your authenticator app.",
  ...signOutButtons,
};
const signOutReplaceInDoubt: LeaveWarningText = {
  title: "Sign out without knowing if your new codes work?",
  description:
    "Your new backup codes might not work yet, so keep both your new and your old codes. The new codes won't show again.",
  ...signOutButtons,
};

/**
 * signOutText returns what Sign out asks on the backup codes step; kind and
 * inDoubt are leaveText's.
 */
export function signOutText(kind: "setup" | "replace", inDoubt: boolean): LeaveWarningText {
  if (inDoubt) return kind === "setup" ? signOutSetupInDoubt : signOutReplaceInDoubt;
  return kind === "setup" ? signOutSetup : signOutReplace;
}

/**
 * savedErrorMessage words a failed "I've saved these codes", in a setup or in
 * a replacement (kind).
 */
export function savedErrorMessage(err: ApiError, kind: "setup" | "replace"): string {
  if (kind === "setup") return userMessage(err);
  // If the lost try worked, the old codes are dead, and the next try is
  // refused without saying so (https://github.com/akhdanfadh/amplop/issues/215):
  // a member who keeps both sets holds the one that works.
  return failureMessage(
    err,
    "Your new codes might not be active yet. Try again, and keep your old codes too.",
  );
}
