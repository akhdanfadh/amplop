import type { ProblemType } from "@/api/generated/model";
import { failureMessage } from "@/api/problem";
import type { ApiError } from "@/api/transport";

const badGateway = 502;
const emailNotSentType: ProblemType = "/api/v0/problems/email-not-sent";

/**
 * sendErrorMessage words a failed request for a verification link.
 */
export function sendErrorMessage(err: ApiError): string {
  // Go saves a link before sending it, so even a failed send may deliver one,
  // and every unexpired link works. That failure's own text says when to try
  // again. The second advice asks for another try, which is safe: the limit
  // bounds how many are sent.
  const advice =
    err.status === badGateway && err.problem?.type === emailNotSentType
      ? "If an email still arrives, its link works."
      : "The link might not have been sent. If no email arrives in a few minutes, send another.";
  return failureMessage(err, advice);
}
