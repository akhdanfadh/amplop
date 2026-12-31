import { RouterProvider } from "@tanstack/react-router";
import { expect } from "vite-plus/test";
import type { Locator } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { appRouter } from "./app-router";
import { conversation, listedAccount, mailApi } from "./mail-api";
import { data } from "./server";

// A page is the first of a visit only in a file where no test before pressed a
// key or a pointer, since the record of the last press lives as long as the
// document (lib/focus-home.ts).

/**
 * openFirst renders the app at address as the first page of a visit, signed
 * in, and returns its router and server.
 */
export async function openFirst(address: string) {
  const { server } = mailApi([conversation(1)], [listedAccount(1, "ana@example.com")]);
  server.on("GET", "/api/v0/totp", () =>
    data({ status: "off", backupCodesLeft: 0, backupCodesWaiting: false, offered: true }),
  );
  server.on("GET", "/api/v0/sessions", () =>
    data({ maxSessions: 100, lastActiveDelaySeconds: 3600, sessions: [] }),
  );
  const router = await appRouter(address, server);
  await render(<RouterProvider router={router} />);
  return { router, server };
}

/**
 * openFirstSignedOut renders the app at address, one for visitors, as the first
 * page of a visit, signed out.
 */
export async function openFirstSignedOut(address: string): Promise<void> {
  await render(<RouterProvider router={await appRouter(address)} />);
}

/**
 * pressAsTool focuses and clicks control as a tool does, e.g. a screen
 * reader, with no key and no pointer.
 */
export async function pressAsTool(control: Locator) {
  await expect.element(control).toBeVisible();
  control.element().focus();
  control.element().dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }));
}
