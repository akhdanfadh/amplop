import { totpStatusBackupCodesLeftMax, type TotpStatus } from "@/api/generated/model";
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
 * What two-factor authentication is, under its heading on Security and as
 * the two-factor page's lead.
 */
export const twoFactorAbout =
  "A code from an authenticator app at each sign-in, after your password.";

/**
 * Security's two-factor row while it is off.
 */
export const offState = "Anyone who knows your password can sign in.";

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

/**
 * The badges for whether two-factor authentication is on.
 */
export const onBadge = "On";
export const offBadge = "Off";

// Security's two-factor row while its status is read, and before the reason
// a read failed.

export const checkingStatus = "Checking two-factor authentication...";
export const statusReadFailed = "Couldn't check two-factor authentication.";

/**
 * Security's two-factor row's way in while it is on.
 */
export const manageLink = "Manage two-factor authentication";

/**
 * Setting it up: the row's way in while it is off, and the two-factor
 * page's title during the setup.
 */
export const setUpName = "Set up two-factor authentication";

/**
 * The setup card's lead, for an administrator whose session may do nothing
 * else until two-factor authentication is on.
 */
export const adminSetupLead =
  "Administrators sign in with a code from an authenticator app as well as a password.";

/**
 * The way out of the setup card, under it.
 */
export const cardSignOut = {
  question: "Not now?",
  label: "Sign out",
  working: "Signing out...",
};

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

/**
 * The password step's words before a setup starts or continues. Naming apps
 * helps someone who has none yet.
 */
export const startLead =
  "Enter your password to start. You need an authenticator app on your phone, such as Google Authenticator, Microsoft Authenticator, 1Password, or Aegis.";

/**
 * The password step's words before backup codes waiting to be saved show
 * again during a setup.
 */
export const waitingLead = "Enter your password to see the backup codes you haven't saved yet.";

/**
 * What an expired setup says before the password step that starts again.
 */
export const expiredNotice =
  "This setup expired. Remove the amplop entry from your authenticator app, then start again.";

/**
 * What the password step says above its field when the setup this page
 * showed can't go on here: another browser started or canceled one, another
 * tab canceled this one, or the member signed in again in another tab, since
 * only the session that started a setup may finish it.
 */
export const endedNotice =
  "This two-factor setup ended because you signed in again, or because one was started or cancelled in another browser or tab. If that wasn't you, sign out and reset your password.";

/**
 * The password step's words under endedNotice, in place of startLead: a
 * member who was setting up has the app it names.
 */
export const endedLead = "Enter your password to start again here.";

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

// A step's buttons: moving on, and what they say while they check.

export const continueLabel = "Continue";
export const checkingLabel = "Checking...";

/**
 * The password step's field.
 */
export const passwordLabel = "Password";

// The two-factor page while it is off: its lead during the setup, and the
// password step's form names, before a setup and before waiting codes.

export const setupLead = "Add amplop to an authenticator app, then save your backup codes.";
export const startForm = "Start setup";
export const showCodesForm = "Show your backup codes";

/**
 * Cancel setup, a way out of the QR and codes steps, and the dialog that
 * asks first: canceling throws away a secret the app may already hold.
 */
export const cancelText = {
  label: "Cancel setup",
  working: "Cancelling...",
  stillThere: "Your setup wasn't cancelled. Try again.",
  title: "Cancel setup?",
  description:
    "Once it's cancelled, remove the amplop entry from your authenticator app. You can start again at any time.",
  keep: "Keep setting up",
} as const;

/**
 * The QR step: its two numbered headings, the QR code's name for a screen
 * reader, the setup key and copying it, and the code check's form name.
 */
export const qrText = {
  scan: "1. Scan this QR code with your authenticator app",
  enter: "2. Enter the code the app shows",
  image: "QR code that adds amplop to an authenticator app",
  // A phone cannot scan its own screen: its authenticator app opens the
  // code's address instead.
  addToApp: "Add to authenticator app",
  keyLead: "Can't scan it? Enter the setup key instead:",
  copy: "Copy setup key",
  copied: "Setup key copied.",
  copyFailed: "Couldn't copy. Select the setup key and copy it yourself.",
  form: "Check the code",
} as const;

/**
 * The codes step: its heading and lead for a setup and for a replacement,
 * copying and downloading, the downloaded file's opening lines, and the
 * saved button with its working words.
 */
export const codesText = {
  setupHeading: "Save your backup codes",
  replaceHeading: "Save your new backup codes",
  setupLead:
    "Each code signs you in once if you lose your authenticator. Two-factor authentication turns on when you confirm you've saved them, and your other browsers are signed out.",
  replaceLead: "Any old codes you have left keep working until you confirm you've saved these.",
  list: "Backup codes",
  copy: "Copy codes",
  copied: "Backup codes copied.",
  copyFailed: "Couldn't copy. Download the codes or select and copy them yourself.",
  download: "Download codes",
  fileHeader: "amplop backup codes\nEach code signs you in once. Keep them private.\n\n",
  saved: "I've saved these codes",
  turningOn: "Turning on...",
  replacing: "Replacing...",
} as const;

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

/**
 * downloadingMessage reports the codes handed to the browser to save; it
 * may still ask where, or refuse.
 */
export function downloadingMessage(file: string): string {
  return `Downloading ${file}.`;
}

/**
 * The backup codes section while two-factor is on: its heading and what it
 * is for, the replacement's lead and form names, the ways in and out, and
 * what the section says once they are replaced.
 */
export const backupText = {
  title: "Backup codes",
  about: "Each one signs you in once if you lose your authenticator.",
  replace: "Replace backup codes",
  replaceLead:
    "Enter a fresh code from your authenticator app; a backup code can't do this. Any old codes you have left keep working until you've saved the new ones.",
  keep: "Keep the current codes",
  replaced: "New backup codes are active. The old ones no longer work.",
} as const;

/**
 * The turn-off section: its heading and what it does for a member, or, for
 * an administrator, why it stays on, in place of what it does; the red button, the form's lead and
 * working words, the switch between code kinds, the way back, and what a
 * lost answer means once the status reads on.
 */
export const turnOffText = {
  title: "Turn off",
  about: "Removes your authenticator and every backup code; your browsers stay signed in.",
  adminReason: "Administrators must keep two-factor authentication on.",
  action: "Turn off two-factor authentication",
  lead: "Signing in will need only your password.",
  working: "Turning off...",
  useBackup: "Use a backup code",
  useAuthenticator: "Use authenticator app",
  keep: "Keep two-factor authentication",
  stillOn: "Two-factor authentication is still on. Try again with a new code.",
} as const;
