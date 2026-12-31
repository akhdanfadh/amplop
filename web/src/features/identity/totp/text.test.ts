import { describe, expect, it } from "vite-plus/test";
import { ApiError } from "@/api/transport";
import { clockTime } from "@/lib/datetime";
import { codesLeft, leaveText, savedErrorMessage, signOutText, withoutTwoFactor } from "./text";

describe("withoutTwoFactor", () => {
  it.each([
    {
      role: "member",
      risk: "Without it, anyone who knows your password can sign in and read your mail.",
    },
    {
      role: "admin",
      risk: "Without it, anyone who knows your password can sign in and read your mail. As you're an administrator, they could also send members' password reset links to themselves, and read the mail of every member without two-factor authentication.",
    },
  ] as const)("says what a role of $role risks", ({ role, risk }) => {
    expect(withoutTwoFactor(role)).toBe(risk);
  });
});

describe("codesLeft", () => {
  it.each([
    // One row a branch. Three is the fewest that says nothing more, two the
    // most that asks for new ones.
    {
      name: "enough codes, with nothing more",
      left: 3,
      waiting: false,
      words: "3 of 10 backup codes left.",
    },
    {
      name: "few codes, asking to replace them",
      left: 2,
      waiting: false,
      words:
        "2 of 10 backup codes left. Replace them so a lost authenticator doesn't lock you out.",
    },
    {
      name: "no codes, asking to make new ones",
      left: 0,
      waiting: false,
      words: "No backup codes left. Make new ones so a lost authenticator doesn't lock you out.",
    },
    {
      name: "new codes not saved yet, while the old ones still work",
      left: 2,
      waiting: true,
      words:
        "2 of 10 backup codes left. New codes were made but not saved yet; your old codes still work.",
    },
    {
      name: "new codes not saved yet, with no old one left",
      left: 0,
      waiting: true,
      words: "No backup codes left. New codes were made but not saved yet.",
    },
  ])("words $name", ({ left, waiting, words }) => {
    expect(codesLeft({ backupCodesLeft: left, backupCodesWaiting: waiting })).toBe(words);
  });
});

describe("savedErrorMessage", () => {
  // Once a replacement took effect, the old codes are dead and the page
  // cannot tell, so the member must not throw either set away.
  it.each([
    [
      "replace",
      "Can't reach amplop. Your new codes might not be active yet. Try again, and keep your old codes too.",
    ],
    ["setup", "Can't reach amplop. This might not have worked. Try again."],
  ] as const)("says after a lost answer in a %s which codes to keep, if any", (kind, message) => {
    // Given an "I've saved these codes" with no answer.
    const err = new ApiError("network", { method: "POST" });

    // When it is worded.
    const said = savedErrorMessage(err, kind);

    // Then only a replacement speaks of old codes.
    expect(said).toBe(message);
  });
});

describe("leaveText", () => {
  const expiresAt = "2026-11-02T10:15:00Z";

  // In doubt the page cannot tell which codes work, or whether two-factor
  // is on, so the words claim neither and name what to keep.
  it.each([
    {
      name: "a setup not confirmed yet is not on",
      kind: "setup",
      inDoubt: false,
      title: "Leave before two-factor authentication is on?",
      description: `It turns on when you confirm you've saved your backup codes. You can come back in this browser until ${clockTime.format(new Date(expiresAt))}.`,
    },
    {
      name: "a setup in doubt might be on, so its codes and entry stay",
      kind: "setup",
      inDoubt: true,
      title: "Leave without knowing if two-factor authentication is on?",
      description:
        "It might be on already. Keep your backup codes and the amplop entry in your authenticator app.",
    },
    {
      name: "a replacement not confirmed yet leaves the old codes working",
      kind: "replace",
      inDoubt: false,
      title: "Leave without activating the new codes?",
      description: "These codes won't show again. Any old codes you have left keep working.",
    },
    {
      name: "a replacement in doubt keeps both sets",
      kind: "replace",
      inDoubt: true,
      title: "Leave without knowing if your new codes work?",
      description:
        "They might not work yet, so keep both your new and your old codes. The new codes won't show again.",
    },
  ] as const)("$name", ({ kind, inDoubt, title, description }) => {
    // Given the backup codes step of kind, in doubt or not.
    // When the member leaves it.
    const asked = leaveText(kind, inDoubt, expiresAt);

    // Then the question says no more than the page knows.
    expect(asked).toMatchObject({ title, description });
  });
});

describe("signOutText", () => {
  // Joined with other work's sentences in one question (signOutQuestion), so
  // each says what it is about.
  it.each([
    {
      name: "a setup starts again after signing in",
      kind: "setup",
      inDoubt: false,
      title: "Sign out before two-factor authentication is on?",
      description:
        "Two-factor authentication turns on when you confirm you've saved your backup codes. After you sign out, you have to start the setup again.",
    },
    {
      name: "a setup in doubt keeps codes and entry",
      kind: "setup",
      inDoubt: true,
      title: "Sign out without knowing if two-factor authentication is on?",
      description:
        "Two-factor authentication might be on already. Keep your backup codes and the amplop entry in your authenticator app.",
    },
    {
      name: "a replacement leaves the old codes",
      kind: "replace",
      inDoubt: false,
      title: "Sign out without activating the new codes?",
      description:
        "Your new backup codes won't work until you confirm you've saved them, and they won't show again. Any old codes you have left keep working.",
    },
    {
      name: "a replacement in doubt keeps both",
      kind: "replace",
      inDoubt: true,
      title: "Sign out without knowing if your new codes work?",
      description:
        "Your new backup codes might not work yet, so keep both your new and your old codes. The new codes won't show again.",
    },
  ] as const)("$name", ({ kind, inDoubt, title, description }) => {
    // Given the backup codes step of kind, in doubt or not.
    // When the member signs out.
    const asked = signOutText(kind, inDoubt);

    // Then
    expect(asked).toMatchObject({ title, description });
  });
});
