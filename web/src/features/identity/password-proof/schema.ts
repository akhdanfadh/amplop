import * as z from "zod";
import { PasswordProof, passwordProofCurrentPasswordMax } from "@/api/generated/model";

/**
 * PasswordSchema is the account's current password, asked before something
 * only its owner may see or do.
 */
export const PasswordSchema = PasswordProof.extend({
  currentPassword: z
    .string()
    .min(1, { error: "Enter your password." })
    .max(passwordProofCurrentPasswordMax, {
      error: `Use at most ${passwordProofCurrentPasswordMax} characters.`,
    }),
});
