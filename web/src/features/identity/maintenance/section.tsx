import { useState, type ReactElement } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { LockIcon, LockOpenIcon } from "lucide-react";
import { useSaveMaintenance } from "@/api/generated/amplop";
import { useLiveSession } from "@/api/session";
import { textLinkClass } from "@/components/link-style";
import { SettingsSection } from "@/components/settings-page";
import { StatusBadge } from "@/components/status-badge";
import { Button } from "@/components/ui/button";
import { PasswordDialog } from "@/features/identity/password-proof/dialog";
import { maintenanceWrite } from "./change";
import { endQuestion, startErrorMessage, type MaintenanceReason } from "./text";

/**
 * Who can use amplop during maintenance, by its reason.
 */
const whoText: Record<MaintenanceReason, string> = {
  "by-hand": "Only administrators.",
  restore:
    "Only administrators, since amplop was restored from a backup. To end maintenance, go through the checks first.",
};

/**
 * What the dialog that starts maintenance asks.
 */
const startQuestion = {
  title: "Start maintenance?",
  label: "Start maintenance?",
  text: "Only administrators can use amplop until one of them ends maintenance. Members who are using it now keep their page, but can't load, change, or send anything. Mail still syncs, and messages already on their way still go out. Nobody can ask for a password reset meanwhile, and nobody is emailed about this.",
  reason: "this keeps members out until maintenance ends",
  button: "Start maintenance",
  working: "Starting...",
  tone: "destructive",
  message: startErrorMessage,
} as const;

/**
 * MaintenanceSection says who can use amplop, and starts or ends maintenance,
 * each asked first, with the administrator's password, in a dialog that stays
 * until the server answers. A restore's maintenance ends on the page about the
 * restore, after its checks.
 */
export function MaintenanceSection(): ReactElement {
  const session = useLiveSession();
  const reason = session?.maintenanceReason ?? null;
  // Undefined after a restore, whose maintenance ends on its own page.
  const next = reason === "restore" ? undefined : session?.underMaintenance ? "end" : "start";

  const client = useQueryClient();
  const [asking, setAsking] = useState<"start" | "end">();
  // Do not keep the typed password after the dialog closes.
  const save = useSaveMaintenance({ mutation: { gcTime: 0, ...maintenanceWrite(client) } });
  // A question whose state is gone closes for good: only the button asks again.
  // The server ends any maintenance, so an old question to end one by hand could
  // end a restore's, past its checks.
  if (asking && asking !== next) setAsking(undefined);

  return (
    <SettingsSection title="Who can use amplop">
      <p>{reason ? whoText[reason] : "Everyone."}</p>
      {next ? (
        // One button for both, so focus stays on it as it changes.
        <Button
          type="button"
          variant={next === "start" ? "outline" : "default"}
          onPress={() => setAsking(next)}
        >
          {next === "start" ? "Start maintenance" : "End maintenance"}
        </Button>
      ) : (
        <Link to="/settings/restore-notice" className={textLinkClass}>
          See what to check
        </Link>
      )}
      <PasswordDialog
        question={
          asking && {
            // By asking, never by next: a start must not turn into an end under
            // somebody's hands.
            ...(asking === "start" ? startQuestion : endQuestion("by-hand")),
            variables: (currentPassword) => ({
              data: { underMaintenance: asking === "start", currentPassword },
            }),
            onDone: () => setAsking(undefined),
          }
        }
        email={session?.email ?? ""}
        mutation={save}
        onClose={() => setAsking(undefined)}
      />
    </SettingsSection>
  );
}

/**
 * MaintenanceBadge says beside the page's title whether maintenance is on.
 */
export function MaintenanceBadge({ on }: { on: boolean }): ReactElement {
  return (
    <StatusBadge tone={on ? "warning" : "neutral"} icon={on ? LockIcon : LockOpenIcon}>
      {on ? "On" : "Off"}
    </StatusBadge>
  );
}
