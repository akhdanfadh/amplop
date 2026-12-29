import { NewCodeSession, totpEnrollmentCodeCodeMax } from "@/api/generated/model";
import { REGEXP_ONLY_DIGITS, REGEXP_ONLY_DIGITS_AND_CHARS } from "input-otp";
import type { ZodString } from "zod";

/**
 * What CodeField needs to know of each kind of code.
 */
export const codeFormats = {
  authenticator: {
    length: totpEnrollmentCodeCodeMax,
    pattern: REGEXP_ONLY_DIGITS,
    inputMode: "numeric",
    label: "Authenticator code",
    paste: codePaste,
  },
  backup: {
    length: 10,
    pattern: REGEXP_ONLY_DIGITS_AND_CHARS,
    inputMode: "text",
    label: "Backup code",
    paste: codePaste,
  },
} as const;

export type CodeKind = keyof typeof codeFormats;

/**
 * Reject incomplete entries locally; the server checks whether the proof is valid.
 */
export function completeCode(base: ZodString, kind: CodeKind): ZodString {
  const { length, pattern } = codeFormats[kind];
  const message = kind === "backup" ? "Enter all 10 characters." : `Enter all ${length} digits.`;
  return base.length(length, { error: message }).regex(new RegExp(pattern), { error: message });
}

export function codeSchema(kind: CodeKind) {
  return NewCodeSession.extend({ code: completeCode(NewCodeSession.shape.code, kind) });
}

/**
 * A displayed separator has no slot. Match the server's accepted paste formatting.
 */
export function codePaste(value: string): string {
  return value.replace(/[\p{White_Space}-]/gu, "");
}
