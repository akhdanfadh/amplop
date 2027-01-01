import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import type { CurrentSession, RestoreEmails } from "@/api/generated/model";
import { appRouter } from "@/test/app-router";
import { fakeClock } from "@/test/clock";
import {
  adminSession,
  data,
  fakeServer,
  restoredMaintenance,
  restoreNotice,
  testedSystemEmail,
} from "@/test/server";
import { whileWaitingMs } from "./emails-section";

const noContent = 204;

const address = "/settings/restore-notice";
const emailsPath = "/api/v0/restore-notice/emails";
const admin: CurrentSession = { ...adminSession, restoreNotice };
const kate = "kate@example.com";
const sam = "sam@example.com";

/**
 * open renders the app at at for an administrator, once the restore's
 * maintenance has ended with kate and sam not emailed. Its server emails them
 * on a press, which then takes until deliver, as far as system email has passed
 * a test: isTested says whether it has, and a test message passes.
 */
async function open(at: string, { isTested }: { isTested: boolean }) {
  const list: Pick<RestoreEmails, "waiting" | "unsent"> = { waiting: [], unsent: [kate, sam] };
  let testedAt = isTested ? testedSystemEmail.testedAt : null;
  const server = fakeServer(admin);
  server.on("GET", "/api/v0/maintenance/settings", () => data(restoredMaintenance));
  server.on("GET", "/api/v0/system-email", () =>
    data({ settings: { ...testedSystemEmail, testedAt } }),
  );
  server.on("POST", "/api/v0/system-email/test-message", () => {
    testedAt = "2026-11-15T10:00:00Z";
    return data({ status: "accepted" });
  });
  server.on("GET", emailsPath, () =>
    data({ ...list, allowedActions: testedAt === null ? [] : ["send"] }),
  );
  server.on("POST", emailsPath, () => {
    list.waiting = list.unsent;
    list.unsent = [];
    return new Response(null, { status: noContent });
  });
  const router = await appRouter(at, server);
  await render(<RouterProvider router={router} />);
  return {
    /**
     * deliver ends the emails on their way: refused's did not go.
     */
    deliver: (refused: string) => {
      list.waiting = [];
      list.unsent = [refused];
    },
  };
}

const section = () => page.getByRole("region", { name: "Emails about the restore" });
const emailThem = () => section().getByRole("button", { name: "Email them" });

describe("the emails about a restore", () => {
  it("lists whom amplop has not emailed, emails them, and then lists whom it could not reach", async () => {
    // Given
    const clock = fakeClock();
    const { deliver } = await open(address, { isTested: true });
    await expect
      .element(section().getByText("These people haven't been emailed yet:"))
      .toBeVisible();
    await expect.element(section().getByRole("list")).toHaveTextContent(`${kate}${sam}`);

    // When
    await userEvent.click(emailThem());

    // Then
    await expect
      .element(section().getByRole("status"))
      .toHaveTextContent(
        "amplop is emailing 2 people. This can take half an hour. Whoever it can't reach is then listed here.",
      );
    expect(emailThem().query()).toBeNull();

    // When they went, but for one.
    deliver(sam);
    await clock.advance(whileWaitingMs);

    // Then
    await expect.element(section().getByText("This person hasn't been emailed yet:")).toBeVisible();
    await expect.element(section().getByRole("list")).toHaveTextContent(sam);
    await expect.element(emailThem()).toBeVisible();
  });

  it("offers no button until a test message has passed", async () => {
    // Given
    await open(address, { isTested: false });
    await expect.element(section().getByText(/^Send a test message that passes in/)).toBeVisible();
    expect(emailThem().query()).toBeNull();

    // When
    await userEvent.click(section().getByRole("link", { name: "System email" }));
    await userEvent.click(page.getByRole("button", { name: "Send test message" }));
    await expect
      .element(page.getByText(/^The mail server accepted the test message/))
      .toBeVisible();
    await userEvent.click(section().getByRole("link", { name: "See who" }));

    // Then
    await expect.element(emailThem()).toBeVisible();
  });

  it("are named on System email, with a link to who is left", async () => {
    // When
    await open("/settings/system-email", { isTested: true });

    // Then
    await expect.element(section().getByText(/^2 people haven't been emailed yet\./)).toBeVisible();
    await expect
      .element(section().getByRole("link", { name: "See who" }))
      .toHaveAttribute("href", address);
  });
});
