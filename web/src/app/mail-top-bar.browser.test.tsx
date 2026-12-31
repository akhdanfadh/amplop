import { describe, expect, it } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { RouterProvider } from "@tanstack/react-router";
import { render } from "vitest-browser-react";
import { appRouter } from "@/test/app-router";
import { boxOf, theWindow } from "@/test/layout";
import { conversation, listedAccount, mailApi } from "@/test/mail-api";
import { stubRouter } from "@/test/stub-router";
import { textSize } from "@/test/text-size";
import { threeBanners } from "@/test/three-banners";
import { drawerSize, narrowestWidth, phoneSize, railSize } from "@/test/viewport";
import { PlacePage, type PlaceAccount } from "@/features/mail/conversations/place-page";
import { Frame } from "./frame";

const projects = "22222222-2222-4222-8222-222222222222";

/**
 * The place a test opens, as the place route gives it to its page: its
 * name, its own name, the account it shows, and whether a conversation is
 * open.
 */
type Opened = {
  place?: string;
  name?: string;
  ownName?: string;
  account?: PlaceAccount;
  pane?: "list" | "reader";
};

/**
 * open renders the signed-in frame around a place's page, on a window
 * width wide, with two accounts.
 *
 * DESIGN: not the whole app (appRouter), so each test gives the place's
 * names, account, and pane directly rather than through its route's
 * loader.
 */
async function open(
  width: number,
  { place = "inbox", name = "Inbox", ownName = name, account, pane = "list" }: Opened = {},
) {
  await page.viewport(width, railSize.height);
  const api = mailApi(
    [conversation(1)],
    [listedAccount(1, "ana@example.com"), listedAccount(2, "ana@work.example")],
  );
  api.places = [
    { accountId: 1, place: "inbox", name: null, parent: null, unread: 3 },
    { accountId: 2, place: "inbox", name: null, parent: null, unread: 2 },
  ];
  api.server.install();
  await stubRouter(
    <div className="flex h-full flex-col">
      <PlacePage
        place={place}
        name={name}
        ownName={ownName}
        account={account}
        openId={undefined}
        pane={pane}
        reader={null}
      />
    </div>,
    {
      at: `/mail/${place}`,
      layout: (content) => (
        <Frame label="Mail" nav={null}>
          {content}
        </Frame>
      ),
    },
  );
}

/**
 * openLongInbox renders the whole app at an Inbox longer than the window,
 * under no banners, or under three (threeBanners).
 */
async function openLongInbox(banners: "no" | "three"): Promise<void> {
  const accounts = [listedAccount(1, "ana@example.com")];
  const api = mailApi(
    Array.from({ length: 30 }, (_, n) => conversation(n + 1)),
    accounts,
  );
  const bannersShown = banners === "three" ? threeBanners(api.server, accounts) : undefined;
  await render(<RouterProvider router={await appRouter("/mail/inbox", api.server)} />);
  await expect.element(page.getByRole("grid").getByText("Subject 30")).toBeInTheDocument();
  await bannersShown?.();
}

describe("the top bar, where the sidebar is a drawer", () => {
  it("holds the place's heading and Check for new mail on a phone, not the counts", async () => {
    await open(phoneSize.width);

    const bar = page.getByRole("banner");
    await expect.element(bar.getByRole("heading", { level: 1, name: "Inbox" })).toBeVisible();
    await expect.element(bar.getByRole("button", { name: "Check for new mail" })).toBeVisible();
    // The list's bold rows show what is unread; the drawer has the counts.
    expect(bar.element().textContent).not.toMatch(/\d/);
    // The logo gives way to the place's own bar.
    expect(bar.getByRole("link", { name: "amplop" }).elements()).toHaveLength(0);
  });

  it("centres the heading between the buttons, at the drawer header's height", async () => {
    await open(phoneSize.width);

    const bar = page.getByRole("banner");
    const heading = bar.getByRole("heading", { level: 1, name: "Inbox" });
    await expect.element(heading).toBeVisible();
    const menu = bar.getByRole("button", { name: "Open sidebar" }).element();
    const check = bar.getByRole("button", { name: "Check for new mail" }).element();
    const before = boxOf(menu);
    await expect.element(heading).toLineUpWith(menu, "middle");
    await expect.element(check).toLineUpWith(menu, "middle");

    // The drawer's header holds its button where the bar held this one.
    await userEvent.click(bar.getByRole("button", { name: "Open sidebar" }));
    const close = page.getByRole("dialog", { name: "Mail" }).getByRole("button", {
      name: "Close sidebar",
    });
    await expect.element(close).toLineUpWith(before, "middle");
  });

  it("holds them in a wider window where the sidebar is still a drawer", async () => {
    await open(drawerSize.width);

    const bar = page.getByRole("banner");
    await expect.element(bar.getByRole("heading", { level: 1, name: "Inbox" })).toBeVisible();
    await expect.element(bar.getByRole("button", { name: "Check for new mail" })).toBeVisible();
  });

  it("shows a nested label by its own name", async () => {
    await open(phoneSize.width, {
      place: projects,
      name: "Work/Projects",
      ownName: "Projects",
      account: { id: 1, color: 1, email: "ana@example.com", name: null },
    });

    const bar = page.getByRole("banner");
    await expect
      .element(bar.getByRole("heading", { level: 1, name: "Projects", exact: true }))
      .toBeVisible();
    await expect.element(bar.getByText("ana@example.com")).toBeVisible();
  });

  it("leaves the bar to the logo while a conversation is open on a phone", async () => {
    await open(phoneSize.width, { pane: "reader" });

    const bar = page.getByRole("banner");
    await expect.element(bar.getByRole("link", { name: "amplop" })).toBeVisible();
    expect(bar.getByRole("heading", { level: 1, name: "Inbox" }).elements()).toHaveLength(0);
  });

  it("scrolls away as a page opens under many banners in a low window", async () => {
    // Given
    await page.viewport(narrowestWidth, 256);

    // When
    await openLongInbox("three");

    // Then the page's own box is in sight.
    await expect.element(page.getByRole("region", { name: "Mail page" })).toBeInside(theWindow);
  });

  // Large text, WCAG 2.2, 1.4.4: a phone on its side, and the lowest window
  // of 1.4.10.
  it.each([
    { where: "a phone on its side", width: 844, height: 390, banners: "no" },
    { where: "a phone on its side", width: 844, height: 390, banners: "three" },
    { where: "the lowest window", width: narrowestWidth, height: 256, banners: "no" },
    { where: "the lowest window", width: narrowestWidth, height: 256, banners: "three" },
  ] as const)(
    "stays in reach of a mail list in $where, with large text and $banners banners",
    async ({ width, height, banners }) => {
      // Given a member who scrolled down to the list, as far as that goes.
      textSize(200);
      await page.viewport(width, height);
      await openLongInbox(banners);
      page.getByRole("region", { name: "Mail page" }).element().scrollIntoView({ block: "end" });

      // When the wheel turns up over the window's upper half, at the left,
      // where a list beside the reading pane is.
      const under = document.elementFromPoint(innerWidth / 4, innerHeight / 4);
      if (!under) throw new Error("nothing shows in the window's upper half");
      await userEvent.wheel(under, { delta: { y: -5000 } });

      // Then
      const menu = page.getByRole("button", { name: "Open sidebar" });
      await expect.element(menu).toBeInside(theWindow);
    },
  );
});
