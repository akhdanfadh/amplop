import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import type { ListedSession } from "@/api/generated/model";
import { appRouter } from "@/test/app-router";
import { listedAccount, mailApi, outgoingMessage } from "@/test/mail-api";
import { data, held, type Method, type Path, type Server } from "@/test/server";
import { fullSize } from "@/test/viewport";

const laptop: ListedSession = {
  id: "0193c8a0-0000-7000-8000-000000000001",
  browser: "Firefox",
  os: "Linux",
  signedInAt: "2026-11-01T10:00:00Z",
  signedInFrom: "203.0.113.7",
  lastActiveAt: "2026-11-01T10:00:00Z",
  current: true,
};
const phone: ListedSession = {
  ...laptop,
  id: "0193c8a0-0000-7000-8000-000000000002",
  browser: "Chrome",
  os: "Android",
  current: false,
};
const old = {
  ...listedAccount(1, "ana@old.example"),
  status: "needs-reconnect" as const,
  needsReconnectSince: "2026-11-10T09:00:00Z",
  allowedActions: ["reconnect" as const],
};
const failed = outgoingMessage({
  status: "failed",
  failure: "gave-up",
  allowedActions: ["send-again"],
});

const button = (name: string) => page.getByRole("button", { name, exact: true });

/**
 * Place is a button that waits for its request: where it is, what opens its
 * page and presses it, the request, and what it says meanwhile.
 */
type Place = {
  [P in Path]: {
    place: string;
    address: string;
    prepare?: (server: Server) => void;
    press: () => Promise<void>;
    method: Method<P>;
    path: P;
    says: string;
  };
}[Path];

/**
 * Each button that says what runs, but for those whose own test holds the
 * words: Check now, Dismiss, Send verification link, the backup codes'
 * buttons, Cancel setup, Sign out on the setup card, Check if I'm signed in,
 * "N new conversations", and Try again. A form's submit and a question's
 * button are not here either: SubmitButton's and ConfirmDialog's tests hold
 * that they draw the words they are given.
 */
const places: Place[] = [
  {
    place: "Sign out of this browser",
    address: "/settings/security",
    press: () => userEvent.click(button("Sign out of this browser")),
    method: "DELETE",
    path: "/api/v0/sessions/current",
    says: "Signing out...",
  },
  {
    place: "Sign out beside another browser",
    address: "/settings/security",
    press: () => userEvent.click(button("Sign out")),
    method: "DELETE",
    path: "/api/v0/sessions/{id}",
    says: "Signing out...",
  },
  {
    place: "Sign out of all other browsers",
    address: "/settings/security",
    press: async () => {
      await userEvent.click(button("Sign out of all other browsers"));
      await userEvent.click(
        page.getByRole("alertdialog").getByRole("button", { name: /^Sign out/ }),
      );
    },
    method: "DELETE",
    path: "/api/v0/sessions/others",
    says: "Signing out of other browsers...",
  },
  {
    place: "Check setup status",
    address: "/setup",
    prepare: (server) => server.on("GET", "/api/v0/setup", () => data({ status: "unconfigured" })),
    press: () => userEvent.click(button("Check setup status")),
    method: "GET",
    path: "/api/v0/setup",
    says: "Checking setup status...",
  },
  {
    place: "Connect Gmail",
    address: "/settings/connected-accounts",
    press: () => userEvent.click(button("Connect Gmail")),
    method: "POST",
    path: "/api/v0/connected-accounts/google",
    says: "Opening Google...",
  },
  {
    place: "Reconnect",
    address: "/settings/connected-accounts",
    press: () => userEvent.click(button("Reconnect")),
    method: "POST",
    path: "/api/v0/connected-accounts/{id}/reconnect",
    says: "Opening Google...",
  },
  {
    place: "Send again",
    address: `/mail/outbox/${failed.id}`,
    press: () => userEvent.click(button("Send again")),
    method: "POST",
    path: "/api/v0/outgoing-messages/{id}/send-again",
    says: "Sending again...",
  },
];

describe("a button whose request runs", () => {
  it.each(places)("says so on $place", async (one) => {
    // Given
    await page.viewport(fullSize.width, fullSize.height);
    const { server } = mailApi([], [old]);
    server.on("GET", "/api/v0/sessions", () =>
      data({ sessions: [laptop, phone], maxSessions: 100 }),
    );
    server.on("GET", "/api/v0/totp", () =>
      data({ status: "off", backupCodesLeft: 0, backupCodesWaiting: false }),
    );
    server.on("GET", "/api/v0/outgoing-messages", () => data({ messages: [failed] }));
    server.on("GET", "/api/v0/outgoing-messages/{id}", () => data(failed));
    one.prepare?.(server);
    const router = await appRouter(one.address, server);
    await render(<RouterProvider router={router} />);
    await expect.element(page.getByRole("heading", { level: 1 }).first()).toBeVisible();
    server.on(one.method, one.path, async (_, earlier) => {
      await held().promise;
      return earlier();
    });

    // When
    await one.press();

    // Then
    await expect.element(button(one.says)).toBeVisible();
  });
});
