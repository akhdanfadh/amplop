import { useRef, useState, type ReactElement } from "react";
import { useGetSystemEmail, type GetSystemEmailQueryResult } from "@/api/generated/amplop";
import type { CurrentSession } from "@/api/generated/model";
import { useReadFailure } from "@/api/read-failure";
import { RefreshError } from "@/components/refresh-error";
import { Button } from "@/components/ui/button";
import { loadedFreshMs } from "@/api/cached-read";
import type { NoticeTone } from "@/components/notice-box";
import { ResultLine } from "@/components/result-line";
import { SettingsPage, SettingsSection } from "@/components/settings-page";
import { RestoreEmailsReminder } from "@/features/identity/restore-notice/emails-section";
import { SettingsForm, type SaveAction } from "./settings-form";
import { Summary, SystemEmailBadge } from "./summary";
import { TestMessageForm } from "./test-message-form";
import { changedBy, systemEmailName } from "./text";

type Notice = { tone: NoticeTone; text: string };

/**
 * What the section says once a save closed the form: once a test was sent, or
 * with the test still to send.
 */
const savedNotice = {
  testing: { tone: "success", text: "Settings saved." },
  untested: { tone: "success", text: "Settings saved. Send a test message to check them." },
} satisfies Record<string, Notice>;

/**
 * What it says once a press closed a form that held what is saved: neutral,
 * since no change took effect.
 */
const unchangedNotice: Notice = { tone: "neutral", text: "No changes to save." };

/**
 * SystemEmailPage is the mail server amplop sends its own messages through:
 * the saved settings, a form to change them, a test message, and, after a
 * restore, a link to whom it has not emailed about it. session
 * is the signed-in member's, and loaded the settings its route read before
 * the page drew.
 *
 * DESIGN: the settings save together, so the saved ones show as a summary,
 * and Edit settings opens the form in its place, which closes on a save,
 * or where nothing changed: the page always says what is saved.
 */
export function SystemEmailPage({
  session,
  loaded,
}: {
  session: CurrentSession;
  loaded: GetSystemEmailQueryResult;
}): ReactElement {
  const systemEmail = useGetSystemEmail({ query: { staleTime: loadedFreshMs } });
  const failure = useReadFailure(systemEmail);
  const settings = (systemEmail.data ?? loaded).data.settings;
  // Nothing saved yet opens the form, with no summary to go back to.
  const [editing, setEditing] = useState(!settings);
  // The notice under the summary once a press on a save button closed the form.
  const [notice, setNotice] = useState<Notice>();
  // When a save last may have replaced the settings, by the browser's clock,
  // which hides an older test result.
  const [writtenAt, setWrittenAt] = useState(0);
  // Counts the "Save and send test" presses that closed the form.
  const [testRequests, setTestRequests] = useState(0);
  const editRef = useRef<HTMLButtonElement>(null);

  // close closes the form after a press of action's button, with said under
  // the summary, and asks for the test "test" promises.
  function close(action: SaveAction, said: Notice): void {
    setNotice(said);
    setEditing(false);
    if (action === "test") setTestRequests((count) => count + 1);
  }

  return (
    <SettingsPage
      title={systemEmailName}
      aside={<SystemEmailBadge settings={settings} />}
      lead="The mail server amplop sends its own messages through, like password reset links. Members' Gmail accounts are separate."
    >
      <RefreshError message="Couldn't check the system email settings." failure={failure} />
      <SettingsSection
        title="Mail server"
        about="The SMTP server and sender amplop's own messages go out with."
        home={() => editRef.current}
      >
        {editing || !settings ? (
          <SettingsForm
            email={session.email}
            saved={settings}
            focusFirst={settings !== undefined}
            onWrite={() => setWrittenAt(Date.now())}
            onSaved={(action) =>
              close(action, action === "test" ? savedNotice.testing : savedNotice.untested)
            }
            onUnchanged={(action) => close(action, unchangedNotice)}
            onCancel={
              settings &&
              (() => {
                setNotice(undefined);
                setEditing(false);
              })
            }
          />
        ) : (
          <>
            <Summary settings={settings} />
            {settings.changeShownUntil && (
              <p className="text-sm text-muted-foreground">
                {changedBy(settings.savedByEmail, session.email).onPage}
              </p>
            )}
            <Button
              ref={editRef}
              type="button"
              variant="outline"
              onPress={() => {
                setNotice(undefined);
                setEditing(true);
              }}
            >
              Edit settings
            </Button>
          </>
        )}
        <ResultLine tone={notice?.tone}>{!editing && notice?.text}</ResultLine>
      </SettingsSection>

      <SettingsSection
        title="Test message"
        about="Sends a message with the saved settings, to check that they work."
      >
        <TestMessageForm
          key={session.email}
          settings={settings}
          recipient={session.email}
          editing={editing || !settings}
          writtenAt={writtenAt}
          sendRequests={testRequests}
          // The notice then no longer asks for the test that is on its way.
          onSend={() =>
            setNotice((said) => (said === savedNotice.untested ? savedNotice.testing : said))
          }
        />
      </SettingsSection>

      <RestoreEmailsReminder />
    </SettingsPage>
  );
}
