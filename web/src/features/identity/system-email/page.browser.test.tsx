import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { RouterProvider } from "@tanstack/react-router";
import {
  NewSystemEmailSettings,
  type ListedSessions,
  type SystemEmailSettings,
  type SystemEmailTestMessageResult,
  type TotpStatus,
} from "@/api/generated/model";
import { getGetMaintenanceSettingsQueryKey } from "@/api/generated/amplop";
import { appRouter } from "@/test/app-router";
import {
  adminSession,
  data,
  fakeServer,
  held,
  lose,
  problem,
  restoredMaintenance,
  testedSystemEmail as saved,
  type Asked,
  type Server,
} from "@/test/server";
import {
  accountPassword,
  answerPasswordDialog,
  wrongPassword,
  wrongPasswordText,
} from "@/features/identity/test/helpers";
import { dayAndTime } from "@/lib/datetime";
import { themeColor } from "@/test/theme-color";
import { phoneSize } from "@/test/viewport";
import { twoFrames, waitFor } from "@/test/wait";

const forbidden = 403;
const unprocessable = 422;
const tooManyRequests = 429;
const fault = 500;

// What Security, the page a test leaves to, reads.

const twoFactorOn: TotpStatus = {
  status: "on",
  backupCodesLeft: 10,
  backupCodesWaiting: false,
  offered: false,
};
const browsers: ListedSessions = { sessions: [], maxSessions: 100, lastActiveDelaySeconds: 3600 };

/**
 * api returns a fake server for an administrator, which holds settings as
 * the saved system email, nothing when left out. A save replaces them,
 * untested, and shows the change; a test message answers test and marks them
 * tested when it is accepted, untested when not.
 */
function api(
  settings?: SystemEmailSettings,
  test: SystemEmailTestMessageResult = { status: "accepted" },
): Server {
  const server = fakeServer(adminSession);
  server.on("GET", "/api/v0/system-email", () => data({ settings }));
  server.on("PUT", "/api/v0/system-email", ({ body }) => {
    const replaces = settings !== undefined;
    const { password, currentPassword: _, ...rest } = NewSystemEmailSettings.parse(body);
    settings = {
      ...rest,
      username: rest.username ?? "",
      hasPassword: Boolean(rest.username && (password || settings?.hasPassword)),
      testedAt: null,
      savedAt: "2026-11-15T09:00:00Z",
      savedByEmail: "ana@example.com",
      changeShownUntil: replaces ? "2026-11-22T09:00:00Z" : null,
    };
    return data({ settings });
  });
  server.on("POST", "/api/v0/system-email/test-message", () => {
    if (settings)
      settings = {
        ...settings,
        testedAt: test.status === "accepted" ? "2026-11-15T10:00:00Z" : null,
      };
    return data(test);
  });
  server.on("GET", "/api/v0/totp", () => data(twoFactorOn));
  server.on("GET", "/api/v0/sessions", () => data(browsers));
  return server;
}

/**
 * sent lists requests as e.g. "GET /api/v0/system-email".
 */
const sent = (requests: Asked[]) =>
  requests.map((request) => `${request.method} ${request.url.pathname}`);

/**
 * writes lists those of server's requests that are no reads.
 */
const writes = (server: Server) =>
  sent(server.requests).filter((request) => !request.startsWith("GET"));

/**
 * open renders the app at System email, its requests answered by server,
 * and returns its router.
 */
async function open(server: Server) {
  const router = await appRouter("/settings/system-email", server);
  await render(<RouterProvider router={router} />);
  return router;
}

const button = (name: string) => page.getByRole("button", { name, exact: true });
const dialog = () => page.getByRole("dialog");

type SaveButton = "Save only" | "Save and send test";

/**
 * save presses the form's button named name and confirms it.
 */
async function save(name: SaveButton) {
  await userEvent.click(button(name));
  await answerPasswordDialog(name);
}

const field = (name: string) => page.getByRole("textbox", { name, exact: true });
const summary = () => page.getByRole("definition");

/**
 * answer returns the line in the section named name that answers a press.
 */
const answer = (name: string) => page.getByRole("region", { name }).getByRole("status");

/**
 * colourOf returns the colour of text on the page.
 */
const colourOf = (text: string) => getComputedStyle(page.getByText(text).element()).color;

describe("System email", () => {
  it("shows the saved settings and opens the form in their place", async () => {
    await open(api(saved));

    await expect.element(page.getByText("Tested", { exact: true })).toBeVisible();
    await expect.element(page.getByText("amplop <amplop@example.com>")).toBeVisible();
    await expect
      .element(page.getByText(/^Last test passed/))
      .toHaveTextContent(`Last test passed ${dayAndTime.format(new Date(saved.testedAt!))}.`);

    await userEvent.click(button("Edit settings"));

    await expect.element(field("Server")).toHaveFocus();
    await expect.element(field("Server")).toHaveValue("smtp.example.com");
    await expect.element(field("Port")).toHaveValue("465");
    await expect.element(page.getByRole("radio", { name: "TLS" })).toBeChecked();
    await expect.element(button("Send test message")).toBeDisabled();
    await expect
      .element(page.getByText("Save or cancel your changes to send a test."))
      .toBeVisible();
    expect(summary().elements()).toHaveLength(0);
  });

  // Always the address, also the reader's own: the row is a record.
  it.each([
    { whose: "another administrator's account", savedByEmail: "sam@example.com" },
    { whose: "the reader's own account", savedByEmail: adminSession.email },
  ])("says when the settings were last saved, from $whose", async ({ savedByEmail }) => {
    // When
    await open(api({ ...saved, savedByEmail }));

    // Then
    await expect
      .element(summary().last())
      .toHaveTextContent(
        `${dayAndTime.format(new Date(saved.savedAt))}, from ${savedByEmail}'s member account`,
      );
  });

  it("shows the banner once a save replaced the settings, with nothing to dismiss it", async () => {
    // Given
    await open(api(saved));
    await userEvent.click(button("Edit settings"));
    const banner = page.getByRole("region", { name: "System email changed" });
    expect(banner.query()).toBeNull();
    await userEvent.fill(field("From name"), "amplop team");

    // When
    await save("Save only");

    // Then
    await expect
      .element(banner.getByText(/^System email was changed on .* from your account\./))
      .toBeVisible();
    expect(banner.getByRole("button").elements()).toHaveLength(0);
  });

  it("keeps the advice about a change away while the form is open", async () => {
    // Given
    await open(api({ ...saved, changeShownUntil: "2026-11-19T09:38:00Z" }));
    const advice = page.getByText(/Ask whoever runs this amplop to follow/);
    await expect.element(advice).toBeVisible();

    // When
    await userEvent.click(button("Edit settings"));

    // Then
    await expect.element(field("Server")).toHaveFocus();
    expect(advice.query()).toBeNull();
  });

  // docker/README.md "When system email changes": the title it sends the reader to.
  it.each([
    {
      whose: "another administrator's account",
      savedByEmail: "sam@example.com",
      start:
        "If nobody you trust made this change, someone else might be using that member account.",
    },
    {
      whose: "the reader's own account",
      savedByEmail: adminSession.email,
      start: "If this wasn't you, someone else might be using your account.",
    },
  ])(
    "says what to do about a change from $whose, while it is shown",
    async ({ savedByEmail, start }) => {
      // Given
      const settings = { ...saved, savedByEmail };
      const server = api({ ...settings, changeShownUntil: "2026-11-19T09:38:00Z" });
      const router = await open(server);
      const advice = page.getByText(
        `${start} Ask whoever runs this amplop to follow "When system email changes" in amplop's guide.`,
      );
      await expect.element(advice).toBeVisible();

      // When the server no longer shows it.
      server.on("GET", "/api/v0/system-email", () => data({ settings }));
      await router.options.context.queryClient.refetchQueries();

      // Then
      await expect.element(advice).not.toBeInTheDocument();
      await expect.element(summary().last()).toBeVisible();
    },
  );

  it("names what the saved settings leave out", async () => {
    // When
    await open(api({ ...saved, security: "none", username: "", hasPassword: false }));

    // Then
    await expect.element(page.getByText("None, not encrypted", { exact: true })).toBeVisible();
    await expect.element(page.getByText("None, no sign-in", { exact: true })).toBeVisible();
    await expect.element(page.getByText("None", { exact: true })).toBeVisible();
  });

  it.each([
    {
      password: "a saved password",
      hasPassword: true,
      said: "Leave empty to keep the saved password. Changing the server, port, or username needs it again.",
    },
    {
      password: "no saved password",
      hasPassword: false,
      said: "The password for this username. Some providers call it an app password.",
    },
  ])("says what to enter under Password with $password", async ({ hasPassword, said }) => {
    // Given
    await open(api({ ...saved, hasPassword }));

    // When
    await userEvent.click(button("Edit settings"));

    // Then
    await expect.element(page.getByText(said, { exact: true })).toBeVisible();
  });

  it.each([
    { mode: "TLS", said: "Encrypted from the start." },
    { mode: "STARTTLS", said: "Switches to an encrypted connection before signing in." },
    { mode: "None", said: "Not encrypted, so it can't sign in. For a local test server only." },
  ])("says under $mode what it does to the connection", async ({ mode, said }) => {
    // When
    await open(api());

    // Then
    await expect
      .element(page.getByRole("radio", { name: mode, exact: true }))
      .toHaveAccessibleDescription(said);
  });

  it("reads the settings once as it opens", async () => {
    const server = api(saved);
    await open(server);
    await expect.element(page.getByText("amplop <amplop@example.com>")).toBeVisible();

    // The page uses what its loader just read rather than reading it again.
    await new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)));
    expect(
      sent(server.requests).filter((request) => request === "GET /api/v0/system-email"),
    ).toHaveLength(1);
  });

  it("saves only, closes the form, and gives focus back to Edit settings", async () => {
    const server = api(saved);
    await open(server);
    await userEvent.click(button("Edit settings"));

    await userEvent.fill(field("From name"), "amplop team");
    await save("Save only");

    await expect.element(button("Edit settings")).toHaveFocus();
    await expect.element(page.getByText("amplop team <amplop@example.com>")).toBeVisible();
    await expect
      .element(page.getByText("Settings saved. Send a test message to check them."))
      .toBeVisible();
    await expect.element(page.getByText("Not confirmed", { exact: true })).toBeVisible();
    // The port goes as a number, the password left out keeps the saved one.
    expect(server.requests.flatMap(({ body }) => (body === undefined ? [] : [body]))).toEqual([
      expect.objectContaining({
        port: 465,
        password: "",
        fromName: "amplop team",
        currentPassword: accountPassword,
      }),
    ]);
    expect(sent(server.requests)).not.toContain("POST /api/v0/system-email/test-message");
  });

  // Nothing visible says it. web/AGENTS.md, "Reading and writing data": a write
  // marks the reads it changes out of date.
  it("marks how maintenance can end out of date after a save", async () => {
    // Given
    const { queryClient } = (await open(api(saved))).options.context;
    queryClient.setQueryData(getGetMaintenanceSettingsQueryKey(), { data: restoredMaintenance });
    await userEvent.click(button("Edit settings"));
    await userEvent.fill(field("From name"), "amplop team");

    // When
    await save("Save only");

    // Then
    await expect.element(button("Edit settings")).toBeVisible();
    expect(queryClient.getQueryState(getGetMaintenanceSettingsQueryKey())?.isInvalidated).toBe(
      true,
    );
  });

  // DESIGN.md "Feedback", "Asking first": the form says what else a save changes.
  it("says above its buttons that a save pauses an open registration", async () => {
    // Given
    await open(api(saved));

    // When
    await userEvent.click(button("Edit settings"));

    // Then
    const note = page.getByText(/Until then, registration is paused if it's open\.$/);
    await expect.element(note).toBeVisible();
    expect(button("Save only")).toBeBelow(note);
  });

  it("says nothing of a pause where the settings have no passed test to lose", async () => {
    // Given
    await open(api({ ...saved, testedAt: null }));

    // When
    await userEvent.click(button("Edit settings"));

    // Then
    await expect.element(button("Save only")).toBeVisible();
    expect(page.getByText(/registration is paused/).query()).toBeNull();
  });

  it("no longer asks for a test once one is sent, whatever it says", async () => {
    // Given
    await open(api(saved, { status: "failed", reason: "auth" }));
    await userEvent.click(button("Edit settings"));
    await userEvent.fill(field("From name"), "amplop team");
    await save("Save only");
    await expect
      .element(answer("Mail server"))
      .toHaveTextContent("Settings saved. Send a test message to check them.");

    // When
    await userEvent.click(button("Send test message"));

    // Then
    await expect
      .element(answer("Test message"))
      .toHaveTextContent(
        "Couldn't sign in to the mail server. Check the username and password, and that your provider lets apps sign in with a password.",
      );
    expect(answer("Mail server")).toHaveTextContent("Settings saved.");
  });

  it("answers a save and a test message in green, and a screen reader announces both", async () => {
    // Given: statuses that are there before their words, or they may be missed.
    await open(api(saved));
    await expect.element(button("Edit settings")).toBeVisible();
    const [server, test] = ["Mail server", "Test message"].map((name) => answer(name).element());
    await userEvent.click(button("Edit settings"));
    await userEvent.fill(field("From name"), "amplop team");

    // When
    await save("Save and send test");

    // Then
    const [savedText, passedText] = [
      "Settings saved.",
      "The mail server accepted the test message. Check the inbox of ana@example.com.",
    ];
    await expect.element(answer("Test message")).toHaveTextContent(passedText);
    expect(answer("Test message").element()).toBe(test);
    await expect.element(answer("Mail server")).toHaveTextContent(savedText);
    expect(answer("Mail server").element()).toBe(server);
    // Both changes are in effect (DESIGN.md "Feedback").
    expect(colourOf(savedText)).toBe(themeColor("success"));
    expect(colourOf(passedText)).toBe(themeColor("success"));
  });

  it.each<{ test: string; answered: SystemEmailTestMessageResult; words: string }>([
    {
      test: "a failed test",
      answered: { status: "failed", reason: "connect" },
      words: "Couldn't connect to the mail server. Check the server and port.",
    },
    {
      test: "a passed test",
      answered: { status: "accepted" },
      words: "The mail server accepted the test message. Check the inbox of ana@example.com.",
    },
  ])(
    "brings the answer to $test after a save into sight on a phone",
    async ({ answered, words }) => {
      // Given
      await page.viewport(phoneSize.width, phoneSize.height);
      await open(api(saved, answered));
      await userEvent.click(button("Edit settings"));
      await userEvent.fill(field("From name"), "amplop team");

      // When
      await save("Save and send test");

      // Then
      await expect.element(answer("Test message")).toHaveTextContent(words);
      await expect.element(answer("Test message")).toBeInViewport({ ratio: 1 });
      await expect.element(button("Send test message")).toHaveFocus();
    },
  );

  it("leaves the page where it is when a test's answer comes while the settings are edited", async () => {
    // Given
    const answered = held();
    await page.viewport(phoneSize.width, phoneSize.height);
    const server = api(saved);
    server.once("POST", "/api/v0/system-email/test-message", async (_, earlier) => {
      await answered.promise;
      return earlier();
    });
    await open(server);
    await userEvent.click(button("Send test message"));
    await userEvent.click(button("Edit settings"));
    await userEvent.fill(field("Server"), "smtp.example.org");
    await expect.element(field("Server")).toBeInViewport({ ratio: 1 });

    // When
    answered.resolve();

    // Then
    await expect
      .element(answer("Test message"))
      .toMatchTextContent(/^The mail server accepted the test message\./u);
    await twoFrames();
    await expect.element(field("Server")).toBeInViewport({ ratio: 1 });
    await expect.element(field("Server")).toHaveFocus();
  });

  it("saves and sends a test, from the button or Enter in a field", async () => {
    const server = api(saved);
    await open(server);
    await userEvent.click(button("Edit settings"));

    await userEvent.type(field("From name"), " team{Enter}");
    await answerPasswordDialog("Save and send test");

    await expect
      .element(
        page.getByText(
          "The mail server accepted the test message. Check the inbox of ana@example.com.",
        ),
      )
      .toBeVisible();
    await expect.element(page.getByText("Tested", { exact: true })).toBeVisible();
    expect(sent(server.requests).filter((request) => !request.startsWith("GET"))).toEqual([
      "PUT /api/v0/system-email",
      "POST /api/v0/system-email/test-message",
    ]);
    await expect.element(button("Send test message")).toHaveFocus();
  });

  it("takes a test's result away once the recipient is edited", async () => {
    // Given
    await open(api(saved));
    await userEvent.click(button("Send test message"));
    await expect
      .element(answer("Test message"))
      .toHaveTextContent(
        "The mail server accepted the test message. Check the inbox of ana@example.com.",
      );

    // When
    await userEvent.type(field("Recipient"), "x");

    // Then
    await expect.element(answer("Test message")).toBeEmptyDOMElement();
  });

  it("moves focus to an invalid recipient when Save and send test cannot send", async () => {
    const server = api(saved);
    await open(server);
    await userEvent.click(button("Edit settings"));
    await userEvent.fill(field("Recipient"), "ana");
    await userEvent.fill(field("From name"), "amplop team");

    await save("Save and send test");

    await expect.element(field("Recipient")).toHaveFocus();
    await expect.element(field("Recipient")).toHaveAttribute("aria-invalid", "true");
    expect(sent(server.requests)).not.toContain("POST /api/v0/system-email/test-message");
  });

  it("keeps the form open after a lost answer, and Cancel shows what was saved", async () => {
    const server = api(saved);
    // The server saves, and its answer is lost.
    server.once("PUT", "/api/v0/system-email", async (_, earlier) => {
      await earlier();
      return lose();
    });
    await open(server);
    await userEvent.click(button("Edit settings"));

    await userEvent.fill(field("From name"), "amplop team");
    const reads = () =>
      sent(server.requests).filter((request) => request === "GET /api/v0/system-email");
    const readsBefore = reads().length;
    await save("Save and send test");

    await expect
      .element(dialog().getByText(/The settings might not have been saved\. Save them again\./))
      .toBeVisible();
    // The page reads what is saved now, and sends no test.
    await waitFor(() => expect(reads()).toHaveLength(readsBefore + 1));
    expect(sent(server.requests)).not.toContain("POST /api/v0/system-email/test-message");

    await userEvent.click(dialog().getByRole("button", { name: "Cancel", exact: true }));
    await expect.element(field("From name")).toBeEnabled();
    await expect.element(button("Save and send test")).toBeEnabled();
    await userEvent.click(button("Cancel"));

    await expect.element(page.getByText("amplop team <amplop@example.com>")).toBeVisible();
    await expect.element(page.getByText("Not confirmed", { exact: true })).toBeVisible();
  });

  it("moves a usual port with Security and keeps a typed one", async () => {
    await open(api(saved));
    await userEvent.click(button("Edit settings"));

    await userEvent.click(page.getByText("STARTTLS", { exact: true }));
    await expect.element(field("Port")).toHaveValue("587");
    await expect
      .element(field("Port"))
      .toHaveAccessibleDescription("Changed to 587, the usual port for STARTTLS.");

    await userEvent.fill(field("Port"), "2525");
    await userEvent.click(page.getByText("TLS", { exact: true }));
    await expect.element(field("Port")).toHaveValue("2525");
    await expect
      .element(field("Port"))
      .toHaveAccessibleDescription("The usual port for TLS is 465.");
  });

  // A manager would fill in the administrator's amplop sign-in, which
  // amplop would then send to the mail server, or save the server's as it.
  it("keeps password managers out of the mail server's sign-in", async () => {
    await open(api());

    const password = page.getByLabelText("Password", { exact: true });
    await expect.element(password).toBeVisible();
    for (const control of [field("Username (optional)"), password]) {
      expect(control.element()).toHaveAttribute("data-1p-ignore");
      expect(control.element()).toHaveAttribute("data-lpignore", "true");
      expect(control.element()).toHaveAttribute("data-bwignore");
      expect(control.element()).toHaveAttribute("data-form-type", "other");
    }
    // Browsers ignore "off" on a password; "new-password" keeps them from
    // filling a saved one.
    await expect.element(password).toHaveAttribute("autocomplete", "new-password");
  });

  it("opens the form at once when nothing is saved, with nothing to cancel", async () => {
    await open(api());

    await expect.element(page.getByText("Not set up", { exact: true })).toBeVisible();
    await expect.element(field("Server")).toBeVisible();
    await expect.element(field("Port")).toHaveValue("587");
    expect(button("Cancel").elements()).toHaveLength(0);
    await expect
      .element(page.getByText("Save the settings before sending a test message."))
      .toBeVisible();
    await expect.element(button("Send test message")).toBeDisabled();
  });

  it("asks before leaving with changes, and not after typing them back", async () => {
    const router = await open(api(saved));
    await userEvent.click(button("Edit settings"));

    await userEvent.fill(field("From name"), "amplop team");
    void router.navigate({ to: "/settings/security" });
    await expect
      .element(page.getByRole("alertdialog", { name: "Discard your changes?" }))
      .toBeVisible();
    await userEvent.click(button("Keep editing"));
    await expect.element(field("From name")).toHaveValue("amplop team");

    await userEvent.fill(field("From name"), "amplop");
    await router.navigate({ to: "/settings/security" });
    await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();
  });

  it("keeps typed settings when the session ends on a save, and signs in back here", async () => {
    const server = api(saved);
    const router = await open(server);
    await userEvent.click(button("Edit settings"));
    await userEvent.fill(field("From name"), "amplop team");

    server.session = undefined;
    await save("Save only");

    const banner = page.getByRole("region", { name: "Signed out" });
    await expect.element(banner).toBeVisible();
    expect(banner.element().textContent).toContain("Copy what you need, then sign in.");
    // Under it the typed settings could not be copied.
    await expect.element(dialog()).not.toBeInTheDocument();
    // A read of the settings now would only be refused as well.
    const asked = sent(server.requests);
    const put = asked.indexOf("PUT /api/v0/system-email");
    expect(asked.slice(put)).not.toContain("GET /api/v0/system-email");
    await expect.element(field("From name")).toHaveValue("amplop team");
    expect(router.state.location.pathname).toBe("/settings/system-email");

    // The leave warning asks, since the typed settings go with the page.
    await userEvent.click(banner.getByRole("link", { name: "sign in" }));
    await userEvent.click(
      page.getByRole("alertdialog").getByRole("button", { name: "Discard changes" }),
    );

    await expect
      .element(page.getByText("You've been signed out. Sign in to continue."))
      .toBeVisible();
    expect(router.state.location.pathname).toBe("/sign-in");
    expect(router.state.location.search).toEqual({ redirect: "/settings/system-email" });
    expect(router.state.location.state.sessionEnded).toBe(true);
  });

  // AGENTS.md "Reading and writing data": the banner says it.
  it("says nothing of a refresh that fails as the session has ended, on a page kept for typed settings", async () => {
    // Given
    const server = api(saved);
    const router = await open(server);
    await userEvent.click(button("Edit settings"));
    await userEvent.fill(field("From name"), "amplop team");
    server.session = undefined;
    await save("Save only");
    await expect.element(page.getByRole("region", { name: "Signed out" })).toBeVisible();

    // When
    await router.options.context.queryClient.refetchQueries();

    // Then
    await twoFrames();
    expect(page.getByText(/Couldn't check the system email settings\./).query()).toBeNull();
  });

  it("opens sign-in when the session ended before the page first drew", async () => {
    // The guard's session read passes; the settings read finds it ended,
    // as when another tab signed out between the two. The loader's 401
    // comes before any page has drawn, so the rule leaves it to the
    // router's view; the frame's own reads, made once it draws, get a 401
    // on a page that needs a session, and the rule opens sign-in.
    const server = api(saved);
    server.once("GET", "/api/v0/sessions/current", () => {
      const session = server.session;
      server.session = undefined;
      return data(session);
    });
    const router = await open(server);

    await expect
      .element(page.getByText("You've been signed out. Sign in to continue."))
      .toBeVisible();
    expect(router.state.location.pathname).toBe("/sign-in");
    expect(router.state.location.search).toEqual({ redirect: "/settings/system-email" });
  });

  it("opens sign-in when the session ends on a test message", async () => {
    const server = api(saved);
    const router = await open(server);
    await expect.element(button("Send test message")).toBeEnabled();

    server.session = undefined;
    await userEvent.click(button("Send test message"));

    await expect
      .element(page.getByText("You've been signed out. Sign in to continue."))
      .toBeVisible();
    expect(router.state.location.pathname).toBe("/sign-in");
    expect(router.state.location.search).toEqual({ redirect: "/settings/system-email" });
  });

  it("says why a test failed, and that the settings have not passed one", async () => {
    await open(api(saved, { status: "failed", reason: "auth" }));
    await expect.element(button("Send test message")).toBeEnabled();

    await userEvent.click(button("Send test message"));

    const why =
      "Couldn't sign in to the mail server. Check the username and password, and that your provider lets apps sign in with a password.";
    await expect.element(answer("Test message")).toHaveTextContent(why);
    expect(colourOf(why)).toBe(themeColor("destructive"));
    // Nothing was saved, so nothing says so.
    expect(answer("Mail server")).toHaveTextContent("");
    await expect.element(page.getByText("These settings haven't passed a test yet.")).toBeVisible();
    await expect.element(page.getByText("Not confirmed", { exact: true })).toBeVisible();
  });

  it("says when to try again after too many test messages, and that the settings are still tested", async () => {
    // Given
    const server = api(saved);
    server.on("POST", "/api/v0/system-email/test-message", () =>
      problem(tooManyRequests, "/api/v0/problems/test-message-throttled", {
        detail: "Too many test messages were sent recently.",
        retryAfter: 600,
      }),
    );
    await open(server);

    // When
    await userEvent.click(button("Send test message"));

    // Then
    await expect
      .element(page.getByRole("alert"))
      .toMatchTextContent(/^Too many test messages were sent recently\. Try again after /u);
    await expect.element(page.getByText("Tested", { exact: true })).toBeVisible();
  });

  it("offers another test when the answer to one is lost", async () => {
    // Given
    const server = api(saved);
    server.on("POST", "/api/v0/system-email/test-message", () => lose());
    await open(server);
    await expect.element(button("Send test message")).toBeEnabled();

    // When
    await userEvent.click(button("Send test message"));

    // Then
    await expect
      .element(page.getByRole("alert"))
      .toHaveTextContent(
        "Can't reach amplop. The test message might not have been sent. Send another one.",
      );
  });

  it("keeps the summary when a refresh fails, says so, and recovers on Try again", async () => {
    const server = api(saved);
    const router = await open(server);
    await expect.element(page.getByText("amplop <amplop@example.com>")).toBeVisible();

    server.on("GET", "/api/v0/system-email", () =>
      problem(fault, "/api/v0/problems/internal-error"),
    );
    await router.options.context.queryClient.refetchQueries();

    await expect
      .element(page.getByText(/Couldn't check the system email settings\./))
      .toBeVisible();
    await expect.element(page.getByText("amplop <amplop@example.com>")).toBeVisible();

    server.on("GET", "/api/v0/system-email", () => data({ settings: saved }));
    await userEvent.click(button("Try again"));
    await expect
      .element(page.getByText(/Couldn't check the system email settings\./))
      .not.toBeInTheDocument();
  });

  it("keeps a save waiting while a test message sends", async () => {
    const test = held();
    const server = api(saved);
    server.once("POST", "/api/v0/system-email/test-message", async (_, earlier) => {
      await test.promise;
      return earlier();
    });
    await open(server);
    await userEvent.click(button("Send test message"));
    await expect.element(button("Sending...")).toBeVisible();

    await userEvent.click(button("Edit settings"));
    await userEvent.fill(field("From name"), "amplop team");
    await expect.element(button("Save and send test")).toBeDisabled();
    await expect.element(button("Save only")).toBeDisabled();

    test.resolve();
    await expect.element(button("Save and send test")).toBeEnabled();
    await save("Save and send test");
    await expect.element(page.getByText("amplop team <amplop@example.com>")).toBeVisible();
    await waitFor(() =>
      expect(
        sent(server.requests).filter(
          (request) => request === "POST /api/v0/system-email/test-message",
        ),
      ).toHaveLength(2),
    );
  });
});

/**
 * edit opens System email on server, and its form with another From name.
 */
async function edit(server: Server) {
  const router = await open(server);
  await userEvent.click(button("Edit settings"));
  await userEvent.fill(field("From name"), "amplop team");
  return router;
}

// backend/internal/identity/README.md "Decisions across features": a change of
// system email asks for the account's password.
describe("Saving system email", () => {
  it.each<{ name: SaveButton }>([{ name: "Save and send test" }, { name: "Save only" }])(
    "asks for the password at $name, in that button's words, and sends nothing yet",
    async ({ name }) => {
      // Given
      const server = api(saved);
      await edit(server);

      // When
      await userEvent.click(button(name));

      // Then
      await expect
        .element(page.getByRole("dialog", { name: "Save the system email settings?" }))
        .toBeVisible();
      await expect
        .element(dialog().getByLabelText("Your amplop password", { exact: true }))
        .toHaveAccessibleDescription(
          "Enter the password you sign in with, since password reset links go through this mail server.",
        );
      await expect.element(dialog().getByRole("button", { name, exact: true })).toBeVisible();
      // The account a password manager fills the password of.
      expect(dialog().element().querySelector("input[autocomplete=username]")).toHaveProperty(
        "value",
        "ana@example.com",
      );
      expect(writes(server)).toEqual([]);
    },
  );

  it("asks for the password at a first save too, and shows what it saved", async () => {
    // Given a form filled in where nothing is saved.
    const server = api();
    await open(server);
    await userEvent.fill(field("Server"), "smtp.example.com");
    await userEvent.fill(field("From address"), "amplop@example.com");
    await userEvent.fill(field("From name"), "amplop");

    // When
    await save("Save only");

    // Then
    await expect.element(page.getByText("amplop <amplop@example.com>")).toBeVisible();
    await expect.element(button("Edit settings")).toHaveFocus();
    expect(writes(server)).toEqual(["PUT /api/v0/system-email"]);
  });

  it("sends nothing on Cancel, and gives focus back to the field Enter was pressed in", async () => {
    // Given
    const server = api(saved);
    await edit(server);
    await userEvent.type(field("From name"), "{Enter}");

    // When
    await userEvent.click(dialog().getByRole("button", { name: "Cancel", exact: true }));

    // Then
    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.element(field("From name")).toHaveFocus();
    await expect.element(field("From name")).toHaveValue("amplop team");
    expect(writes(server)).toEqual([]);
  });

  it("keeps no password in memory once it is saved", async () => {
    // Given
    const router = await edit(api(saved));

    // When
    await save("Save only");

    // Then: nothing visible says that the sent passwords are gone.
    await expect.element(page.getByText("amplop team <amplop@example.com>")).toBeVisible();
    const sentWrites = router.options.context.queryClient.getMutationCache();
    await expect.poll(() => sentWrites.getAll()).toEqual([]);
  });

  it("shows a refused setting at its field in the form, which takes focus", async () => {
    // Given
    const server = api(saved);
    const refusal = "Enter a host name without control characters.";
    server.once("PUT", "/api/v0/system-email", () =>
      problem(unprocessable, "/api/v0/problems/validation-error", {
        errors: [{ location: "body.host", message: refusal }],
      }),
    );
    await edit(server);

    // When
    await save("Save only");

    // Then
    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.element(field("Server")).toHaveFocus();
    await expect.element(field("Server")).toHaveAttribute("aria-invalid", "true");
    await expect
      .element(field("Server"))
      .toHaveAccessibleDescription(`The SMTP host name, like smtp.example.com. ${refusal}`);
    await expect.element(field("From name")).toHaveValue("amplop team");
  });

  it("says a refusal that no password mends under the form's buttons", async () => {
    // Given
    const server = api(saved);
    server.once("PUT", "/api/v0/system-email", () =>
      problem(forbidden, "/api/v0/problems/forbidden", {
        detail: "Only administrators can do this.",
      }),
    );
    await edit(server);

    // When
    await save("Save only");

    // Then
    await expect.element(dialog()).not.toBeInTheDocument();
    const failure = page.getByRole("alert");
    await expect.element(failure).toHaveTextContent("Only administrators can do this.");
    await expect.element(failure).toBeBelow(button("Save only"));
  });

  it("takes that refusal away at the next press", async () => {
    // Given
    const server = api(saved);
    server.once("PUT", "/api/v0/system-email", () => problem(forbidden));
    await edit(server);
    await save("Save only");
    const failure = page.getByRole("alert");
    await expect.element(failure).not.toBeEmptyDOMElement();
    await expect.element(dialog()).not.toBeInTheDocument();

    // When
    await userEvent.click(button("Save only"));
    await userEvent.click(dialog().getByRole("button", { name: "Cancel", exact: true }));

    // Then
    await expect.element(dialog()).not.toBeInTheDocument();
    expect(failure.query()).toBeNull();
  });

  it("takes that refusal away at an edit", async () => {
    // Given
    const server = api(saved);
    server.once("PUT", "/api/v0/system-email", () => problem(forbidden));
    await edit(server);
    await save("Save only");
    const failure = page.getByRole("alert");
    await expect.element(failure).not.toBeEmptyDOMElement();
    await expect.element(dialog()).not.toBeInTheDocument();

    // When
    await userEvent.fill(field("From name"), "amplop crew");

    // Then
    await expect.element(failure).not.toBeInTheDocument();
  });

  it("keeps the result of an earlier test after a save that was refused", async () => {
    // Given
    const server = api(saved);
    server.once("PUT", "/api/v0/system-email", wrongPassword);
    await open(server);
    await userEvent.click(button("Send test message"));
    const accepted = page.getByText(/^The mail server accepted the test message\./u);
    await expect.element(accepted).toBeVisible();
    await userEvent.click(button("Edit settings"));
    await userEvent.fill(field("From name"), "amplop team");

    // When
    await save("Save only");

    // Then
    await expect.element(dialog().getByText(wrongPasswordText)).toBeVisible();
    await expect.element(accepted).toBeInTheDocument();
  });

  it("hides the result of an earlier test after a save that might have landed", async () => {
    // Given
    const server = api(saved);
    server.once("PUT", "/api/v0/system-email", () => lose());
    await open(server);
    await userEvent.click(button("Send test message"));
    const accepted = page.getByText(/^The mail server accepted the test message\./u);
    await expect.element(accepted).toBeVisible();
    await userEvent.click(button("Edit settings"));
    await userEvent.fill(field("From name"), "amplop team");

    // When
    await save("Save only");

    // Then
    await expect.element(dialog().getByRole("alert")).toBeVisible();
    expect(accepted.query()).toBeNull();
  });

  it("shows what is saved after a save whose answer was lost, also when a wrong password follows", async () => {
    // Given a save that landed, whose answer was lost, and the read after it,
    // which the next save cancels.
    const server = api(saved);
    server.once("PUT", "/api/v0/system-email", async (_, earlier) => {
      await earlier();
      return lose();
    });
    await edit(server);
    server.once("GET", "/api/v0/system-email", () => new Promise<Response>(() => {}));
    await save("Save only");
    await expect.element(dialog().getByRole("alert")).toBeVisible();
    server.once("PUT", "/api/v0/system-email", wrongPassword);

    // When a wrong password follows, and the administrator gives up.
    await answerPasswordDialog("Save only");
    await expect.element(dialog().getByText(wrongPasswordText)).toBeVisible();
    await userEvent.click(dialog().getByRole("button", { name: "Cancel", exact: true }));
    await expect.element(dialog()).not.toBeInTheDocument();
    await userEvent.click(button("Cancel"));

    // Then
    await expect.element(page.getByText("amplop team <amplop@example.com>")).toBeVisible();
    await expect.element(page.getByText("Not confirmed", { exact: true })).toBeVisible();
  });

  it("saves nothing and asks nothing where nothing changed", async () => {
    // Given a value typed and typed back.
    const server = api(saved);
    await edit(server);
    await userEvent.fill(field("From name"), saved.fromName);

    // When
    await userEvent.click(button("Save only"));

    // Then
    await expect.element(answer("Mail server")).toHaveTextContent("No changes to save.");
    // Green says that a change is now in effect (DESIGN.md "Feedback").
    expect(colourOf("No changes to save.")).toBe(themeColor("foreground"));
    await expect.element(button("Edit settings")).toHaveFocus();
    await expect.element(page.getByText("Tested", { exact: true })).toBeVisible();
    expect(dialog().query()).toBeNull();
    expect(writes(server)).toEqual([]);
  });

  it("only sends the test at Save and send test where nothing changed, and says no save", async () => {
    // Given
    const server = api(saved);
    await open(server);
    await userEvent.click(button("Edit settings"));

    // When
    await userEvent.click(button("Save and send test"));

    // Then
    await expect
      .element(answer("Test message"))
      .toHaveTextContent(
        "The mail server accepted the test message. Check the inbox of ana@example.com.",
      );
    expect(answer("Mail server")).toHaveTextContent("No changes to save.");
    expect(dialog().query()).toBeNull();
    expect(writes(server)).toEqual(["POST /api/v0/system-email/test-message"]);
  });

  it("asks where only the mail server's password was typed", async () => {
    // Given
    const server = api(saved);
    await open(server);
    await userEvent.click(button("Edit settings"));
    await userEvent.fill(page.getByLabelText("Password", { exact: true }), "a new app password");

    // When
    await save("Save only");

    // Then
    await expect
      .element(answer("Mail server"))
      .toHaveTextContent("Settings saved. Send a test message to check them.");
    expect(server.requests.find((request) => request.method === "PUT")?.body).toEqual(
      expect.objectContaining({
        password: "a new app password",
        currentPassword: accountPassword,
      }),
    );
  });

  it("asks at a form as it opened once other settings were saved elsewhere", async () => {
    // Given an open form, and another save the page has read since.
    const server = api(saved);
    const router = await open(server);
    await userEvent.click(button("Edit settings"));
    server.on("GET", "/api/v0/system-email", () =>
      data({ settings: { ...saved, fromName: "someone else's" } }),
    );
    await router.options.context.queryClient.refetchQueries();

    // When
    await userEvent.click(button("Save only"));

    // Then
    await expect.element(dialog()).toBeVisible();
  });

  it("asks where the page can't know what is saved, after an answer and the read after it were lost", async () => {
    // Given a save that landed, and the old values typed back.
    const server = api(saved);
    server.once("PUT", "/api/v0/system-email", async (_, earlier) => {
      await earlier();
      return lose();
    });
    await edit(server);
    server.on("GET", "/api/v0/system-email", () => lose());
    await save("Save only");
    await expect.element(dialog().getByRole("alert")).toBeVisible();
    await userEvent.click(dialog().getByRole("button", { name: "Cancel", exact: true }));
    await expect.element(dialog()).not.toBeInTheDocument();
    await userEvent.fill(field("From name"), saved.fromName);

    // When
    await userEvent.click(button("Save only"));

    // Then
    await expect.element(dialog()).toBeVisible();
    expect(page.getByText("No changes to save.").query()).toBeNull();
  });
});
