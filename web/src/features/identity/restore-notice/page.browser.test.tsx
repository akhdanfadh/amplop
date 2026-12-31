import type { ReactElement } from "react";
import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { getGetMaintenanceQueryKey, getGetRegistrationQueryKey } from "@/api/generated/amplop";
import { SaveMaintenanceBody, type CurrentSession } from "@/api/generated/model";
import { endKeptSignedOut } from "@/api/session-end";
import type { ChoiceText } from "@/components/choice-dialog";
import { useUnsentWork } from "@/components/leave-warning";
import { wrongPassword, wrongPasswordText } from "@/features/identity/test/helpers";
import { appRouter } from "@/test/app-router";
import { holdClosing } from "@/test/hold-closing";
import { adminSession, data, fakeServer, held, lose, problem, type Server } from "@/test/server";
import { twoFrames } from "@/test/wait";

const noContent = 204;
const unauthorized = 401;
const fault = 500;

const address = "/settings/restore-notice";
const maintenancePath = "/api/v0/maintenance";
const restored: CurrentSession = {
  ...adminSession,
  underMaintenance: true,
  maintenanceReason: "restore",
};
const byHand: CurrentSession = { ...restored, maintenanceReason: "by-hand" };
const password = "a long password";

/**
 * restoredServer returns the server of an amplop under maintenance after a
 * restore, for its administrator, who ends it with password.
 */
function restoredServer(): Server {
  const server = fakeServer(restored);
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
const banner = () => page.getByRole("region", { name: "Maintenance", exact: true });

/**
 * send opens the dialog and sends typed.
 */
async function send(typed: string): Promise<void> {
  await userEvent.click(opener());
  await userEvent.fill(field(), typed);
  await userEvent.click(dialog().getByRole("button", { name: "End maintenance", exact: true }));
}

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
    { who: "an administrator without maintenance", session: adminSession },
    { who: "an administrator during one started by hand", session: byHand },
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
        "Everyone who is active in Members can sign in again. That includes anyone deactivated after the backup was made, unless you deactivated them again. Visitors can create member accounts if registration is open. Enter the password you sign in with, since this lets members back in.",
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
    await expect.element(page.getByText("Everyone can sign in again.")).toBeVisible();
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
