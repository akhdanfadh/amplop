import { expect } from "vite-plus/test";
import { page } from "vite-plus/test/browser/context";
import type { ListedAccount } from "@/api/generated/model";
import { adminSession, data, testedSystemEmail, type Server } from "./server";

/**
 * threeBanners has server answer an administrator whose signed-in pages show
 * three banners: mail sync stopped, system email to test, and an address to
 * verify. accounts are the connected accounts it lists. It returns a wait for
 * all three.
 */
export function threeBanners(server: Server, accounts: ListedAccount[] = []): () => Promise<void> {
  server.session = { ...adminSession, emailVerified: false };
  server.on("GET", "/api/v0/connected-accounts", () => data({ accounts, syncStopped: true }));
  server.on("GET", "/api/v0/system-email", () =>
    data({ settings: { ...testedSystemEmail, testedAt: null } }),
  );
  return async () => {
    const stopped = page.getByRole("region", { name: "Mail sync stopped" });
    const reminders = page.getByRole("region", { name: "Setup reminders" });
    await expect.element(stopped).toBeInTheDocument();
    await expect.element(reminders.getByText(/isn't verified/)).toBeInTheDocument();
    await expect.element(reminders.getByText(/test message/)).toBeInTheDocument();
  };
}
