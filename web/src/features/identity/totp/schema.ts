import { TotpDisableCode, TotpReplacementCode, TotpEnrollmentCode } from "@/api/generated/model";
import { completeCode, type CodeKind } from "@/features/identity/auth/code-schema";

/**
 * EnrollmentCodeSchema is the first code from the authenticator being set up.
 */
export const EnrollmentCodeSchema = TotpEnrollmentCode.extend({
  code: completeCode(TotpEnrollmentCode.shape.code, "authenticator"),
});

/**
 * ReplacementCodeSchema is a fresh authenticator code; a backup code
 * cannot replace the backup codes.
 */
export const ReplacementCodeSchema = TotpReplacementCode.extend({
  code: completeCode(TotpReplacementCode.shape.code, "authenticator"),
});

/**
 * turnOffSchema takes either proof, so the field follows the selected kind.
 */
export function turnOffSchema(kind: CodeKind) {
  return TotpDisableCode.extend({ code: completeCode(TotpDisableCode.shape.code, kind) });
}
