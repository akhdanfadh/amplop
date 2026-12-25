import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { getGetCurrentSessionQueryKey } from "@/api/generated/amplop";
import type { ListedSessions, TotpStatus } from "@/api/generated/model";
import { appRouter } from "@/test/app-router";
import { conversation, listedAccount, mailApi, message } from "@/test/mail-api";
import { data, held } from "@/test/server";

const inInbox = conversation(2);

/**
 * A conversation only All mail lists, so its row shows that All mail has
 * opened.
 */
const archived = conversation(1, { inbox: false });

// What Security, the settings' first page, reads.

const twoFactorOff: TotpStatus = { status: "off", backupCodesLeft: 0, backupCodesWaiting: false };
const browsers: ListedSessions = { sessions: [], maxSessions: 100 };

/**
 * open renders the app at the Inbox in a window width wide, over inInbox
 * and archived, and returns its router and server once the list shows.
 */
async function open(width: number) {
  await page.viewport(width, 900);
  const { messages, server } = mailApi([inInbox, archived], [listedAccount(1, "ana@example.com")]);
  messages[inInbox.id] = [message(inInbox)];
  server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
  server.on("GET", "/api/v0/sessions", () => data(browsers));
  const router = await appRouter("/mail/inbox", server);
  await render(<RouterProvider router={router} />);
  await expect.element(rowOf(inInbox.subject)).toBeVisible();
  return { router, server };
}

/**
 * list returns the conversation list.
 */
function list() {
  return page.getByRole("grid", { name: "Conversations" });
}

/**
 * rowOf returns the row of the conversation with subject.
 */
function rowOf(subject: string) {
  return list().getByRole("row", { name: new RegExp(`${subject},`) });
}

/**
 * hasFocus reports whether focus is in the page's own box, beside the
 * sidebar, of area, e.g. Mail.
 */
function hasFocus(area: string): boolean {
  const box = page.getByRole("region", { name: `${area} page` });
  return box.element().contains(document.activeElement);
}

describe("a page opened by keyboard", () => {
  it("has focus when the sidebar opened it, its list at most three Tabs away", async () => {
    // Given
    await open(1440);
    page.getByRole("link", { name: "All mail" }).element().focus();

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(rowOf(archived.subject)).toBeVisible();
    await expect.poll(() => hasFocus("Mail")).toBe(true);
    const reachesList = vi.fn<() => void>();
    list().element().addEventListener("focusin", reachesList);
    await userEvent.keyboard("{Tab}{Tab}{Tab}");
    expect(reachesList).toHaveBeenCalled();
  });

  // On a phone the conversation hides the list, and the pressed row with it.
  it("has focus when a row opened it on a phone", async () => {
    // Given
    const { router } = await open(390);
    rowOf(inInbox.subject).element().focus();

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(page.getByRole("heading", { name: inInbox.subject })).toBeVisible();
    await expect.poll(() => router.state.status).toBe("idle");
    await expect.poll(() => hasFocus("Mail")).toBe(true);
  });

  // The session's read holds the page back until the menu has closed: a page
  // that draws while the menu still closes gets no focus yet
  // (https://github.com/akhdanfadh/amplop/issues/49).
  it("has focus when Settings in the member menu opened it, once the menu had closed", async () => {
    // Given
    const { router, server } = await open(1440);
    const session = held();
    server.once("GET", "/api/v0/sessions/current", async (_, earlier) => {
      await session.promise;
      return earlier();
    });
    void router.options.context.queryClient.invalidateQueries({
      queryKey: getGetCurrentSessionQueryKey(),
    });
    page.getByRole("button", { name: "ana@example.com" }).element().focus();
    await userEvent.keyboard("{Enter}");
    const menu = page.getByRole("dialog", { name: "Member menu" });
    const settings = menu.getByRole("link", { name: "Settings" });
    await expect.element(settings).toBeVisible();
    settings.element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.element(menu).not.toBeInTheDocument();

    // When
    session.resolve();

    // Then
    await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();
    await expect.poll(() => hasFocus("Settings")).toBe(true);
  });
});
