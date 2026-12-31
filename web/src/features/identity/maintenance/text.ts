import { failureMessage } from "@/api/problem";
import type { CurrentSession } from "@/api/generated/model";
import type { ApiError } from "@/api/transport";

/**
 * Why amplop is under maintenance, as the session says it.
 */
export type MaintenanceReason = NonNullable<CurrentSession["maintenanceReason"]>;

/**
 * The name of the page that switches maintenance.
 */
export const maintenanceName = "Maintenance";

/**
 * Who can register once maintenance ends.
 */
const visitors = "Visitors can create member accounts if registration is open.";

/**
 * What both dialogs that end maintenance say, however it started.
 */
const ending = {
  title: "End maintenance?",
  label: "End maintenance?",
  button: "End maintenance",
  working: "Ending...",
  message: endErrorMessage,
};

/**
 * endQuestion returns what the dialog that ends maintenance started by hand asks.
 */
export function endQuestion() {
  return {
    ...ending,
    text: `Everyone can use amplop again. ${visitors}`,
    reason: "this lets members back in",
  };
}

/**
 * What the end of a restore's maintenance does with members' passwords, as the
 * dialog that ends it says.
 */
const endPasswords = {
  expire:
    "Everyone else's old password stops working. When they sign in, amplop offers to email them a link to choose a new one.",
  keep: "Everyone else's old password keeps working. If someone had replaced theirs, the old one works again, also for anyone else who knows it.",
};

/**
 * opensText says whom the end of a restore's maintenance opens amplop to, and
 * that it emails them about the restore, by testedAt: when the system email
 * settings in use passed a test, null when they have not or none are saved, and
 * undefined while it is not read. Without hasMembers it says nothing of emails.
 *
 * DESIGN: it goes by the tested time alone, as the server decides. A send can
 * still fail: the page then lists whom amplop could not email.
 */
function opensText(hasMembers: boolean, testedAt: string | null | undefined): string {
  const opens =
    "amplop opens to everyone who is active in Members, also anyone deactivated after the backup was made, unless you deactivated them again.";
  if (!hasMembers) return opens;
  if (testedAt) return `${opens} Everyone active is emailed about the restore.`;
  return testedAt === null
    ? `${opens} Nobody is emailed about the restore, since system email hasn't passed a test.`
    : `${opens} If system email has passed a test, everyone active is emailed about the restore.`;
}

/**
 * restoredEndQuestion returns what the dialog that ends a restore's maintenance
 * asks. passwords says what the end does with members', and is undefined when
 * there is no member; testedAt is opensText's.
 */
export function restoredEndQuestion(
  passwords: keyof typeof endPasswords | undefined,
  testedAt: string | null | undefined,
) {
  // First, as the one that can't be taken back, and apart: beside who amplop
  // opens to in one block, "stop working" reads as its opposite.
  const paragraphs = [
    passwords && endPasswords[passwords],
    `${opensText(passwords !== undefined, testedAt)} ${visitors}`,
  ];
  return {
    ...ending,
    text: paragraphs.filter(Boolean).join("\n\n"),
    // Not "lets members back in": there may be no member.
    reason: "this opens amplop again",
  };
}

/**
 * choiceErrorMessage words a failed request to save the choice about passwords.
 * After a lost answer the marked choice is the one read since, and pressing a
 * marked radio does nothing, so it asks for a look first.
 */
export function choiceErrorMessage(err: ApiError): string {
  return failureMessage(
    err,
    "Your choice might not have been saved. Check which one is marked, and choose again if it's wrong.",
    "Couldn't save your choice.",
  );
}

/**
 * startErrorMessage words a failed request to start maintenance. Starting it
 * again changes nothing, so a lost answer asks only to try again.
 */
export function startErrorMessage(err: ApiError): string {
  return failureMessage(
    err,
    "Maintenance might not have started. Try again.",
    "Couldn't start maintenance.",
  );
}

/**
 * endErrorMessage words a failed request to end maintenance. Ending it again
 * changes nothing, so a lost answer asks only to try again.
 */
export function endErrorMessage(err: ApiError): string {
  return failureMessage(
    err,
    "Maintenance might not have ended. Try again.",
    "Couldn't end maintenance.",
  );
}
