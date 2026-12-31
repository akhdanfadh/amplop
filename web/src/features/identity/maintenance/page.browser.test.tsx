import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { SaveMaintenanceBody, type CurrentSession } from "@/api/generated/model";
import { sessionFreshMs } from "@/api/session";
import {
  accountPassword,
  wrongPassword,
  wrongPasswordText,
} from "@/features/identity/test/helpers";
import { appRouter } from "@/test/app-router";
import { fakeClock } from "@/test/clock";
import { adminSession, data, fakeServer, lose, problem, type Server } from "@/test/server";
import { themeColor } from "@/test/theme-color";

const noContent = 204;
const fault = 500;

const address = "/settings/maintenance";
const maintenancePath = "/api/v0/maintenance";
const byHand: CurrentSession = {
  ...adminSession,
  underMaintenance: true,
  maintenanceReason: "by-hand",
};
const restored: CurrentSession = { ...byHand, maintenanceReason: "restore" };

/**
 * serve returns the server of an administrator with session, who starts and
 * ends maintenance with accountPassword.
 */
function serve(session: CurrentSession): Server {
  const server = fakeServer(session);
  server.on("GET", "/api/v0/members", () => data({ members: [] }));
  server.on("PUT", maintenancePath, ({ body }) => {
    const { currentPassword, underMaintenance } = SaveMaintenanceBody.parse(body);
    if (currentPassword !== accountPassword) return wrongPassword();
    server.session = underMaintenance ? byHand : adminSession;
    return new Response(null, { status: noContent });
  });
  return server;
}

/**
 * open renders the app at at, the page's address when left out, over server.
 * It returns the router, and change, which gives the server another session,
 * as somebody else's start or end does, and has the page read it.
 */
async function open(server: Server, at = address) {
  const router = await appRouter(at, server);
  await render(<RouterProvider router={router} />);
  const change = async (session: CurrentSession) => {
    server.session = session;
    await router.options.context.queryClient.invalidateQueries();
  };
  return { router, change };
}

const title = () => page.getByRole("heading", { level: 1, name: "Maintenance", exact: true });
const badge = (word: "On" | "Off") => page.getByText(word, { exact: true });
const button = (name: string) => page.getByRole("button", { name, exact: true });
const dialog = () => page.getByRole("dialog");
const field = () => dialog().getByLabelText("Your amplop password", { exact: true });
const writes = (server: Server) =>
  server.requests.filter(({ method }) => method === "PUT").map(({ body }) => body);

/**
 * send types password in the open dialog and presses its button.
 */
async function send(name: string, password: string): Promise<void> {
  await userEvent.fill(field(), password);
  await userEvent.click(dialog().getByRole("button", { name, exact: true }));
}

describe("Maintenance", () => {
  it.each([
    { act: "Start maintenance", session: adminSession, button: "a red button", red: true },
    { act: "End maintenance", session: byHand, button: "no red button", red: false },
  ])("$act asks with $button", async ({ act, session, red }) => {
    // Given
    await open(serve(session));

    // When
    await userEvent.click(button(act));

    // Then
    const answer = dialog().getByRole("button", { name: act, exact: true });
    await expect.element(answer).toBeVisible();
    const { color } = getComputedStyle(answer.element());
    expect(color === themeColor("destructive")).toBe(red);
  });

  it.each([
    {
      state: "off",
      session: adminSession,
      word: "Off",
      says: "Everyone.",
      act: "Start maintenance",
    },
    {
      state: "on by hand",
      session: byHand,
      word: "On",
      says: "Only administrators.",
      act: "End maintenance",
    },
  ] as const)("says who can use amplop while it is $state, with one button", async (row) => {
    // When
    await open(serve(row.session));

    // Then
    await expect.element(title()).toBeVisible();
    await expect
      .element(
        page.getByText(
          "Maintenance closes amplop to everyone but administrators, e.g. while you work on the server.",
          { exact: true },
        ),
      )
      .toBeVisible();
    await expect.element(badge(row.word)).toBeVisible();
    await expect.element(page.getByText(row.says, { exact: true })).toBeVisible();
    await expect.element(button(row.act)).toBeVisible();
    expect(page.getByRole("button", { name: /^(Start|End) maintenance$/ }).elements()).toHaveLength(
      1,
    );
  });

  it("leads to the checks after a restore, in place of a button", async () => {
    // When
    await open(serve(restored));

    // Then
    await expect.element(badge("On")).toBeVisible();
    await expect
      .element(
        page.getByText(
          "Only administrators, since amplop was restored from a backup. To end maintenance, go through the checks first.",
          {
            exact: true,
          },
        ),
      )
      .toBeVisible();
    await expect
      .element(page.getByRole("link", { name: "See what to check" }))
      .toHaveAttribute("href", "/settings/restore-notice");
    expect(page.getByRole("button", { name: /maintenance$/ }).query()).toBeNull();
  });

  it("opens from the settings' list, with what another administrator changed since", async () => {
    // Given a session read that is no longer fresh.
    const clock = fakeClock();
    const server = serve(adminSession);
    await open(server, "/settings/members");
    await clock.advance(sessionFreshMs);
    server.session = byHand;

    // When
    await userEvent.click(page.getByRole("link", { name: "Maintenance", exact: true }));

    // Then
    await expect.element(title()).toBeVisible();
    await expect.element(button("End maintenance")).toBeVisible();
  });

  it.each([
    {
      act: "Start maintenance",
      session: adminSession,
      asks: "Start maintenance?",
      says: "Only administrators can use amplop until one of them ends maintenance. Members who are using it now keep their page, but can't load, change, or send anything. Mail still syncs, and messages already on their way still go out. Nobody can ask for a password reset meanwhile, and nobody is emailed about this. Enter the password you sign in with, since this keeps members out until maintenance ends.",
    },
    {
      act: "End maintenance",
      session: byHand,
      asks: "End maintenance?",
      says: "Everyone can use amplop again. Visitors can create member accounts if registration is open. Enter the password you sign in with, since this lets members back in.",
    },
  ])("$act says what it does, and asks for the password first", async (row) => {
    // Given
    const server = serve(row.session);
    await open(server);

    // When
    await userEvent.click(button(row.act));

    // Then
    await expect.element(page.getByRole("dialog", { name: row.asks })).toBeVisible();
    await expect.element(field()).toHaveFocus();
    await expect.element(field()).toHaveAccessibleDescription(row.says);
    // Hidden, so nothing visible says whose password a password manager offers.
    const username = dialog().element().querySelector("input[autocomplete=username]");
    expect(username).toHaveValue(adminSession.email);
    expect(writes(server)).toEqual([]);
  });

  it.each([
    {
      act: "Start maintenance",
      session: adminSession,
      next: "End maintenance",
      says: "Only administrators.",
      under: true,
    },
    {
      act: "End maintenance",
      session: byHand,
      next: "Start maintenance",
      says: "Everyone.",
      under: false,
    },
  ])(
    "$act with the right password says who can use amplop then, with focus on its button",
    async (row) => {
      // Given
      const server = serve(row.session);
      await open(server);
      await userEvent.click(button(row.act));

      // When
      await send(row.act, accountPassword);

      // Then
      await expect.element(dialog()).not.toBeInTheDocument();
      await expect.element(page.getByText(row.says, { exact: true })).toBeVisible();
      await expect.element(button(row.next)).toHaveFocus();
      expect(writes(server)).toEqual([
        { underMaintenance: row.under, currentPassword: accountPassword },
      ]);
    },
  );

  it("says that maintenance has started before the session is read again", async () => {
    // Given
    const server = serve(adminSession);
    server.on("PUT", maintenancePath, () => {
      server.on("GET", "/api/v0/sessions/current", () => new Promise(() => {}));
      return new Response(null, { status: noContent });
    });
    await open(server);
    await userEvent.click(button("Start maintenance"));

    // When
    await send("Start maintenance", accountPassword);

    // Then
    await expect.element(page.getByText("Only administrators.", { exact: true })).toBeVisible();
    await expect.element(badge("On")).toBeVisible();
  });

  it.each([
    { act: "Start maintenance", session: adminSession },
    { act: "End maintenance", session: byHand },
  ])("$act shows a wrong password at its field, and holds none once closed", async (row) => {
    // Given
    const { router } = await open(serve(row.session));
    await userEvent.click(button(row.act));
    await send(row.act, "a wrong password");
    await expect.element(dialog().getByText(wrongPasswordText)).toBeVisible();
    await userEvent.click(dialog().getByRole("button", { name: "Cancel" }));
    await expect.element(dialog()).not.toBeInTheDocument();
    // Nothing visible says that it is gone from memory.
    const inMemory = () =>
      JSON.stringify(
        router.options.context.queryClient
          .getMutationCache()
          .getAll()
          .map(({ state }) => state),
      );
    await expect.poll(inMemory).not.toContain("a wrong password");

    // When
    await userEvent.click(button(row.act));

    // Then
    await expect.element(field()).toHaveValue("");
    expect(dialog().getByText(wrongPasswordText).query()).toBeNull();
  });

  it.each([
    {
      act: "Start maintenance",
      session: adminSession,
      says: "It failed. Maintenance might not have started. Try again.",
      next: "End maintenance",
    },
    {
      act: "End maintenance",
      session: byHand,
      says: "It failed. Maintenance might not have ended. Try again.",
      next: "Start maintenance",
    },
  ])("$act keeps a failure in the dialog, where pressing again works", async (row) => {
    // Given
    const server = serve(row.session);
    server.once("PUT", maintenancePath, () => problem(fault));
    await open(server);
    await userEvent.click(button(row.act));
    await send(row.act, accountPassword);
    await expect.element(dialog().getByRole("alert")).toHaveTextContent(row.says);

    // When
    await userEvent.click(dialog().getByRole("button", { name: row.act, exact: true }));

    // Then
    await expect.element(button(row.next)).toBeVisible();
    await expect.element(dialog()).not.toBeInTheDocument();
  });

  it("closes its question when only the answer to a start was lost", async () => {
    // Given
    const server = serve(adminSession);
    server.once("PUT", maintenancePath, async (_, earlier) => {
      await earlier();
      return lose();
    });
    await open(server);
    await userEvent.click(button("Start maintenance"));

    // When
    await send("Start maintenance", accountPassword);

    // Then
    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.element(page.getByText("Only administrators.", { exact: true })).toBeVisible();
    expect(writes(server)).toHaveLength(1);
  });

  it("keeps the start's question closed, which somebody else's start closed, once that has ended", async () => {
    // Given
    const { change } = await open(serve(adminSession));
    await userEvent.click(button("Start maintenance"));
    await userEvent.fill(field(), "half a pass");
    await change(byHand);
    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.element(button("End maintenance")).toBeVisible();

    // When
    await change(adminSession);

    // Then
    await expect.element(button("Start maintenance")).toBeVisible();
    expect(dialog().query()).toBeNull();
  });

  // Its answer would end a restore's maintenance past the checks.
  it("closes the end's question when a restore started the maintenance instead", async () => {
    // Given
    const { change } = await open(serve(byHand));
    await userEvent.click(button("End maintenance"));
    await expect.element(dialog()).toBeVisible();

    // When
    await change(restored);

    // Then
    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.element(page.getByRole("link", { name: "See what to check" })).toBeVisible();
  });
});
