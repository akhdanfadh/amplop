import { describe, expect, it } from "vite-plus/test";
import { page, userEvent, type Locator } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { RouterProvider } from "@tanstack/react-router";
import {
  NewRegistrationSettings,
  type RegistrationSettings,
  type SystemEmailSettings,
  type SystemEmailTestMessageResult,
} from "@/api/generated/model";
import {
  accountPassword,
  answerPasswordDialog,
  wrongPassword,
  wrongPasswordText,
} from "@/features/identity/test/helpers";
import { appRouter } from "@/test/app-router";
import { holdClosing } from "@/test/hold-closing";
import { boxOfWords } from "@/test/layout";
import {
  adminSession,
  data,
  fakeServer,
  held,
  holdReads,
  lose,
  problem,
  type Server,
} from "@/test/server";
import { doubleTextSize } from "@/test/text-size";
import { narrowestWidth, railSize } from "@/test/viewport";

const conflict = 409;
const fault = 500;
const testedAt = "2026-11-12T09:38:00Z";
const systemEmail: SystemEmailSettings = {
  host: "smtp.example.com",
  port: 587,
  security: "starttls",
  username: "",
  hasPassword: false,
  fromAddress: "amplop@example.com",
  fromName: "amplop",
  testedAt,
  savedAt: "2026-11-12T09:38:00Z",
  savedByEmail: "ana@example.com",
  changeShownUntil: null,
};

/**
 * Api is the fake server and what it holds: opened, whether an
 * administrator opened registration, and systemEmail, the saved settings,
 * whose testedAt says whether they passed a test. A test changes either
 * as another tab would.
 */
type Api = { server: Server; opened: boolean; systemEmail: SystemEmailSettings };

/**
 * registrationOf returns the settings the API shows for state.
 */
function registrationOf(state: Api): RegistrationSettings {
  const tested = state.systemEmail.testedAt !== null;
  return {
    status: state.opened ? (tested ? "open" : "paused") : "closed",
    systemEmailTested: tested,
    allowedActions: tested ? ["open", "close"] : ["close"],
  };
}

/**
 * api returns a fake server for an administrator, with registration
 * opened or closed and system email saved, tested or not. Opening needs
 * tested system email; a system email save clears its test, which pauses
 * an open registration; a test message answers test, and passes or clears
 * the test with it.
 */
function api(
  registration: "open" | "closed",
  email: "tested" | "untested",
  test: SystemEmailTestMessageResult = { status: "accepted" },
): Api {
  const server = fakeServer(adminSession);
  const state: Api = {
    server,
    opened: registration === "open",
    systemEmail: { ...systemEmail, testedAt: email === "tested" ? testedAt : null },
  };
  server.on("GET", "/api/v0/registration/settings", () => data(registrationOf(state)));
  server.on("PUT", "/api/v0/registration/settings", ({ body }) => {
    const opening = NewRegistrationSettings.parse(body).open;
    if (opening && state.systemEmail.testedAt === null)
      return problem(conflict, "/api/v0/problems/system-email-not-tested", {
        detail: "Send a test message that passes first.",
      });
    state.opened = opening;
    return data(registrationOf(state));
  });
  server.on("GET", "/api/v0/system-email", () => data({ settings: state.systemEmail }));
  server.on("PUT", "/api/v0/system-email", () => {
    state.systemEmail = { ...state.systemEmail, testedAt: null };
    return data({ settings: state.systemEmail });
  });
  server.on("POST", "/api/v0/system-email/test-message", () => {
    state.systemEmail = {
      ...state.systemEmail,
      testedAt: test.status === "accepted" ? "2026-11-15T10:00:00Z" : null,
    };
    return data(test);
  });
  return state;
}

/**
 * serverFault is a server fault, as the API words one, with its request's code.
 */
function serverFault(): Response {
  const answer = problem(fault, "/api/v0/problems/internal-error", {
    detail: "Something went wrong on our side.",
  });
  answer.headers.set("X-Request-ID", "req-7");
  return answer;
}

/**
 * The router of the page open now, whose reads reread marks.
 */
let opened: Awaited<ReturnType<typeof appRouter>> | undefined;

/**
 * open renders the app at Registration, its requests answered by server,
 * and returns its router.
 */
async function open(server: Server) {
  const router = await appRouter("/settings/registration", server);
  opened = router;
  await render(<RouterProvider router={router} />);
  return router;
}

/**
 * reread marks every read out of date, so the page reads its own again,
 * as it does e.g. on returning to the window.
 */
async function reread(): Promise<void> {
  await opened?.options.context.queryClient.invalidateQueries();
}

const button = (name: string) => page.getByRole("button", { name, exact: true });
const dialog = () => page.getByRole("alertdialog");
const passwordDialog = () => page.getByRole("dialog");

/**
 * changes returns the body of each change of registration server was sent.
 */
const changes = (server: Server) =>
  server.requests.filter(({ method }) => method === "PUT").map(({ body }) => body);

/**
 * pressUnder presses the button name inside region while a fading dialog covers
 * it: by a click event alone, as assistive technology presses.
 */
async function pressUnder(region: Locator, name: string): Promise<void> {
  const under = region.getByRole("button", { name, exact: true, includeHidden: true });
  await expect.element(under).toBeInTheDocument();
  under.element().dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }));
}

/**
 * confirmClose presses the button of the open question about closing.
 */
const confirmClose = () =>
  userEvent.click(dialog().getByRole("button", { name: "Close registration" }));

/**
 * saveSettings saves System email's open form, giving a password in the
 * dialog the save opens.
 */
async function saveSettings(): Promise<void> {
  // A save that changes nothing sends none.
  await userEvent.fill(
    page.getByRole("textbox", { name: "From name", exact: true }),
    "amplop team",
  );
  await userEvent.click(button("Save only"));
  await answerPasswordDialog("Save only");
}

/**
 * fillOf returns the colour element is filled with.
 */
const fillOf = (element: Element) => getComputedStyle(element).backgroundColor;

/**
 * frames waits for the browser to draw twice, e.g. after a scroll.
 */
function frames(): Promise<void> {
  return new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(() => done())));
}

describe("Registration", () => {
  // WCAG 2.2, 1.4.4: text at 200% loses nothing.
  it("keeps its button's words inside the page in the narrowest window with large text", async () => {
    // Given
    await page.viewport(narrowestWidth, railSize.height);
    doubleTextSize();

    // When
    await open(api("closed", "tested").server);

    // Then
    const says = "Open registration";
    await expect.element(button(says)).toBeVisible();
    expect(button(says)).toBeInside(page.getByRole("region", { name: "Sign-up" }));
    expect(boxOfWords(says)).toBeInside(button(says));
  });

  // WCAG 2.2, 1.4.4, and 1.4.10: nothing to scroll sideways for.
  it("keeps the question for the password inside the narrowest window with large text", async () => {
    // Given
    await page.viewport(narrowestWidth, railSize.height);
    doubleTextSize();
    const { server } = api("closed", "tested");
    server.on("PUT", "/api/v0/registration/settings", wrongPassword);
    await open(server);
    await userEvent.click(button("Open registration"));

    // When
    await answerPasswordDialog("Open registration");

    // Then
    const said = passwordDialog().getByText(wrongPasswordText);
    await expect.element(said).toBeVisible();
    for (const part of [
      said,
      passwordDialog().getByRole("heading"),
      passwordDialog().getByText(/^Anyone who can reach this amplop/),
      passwordDialog().getByLabelText("Your amplop password", { exact: true }),
      passwordDialog().getByRole("button", { name: "Open registration" }),
      passwordDialog().getByRole("button", { name: "Cancel" }),
    ])
      expect(part).toBeInside(passwordDialog());
    expect(passwordDialog()).not.toScrollSideways();
  });

  it("holds the change in its dialog until it is saved", async () => {
    const save = held();
    const { server } = api("closed", "tested");
    server.on("PUT", "/api/v0/registration/settings", async (_, earlier) => {
      await save.promise;
      return earlier();
    });
    await open(server);
    await expect.element(page.getByText("Closed", { exact: true })).toBeVisible();

    await userEvent.click(button("Open registration"));
    await answerPasswordDialog("Open registration");
    await expect.element(button("Opening...")).toBeVisible();
    await expect.element(button("Cancel")).toBeDisabled();
    // A change already sent can't be called back.
    await userEvent.keyboard("{Escape}");
    await expect.element(passwordDialog()).toBeVisible();

    save.resolve();
    await expect.element(passwordDialog()).not.toBeInTheDocument();
    await expect.element(page.getByText("Open", { exact: true })).toBeVisible();
    await expect.element(button("Close registration")).toHaveFocus();
    expect(changes(server)).toEqual([{ open: true, currentPassword: accountPassword }]);
  });

  it("says why opening asks for the password", async () => {
    // Given
    await open(api("closed", "tested").server);

    // When
    await userEvent.click(button("Open registration"));

    // Then
    await expect
      .element(
        passwordDialog().getByText(
          "Enter the password you sign in with, since this lets new people in.",
          { exact: true },
        ),
      )
      .toBeVisible();
  });

  it("asks about opening with a button of the same colour as the page's", async () => {
    // Given
    await open(api("closed", "tested").server);
    const opener = button("Open registration");
    await expect.element(opener).toBeVisible();
    const pressed = opener.element();
    const main = fillOf(pressed);

    // When
    await userEvent.click(pressed);

    // Then: once the page's button has faded back, no longer under the pointer.
    const confirm = passwordDialog().getByRole("button", { name: "Open registration" });
    await expect.element(confirm).toBeVisible();
    await expect.poll(() => fillOf(pressed)).toBe(main);
    expect(fillOf(confirm.element())).toBe(main);
  });

  it("asks about closing with a button that is neither the main one's colour nor Cancel's", async () => {
    // Given a paused registration, whose way to System email is the main button.
    await open(api("open", "untested").server);
    const link = page.getByRole("link", { name: "Go to System email" });
    await expect.element(link).toBeVisible();
    const main = fillOf(link.element());

    // When
    await userEvent.click(button("Close registration"));

    // Then
    const close = dialog().getByRole("button", { name: "Close registration" });
    await expect.element(close).toBeVisible();
    expect(fillOf(close.element())).not.toBe(main);
    expect(fillOf(close.element())).not.toBe(fillOf(button("Cancel").element()));
  });

  it("shows an opening at once, before registration is read again", async () => {
    // Given
    const { server } = api("closed", "tested");
    await open(server);
    await userEvent.click(button("Open registration"));
    holdReads(server, "/api/v0/registration/settings");

    // When
    await answerPasswordDialog("Open registration");

    // Then
    await expect.element(passwordDialog()).not.toBeInTheDocument();
    await expect.element(button("Close registration")).toBeVisible();
  });

  it("offers a password manager the signed-in account when opening asks", async () => {
    // Given
    await open(api("closed", "tested").server);

    // When
    await userEvent.click(button("Open registration"));

    // Then: hidden, so nothing visible says it.
    await expect.element(passwordDialog()).toBeVisible();
    const username = passwordDialog().element().querySelector("input[autocomplete=username]");
    expect(username).toHaveValue(adminSession.email);
    await expect
      .element(passwordDialog().getByRole("form", { name: "Open registration?" }))
      .toBeVisible();
  });

  it("says nothing of an earlier failure when closing is asked again", async () => {
    // Given
    const { server } = api("open", "tested");
    server.once("PUT", "/api/v0/registration/settings", serverFault);
    await open(server);
    await userEvent.click(button("Close registration"));
    await confirmClose();
    await expect.element(dialog().getByRole("alert")).toBeVisible();
    await userEvent.click(button("Cancel"));
    await expect.element(dialog()).not.toBeInTheDocument();

    // When
    await userEvent.click(button("Close registration"));

    // Then
    await expect.element(dialog()).toBeVisible();
    expect(dialog().getByRole("alert").elements()).toHaveLength(0);
  });

  it("stays closed after a wrong password, and opens with the right one", async () => {
    // Given
    const state = api("closed", "tested");
    state.server.once("PUT", "/api/v0/registration/settings", wrongPassword);
    await open(state.server);
    await userEvent.click(button("Open registration"));
    await answerPasswordDialog("Open registration");
    await expect.element(passwordDialog().getByText(wrongPasswordText)).toBeVisible();
    expect(state.opened).toBe(false);

    // When: another password, since the form refuses the same one again by
    // itself, and Enter, since a second click on one place so soon counts as a
    // double click's.
    await userEvent.fill(
      passwordDialog().getByLabelText("Your amplop password", { exact: true }),
      "the right password",
    );
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(passwordDialog()).not.toBeInTheDocument();
    await expect.element(button("Close registration")).toHaveFocus();
    expect(state.opened).toBe(true);
  });

  it("closes without asking for the password", async () => {
    // Given
    const state = api("open", "tested");
    await open(state.server);
    await userEvent.click(button("Close registration"));

    // When
    await confirmClose();

    // Then
    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.element(button("Open registration")).toHaveFocus();
    expect(changes(state.server)).toEqual([{ open: false }]);
  });

  it.each([
    { way: "Cancel", leave: () => userEvent.click(button("Cancel")) },
    {
      way: "the page leaves",
      leave: () => opened?.navigate({ to: "/settings/system-email" }),
    },
  ])("keeps no password in memory after $way", async ({ leave }) => {
    // Given a wrong password, which stays in the dialog.
    const { server } = api("closed", "tested");
    server.on("PUT", "/api/v0/registration/settings", wrongPassword);
    const router = await open(server);
    await userEvent.click(button("Open registration"));
    await answerPasswordDialog("Open registration");
    await expect.element(passwordDialog().getByText(wrongPasswordText)).toBeVisible();

    // When
    await leave();

    // Then: nothing visible says that the sent password is gone.
    await expect.element(passwordDialog()).not.toBeInTheDocument();
    const sentWrites = router.options.context.queryClient.getMutationCache();
    await expect.poll(() => sentWrites.getAll()).toEqual([]);
  });

  it("sends no second change when its button is pressed again as the dialog fades", async () => {
    // Given
    const state = api("open", "tested");
    await open(state.server);
    await userEvent.click(button("Close registration"));
    const letGo = holdClosing();
    await userEvent.click(dialog().getByRole("button", { name: "Close registration" }));
    await expect.poll(() => dialog().element().closest("[data-exiting]")).not.toBeNull();

    // When: by the keyboard, since a second click on one place counts as a
    // double click's.
    await expect
      .element(dialog().getByRole("button", { name: "Close registration" }))
      .toHaveFocus();
    await userEvent.keyboard("{Enter}");

    // Then
    letGo();
    await expect.element(dialog()).not.toBeInTheDocument();
    expect(changes(state.server)).toHaveLength(1);
    expect(state.opened).toBe(false);
  });

  it("closes the dialog of a close confirmed while the password dialog still fades", async () => {
    // Given registration just opened, its dialog fading, and a server that
    // takes its time over the next change.
    const state = api("closed", "tested");
    await open(state.server);
    await userEvent.click(button("Open registration"));
    const letGo = holdClosing();
    await answerPasswordDialog("Open registration");
    await expect.poll(() => passwordDialog().element().closest("[data-exiting]")).not.toBeNull();
    const answer = held();
    state.server.once("PUT", "/api/v0/registration/settings", async (_, earlier) => {
      await answer.promise;
      return earlier();
    });

    // When it is closed again, and the answer comes after the fade.
    await pressUnder(page.getByRole("main", { includeHidden: true }), "Close registration");
    await pressUnder(page.getByRole("alertdialog", { includeHidden: true }), "Close registration");
    await expect.poll(() => changes(state.server)).toHaveLength(2);
    letGo();
    await expect.element(passwordDialog()).not.toBeInTheDocument();
    answer.resolve();

    // Then
    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.element(button("Open registration")).toBeVisible();
    expect(state.opened).toBe(false);
  });

  it.each([
    {
      status: "closed",
      registration: "closed",
      email: "tested",
      said: "Closed. Visitors can't create a member account.",
    },
    {
      status: "open",
      registration: "open",
      email: "tested",
      said: "Open. Anyone who can reach this amplop can create a member account.",
    },
    {
      status: "paused",
      registration: "open",
      email: "untested",
      said: "Paused. Registration is open, but visitors can't ask for a sign-up link until a test message passes with the system email settings in use. Links already sent still work.",
    },
  ] as const)("says what $status means for visitors", async ({ registration, email, said }) => {
    // When
    await open(api(registration, email).server);

    // Then
    await expect.element(page.getByText(said, { exact: true })).toBeVisible();
  });

  it.each([
    {
      from: "closed",
      action: "Open registration",
      asked: passwordDialog,
      said: "Anyone who can reach this amplop can create a member account. Each member adds storage and sync work to this server.",
    },
    {
      from: "open",
      action: "Close registration",
      asked: dialog,
      said: "Sign-up links already sent stop working. Existing members keep their member accounts.",
    },
  ] as const)("says what follows before $action", async ({ from, action, asked, said }) => {
    // Given
    await open(api(from, "tested").server);

    // When
    await userEvent.click(button(action));

    // Then
    await expect.element(asked().getByText(said, { exact: true })).toBeVisible();
  });

  it.each([
    {
      status: "open",
      email: "tested",
      said: "Open, but nobody can create a member account during maintenance.",
    },
    {
      status: "paused",
      email: "untested",
      said: "Paused. Nobody can create a member account until maintenance ends and a test message passes with the system email settings in use.",
    },
  ] as const)("says what $status means during maintenance", async ({ email, said }) => {
    // Given
    const { server } = api("open", email);
    server.session = { ...adminSession, underMaintenance: true };

    // When
    await open(server);

    // Then
    await expect.element(page.getByText(said, { exact: true })).toBeVisible();
  });

  it("says before it opens that visitors wait for the end of maintenance", async () => {
    // Given
    const { server } = api("closed", "tested");
    server.session = { ...adminSession, underMaintenance: true };
    await open(server);

    // When
    await userEvent.click(button("Open registration"));

    // Then
    await expect
      .element(passwordDialog().getByLabelText("Your amplop password", { exact: true }))
      .toHaveAccessibleDescription(
        "Once maintenance ends, anyone who can reach this amplop can create a member account. Each member adds storage and sync work to this server. Enter the password you sign in with, since this lets new people in once maintenance ends.",
      );
  });

  // DESIGN.md "Buttons": the main one first.
  it("puts the way to System email before Close while registration is paused", async () => {
    // When
    await open(api("open", "untested").server);

    // Then
    await expect
      .element(page.getByRole("link", { name: "Go to System email" }))
      .toBeLeftOf(button("Close registration"));
  });

  it("explains a missing Open and leads to System email", async () => {
    await open(api("closed", "untested").server);

    await expect.element(page.getByText(/needs system email that passed a test/)).toBeVisible();
    await expect.element(button("Open registration")).not.toBeInTheDocument();
    await expect
      .element(page.getByRole("link", { name: "Go to System email" }))
      .toHaveAttribute("href", "/settings/system-email");
  });

  it("moves focus to System email when closing leaves no button", async () => {
    await open(api("open", "untested").server);
    await expect.element(page.getByText("Paused", { exact: true })).toBeVisible();

    await userEvent.click(button("Close registration"));
    await userEvent.click(dialog().getByRole("button", { name: "Close registration" }));

    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.element(page.getByText("Closed", { exact: true })).toBeVisible();
    await expect.element(page.getByRole("link", { name: "Go to System email" })).toHaveFocus();
  });

  it.each([
    {
      what: "a refused Open",
      from: "closed",
      action: "Open registration",
      asked: passwordDialog,
      send: () => answerPasswordDialog("Open registration"),
      answer: () =>
        problem(conflict, "/api/v0/problems/system-email-not-tested", {
          detail: "Send a test message that passes first.",
        }),
      said: "Couldn't open registration. Send a test message that passes first.",
    },
    {
      what: "an Open whose answer was lost",
      from: "closed",
      action: "Open registration",
      asked: passwordDialog,
      send: () => answerPasswordDialog("Open registration"),
      answer: () => lose(),
      said: "Can't reach amplop. Registration might not have been opened. Try again.",
    },
    {
      what: "a refused Close",
      from: "open",
      action: "Close registration",
      asked: dialog,
      send: confirmClose,
      answer: () => problem(conflict),
      said: "Couldn't close registration. It failed.",
    },
    {
      what: "a Close whose answer was lost",
      from: "open",
      action: "Close registration",
      asked: dialog,
      send: confirmClose,
      answer: () => lose(),
      said: "Can't reach amplop. Registration might not have been closed. Try again.",
    },
  ] as const)(
    "names the change after $what",
    async ({ from, action, asked, send, answer, said }) => {
      // Given
      const { server } = api(from, "tested");
      server.on("PUT", "/api/v0/registration/settings", answer);
      await open(server);
      await userEvent.click(button(action));

      // When
      await send();

      // Then
      await expect.element(asked().getByRole("alert")).toHaveTextContent(said);
    },
  );

  it("shows a failure in the dialog, where pressing again retries", async () => {
    const state = api("open", "tested");
    state.server.once("PUT", "/api/v0/registration/settings", serverFault);
    await open(state.server);

    await userEvent.click(button("Close registration"));
    await confirmClose();
    // A fault leaves it unknown whether the change was saved.
    await expect
      .element(dialog().getByRole("alert"))
      .toHaveTextContent(
        "Something went wrong on our side. Registration might not have been closed. Try again.",
      );
    await expect
      .element(dialog().getByText("Code for reporting this problem: req-7"))
      .toBeVisible();
    await expect.element(button("Close registration").last()).toHaveFocus();

    await userEvent.keyboard("{Enter}");
    await expect.element(dialog()).not.toBeInTheDocument();
    expect(state.opened).toBe(false);
  });

  it("keeps the page and says so when a refresh fails", async () => {
    const { server } = api("open", "tested");
    await open(server);

    await expect.element(button("Close registration")).toBeVisible();
    // The page's own reread, e.g. on returning to the window, fails.
    server.on("GET", "/api/v0/registration/settings", serverFault);
    await reread();
    await expect.element(page.getByText(/Couldn't refresh registration/)).toBeVisible();
    await expect.element(button("Close registration")).toBeVisible();
  });

  it("reads registration again after System email changed it", async () => {
    const read = held();
    const { server } = api("open", "tested");
    const router = await open(server);
    await expect.element(page.getByText("Open", { exact: true })).toBeVisible();

    await router.navigate({ to: "/settings/system-email" });
    await userEvent.click(button("Edit settings"));
    await saveSettings();
    await expect.element(button("Edit settings")).toBeVisible();
    // Back to Registration, whose read now waits: the page must not draw
    // the status it knows is out of date meanwhile.
    server.once("GET", "/api/v0/registration/settings", async (_, earlier) => {
      await read.promise;
      return earlier();
    });
    const back = router.navigate({ to: "/settings/registration" });
    await frames();
    expect(document.body.textContent).not.toMatch(/Anyone who can reach this amplop can create/);

    read.resolve();
    await back;
    await expect.element(page.getByText("Paused", { exact: true })).toBeVisible();
  });
});

describe("Registration, when things change elsewhere", () => {
  it("moves focus on when the action went away while its dialog was open", async () => {
    const state = api("closed", "tested");
    await open(state.server);

    await userEvent.click(button("Open registration"));
    await expect.element(passwordDialog()).toBeVisible();
    // Meanwhile system email loses its test, e.g. in another tab: the
    // page's next read has no Open.
    state.systemEmail = { ...state.systemEmail, testedAt: null };
    await reread();
    await expect
      .element(page.getByText(/needs system email that passed a test/))
      .toBeInTheDocument();
    await userEvent.keyboard("{Escape}");

    await expect.element(passwordDialog()).not.toBeInTheDocument();
    await expect.element(page.getByRole("link", { name: "Go to System email" })).toHaveFocus();
  });

  it("shows a closing whose answer was lost", async () => {
    // Given a server that closes registration, then fails.
    const { server } = api("open", "tested");
    server.on("PUT", "/api/v0/registration/settings", async (_, earlier) => {
      await earlier();
      return serverFault();
    });
    await open(server);
    await userEvent.click(button("Close registration"));
    await confirmClose();
    await expect.element(dialog().getByRole("alert")).toBeVisible();

    // When
    await userEvent.click(button("Cancel"));

    // Then
    await expect.element(button("Open registration")).toBeVisible();
  });

  it("stays open when a read that began before the opening is answered after it", async () => {
    // Given a read on its way, which found registration closed.
    const state = api("closed", "tested");
    await open(state.server);
    const answers = held();
    const begun = held();
    state.server.on("GET", "/api/v0/registration/settings", async (_, earlier) => {
      const found = await earlier();
      begun.resolve();
      await answers.promise;
      return found;
    });
    void reread();
    await begun.promise;
    await userEvent.click(button("Open registration"));

    // When
    await answerPasswordDialog("Open registration");
    await expect.element(passwordDialog()).not.toBeInTheDocument();
    answers.resolve();

    // Then
    await frames();
    await expect.element(button("Close registration")).toBeVisible();
    expect(button("Open registration").query()).toBeNull();
  });

  it("offers System email after an opening it refused for a lost test", async () => {
    // Given system email that lost its test after the page read it.
    const state = api("closed", "tested");
    state.server.on("PUT", "/api/v0/registration/settings", () =>
      problem(conflict, "/api/v0/problems/system-email-not-tested", {
        detail: "Send a test message that passes first.",
      }),
    );
    await open(state.server);
    await userEvent.click(button("Open registration"));
    state.systemEmail = { ...state.systemEmail, testedAt: null };
    await answerPasswordDialog("Open registration");
    await expect.element(passwordDialog().getByRole("alert")).toBeVisible();

    // When
    await userEvent.click(button("Cancel"));

    // Then
    await expect.element(page.getByRole("link", { name: "Go to System email" })).toBeVisible();
  });

  it("reads registration again after a failed test on System email", async () => {
    const router = await open(api("open", "tested", { status: "failed", reason: "auth" }).server);
    await expect.element(page.getByText("Open", { exact: true })).toBeVisible();

    await router.navigate({ to: "/settings/system-email" });
    await userEvent.click(button("Send test message"));
    await expect.element(page.getByText(/sign-in|failed|Couldn't/i).first()).toBeVisible();
    await router.navigate({ to: "/settings/registration" });

    await expect.element(page.getByText("Paused", { exact: true })).toBeVisible();
  });

  it("shows the router's failure view when the reread on a visit back fails", async () => {
    const { server } = api("open", "tested");
    const router = await open(server);
    await expect.element(page.getByText("Open", { exact: true })).toBeVisible();

    await router.navigate({ to: "/settings/system-email" });
    await userEvent.click(button("Edit settings"));
    await saveSettings();
    await expect.element(button("Edit settings")).toBeVisible();
    server.once("GET", "/api/v0/registration/settings", serverFault);
    await router.navigate({ to: "/settings/registration" });

    // Not the old status: the read it waited for failed, and says so.
    await expect.element(button("Try again")).toBeVisible();
    expect(document.body.textContent).not.toMatch(/Anyone who can reach this amplop can create/);
  });
});
