import type { ReactElement } from "react";
import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { getGetMaintenanceQueryKey, getGetRegistrationQueryKey } from "@/api/generated/amplop";
import {
  NewMaintenanceSettings,
  SaveMaintenanceBody,
  type CurrentSession,
  type MaintenanceSettings,
} from "@/api/generated/model";
import { endKeptSignedOut } from "@/api/session-end";
import type { ChoiceText } from "@/components/choice-dialog";
import { useUnsentWork } from "@/components/leave-warning";
import { wrongPassword, wrongPasswordText } from "@/features/identity/test/helpers";
import { appRouter } from "@/test/app-router";
import { holdClosing } from "@/test/hold-closing";
import {
  adminSession,
  data,
  fakeServer,
  held,
  lose,
  problem,
  restoredMaintenance,
  type Server,
} from "@/test/server";
import { twoFrames } from "@/test/wait";

const noContent = 204;
const unauthorized = 401;
const conflict = 409;
const fault = 500;

const address = "/settings/restore-notice";
const maintenancePath = "/api/v0/maintenance";
const settingsPath = "/api/v0/maintenance/settings";
const restored: CurrentSession = {
  ...adminSession,
  underMaintenance: true,
  maintenanceReason: "restore",
};
const byHand: CurrentSession = { ...restored, maintenanceReason: "by-hand" };
const password = "a long password";

/**
 * The settings of a restore's maintenance that can't end yet: system email has
 * passed no test since.
 */
const untested: MaintenanceSettings = {
  allowedActions: ["choose-passwords"],
  keepPasswords: false,
  systemEmailTestedSinceRestore: false,
};

/**
 * The same with no member, whose password could stop: nothing to choose, and
 * nothing to wait for.
 */
const noMember: MaintenanceSettings = { ...untested, allowedActions: ["end"] };

/**
 * restoredServer returns the server of an amplop under maintenance after a
 * restore, for its administrator, who ends it with password. settings are what
 * can be done to it, until a saved choice changes them.
 */
function restoredServer(settings = restoredMaintenance): Server {
  const server = fakeServer(restored);
  server.on("GET", settingsPath, () => data(settings));
  server.on("PUT", settingsPath, ({ body }) => {
    const { keepPasswords } = NewMaintenanceSettings.parse(body);
    const canEnd = keepPasswords || settings.systemEmailTestedSinceRestore;
    settings = {
      ...settings,
      keepPasswords,
      allowedActions: canEnd ? ["end", "choose-passwords"] : ["choose-passwords"],
    };
    return data(settings);
  });
  server.on("GET", maintenancePath, () =>
    data({ underMaintenance: server.session?.underMaintenance ?? false }),
  );
  server.on("PUT", maintenancePath, ({ body }) => {
    if (SaveMaintenanceBody.parse(body).currentPassword !== password) return wrongPassword();
    server.session = adminSession;
    return new Response(null, { status: noContent });
  });
  return server;
}

/**
 * open renders the app at at, the page's address when left out, over server,
 * with beside next to it. It returns the router, and reread, which marks every
 * read out of date, so the page reads its own again, as on returning to the
 * window.
 */
async function open(server: Server, at = address, beside?: ReactElement) {
  const router = await appRouter(at, server);
  await render(
    <>
      {beside}
      <RouterProvider router={router} />
    </>,
  );
  return { router, reread: () => router.options.context.queryClient.invalidateQueries() };
}

const heading = (name: string) => page.getByRole("heading", { name, exact: true });
const opener = () => page.getByRole("button", { name: "End maintenance", exact: true });
const dialog = () => page.getByRole("dialog", { name: "End maintenance?" });
const field = () => dialog().getByLabelText("Your amplop password", { exact: true });
const sending = () => dialog().getByRole("button", { name: "Ending..." });
/**
 * fading returns whether the dialog is on its way out.
 */
const fading = () => dialog().element().closest("[data-exiting]") !== null;
const choice = (name: string) => page.getByRole("radio", { name, exact: true });
const stopping = "Old passwords stop working";
const keeping = "Old passwords keep working";
const stop = () => choice(stopping);
const keep = () => choice(keeping);
/**
 * press presses the words of the choice radio returns: they cover its input,
 * which has no size of its own to see.
 */
const press = (radio: typeof stop) =>
  userEvent.click(page.getByText(radio === stop ? stopping : keeping, { exact: true }));
const toSystemEmail = () => page.getByRole("link", { name: "Go to System email" });
const banner = () => page.getByRole("region", { name: "Maintenance", exact: true });

/**
 * send opens the dialog and sends typed.
 */
async function send(typed: string): Promise<void> {
  await userEvent.click(opener());
  await userEvent.fill(field(), typed);
  await userEvent.click(dialog().getByRole("button", { name: "End maintenance", exact: true }));
}

/**
 * sentChoices lists what the page asked server to save about passwords.
 */
const sentChoices = (server: Server) =>
  server.requests
    .filter(({ method, path }) => method === "PUT" && path === settingsPath)
    .map(({ body }) => body);

const notTestedType = "/api/v0/problems/system-email-not-tested";
const notTested = {
  title: "System email not tested",
  detail:
    "Send a test message that passes before ending maintenance. Or choose to keep the old passwords, but only if the backup has everyone's newest one.",
};

const unsentText: ChoiceText = {
  title: "Leave?",
  description: "It is lost.",
  stay: "Stay",
  leave: "Leave",
  leaveVariant: "default",
};

/**
 * UnsentWork is work the page holds that a sign-in would lose, e.g. a typed
 * reply.
 */
function UnsentWork(): null {
  useUnsentWork(unsentText, "stay");
  return null;
}

describe("Restored from a backup", () => {
  it("leads an administrator to the three pages to check", async () => {
    // When
    await open(restoredServer());

    // Then
    await expect.element(heading("Restored from a backup")).toBeVisible();
    for (const [name, href] of [
      ["Open Members", "/settings/members"],
      ["Open Registration", "/settings/registration"],
      ["Open System email", "/settings/system-email"],
    ])
      // oxlint-disable-next-line no-await-in-loop -- one link at a time.
      await expect.element(page.getByRole("link", { name })).toHaveAttribute("href", href);
    await expect.element(opener()).toBeVisible();
  });

  it.each([
    { who: "an administrator with no notice, without maintenance", session: adminSession },
    { who: "an administrator with no notice, during one started by hand", session: byHand },
  ])("opens the settings instead for $who", async ({ session }) => {
    // Given
    const server = fakeServer(session);
    server.on("GET", "/api/v0/totp", () => problem(fault));
    server.on("GET", "/api/v0/sessions", () => problem(fault));

    // When
    const { router } = await open(server);

    // Then
    await expect.element(heading("Security")).toBeVisible();
    expect(router.state.location.pathname).toBe("/settings/security");
  });

  it("says what the end does, and asks for the password, before it ends", async () => {
    // Given
    const server = restoredServer();
    await open(server);

    // When
    await userEvent.click(opener());

    // Then
    await expect.element(field()).toHaveFocus();
    await expect
      .element(field())
      .toHaveAccessibleDescription(
        "Everyone else's old password stops working. When they sign in, amplop offers to email them a link to choose a new one. amplop opens to everyone who is active in Members, also anyone deactivated after the backup was made, unless you deactivated them again. Everyone active is emailed about the restore. Visitors can create member accounts if registration is open. Enter the password you sign in with, since this opens amplop again.",
      );
    // Hidden, so nothing visible says whose password a password manager offers.
    const username = dialog().element().querySelector("input[autocomplete=username]");
    expect(username).toHaveValue(restored.email);
    expect(server.requests.filter(({ method }) => method === "PUT")).toEqual([]);
  });

  it("stays and says that maintenance has ended, with focus on it", async () => {
    // Given
    const { router } = await open(restoredServer());

    // When
    await send(password);

    // Then
    await expect.element(heading("Maintenance has ended")).toHaveFocus();
    await expect.element(page.getByText("amplop is open to everyone again.")).toBeVisible();
    await expect.element(dialog()).not.toBeInTheDocument();
    expect(opener().query()).toBeNull();
    expect(banner().query()).toBeNull();
    expect(router.state.location.pathname).toBe(address);
  });

  it("stays after the end also when the app loads its page again", async () => {
    // Given
    const { router } = await open(restoredServer());
    await send(password);
    await expect.element(heading("Maintenance has ended")).toBeVisible();

    // When
    await router.invalidate();

    // Then
    expect(router.state.location.pathname).toBe(address);
    await expect.element(heading("Maintenance has ended")).toBeVisible();
  });

  it("shows a wrong password at its field, and holds none when it opens again", async () => {
    // Given
    await open(restoredServer());
    await send("a wrong password");
    const wrong = dialog().getByText(wrongPasswordText);
    await expect.element(wrong).toBeVisible();
    await expect.element(field()).toHaveAttribute("aria-invalid", "true");
    await userEvent.click(dialog().getByRole("button", { name: "Cancel" }));
    await expect.element(dialog()).not.toBeInTheDocument();

    // When
    await userEvent.click(opener());

    // Then
    await expect.element(field()).toHaveValue("");
    expect(wrong.query()).toBeNull();
  });

  it.each([
    { typed: password, how: "it ended maintenance", leave: () => Promise.resolve() },
    {
      typed: "a wrong password",
      how: "it was refused and cancelled",
      leave: async () => {
        await expect.element(dialog().getByText(wrongPasswordText)).toBeVisible();
        await userEvent.click(dialog().getByRole("button", { name: "Cancel" }));
      },
    },
  ])("keeps no sent password in memory once $how", async ({ typed, leave }) => {
    // Given
    const { router } = await open(restoredServer());
    const inMemory = () =>
      JSON.stringify(
        router.options.context.queryClient
          .getMutationCache()
          .getAll()
          .map(({ state }) => state),
      );
    await send(typed);

    // When
    await leave();

    // Then
    await expect.element(dialog()).not.toBeInTheDocument();
    // Nothing visible says that it is gone from memory.
    await expect.poll(inMemory).not.toContain(typed);
  });

  it("keeps a failure in the dialog, where pressing again ends it", async () => {
    // Given
    const server = restoredServer();
    server.once("PUT", maintenancePath, () => problem(fault));
    await open(server);
    await send(password);
    await expect
      .element(dialog().getByRole("alert"))
      .toHaveTextContent("It failed. Maintenance might not have ended. Try again.");

    // When
    await userEvent.click(dialog().getByRole("button", { name: "End maintenance" }));

    // Then
    await expect.element(heading("Maintenance has ended")).toBeVisible();
  });

  it("says that maintenance has ended when only the answer was lost", async () => {
    // Given
    const server = restoredServer();
    server.once("PUT", maintenancePath, async (_, earlier) => {
      await earlier();
      return lose();
    });
    await open(server);

    // When
    await send(password);

    // Then
    await expect.element(heading("Maintenance has ended")).toHaveFocus();
    await expect.element(dialog()).not.toBeInTheDocument();
  });

  it("says that maintenance has ended before the session is read again", async () => {
    // Given
    const server = restoredServer();
    const read = held();
    server.on("PUT", maintenancePath, () => {
      server.on("GET", "/api/v0/sessions/current", async () => {
        await read.promise;
        return data(adminSession);
      });
      return new Response(null, { status: noContent });
    });
    await open(server);

    // When
    await send(password);

    // Then
    await expect.element(heading("Maintenance has ended")).toBeVisible();
    read.resolve();
  });

  it("keeps saying so when a read from before the end answers late", async () => {
    // Given
    const server = restoredServer();
    const { router, reread } = await open(server);
    await expect.element(opener()).toBeVisible();
    const asked = held();
    const late = held();
    server.once("GET", "/api/v0/sessions/current", async () => {
      asked.resolve();
      await late.promise;
      return data(restored);
    });
    void reread();
    await asked.promise;
    await send(password);
    await expect.element(heading("Maintenance has ended")).toBeVisible();
    await expect.element(dialog()).not.toBeInTheDocument();

    // When
    late.resolve();
    await twoFrames();

    // Then
    await expect.poll(() => router.options.context.queryClient.isFetching()).toBe(0);
    expect(opener().query()).toBeNull();
    await expect.element(heading("Maintenance has ended")).toBeVisible();
  });

  it("says so when somebody else ended it, and closes the dialog", async () => {
    // Given
    const server = restoredServer();
    const { reread } = await open(server);
    await userEvent.click(opener());
    await userEvent.fill(field(), "half a pass");

    // When
    server.session = adminSession;
    await reread();

    // Then
    await expect.element(heading("Maintenance has ended")).toHaveFocus();
    await expect.element(dialog()).not.toBeInTheDocument();
  });

  it("asks nothing by itself when maintenance starts again under it", async () => {
    // Given
    const server = restoredServer();
    const { reread } = await open(server);
    await userEvent.click(opener());
    await expect.element(dialog()).toBeVisible();
    server.session = adminSession;
    await reread();
    await expect.element(dialog()).not.toBeInTheDocument();

    // When
    server.session = restored;
    await reread();

    // Then
    await expect.element(opener()).toBeVisible();
    expect(dialog().query()).toBeNull();
  });

  it("has no end for a maintenance started by hand under it", async () => {
    // Given
    const server = restoredServer();
    const { reread } = await open(server);
    await userEvent.click(opener());
    await expect.element(dialog()).toBeVisible();

    // When
    server.session = byHand;
    await reread();

    // Then
    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.element(heading("Restored from a backup")).toBeVisible();
    expect(opener().query()).toBeNull();
    expect(heading("Maintenance has ended").query()).toBeNull();
  });

  // The banner that says to copy the work must not lie under the dialog.
  it("closes the dialog when the session ends while the page holds work", async () => {
    // Given
    const server = restoredServer();
    server.on("PUT", maintenancePath, () =>
      problem(unauthorized, "/api/v0/problems/unauthenticated"),
    );
    await open(server, address, <UnsentWork />);

    // When
    await send(password);

    // Then
    await expect.element(page.getByRole("region", { name: "Signed out" })).toBeVisible();
    await expect.element(dialog()).not.toBeInTheDocument();
  });

  it("stays closed when the member signs in again after the session ended", async () => {
    // Given
    const server = restoredServer();
    const { reread } = await open(server, address, <UnsentWork />);
    await userEvent.click(opener());
    await expect.element(dialog()).toBeVisible();
    server.session = undefined;
    await reread();
    await expect.element(dialog()).not.toBeInTheDocument();

    // When the member signs in in another tab.
    server.session = restored;
    endKeptSignedOut();
    await reread();
    await twoFrames();

    // Then
    expect(dialog().query()).toBeNull();
    await expect.element(opener()).toBeVisible();
  });

  it("stays until a sent password has its answer when the session ends meanwhile", async () => {
    // Given
    const server = restoredServer();
    const reply = held();
    server.once("PUT", maintenancePath, async () => {
      await reply.promise;
      return problem(fault);
    });
    const { reread } = await open(server, address, <UnsentWork />);
    await send(password);
    await expect.element(sending()).toBeVisible();

    // When
    server.session = undefined;
    await reread();

    // Then: hidden, since it lies under the dialog.
    await expect
      .element(page.getByRole("region", { name: "Signed out", includeHidden: true }))
      .toBeInTheDocument();
    await twoFrames();
    expect(fading()).toBe(false);

    // When
    reply.resolve();

    // Then
    await expect.element(dialog()).not.toBeInTheDocument();
  });

  it("shows no failure that comes while the dialog fades", async () => {
    // Given
    const server = restoredServer();
    const reply = held();
    server.once("PUT", maintenancePath, async () => {
      await reply.promise;
      return problem(fault);
    });
    const { router, reread } = await open(server);
    await send(password);
    await expect.element(sending()).toBeVisible();
    // Somebody else ended maintenance, which closes the dialog.
    holdClosing();
    server.session = adminSession;
    await reread();
    await expect.poll(fading).toBe(true);

    // When
    reply.resolve();

    // Then: nothing visible says that the answer has come.
    await expect.poll(() => router.options.context.queryClient.isMutating()).toBe(0);
    await twoFrames();
    expect(dialog().getByRole("alert").query()).toBeNull();
  });

  // Nothing visible says it. web/AGENTS.md, "Reading and writing data": a write
  // marks the reads it changes out of date.
  it("marks what sign-in read in this tab out of date", async () => {
    // Given
    const { router } = await open(restoredServer(), "/sign-in?prompt=login");
    await expect.element(page.getByText(/amplop is under maintenance/)).toBeVisible();
    await router.navigate({ to: address });

    // When
    await send(password);

    // Then
    await expect.element(heading("Maintenance has ended")).toBeVisible();
    const { queryClient } = router.options.context;
    const outOfDate = [getGetMaintenanceQueryKey(), getGetRegistrationQueryKey()].map(
      (key) => queryClient.getQueryState(key)?.isInvalidated,
    );
    expect(outOfDate).toEqual([true, true]);
  });
});

describe("The choice about passwords after a restore", () => {
  it.each([
    { saved: "stop", keepPasswords: false, says: /^Everyone else's old password stops working\./ },
    { saved: "keep", keepPasswords: true, says: /^Everyone else's old password keeps working\./ },
  ])(
    "marks what is saved ($saved), and the end's question says it first",
    async ({ keepPasswords, says }) => {
      // Given
      await open(restoredServer({ ...restoredMaintenance, keepPasswords }));
      const [marked, other] = keepPasswords ? [keep, stop] : [stop, keep];
      await expect.element(marked()).toBeChecked();
      await expect.element(other()).not.toBeChecked();

      // When
      await userEvent.click(opener());

      // Then
      await expect.element(field()).toHaveAccessibleDescription(says);
    },
  );

  it("names its choices as one group, and warns at the one that keeps passwords", async () => {
    await open(restoredServer());

    await expect
      .element(page.getByRole("radiogroup", { name: "When maintenance ends" }))
      .toBeVisible();
    await expect.element(keep()).toHaveAccessibleDescription(/^Choose this only if the backup/);
  });

  it("offers no choice without members, and the end's question says nothing of passwords", async () => {
    // Given
    await open(restoredServer(noMember));

    // When
    await userEvent.click(opener());

    // Then
    await expect.element(field()).toHaveAccessibleDescription(/^amplop opens to everyone/);
    // Hidden, since the page lies under the dialog.
    expect(page.getByRole("radio", { includeHidden: true }).elements()).toEqual([]);
  });

  it("saves a choice as it is made, which the end's question then says", async () => {
    // Given
    const server = restoredServer();
    await open(server);

    // When
    await press(keep);

    // Then
    await expect.element(keep()).toBeChecked();
    await expect.element(opener()).toBeEnabled();
    expect(sentChoices(server)).toEqual([{ keepPasswords: true }]);
    await userEvent.click(opener());
    await expect.element(field()).toHaveAccessibleDescription(/old password keeps working/);
  });

  it("reads the choice again as the end asks, so the question says what is saved now", async () => {
    // Given another administrator who keeps passwords meanwhile.
    const server = restoredServer();
    await open(server);
    await expect.element(stop()).toBeChecked();
    server.on("GET", settingsPath, () => data({ ...restoredMaintenance, keepPasswords: true }));

    // When
    await userEvent.click(opener());

    // Then
    await expect.element(field()).toHaveAccessibleDescription(/old password keeps working/);
  });

  it("saves the last choice made while an earlier one is on its way", async () => {
    // Given a first save with no answer yet.
    const server = restoredServer();
    const reply = held();
    server.once("PUT", settingsPath, async (_, earlier) => {
      await reply.promise;
      return earlier();
    });
    await open(server);
    await press(stop);

    // When
    await userEvent.keyboard("{ArrowDown}{ArrowUp}");

    // Then
    await expect.element(stop()).toBeChecked();
    reply.resolve();
    await expect.element(opener()).toBeEnabled();
    await expect.element(stop()).toBeChecked();
    expect(sentChoices(server)).toEqual([{ keepPasswords: true }, { keepPasswords: false }]);
  });

  it("lets nobody end maintenance while a choice is on its way", async () => {
    // Given
    const server = restoredServer();
    const reply = held();
    server.once("PUT", settingsPath, async (_, earlier) => {
      await reply.promise;
      return earlier();
    });
    await open(server);

    // When
    await press(keep);

    // Then
    await expect.element(keep()).toBeChecked();
    await expect.element(opener()).toBeDisabled();
    reply.resolve();
    await expect.element(opener()).toBeEnabled();
  });

  it("says why a choice was not saved, marks what is, and keeps saying it", async () => {
    // Given
    const server = restoredServer();
    server.once("PUT", settingsPath, () => problem(fault));
    const { reread } = await open(server);

    // When
    await press(keep);

    // Then
    const failure = page.getByText(/^It failed\. Your choice might not have been saved\./);
    await expect.element(failure).toBeVisible();
    await expect.element(stop()).toBeChecked();
    await reread();
    await expect.element(failure).toBeVisible();
  });

  it("says why a choice was not saved, also when a read from before it fails meanwhile", async () => {
    // Given a read with no answer yet.
    const server = restoredServer();
    const { reread } = await open(server);
    await expect.element(stop()).toBeChecked();
    const asked = held();
    const read = held();
    server.once("GET", settingsPath, async () => {
      asked.resolve();
      await read.promise;
      return problem(fault);
    });
    const reply = held();
    server.once("PUT", settingsPath, async () => {
      await reply.promise;
      return problem(fault);
    });
    void reread();
    await asked.promise;

    // When it fails while the choice is on its way.
    await press(keep);
    await expect.element(keep()).toBeChecked();
    read.resolve();
    await twoFrames();
    reply.resolve();

    // Then
    await expect.element(opener()).toBeEnabled();
    expect(page.getByRole("alert").element()).toMatchTextContent(
      /^It failed\. Your choice might not have been saved\./,
    );
  });

  it("says why the last of two choices was not saved, though the read after the first failed", async () => {
    // Given a first save that works, whose read after it fails, and a second
    // that fails, whose read after it works.
    const server = restoredServer();
    const reply = held();
    server.once("PUT", settingsPath, async (_, earlier) => {
      await reply.promise;
      const answer = await earlier();
      server.once("GET", settingsPath, () => problem(fault));
      server.once("PUT", settingsPath, async () => {
        // The page tells the two failures apart by the millisecond.
        await twoFrames();
        return problem(fault);
      });
      return answer;
    });
    await open(server);
    await press(stop);

    // When
    await userEvent.keyboard("{ArrowDown}{ArrowUp}");
    await expect.element(stop()).toBeChecked();
    reply.resolve();

    // Then
    await expect.element(opener()).toBeEnabled();
    await expect.element(keep()).toBeChecked();
    expect(page.getByRole("alert").element()).toMatchTextContent(
      /^It failed\. Your choice might not have been saved\./,
    );
  });

  it("marks the saved choice when the read after it fails", async () => {
    // Given
    const server = restoredServer();
    server.once("PUT", settingsPath, async (_, earlier) => {
      const answer = await earlier();
      server.once("GET", settingsPath, () => problem(fault));
      return answer;
    });
    await open(server);

    // When
    await press(keep);

    // Then
    await expect
      .element(page.getByRole("alert"))
      .toMatchTextContent("Couldn't check what happens to passwords.");
    await expect.element(keep()).toBeChecked();
  });

  it("marks what was saved when only the answer was lost", async () => {
    // Given
    const server = restoredServer();
    server.once("PUT", settingsPath, async (_, earlier) => {
      await earlier();
      return lose();
    });
    await open(server);

    // When
    await press(keep);

    // Then
    await expect
      .element(page.getByRole("alert"))
      .toHaveTextContent(
        "Can't reach amplop. Your choice might not have been saved. Check which one is marked, and choose again if it's wrong.",
      );
    await expect.element(keep()).toBeChecked();
    await expect.element(opener()).toBeEnabled();
  });

  it("lets nobody end maintenance until a lost answer is settled", async () => {
    // Given a save whose answer is lost, and the read after it with none yet.
    const server = restoredServer();
    const asked = held();
    const read = held();
    server.once("PUT", settingsPath, () => {
      server.once("GET", settingsPath, async (_, earlier) => {
        asked.resolve();
        await read.promise;
        return earlier();
      });
      return lose();
    });
    await open(server);

    // When
    await press(keep);
    await asked.promise;
    await twoFrames();

    // Then
    expect(opener().element()).toBeDisabled();
    read.resolve();
    await expect.element(opener()).toBeEnabled();
    await expect.element(stop()).toBeChecked();
  });

  it("asks for another look, and for no end, when the read after a lost answer fails too", async () => {
    // Given
    const server = restoredServer();
    server.once("PUT", settingsPath, async (_, earlier) => {
      await earlier();
      server.once("GET", settingsPath, () => problem(fault));
      return lose();
    });
    await open(server);
    await press(keep);
    await expect
      .element(page.getByRole("alert"))
      .toMatchTextContent("Couldn't check what happens to passwords.");
    await expect.element(opener()).toBeDisabled();

    // When
    await userEvent.click(page.getByRole("button", { name: "Try again" }));

    // Then
    await expect.element(keep()).toHaveFocus();
    await expect.element(keep()).toBeChecked();
    await expect.element(opener()).toBeEnabled();
    expect(page.getByRole("alert").query()).toBeNull();
  });

  it("goes with its page's button when maintenance ended elsewhere", async () => {
    // Given
    const server = restoredServer();
    await open(server);
    await expect.element(stop()).toBeChecked();
    server.session = adminSession;
    server.on("PUT", settingsPath, () =>
      problem(conflict, "/api/v0/problems/no-password-choice", {
        title: "No choice about passwords",
      }),
    );

    // When
    await press(keep);

    // Then
    await expect.element(heading("Maintenance has ended")).toBeVisible();
    expect(page.getByRole("radio").elements()).toEqual([]);
    expect(page.getByRole("alert").query()).toBeNull();
  });

  it("leads to System email while no test message has passed since the restore", async () => {
    // Given
    await open(restoredServer(untested));
    await expect.element(toSystemEmail()).toHaveAttribute("href", "/settings/system-email");
    await expect
      .element(page.getByText(/ending maintenance needs a test message that has passed since/))
      .toBeVisible();
    expect(opener().query()).toBeNull();

    // When: a choice that needs no email.
    await press(keep);

    // Then
    await expect.element(opener()).toBeEnabled();
    expect(toSystemEmail().query()).toBeNull();
  });

  it("keeps the typed password when the end needs a test message, and sends it again", async () => {
    // Given system email that lost its passed test since the page read it.
    const server = restoredServer();
    server.once("PUT", maintenancePath, () => {
      server.once("GET", settingsPath, () => data(untested));
      return problem(conflict, notTestedType, notTested);
    });
    await open(server);
    await send(password);
    await expect
      .element(dialog().getByRole("alert"))
      .toHaveTextContent(`Couldn't end maintenance. ${notTested.detail}`);
    // Hidden, since the page, which has read that, lies under the dialog.
    await expect
      .element(page.getByRole("link", { name: "Go to System email", includeHidden: true }))
      .toBeInTheDocument();
    await expect.element(field()).toHaveValue(password);

    // When a test has passed.
    await userEvent.click(dialog().getByRole("button", { name: "End maintenance" }));

    // Then
    await expect.element(heading("Maintenance has ended")).toBeVisible();
  });

  it("offers the way to System email, focused, after an end that needed a test", async () => {
    // Given
    const server = restoredServer();
    server.once("PUT", maintenancePath, () => {
      server.on("GET", settingsPath, () => data(untested));
      return problem(conflict, notTestedType, notTested);
    });
    await open(server);
    await send(password);
    await expect.element(dialog().getByRole("alert")).toBeVisible();

    // When
    await userEvent.click(dialog().getByRole("button", { name: "Cancel" }));

    // Then
    await expect.element(toSystemEmail()).toHaveFocus();
    expect(opener().query()).toBeNull();
  });

  it("can end once a test message passes that was still on its way", async () => {
    // Given a test message with no answer yet, and the page opened again.
    const server = restoredServer(untested);
    const reply = held();
    server.on("POST", "/api/v0/system-email/test-message", async () => {
      await reply.promise;
      server.on("GET", settingsPath, () => data(restoredMaintenance));
      return data({ status: "accepted" });
    });
    const { router } = await open(server, "/settings/system-email");
    await userEvent.click(page.getByRole("button", { name: "Send test message" }));
    await router.navigate({ to: address });
    await expect.element(toSystemEmail()).toBeVisible();

    // When
    reply.resolve();

    // Then
    await expect.element(opener()).toBeEnabled();
  });

  it("says that it checks how maintenance can end, and then offers both", async () => {
    // Given
    const server = restoredServer();
    const read = held();
    server.once("GET", settingsPath, async (_, earlier) => {
      await read.promise;
      return earlier();
    });
    await open(server);
    const checking = page.getByText("Checking how maintenance can end...");
    await expect.element(checking).toBeVisible();
    expect(opener().query()).toBeNull();

    // When
    read.resolve();

    // Then
    await expect.element(opener()).toBeEnabled();
    await expect.element(stop()).toBeChecked();
    await expect.element(checking).not.toBeInTheDocument();
  });

  it("offers neither while the first read fails, says so once, and recovers on Try again", async () => {
    // Given
    const server = restoredServer();
    server.once("GET", settingsPath, () => problem(fault));
    await open(server);
    await expect
      .element(page.getByRole("alert"))
      .toMatchTextContent("Couldn't check how maintenance can end.");
    expect(opener().query()).toBeNull();
    expect(page.getByRole("radio").elements()).toEqual([]);

    // When
    await userEvent.click(page.getByRole("button", { name: "Try again" }));

    // Then
    await expect.element(opener()).toHaveFocus();
    await expect.element(stop()).toBeChecked();
    expect(page.getByRole("alert").query()).toBeNull();
  });

  it("says without members too that a later read failed, and recovers on Try again", async () => {
    // Given
    const server = restoredServer(noMember);
    const { reread } = await open(server);
    await expect.element(opener()).toBeEnabled();
    server.once("GET", settingsPath, () => problem(fault));
    await reread();
    await expect
      .element(page.getByRole("alert"))
      .toMatchTextContent("Couldn't check how maintenance can end.");
    await expect.element(opener()).toBeDisabled();

    // When
    await userEvent.click(page.getByRole("button", { name: "Try again" }));

    // Then
    await expect.element(opener()).toBeEnabled();
    expect(page.getByRole("alert").query()).toBeNull();
  });

  it("says nothing of a read that fails once maintenance has ended", async () => {
    // Given no member, and settings that can't be read after the end.
    const server = restoredServer(noMember);
    const { router } = await open(server);
    await expect.element(opener()).toBeEnabled();
    const failed = held();
    server.once("PUT", maintenancePath, (_, earlier) => {
      server.on("GET", settingsPath, () => {
        failed.resolve();
        return problem(fault);
      });
      return earlier();
    });

    // When
    await send(password);

    // Then
    await expect.element(heading("Maintenance has ended")).toBeVisible();
    await failed.promise;
    await expect.poll(() => router.options.context.queryClient.isFetching()).toBe(0);
    await twoFrames();
    expect(page.getByText(/Couldn't check/).query()).toBeNull();
  });

  it("stops checking how maintenance can end once it ended elsewhere", async () => {
    // Given a first read with no answer yet.
    const server = restoredServer();
    const read = held();
    server.on("GET", settingsPath, async () => {
      await read.promise;
      return data(restoredMaintenance);
    });
    const { reread } = await open(server);
    const checking = page.getByText("Checking how maintenance can end...");
    await expect.element(checking).toBeVisible();

    // When
    server.session = adminSession;
    void reread();

    // Then
    await expect.element(heading("Maintenance has ended")).toBeVisible();
    expect(checking.query()).toBeNull();
    read.resolve();
  });

  // web/AGENTS.md, "Reading and writing data": the banner says it.
  it.each([
    { members: "with members", settings: restoredMaintenance },
    { members: "without members", settings: noMember },
  ])(
    "says nothing of a read that fails as the session has ended, $members",
    async ({ settings }) => {
      // Given
      const server = restoredServer(settings);
      const { reread } = await open(server, address, <UnsentWork />);
      await expect.element(opener()).toBeEnabled();

      // When
      server.session = undefined;
      await reread();

      // Then
      await expect.element(page.getByRole("region", { name: "Signed out" })).toBeVisible();
      await expect.element(opener()).toBeDisabled();
      expect(page.getByText(/Couldn't check/).query()).toBeNull();
    },
  );
});
