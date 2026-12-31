import type { ReactNode } from "react";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent, type Locator } from "vite-plus/test/browser/context";
import { onlineManager } from "@tanstack/react-query";
import { getGetCurrentSessionQueryKey } from "@/api/generated/amplop";
import type { CurrentSession } from "@/api/generated/model";
import { ComposeProvider, ComposeStore } from "@/features/mail/outgoing-messages/compose-store";
import { ComposeWindow } from "@/features/mail/outgoing-messages/compose-window";
import { focusRingCut } from "@/test/focus-ring";
import { boxOf, theWindow } from "@/test/layout";
import { testQueryClient } from "@/test/query-client";
import { adminSession, fakeServer, memberSession } from "@/test/server";
import { stubRouter } from "@/test/stub-router";
import { textSize } from "@/test/text-size";
import { threeBanners } from "@/test/three-banners";
import { drawerSize, narrowestWidth, phoneSize, railSize } from "@/test/viewport";
import { Frame } from "./frame";
import { LeaveWarning } from "@/components/leave-warning";

/**
 * The member the frame names.
 */
const ada: CurrentSession = { ...memberSession, email: "ada@example.org" };

/**
 * serve installs a server ada is signed in to.
 */
function serve(): void {
  fakeServer(ada).install();
}

/**
 * Inbox is a page holding typed text, which a leave warning guards.
 */
function Inbox() {
  return (
    <>
      <h1>Inbox</h1>
      <LeaveWarning
        active
        onSessionEnd="stay"
        text={{
          title: "Leave without sending?",
          description: "Your message will be lost.",
          stay: "Keep editing",
          leave: "Leave",
          leaveVariant: "destructive",
        }}
        signOutText={{
          title: "Sign out without sending?",
          description: "Your message will be lost.",
          stay: "Keep editing",
          leave: "Sign out",
          leaveVariant: "destructive",
        }}
      />
    </>
  );
}

/**
 * Shown says what show renders: compose is the compose window's store, a
 * new one when left out; inbox is the page in the frame, Inbox when left
 * out; beside goes next to the frame, e.g. the compose window.
 */
type Shown = { compose?: ComposeStore; inbox?: ReactNode; beside?: ReactNode };

/**
 * show renders the frame named Mail, with a link in its nav, around the
 * page, with a blank /sign-in page to leave for, and returns the router.
 */
async function show({ compose = new ComposeStore(), inbox = <Inbox />, beside }: Shown = {}) {
  const { router } = await stubRouter(inbox, {
    pages: ["/sign-in"],
    layout: (shown) => (
      <ComposeProvider value={compose}>
        <Frame label="Mail" nav={<a href="#inbox">Inbox</a>}>
          {shown}
        </Frame>
        {beside}
      </ComposeProvider>
    ),
  });
  return router;
}

/**
 * showBanners renders the frame in a window of width by height under three
 * banners (threeBanners), around a page taller than the window whose last
 * button is Archive.
 */
async function showBanners(width: number, height: number): Promise<void> {
  await page.viewport(width, height);
  const server = fakeServer(adminSession).install();
  const bannersShown = threeBanners(server);
  const client = testQueryClient();
  client.setQueryData(getGetCurrentSessionQueryKey(), { data: server.session! });
  await stubRouter(
    <>
      <h1>Inbox</h1>
      <div className="h-240 shrink-0" />
      <button type="button">Archive</button>
    </>,
    {
      layout: (shown) => (
        <Frame label="Mail" nav={null}>
          {shown}
        </Frame>
      ),
      client,
    },
  );
  await bannersShown();
}

/**
 * pageBox returns the box the page opens in.
 */
const pageBox = () => page.getByRole("region", { name: "Mail page" });

/**
 * pressEnter presses link by keyboard.
 */
async function pressEnter(link: Locator): Promise<void> {
  link.element().focus();
  await userEvent.keyboard("{Enter}");
}

describe("Frame", () => {
  it("opens the drawer with its button where the top bar's was, so nothing jumps", async () => {
    serve();
    await show();
    for (const width of [phoneSize.width, drawerSize.width]) {
      // oxlint-disable-next-line eslint/no-await-in-loop -- one window at a time.
      await page.viewport(width, railSize.height);
      const open = page.getByRole("banner").getByRole("button", { name: "Open sidebar" });
      // oxlint-disable-next-line eslint/no-await-in-loop -- one window at a time.
      await expect.element(open).toBeVisible();
      // The top bar's button stays where it is under the open drawer, out
      // of a locator's reach.
      const openButton = open.element();
      // oxlint-disable-next-line eslint/no-await-in-loop -- one window at a time.
      await userEvent.click(open);
      const close = page.getByRole("dialog").getByRole("button", { name: "Close sidebar" });
      // oxlint-disable-next-line eslint/no-await-in-loop -- one window at a time.
      await expect.element(close).toBeVisible();
      // Once the drawer has slid in, its button is no pixel right of or
      // below the top bar's.
      // oxlint-disable-next-line eslint/no-await-in-loop -- one window at a time.
      await expect.element(close).toLineUpWith(openButton, "top");
      // oxlint-disable-next-line eslint/no-await-in-loop -- one window at a time.
      await expect.element(close).toLineUpWith(openButton, "left");
      // By its button, not Escape: the pointer rests on that button, and
      // while its tooltip shows, Escape closes only the tooltip.
      // oxlint-disable-next-line eslint/no-await-in-loop -- one window at a time.
      await userEvent.click(close);
      // oxlint-disable-next-line eslint/no-await-in-loop -- one window at a time.
      await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
    }
  });

  it.each([
    ["by mouse, from another page", "/sign-in", (logo: Locator) => userEvent.click(logo)],
    ["by key, from another page", "/sign-in", pressEnter],
    ["by mouse, on the page it opens", "/", (logo: Locator) => userEvent.click(logo)],
    ["by key, on the page it opens", "/", pressEnter],
  ])("closes the drawer as its logo is pressed %s", async (_, from, press) => {
    // Given
    await page.viewport(phoneSize.width, phoneSize.height);
    serve();
    const router = await show({ inbox: <h1>Inbox</h1> });
    await router.navigate({ href: from });
    await userEvent.click(page.getByRole("button", { name: "Open sidebar" }));
    const drawer = page.getByRole("dialog", { name: "Mail" });
    const logo = drawer.getByRole("link", { name: "amplop" });
    await expect.element(logo).toBeVisible();

    // When
    await press(logo);

    // Then
    await expect.element(page.getByRole("heading", { name: "Inbox" })).toBeVisible();
    await expect.element(drawer).not.toBeInTheDocument();
  });

  it("names the member in a tooltip on the rail, whose button opens the member menu", async () => {
    serve();
    localStorage.setItem("amplop-sidebar-open", "false");
    await show();
    const member = page.getByRole("button", { name: "Member menu, ada@example.org" });
    // React Aria shows tooltips on hover once the pointer is in use.
    await userEvent.click(page.getByRole("heading", { name: "Inbox" }));
    await userEvent.hover(member);
    await expect.element(page.getByRole("tooltip")).toHaveTextContent("ada@example.org");

    await userEvent.click(member);
    await expect.element(page.getByRole("dialog", { name: "Member menu" })).toBeVisible();
  });

  it("asks nothing for a step that keeps the page's address", async () => {
    serve();
    const router = await show();
    await expect.element(page.getByRole("heading", { name: "Inbox" })).toBeVisible();

    // As the compose window's entry on a phone: the same address, new state.
    router.history.push(router.history.location.href, { composeWindow: "one" });
    await expect.poll(() => router.history.location.state.composeWindow).toBe("one");
    expect(page.getByRole("alertdialog").query()).toBeNull();
  });

  it("lets F6 move between the page and the compose window, whose ring is whole", async () => {
    serve();
    const compose = new ComposeStore();
    await show({
      compose,
      inbox: (
        <>
          <h1 tabIndex={-1}>Inbox</h1>
          <button type="button">Archive</button>
        </>
      ),
      beside: <ComposeWindow />,
    });
    await userEvent.click(page.getByRole("button", { name: "Archive" }));
    compose.open();
    const window = page.getByRole("region", { name: "New message" });
    await expect.element(window).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Archive" }));

    await userEvent.keyboard("{F6}");
    await expect.element(window).toHaveFocus();
    // Read again until the window has risen into place.
    await expect.poll(() => focusRingCut(window.element())).toBeUndefined();
    await userEvent.keyboard("{F6}");
    await expect.element(page.getByRole("button", { name: "Archive" })).toHaveFocus();
  });

  // WCAG 2.2, 1.4.10 (1280 by 1024 px at 400% zoom) and 1.4.4.
  it.each([
    {
      where: "a low window",
      size: { width: narrowestWidth, height: 256 },
      percent: 100,
      least: () => innerHeight / 2,
    },
    {
      where: "a phone with large text",
      size: phoneSize,
      percent: 200,
      least: () => 12 * parseFloat(getComputedStyle(document.documentElement).fontSize),
    },
  ])("keeps the page readable under many banners in $where", async ({ size, percent, least }) => {
    // Given
    textSize(percent);
    await showBanners(size.width, size.height);
    const archive = page.getByRole("button", { name: "Archive" });

    // When the keyboard reaches the page's last control.
    archive.element().focus();

    // Then it is in sight, in a page of the least height Frame gives it.
    await expect.element(archive).toBeInside(pageBox());
    await expect.element(archive).toBeInside(theWindow);
    await expect.element(pageBox()).toBeInside(theWindow);
    expect(boxOf(pageBox()).height).toBe(least());
    // The content beside the sidebar scrolls for it, never the window.
    expect(document.documentElement.scrollHeight).toBe(innerHeight);
  });

  it("scrolls only the page where the banners leave it room", async () => {
    // Given
    await showBanners(phoneSize.width, phoneSize.height);
    const banners = page.getByRole("region", { name: "Setup reminders" });
    const { top } = boxOf(banners);

    // When
    page.getByRole("button", { name: "Archive" }).element().focus();

    // Then
    await expect.element(page.getByRole("button", { name: "Archive" })).toBeInside(theWindow);
    expect(boxOf(banners).top).toBe(top);
    expect(boxOf(pageBox()).bottom).toBe(innerHeight);
  });

  it("puts the setup reminders under the offline banner, which is still announced", async () => {
    onlineManager.setOnline(false);
    // Offline, nothing is read: the session is in the cache already, as
    // the route guard leaves it.
    const session = { ...memberSession, emailVerified: false };
    fakeServer(session).install();
    const client = testQueryClient();
    client.setQueryData(getGetCurrentSessionQueryKey(), { data: session });
    await stubRouter(null, {
      pages: ["/"],
      layout: (shown) => (
        <Frame label="Mail" nav={null}>
          {shown}
        </Frame>
      ),
      client,
    });
    await expect.element(page.getByRole("heading", { level: 1 })).toBeVisible();

    const reminders = page.getByRole("region", { name: "Setup reminders" });
    const offline = page.getByRole("status");
    await expect
      .element(offline)
      .toHaveTextContent(
        "You're offline. amplop shows what it already loaded and catches up when the connection returns.",
      );
    await expect.element(reminders).toBeVisible();
    // Found again as a landmark of its own while it shows.
    await expect.element(page.getByRole("region", { name: "Offline" })).toBeVisible();
    expect(
      offline.element().compareDocumentPosition(reminders.element()) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });
});
