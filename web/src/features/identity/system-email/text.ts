import type { SystemEmailSettings, SystemEmailTestMessageResult } from "@/api/generated/model";

type Security = SystemEmailSettings["security"];
type Reason = NonNullable<SystemEmailTestMessageResult["reason"]>;

/**
 * The page's name, in the settings sidebar and as its title.
 */
export const systemEmailName = "System email";

/**
 * Each security mode's name.
 */
export const securityNames: Record<Security, string> = {
  tls: "TLS",
  starttls: "STARTTLS",
  none: "None",
};

/**
 * portHint names port as the usual port for security, or, for a mode
 * without one (port undefined), says the test server picks it. state says
 * whether the field holds the port because it "changed" with Security just
 * now, or as the member "kept" it.
 */
export function portHint(
  security: Security,
  port: string | undefined,
  state: "changed" | "kept",
): string {
  if (!port) return "The port your test server listens on.";
  const mode = securityNames[security];
  if (state === "changed") return `Changed to ${port}, the usual port for ${mode}.`;
  return `The usual port for ${mode} is ${port}.`;
}

/**
 * Go names the step that failed, not its cause, so each message points at
 * the settings that step uses.
 */
const failures: Record<Reason, string> = {
  connect: "Couldn't connect to the mail server. Check the server and port.",
  tls: "Couldn't set up an encrypted connection. Check the security setting and port.",
  // Not "rejected": this is the reason too when the server offers no sign-in
  // with a password. A provider can also turn that off for apps, and then
  // refuses the right password.
  auth: "Couldn't sign in to the mail server. Check the username and password, and that your provider lets apps sign in with a password.",
  sender: "The mail server refused the message from this sender. Check the From address.",
  recipient: "The mail server refused the recipient. Check the recipient address.",
  timeout: "The mail server stopped responding. Check the server and port, then try again.",
};
const failed = "The test message failed. Check the settings and try again.";

/**
 * testResultMessage words a test result received from Go.
 */
export function testResultMessage(result: SystemEmailTestMessageResult, recipient: string): string {
  if (result.status === "accepted")
    return `The mail server accepted the test message. Check the inbox of ${recipient}.`;
  return (result.reason && failures[result.reason]) || failed;
}
