import { RouterProvider } from "@tanstack/react-router";
import { describe, expect, it } from "vite-plus/test";
import { page, userEvent, type Locator } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { getGetCurrentSessionQueryKey, getGetTOTPStatusQueryKey } from "@/api/generated/amplop";
import type {
  ConversationRow,
  ListedSessions,
  PlaceCount,
  TotpStatus,
} from "@/api/generated/model";
import { showError } from "@/components/ui/toast";
import { arriveIn, homeOf } from "@/lib/focus-home";
import { appRouter } from "@/test/app-router";
import { focusRingCut, ringUnlessTold } from "@/test/focus-ring";
import { mostWords } from "@/features/mail/conversations/search";
import { conversation, listedAccount, mailApi, message, outgoingMessage } from "@/test/mail-api";
import { ownSignOut } from "@/test/own-sign-out";
import { pressTextAbove } from "@/test/press-text";
import {
  adminSession,
  data,
  held,
  holdReads,
  problem,
  registrationClosed,
  restoredMaintenance,
} from "@/test/server";
import { drawerSize, fullSize, phoneSize } from "@/test/viewport";
import { twoFrames } from "@/test/wait";
import type { FileRouteTypes } from "./routeTree.gen";

const inInbox = conversation(2);

/**
 * A conversation only All mail lists, so its row shows that All mail has
 * opened.
 */
const archived = conversation(1, { inbox: false });

const saved = outgoingMessage();
const deck = outgoingMessage({ subject: "Q4 deck" });

// What Security, the settings' first page, reads.

const twoFactorOff: TotpStatus = {
  status: "off",
  backupCodesLeft: 0,
  backupCodesWaiting: false,
  offered: true,
};
const twoFactorOn: TotpStatus = {
  ...twoFactorOff,
  status: "on",
  backupCodesLeft: 10,
  offered: false,
};
const browsers: ListedSessions = { sessions: [], maxSessions: 100, lastActiveDelaySeconds: 3600 };

/**
 * renderAt renders the app at address over rows and accounts, one by
 * default, and returns its router and server, the server's conversations, and
 * the actions it refuses (MailApi). A key is pressed first: focus starts
 * elsewhere on a page nobody has pressed anything on
 * (`first-page.browser.test.tsx`).
 */
async function renderAt(
  address: string,
  rows: ConversationRow[],
  accounts = [listedAccount(1, "ana@example.com")],
  labels: PlaceCount[] = [],
) {
  const api = mailApi(rows, accounts);
  const { conversations, messages, refuse, server } = api;
  if (labels.length > 0) api.places = labels;
  messages[inInbox.id] = [message(inInbox)];
  server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
  server.on("GET", "/api/v0/sessions", () => data(browsers));
  const router = await appRouter(address, server);
  await userEvent.keyboard("{ArrowDown}");
  await render(<RouterProvider router={router} />);
  return { router, server, conversations, refuse };
}

/**
 * App is what a helper needs of the app renderAt rendered.
 */
type App = Pick<Awaited<ReturnType<typeof renderAt>>, "router" | "server">;

/**
 * open renders the app at the Inbox in a window width wide, over inInbox
 * and archived, and returns what renderAt does once the list shows.
 */
async function open(width: number) {
  await page.viewport(width, fullSize.height);
  const app = await renderAt("/mail/inbox", [inInbox, archived]);
  await expect.element(rowOf(inInbox.subject)).toBeVisible();
  return app;
}

/**
 * holdPage makes the next page wait for the session's read until resolve.
 */
function holdPage({ router, server }: App) {
  const read = holdReads(server, "/api/v0/sessions/current");
  void router.options.context.queryClient.invalidateQueries({
    queryKey: getGetCurrentSessionQueryKey(),
  });
  return read;
}

/**
 * holdRows makes the next list wait for its rows until resolve.
 */
function holdRows({ server }: App) {
  return holdReads(server, "/api/v0/conversations");
}

/**
 * holdConnectedAccounts has Connected accounts show "Loading..." at once, in
 * place of the page before, until resolve.
 */
function holdConnectedAccounts({ router, server }: App) {
  router.update({ ...router.options, defaultPendingMs: 0 });
  const accounts = holdReads(server, "/api/v0/connected-accounts");
  void router.options.context.queryClient.invalidateQueries();
  return accounts;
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
 * placeTitle returns the title of the page called name.
 */
function placeTitle(name: string) {
  return page.getByRole("heading", { level: 1, name });
}

/**
 * hasFocus reports whether focus is in the page's own box, beside the
 * sidebar, of area, e.g. Mail.
 */
function hasFocus(area: string): boolean {
  const box = page.getByRole("region", { name: `${area} page` });
  return box.element().contains(document.activeElement);
}

/**
 * goAndSettle goes back or forward in router's history to address, and returns
 * once its page has opened.
 */
async function goAndSettle(router: App["router"], way: "back" | "forward", address: string) {
  router.history[way]();
  await expect.poll(() => router.state.resolvedLocation?.pathname).toBe(address);
  await twoFrames();
}

/**
 * openPausedRegistration opens Registration as an administrator, paused, so it
 * links to System email.
 */
async function openPausedRegistration({ router, server }: App) {
  server.session = adminSession;
  server.on("GET", "/api/v0/registration/settings", () =>
    data({ allowedActions: ["close"], status: "paused", systemEmailTested: false }),
  );
  await router.options.context.queryClient.invalidateQueries();
  await router.navigate({ to: "/settings/registration" });
  await expect.element(page.getByRole("link", { name: "Go to System email" })).toBeInTheDocument();
}

/**
 * holdSystemEmail opens Registration as openPausedRegistration does, and has
 * System email show "Loading..." at once, in its place, until resolve.
 */
async function holdSystemEmail({ router, server }: App) {
  await openPausedRegistration({ router, server });
  router.update({ ...router.options, defaultPendingMs: 0 });
  const settings = holdReads(server, "/api/v0/system-email");
  void router.options.context.queryClient.invalidateQueries();
  return settings;
}

/**
 * openSettings opens Settings from the member menu by keyboard.
 */
async function openSettings() {
  page.getByRole("button", { name: "ana@example.com" }).element().focus();
  await userEvent.keyboard("{Enter}");
  const settings = page.getByRole("link", { name: "Settings" });
  await expect.element(settings).toBeVisible();
  settings.element().focus();
  await userEvent.keyboard("{Enter}");
}

/**
 * openCompose opens the compose window, which takes focus.
 */
async function openCompose() {
  await userEvent.click(page.getByRole("button", { name: "Compose" }));
  const window = page.getByRole("region", { name: "New message" });
  await expect.element(window).toContainFocus();
}

/**
 * askToLeave opens System email with a typed field, and presses Connected
 * accounts in the sidebar, which asks first.
 */
async function askToLeave() {
  const app = await open(fullSize.width);
  app.server.session = adminSession;
  app.server.on("GET", "/api/v0/system-email", () => data({ settings: undefined }));
  await app.router.options.context.queryClient.invalidateQueries();
  await app.router.navigate({ to: "/settings/system-email" });
  await userEvent.fill(page.getByRole("textbox", { name: "Server" }), "smtp.example.com");
  const link = page.getByRole("navigation").getByRole("link", { name: "Connected accounts" });
  link.element().focus();
  await userEvent.keyboard("{Enter}");
  const dialog = page.getByRole("alertdialog");
  await expect.element(dialog).toBeVisible();
  return { ...app, link, dialog };
}

describe("a page opened by keyboard", () => {
  // On a phone the conversation hides the list, and the pressed row with it.
  it("has focus when a row opened it on a phone", async () => {
    // Given
    const { router } = await open(phoneSize.width);
    rowOf(inInbox.subject).element().focus();

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(page.getByRole("heading", { name: inInbox.subject })).toBeVisible();
    await expect.poll(() => router.state.status).toBe("idle");
    await expect.poll(() => hasFocus("Mail")).toBe(true);
  });

  // The session's read holds the page back until the menu has closed.
  it("has focus when Settings in the member menu opened it, once the menu had closed", async () => {
    // Given
    const pageRead = holdPage(await open(fullSize.width));
    await openSettings();
    await expect.element(page.getByRole("dialog", { name: "Member menu" })).not.toBeInTheDocument();

    // When
    pageRead.resolve();

    // Then
    await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();
    await expect.poll(() => hasFocus("Settings")).toBe(true);
  });

  // The page is inert until the drawer has closed. All mail was open before,
  // so its rows are there at once: the list takes focus from the drawer, not
  // from the title that stands in for late rows.
  it("has focus when the phone's drawer opened it, on its list's first row", async () => {
    // Given
    const { router } = await open(phoneSize.width);
    await router.navigate({ to: "/mail/$place", params: { place: "all" } });
    await expect.element(rowOf(archived.subject)).toBeVisible();
    router.history.back();
    await expect.element(rowOf(archived.subject)).not.toBeInTheDocument();
    page.getByRole("button", { name: "Open sidebar" }).element().focus();
    await userEvent.keyboard("{Enter}");
    const drawer = page.getByRole("dialog", { name: "Mail" });
    drawer.getByRole("link", { name: "All mail" }).element().focus();

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(drawer).not.toBeInTheDocument();
    await expect.element(rowOf(inInbox.subject)).toHaveFocus();
  });

  it("has focus when the phone's drawer opened it, had closed, and the page came late", async () => {
    // Given
    const app = await open(phoneSize.width);
    const pageRead = holdPage(app);
    const opener = page.getByRole("button", { name: "Open sidebar" });
    opener.element().focus();
    await userEvent.keyboard("{Enter}");
    const drawer = page.getByRole("dialog", { name: "Mail" });
    drawer.getByRole("link", { name: "All mail" }).element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.element(opener).toHaveFocus();

    // When
    pageRead.resolve();

    // Then
    await expect.element(rowOf(archived.subject)).toBeVisible();
    await expect.element(rowOf(inInbox.subject)).toHaveFocus();
  });

  // With its code there already the page draws while the menu still closes,
  // and is inert until it has.
  it("has focus when Settings in the member menu opened it before the menu had closed", async () => {
    // Given
    const { router } = await open(fullSize.width);
    await router.preloadRoute({ to: "/settings/security" });

    // When
    await openSettings();

    // Then
    await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toHaveFocus();
  });

  it("has the arrow keys on its list", async () => {
    // Given
    const { router } = await open(fullSize.width);
    const allMail = page.getByRole("link", { name: "All mail" });
    allMail.element().focus();

    // When
    await userEvent.keyboard("{Enter}");
    await expect.poll(() => router.state.status).toBe("idle");

    // Then
    await expect.element(rowOf(inInbox.subject)).toHaveFocus();
    await userEvent.keyboard("{ArrowDown}");
    await expect.element(rowOf(archived.subject)).toHaveFocus();
  });

  it("has its home in sight when a link far down the page before opened it", async () => {
    // Given
    const { router, server } = await open(fullSize.width);
    await openPausedRegistration({ router, server });
    await page.viewport(fullSize.width, 200);
    const main = page.getByRole("main");
    const link = main.getByRole("link", { name: "Go to System email" });
    await expect.element(link).toBeInTheDocument();
    link.element().scrollIntoView({ block: "start" });
    await twoFrames();
    await expect.element(placeTitle("Registration")).not.toBeInViewport();
    link.element().focus();

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    const title = placeTitle("System email");
    await expect.element(title).toHaveFocus();
    await expect.element(title).toBeInViewport({ ratio: 1 });
  });

  it("leaves the caret in the compose window when the page moves on by itself", async () => {
    // Given
    const { router, server } = await open(fullSize.width);
    await openCompose();
    server.on("GET", "/api/v0/totp", () => data(twoFactorOn));
    await router.navigate({ to: "/settings/security/two-factor" });
    await expect.element(placeTitle("Two-factor authentication")).toBeVisible();
    const subject = page.getByRole("textbox", { name: "Subject" });
    await userEvent.fill(subject, "Lunch");

    // When: turned off elsewhere, as a read finds out.
    server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
    void router.options.context.queryClient.invalidateQueries({
      queryKey: getGetTOTPStatusQueryKey(),
    });

    // Then
    await expect.element(placeTitle("Security")).toBeVisible();
    await expect.poll(() => router.state.status).toBe("idle");
    await expect.element(subject).toHaveFocus();
  });

  it("leaves the caret in the compose window when two-factor's setup opens", async () => {
    // Given
    const { router } = await open(fullSize.width);
    await openCompose();
    const subject = page.getByRole("textbox", { name: "Subject" });
    await userEvent.fill(subject, "Lunch");

    // When
    await router.navigate({ to: "/settings/security/two-factor" });

    // Then
    await expect.element(page.getByLabelText("Password", { exact: true })).toBeVisible();
    await twoFrames();
    await expect.element(subject).toHaveFocus();
  });

  it("leaves focus in the sidebar when the open page only runs its checks again", async () => {
    // Given
    const { router } = await open(fullSize.width);
    const allMail = page.getByRole("link", { name: "All mail" });
    allMail.element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.element(rowOf(inInbox.subject)).toHaveFocus();
    allMail.element().focus();

    // When
    await router.invalidate();

    // Then
    await expect.element(allMail).toHaveFocus();
  });

  it("has the arrow keys on a list whose rows came late, also after a key before them", async () => {
    // Given
    const rows = holdRows(await open(fullSize.width));
    page.getByRole("link", { name: "All mail" }).element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.element(placeTitle("All mail")).toHaveFocus();
    await userEvent.keyboard("{ArrowDown}");

    // When
    rows.resolve();

    // Then
    await expect.element(rowOf(inInbox.subject)).toHaveFocus();
  });

  it("leaves focus on a control the member went to while the rows loaded", async () => {
    // Given
    const rows = holdRows(await open(fullSize.width));
    page.getByRole("link", { name: "All mail" }).element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.element(placeTitle("All mail")).toHaveFocus();
    await userEvent.keyboard("{Tab}");
    const next = document.activeElement;
    expect(next).not.toBe(placeTitle("All mail").element());

    // When
    rows.resolve();

    // Then
    await expect.element(rowOf(inInbox.subject)).toBeVisible();
    await twoFrames();
    expect(document.activeElement).toBe(next);
  });

  // As a page picked in the drawer waits until that has closed; the test holds
  // it back for longer, to press a key meanwhile.
  it("leaves focus on a control the member went to while the page was inert", async () => {
    // Given
    await open(fullSize.width);
    const box = page.getByRole("region", { name: "Mail page" }).element();
    if (!(box instanceof HTMLElement)) throw new Error("no page box");
    page.getByRole("link", { name: "All mail" }).element().focus();
    box.inert = true;
    arriveIn(box);
    await userEvent.keyboard("{Tab}");
    const next = document.activeElement;
    expect(next).not.toBe(document.body);

    // When
    box.inert = false;

    // Then
    await twoFrames();
    expect(document.activeElement).toBe(next);
  });

  it("keeps focus on an empty place's title when mail comes later", async () => {
    // Given
    await page.viewport(fullSize.width, fullSize.height);
    const { router, conversations } = await renderAt("/settings/security", []);
    const back = page.getByRole("link", { name: "Back to mail" });
    await expect.element(back).toBeVisible();
    back.element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.element(page.getByText("Nothing in Inbox")).toBeVisible();
    await expect.element(placeTitle("Inbox")).toHaveFocus();

    // When
    conversations.push(inInbox);
    void router.options.context.queryClient.invalidateQueries();

    // Then
    await expect.element(rowOf(inInbox.subject)).toBeVisible();
    await expect.element(placeTitle("Inbox")).toHaveFocus();
  });

  it("leaves focus on a control the member went to while the page loaded", async () => {
    // Given
    const app = await open(fullSize.width);
    const { router } = app;
    const pageRead = holdPage(app);
    const allMail = page.getByRole("link", { name: "All mail" });
    allMail.element().focus();
    await userEvent.keyboard("{Enter}{Tab}");
    const next = document.activeElement;
    expect(next).not.toBe(allMail.element());

    // When
    pageRead.resolve();

    // Then
    await expect.element(rowOf(archived.subject)).toBeVisible();
    await expect.poll(() => router.state.status).toBe("idle");
    expect(document.activeElement).toBe(next);
  });

  it.each(["Back", "Forward"])("leaves focus in the sidebar on %s", async (way) => {
    // Given
    const { router } = await open(fullSize.width);
    const allMail = page.getByRole("link", { name: "All mail" });
    allMail.element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.element(rowOf(archived.subject)).toBeVisible();
    // Forward from the Inbox, reached by Back.
    if (way === "Forward") await goAndSettle(router, "back", "/mail/inbox");
    allMail.element().focus();

    // When
    if (way === "Forward") await goAndSettle(router, "forward", "/mail/all");
    else await goAndSettle(router, "back", "/mail/inbox");

    // Then
    await expect.element(allMail).toHaveFocus();
  });

  it("leaves focus in the sidebar on Back to a page whose link opened a new tab before", async () => {
    // Given
    const { router } = await open(fullSize.width);
    await router.navigate({ to: "/mail/$place", params: { place: "all" } });
    await expect.element(rowOf(archived.subject)).toBeVisible();
    const inbox = page.getByRole("link", { name: /^Inbox/ });
    // Last of all, after the app has seen the click, so no tab really opens.
    window.addEventListener("click", (event) => event.preventDefault(), { once: true });
    await userEvent.click(inbox, { modifiers: ["ControlOrMeta"] });
    expect(router.state.location.pathname).toBe("/mail/all");
    inbox.element().focus();

    // When
    await goAndSettle(router, "back", "/mail/inbox");

    // Then
    await expect.element(inbox).toHaveFocus();
  });

  it("has focus on its loading view when the control pressed went with the page before", async () => {
    // Given
    const { router, server } = await open(fullSize.width);
    await router.navigate({ to: "/settings/security" });
    const accounts = holdConnectedAccounts({ router, server });
    const pressed = ownSignOut();
    // It comes with the list of browsers.
    await expect.element(pressed).toBeVisible();
    pressed.element().focus();
    await userEvent.keyboard("{Shift}");

    // When
    void router.navigate({ to: "/settings/connected-accounts" });

    // Then
    await expect.element(page.getByText("Loading...")).toHaveFocus();
    accounts.resolve();
  });

  it("has focus once its loading view goes", async () => {
    // Given
    const { router, server } = await open(fullSize.width);
    await router.navigate({ to: "/settings/security" });
    const accounts = holdConnectedAccounts({ router, server });
    const pressed = ownSignOut();
    // It comes with the list of browsers.
    await expect.element(pressed).toBeVisible();
    pressed.element().focus();
    void router.navigate({ to: "/settings/connected-accounts" });
    await expect.element(page.getByText("Loading...")).toHaveFocus();

    // When
    accounts.resolve();

    // Then
    await expect.element(placeTitle("Connected accounts")).toHaveFocus();
  });

  it("has focus when a link that redirects opened it", async () => {
    // Given
    const { router } = await open(fullSize.width);
    await router.navigate({ to: "/mail/$place", params: { place: "all" } });
    await expect.element(rowOf(archived.subject)).toBeVisible();
    page.getByRole("link", { name: "amplop" }).element().focus();

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(rowOf(archived.subject)).not.toBeInTheDocument();
    await expect.element(rowOf(inInbox.subject)).toHaveFocus();
  });

  // Its link goes with its page as the loading view takes that one's place.
  it("leaves focus on a control the member went to while the page a link in the page opened loaded", async () => {
    // Given
    const { router, server } = await open(fullSize.width);
    const settings = await holdSystemEmail({ router, server });
    page.getByRole("link", { name: "Go to System email" }).element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.element(page.getByText("Loading...")).toHaveFocus();
    const next = page.getByRole("link", { name: "Connected accounts" });
    next.element().focus();

    // When
    settings.resolve();

    // Then
    await expect.element(placeTitle("System email")).toBeVisible();
    await expect.poll(() => router.state.status).toBe("idle");
    await expect.element(next).toHaveFocus();
  });

  // Safari gives a clicked link no focus, and a click by code moves none either.
  it.each([
    ["its link pressed by keyboard", () => userEvent.keyboard("{Enter}")],
    [
      "its link clicked, which gave it no focus",
      async (link: HTMLElement | SVGElement) => {
        link.blur();
        link.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }));
      },
    ],
  ])(
    "leaves focus on a control the member went to while a page that redirects loaded, %s",
    async (_, press) => {
      // Given
      const app = await open(fullSize.width);
      await app.router.navigate({ to: "/mail/$place", params: { place: "all" } });
      await expect.element(rowOf(archived.subject)).toBeVisible();
      const pageRead = holdPage(app);
      const logo = page.getByRole("link", { name: "amplop" });
      logo.element().focus();
      await press(logo.element());
      await userEvent.keyboard("{Tab}");
      const next = document.activeElement;
      expect(next).not.toBe(logo.element());

      // When
      pageRead.resolve();

      // Then
      await expect.element(rowOf(archived.subject)).not.toBeInTheDocument();
      await expect.poll(() => app.router.state.status).toBe("idle");
      expect(document.activeElement).toBe(next);
    },
  );

  it("has focus on the title of an error when it failed to load", async () => {
    // Given
    const { router, server } = await open(fullSize.width);
    await router.navigate({ to: "/settings/security" });
    server.on("GET", "/api/v0/connected-accounts", () =>
      problem(500, "/api/v0/problems/internal-error"),
    );
    void router.options.context.queryClient.invalidateQueries();
    page.getByRole("link", { name: "Connected accounts" }).element().focus();

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(placeTitle("Couldn't load this page")).toHaveFocus();
  });

  it("leaves focus on a control the member went to while the page failed to load", async () => {
    // Given
    const { router, server } = await open(fullSize.width);
    await router.navigate({ to: "/settings/security" });
    const accounts = held();
    server.on("GET", "/api/v0/connected-accounts", async () => {
      await accounts.promise;
      return problem(500, "/api/v0/problems/internal-error");
    });
    void router.options.context.queryClient.invalidateQueries();
    page.getByRole("link", { name: "Connected accounts" }).element().focus();
    await userEvent.keyboard("{Enter}{Tab}");
    const next = document.activeElement;

    // When
    accounts.resolve();

    // Then
    await expect.element(placeTitle("Couldn't load this page")).toBeVisible();
    await expect.poll(() => router.state.status).toBe("idle");
    expect(document.activeElement).toBe(next);
  });

  it.each([
    ["beside the page", fullSize.width],
    ["over the page, on a phone", phoneSize.width],
  ])("has focus when a link in the compose window opened it, %s", async (_, width) => {
    // Given
    await page.viewport(width, fullSize.height);
    await renderAt("/mail/inbox", [], []);
    if (width === phoneSize.width)
      await userEvent.click(page.getByRole("button", { name: "Open sidebar" }));
    const compose = page.getByRole("button", { name: "Compose" });
    await expect.element(compose).toBeVisible();
    compose.element().focus();
    await userEvent.keyboard("{Enter}");
    const link = page.getByRole("link", { name: "Open Connected accounts" });
    await expect.element(link).toBeVisible();
    link.element().focus();

    // When
    await userEvent.keyboard("{Enter}");

    // Then
    await expect.element(placeTitle("Connected accounts")).toHaveFocus();
  });

  // Safari gives a clicked link no focus, and a click by code moves none either.
  it("has focus when a link in the compose window opened it by a click that gave it none", async () => {
    // Given
    await page.viewport(fullSize.width, fullSize.height);
    await renderAt("/mail/inbox", [], []);
    await userEvent.click(page.getByRole("button", { name: "Compose" }));
    const link = page.getByRole("link", { name: "Open Connected accounts" });
    await expect.element(link).toBeVisible();
    const window = page.getByRole("region", { name: "New message" });
    window.getByRole("button", { name: "Close" }).element().focus();

    // When
    const element = link.element();
    if (!(element instanceof HTMLElement)) throw new Error("no link");
    element.click();

    // Then
    await expect.element(placeTitle("Connected accounts")).toHaveFocus();
  });

  // The drawer takes the pressed link with it, so nothing on the screen tells
  // that the member has moved on but where focus is.
  it("leaves focus in the compose window when the member went back to it while the page loaded", async () => {
    // Given
    const app = await open(drawerSize.width);
    await userEvent.click(page.getByRole("button", { name: "Open sidebar" }));
    await userEvent.click(page.getByRole("button", { name: "Compose" }));
    const subject = page.getByRole("textbox", { name: "Subject" });
    await expect.element(subject).toBeVisible();
    const drawer = page.getByRole("dialog", { name: "Mail" });
    await expect.element(drawer).not.toBeInTheDocument();
    const pageRead = holdPage(app);
    await userEvent.click(page.getByRole("button", { name: "Open sidebar" }));
    drawer.getByRole("link", { name: "All mail" }).element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.element(drawer).not.toBeInTheDocument();
    await userEvent.click(subject);

    // When
    pageRead.resolve();

    // Then
    await expect.element(rowOf(archived.subject)).toBeVisible();
    await expect.poll(() => app.router.state.status).toBe("idle");
    await expect.element(subject).toHaveFocus();
  });

  // As above: in a drawer's window only where focus is tells.
  it("leaves focus on a toast the member went to while the page loaded", async () => {
    // Given
    const app = await open(drawerSize.width);
    showError("Couldn't archive");
    const pageRead = holdPage(app);
    await userEvent.click(page.getByRole("button", { name: "Open sidebar" }));
    const drawer = page.getByRole("dialog", { name: "Mail" });
    drawer.getByRole("link", { name: "All mail" }).element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.element(drawer).not.toBeInTheDocument();
    await expect.element(page.getByRole("button", { name: "Open sidebar" })).toHaveFocus();
    await userEvent.keyboard("{Shift>}{F6}{/Shift}");
    const toast = document.activeElement;
    expect(toast?.textContent).toContain("Couldn't archive");

    // When
    pageRead.resolve();

    // Then
    await expect.element(rowOf(archived.subject)).toBeVisible();
    await expect.poll(() => app.router.state.status).toBe("idle");
    expect(document.activeElement).toBe(toast);
  });

  it("leaves focus in the page's own bar when the member went there while the page loaded", async () => {
    // Given
    const app = await open(phoneSize.width);
    const pageRead = holdPage(app);
    await userEvent.click(page.getByRole("button", { name: "Open sidebar" }));
    const drawer = page.getByRole("dialog", { name: "Mail" });
    drawer.getByRole("link", { name: "All mail" }).element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.element(drawer).not.toBeInTheDocument();
    const next = page.getByRole("button", { name: "Search", exact: true });
    next.element().focus();

    // When
    pageRead.resolve();

    // Then
    await expect.element(rowOf(archived.subject)).toBeVisible();
    await expect.poll(() => app.router.state.status).toBe("idle");
    await expect.element(next).toHaveFocus();
  });

  it.each([
    ["the page put it, with nothing to search for", undefined, () => page.getByRole("searchbox")],
    ["the member went from the heading", "Subject", () => placeTitle("Search results")],
  ])(
    "leaves the caret in the search box, where %s, as the results of what they type come",
    async (_, q, home) => {
      // Given
      const { router, server } = await open(fullSize.width);
      await router.navigate({ to: "/settings/security" });
      const results = holdReads(server, "/api/v0/conversations/search");
      void router.navigate({ to: "/mail/$place", params: { place: "search" }, search: { q } });
      await expect.element(home()).toHaveFocus();
      const box = page.getByRole("searchbox");
      if (q) await userEvent.click(box);
      await userEvent.keyboard("{ControlOrMeta>}a{/ControlOrMeta}Subject 1{Enter}");
      await expect.poll(() => router.state.location.search).toEqual({ q: "Subject 1" });

      // When
      results.resolve();

      // Then
      await expect.element(page.getByRole("row", { name: /Subject 1/ })).toBeVisible();
      await expect.element(box).toHaveFocus();
    },
  );

  it("has the arrow keys on a list whose rows came late after its link went with its page", async () => {
    // Given
    await page.viewport(fullSize.width, fullSize.height);
    const app = await renderAt("/mail/nowhere!", [inInbox, archived]);
    const start = page.getByRole("link", { name: "open amplop's start page" });
    await expect.element(start).toBeVisible();
    const rows = holdRows(app);
    start.element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.element(placeTitle("Inbox")).toHaveFocus();

    // When
    rows.resolve();

    // Then
    await expect.element(rowOf(inInbox.subject)).toHaveFocus();
  });
});

describe("a frame that has gone", () => {
  it("leaves nothing listening to the router", async () => {
    // Given
    const { router } = await open(fullSize.width);
    const listening = () => router.subscribers.size + router.history.subscribers.size;
    const before = listening();

    // When
    await router.navigate({ to: "/settings/security" });
    await expect.element(placeTitle("Security")).toBeVisible();
    router.history.back();
    await expect.element(rowOf(inInbox.subject)).toBeVisible();

    // Then
    await expect.poll(listening).toBe(before);
  });
});

describe("a page the app opens by itself", () => {
  // The member went to the sidebar, and picked nothing there.
  it("leaves focus in the sidebar when two-factor was turned off elsewhere", async () => {
    // Given
    const { router, server } = await open(fullSize.width);
    server.on("GET", "/api/v0/totp", () => data(twoFactorOn));
    await router.navigate({ to: "/settings/security/two-factor" });
    await expect.element(page.getByText("Backup codes").first()).toBeVisible();
    const next = page.getByRole("link", { name: "Connected accounts" });
    next.element().focus();

    // When
    server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
    void router.options.context.queryClient.invalidateQueries({
      queryKey: getGetTOTPStatusQueryKey(),
    });

    // Then
    await expect.element(placeTitle("Security")).toBeVisible();
    await expect.poll(() => router.state.status).toBe("idle");
    await expect.element(next).toHaveFocus();
  });

  // The click counted for the move before, not for one the app makes later.
  it("leaves focus on a link the member went back from when the app then opens its page", async () => {
    // Given
    const { router, server } = await open(fullSize.width);
    server.on("GET", "/api/v0/totp", () => data(twoFactorOn));
    await router.navigate({ to: "/settings/security/two-factor" });
    await expect.element(page.getByText("Backup codes").first()).toBeVisible();
    const security = page.getByRole("navigation").getByRole("link", { name: "Security" });
    await userEvent.click(security);
    await expect.element(placeTitle("Security")).toHaveFocus();
    await goAndSettle(router, "back", "/settings/security/two-factor");
    security.element().focus();

    // When: two-factor was turned off elsewhere.
    server.on("GET", "/api/v0/totp", () => data(twoFactorOff));
    void router.options.context.queryClient.invalidateQueries({
      queryKey: getGetTOTPStatusQueryKey(),
    });

    // Then
    await expect.element(placeTitle("Security")).toBeVisible();
    await expect.poll(() => router.state.status).toBe("idle");
    await expect.element(security).toHaveFocus();
  });

  // The member had picked that page by its link, so what replaces it by itself
  // must not count as their pick too.
  it("leaves focus in the sidebar when the account whose mail was picked there has gone", async () => {
    // Given
    await page.viewport(fullSize.width, fullSize.height);
    const accounts = [listedAccount(1, "ana@example.com"), listedAccount(2, "bo@example.com")];
    const mail = [inInbox, conversation(3, { accountId: 2 })];
    const { router } = await renderAt("/mail/inbox", mail, accounts);
    await userEvent.click(page.getByRole("link", { name: "bo@example.com" }));
    await expect.element(rowOf("Subject 3")).toHaveFocus();
    const next = page.getByRole("link", { name: "Sent" });
    next.element().focus();

    // When: it was disconnected elsewhere, and the open page's checks run again.
    accounts.pop();
    await router.options.context.queryClient.invalidateQueries();
    await router.invalidate();

    // Then
    await expect.poll(() => router.state.resolvedLocation?.search).toEqual({});
    await expect.element(rowOf(inInbox.subject)).toBeVisible();
    await expect.element(next).toHaveFocus();
  });

  // Its account's row takes focus, as when another label is deleted.
  it("leaves focus in the sidebar when the member deleted the open label there", async () => {
    // Given
    await page.viewport(fullSize.width, fullSize.height);
    const label = "00000000-0000-4000-8000-0000000000d1";
    const { router } = await renderAt("/mail/inbox?account=1", [inInbox], undefined, [
      { accountId: 1, name: "Receipts", parent: null, place: label, unread: 0 },
    ]);
    await userEvent.click(page.getByRole("link", { name: "Receipts" }));
    await expect.element(placeTitle("Receipts")).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Actions for Receipts" }));
    await userEvent.click(page.getByRole("menuitem", { name: "Delete label…" }));
    const dialog = page.getByRole("alertdialog", { name: "Delete Receipts?" });
    await expect.element(dialog).toBeVisible();

    // When
    await userEvent.click(dialog.getByRole("button", { name: "Delete Receipts" }));

    // Then
    await expect.element(rowOf(inInbox.subject)).toBeVisible();
    await expect.poll(() => router.state.status).toBe("idle");
    await expect.element(dialog).not.toBeInTheDocument();
    const account = page.getByRole("link", { name: "ana@example.com" });
    await expect.element(account).toHaveFocus();
  });
});

describe("a link outside a page that asks before the member leaves", () => {
  it("gives focus to the page it opens once they leave", async () => {
    // Given
    const { dialog } = await askToLeave();

    // When
    await userEvent.click(dialog.getByRole("button", { name: "Discard changes" }));

    // Then
    await expect.element(placeTitle("Connected accounts")).toHaveFocus();
  });

  it("keeps focus when they stayed, and the app then opens another page", async () => {
    // Given
    const { router, link, dialog } = await askToLeave();
    await userEvent.click(dialog.getByRole("button", { name: "Keep editing" }));
    await expect.element(link).toHaveFocus();

    // When
    await router.navigate({ to: "/settings/security", ignoreBlocker: true });

    // Then
    await expect.element(placeTitle("Security")).toBeVisible();
    await expect.poll(() => router.state.status).toBe("idle");
    await expect.element(link).toHaveFocus();
  });
});

describe("a conversation's title", () => {
  it("has focus on Back to it, also from the sidebar", async () => {
    // Given
    const { router } = await open(fullSize.width);
    await router.navigate({
      to: "/mail/$place/$conversationId",
      params: { place: "inbox", conversationId: inInbox.id },
    });
    const title = page.getByRole("heading", { level: 2, name: inInbox.subject });
    await expect.element(title).toBeVisible();
    const allMail = page.getByRole("link", { name: "All mail" });
    allMail.element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.element(rowOf(archived.subject)).toBeVisible();
    allMail.element().focus();

    // When
    router.history.back();

    // Then
    await expect.element(title).toHaveFocus();
  });

  it("has no ring after a click, in a browser that rings unless told", async () => {
    // Given
    await open(fullSize.width);
    ringUnlessTold();

    // When
    await userEvent.click(rowOf(inInbox.subject));

    // Then
    const title = page.getByRole("heading", { level: 2, name: inInbox.subject });
    await expect.element(title).toHaveFocus();
    expect(focusRingCut(title.element())).toBe("no ring");
  });
});

describe("F6 into a page", () => {
  it("starts at its home when nothing in it has had focus", async () => {
    // Given
    const { router } = await open(fullSize.width);
    await router.navigate({ to: "/mail/$place", params: { place: "all" } });
    await expect.element(rowOf(archived.subject)).toBeVisible();
    await openCompose();
    // Mail opens anew, while focus stays in the window.
    await router.navigate({ to: "/settings/security" });
    await expect.element(placeTitle("Security")).toBeVisible();
    router.history.back();
    await expect.element(rowOf(archived.subject)).toBeVisible();
    await expect.poll(() => router.state.status).toBe("idle");
    expect(hasFocus("Mail")).toBe(false);

    // When
    await userEvent.keyboard("{F6}");

    // Then
    await expect.element(rowOf(inInbox.subject)).toHaveFocus();
  });

  it("starts at its home when what had focus in it has gone", async () => {
    // Given
    const { router } = await open(fullSize.width);
    await router.navigate({ to: "/mail/$place", params: { place: "all" } });
    await expect.element(rowOf(archived.subject)).toBeVisible();
    rowOf(archived.subject).element().focus();
    await openCompose();
    router.history.back();
    await expect.element(rowOf(archived.subject)).not.toBeInTheDocument();

    // When
    await userEvent.keyboard("{F6}");

    // Then
    await expect.element(rowOf(inInbox.subject)).toHaveFocus();
  });

  it("goes back to what last had focus in it", async () => {
    // Given
    await open(fullSize.width);
    const search = page.getByRole("searchbox");
    await userEvent.click(search);
    await openCompose();

    // When
    await userEvent.keyboard("{F6}");

    // Then
    await expect.element(search).toHaveFocus();
  });

  it.each([
    ["the message", () => data(deck), deck.subject],
    [
      "that it is gone",
      () => problem(404, "/api/v0/problems/outgoing-message-not-found"),
      "This message isn't in your Outbox",
    ],
  ])("starts at the title of a reading pane on a phone: %s", async (_, answer, title) => {
    // Given
    const { router, server } = await open(phoneSize.width);
    // Its row is in the list, which the open message hides.
    server.on("GET", "/api/v0/outgoing-messages", () => data({ messages: [deck] }));
    server.on("GET", "/api/v0/outgoing-messages/{id}", answer);
    // The notice has focus before the title shows, so nothing in the page has
    // had it for F6 to return to.
    showError("Couldn't archive");
    await expect.element(page.getByText("Couldn't archive")).toBeVisible();
    await userEvent.keyboard("{F6}");
    expect(document.activeElement?.textContent).toContain("Couldn't archive");
    await router.navigate({ to: "/mail/outbox/$id", params: { id: deck.id } });
    const heading = page.getByRole("heading", { name: title });
    await expect.element(heading).toBeVisible();

    // When
    await userEvent.keyboard("{F6}");

    // Then
    await expect.element(heading).toHaveFocus();
  });
});

describe("F6 into a page whose list still loads beside an open conversation", () => {
  it.each([
    ["the place's heading", "all", {}, () => placeTitle("All mail")],
    [
      "the conversation's title in a search, whose heading is not on screen",
      "search",
      { q: "Subject" },
      () => page.getByRole("heading", { level: 2, name: inInbox.subject }),
    ],
  ])("starts at %s", async (_, place, search, home) => {
    // Given
    const { router, server } = await open(fullSize.width);
    await openCompose();
    // Mail opens anew, while focus stays in the window.
    await router.navigate({ to: "/settings/security" });
    await expect.element(placeTitle("Security")).toBeVisible();
    const rows = holdReads(server, "/api/v0/conversations", "/api/v0/conversations/search");
    await router.options.context.queryClient.resetQueries();
    await router.navigate({
      to: "/mail/$place/$conversationId",
      params: { place, conversationId: inInbox.id },
      search,
    });
    await expect
      .element(page.getByRole("heading", { level: 2, name: inInbox.subject }))
      .toBeVisible();
    expect(hasFocus("Mail")).toBe(false);

    // When
    await userEvent.keyboard("{F6}");

    // Then
    await expect.element(home()).toHaveFocus();
    rows.resolve();
  });
});

describe("F6 into the Outbox while it has no rows beside an open message", () => {
  it("starts at the page's heading", async () => {
    // Given
    const { router, server } = await open(fullSize.width);
    await openCompose();
    // Mail opens anew, while focus stays in the window.
    await router.navigate({ to: "/settings/security" });
    await expect.element(placeTitle("Security")).toBeVisible();
    server.on("GET", "/api/v0/outgoing-messages", () => data({ messages: [] }));
    server.on("GET", "/api/v0/outgoing-messages/{id}", () => data(deck));
    await router.navigate({ to: "/mail/outbox/$id", params: { id: deck.id } });
    await expect.element(page.getByRole("heading", { name: deck.subject })).toBeVisible();
    expect(hasFocus("Mail")).toBe(false);

    // When
    await userEvent.keyboard("{F6}");

    // Then
    await expect.element(placeTitle("Outbox")).toHaveFocus();
  });
});

describe("a conversation that comes late", () => {
  it("leaves the caret in the search box where the member types", async () => {
    // Given
    const app = await open(fullSize.width);
    const late = conversation(3, { inbox: false });
    app.conversations.push(late);
    const read = holdReads(app.server, "/api/v0/conversations/{id}");
    void app.router.navigate({
      to: "/mail/$place/$conversationId",
      params: { place: "inbox", conversationId: late.id },
    });
    const box = page.getByRole("searchbox");
    await userEvent.click(box);
    await userEvent.keyboard("l");

    // When
    read.resolve();

    // Then
    await expect.element(page.getByRole("heading", { level: 2, name: late.subject })).toBeVisible();
    await expect.element(box).toHaveFocus();
  });
});

describe("the page behind the compose window", () => {
  // Send ends full screen by itself, a while after F6.
  it("takes no focus from the window's status after F6 in full screen", async () => {
    // Given
    const { router, server } = await open(fullSize.width);
    const sending = held();
    server.on("POST", "/api/v0/outgoing-messages", async () => {
      await sending.promise;
      return data(saved, 201);
    });
    server.on("GET", "/api/v0/outgoing-messages/{id}", () => data(saved));
    server.on("GET", "/api/v0/outgoing-messages", () => data({ messages: [saved] }));
    await openCompose();
    await userEvent.type(page.getByRole("textbox", { name: "To" }), "bo@example.com,");
    await userEvent.type(page.getByRole("textbox", { name: "Subject" }), "Hi");
    await userEvent.click(page.getByRole("button", { name: /From/ }));
    await userEvent.click(page.getByRole("option").first());
    // A page nothing has had focus in.
    await router.navigate({ to: "/settings/security" });
    await expect.element(placeTitle("Security")).toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Full screen", exact: true }));
    await userEvent.click(page.getByRole("button", { name: "Send" }));
    await expect.element(page.getByText("Sending...").first()).toBeVisible();
    await userEvent.keyboard("{F6}");
    const box = page.getByRole("region", { name: "Settings page" }).element();
    expect(box.closest("[inert]")).not.toBeNull();

    // When
    sending.resolve();

    // Then
    await expect.poll(() => box.closest("[inert]")).toBeNull();
    await expect.element(page.getByText("Sending...").first()).not.toBeInTheDocument();
    expect(hasFocus("Settings")).toBe(false);
  });

  it("stays where it was scrolled when the window closes, its text pressed before", async () => {
    // Given
    const { router } = await open(fullSize.width);
    await openCompose();
    await router.navigate({ to: "/settings/security" });
    await page.viewport(fullSize.width, 420);
    const signOut = ownSignOut();
    await expect.element(signOut).toBeInTheDocument();
    const box = page.getByRole("region", { name: "Settings page" }).element();
    box.scrollTop = box.scrollHeight;
    const { scrollTop } = box;
    expect(scrollTop).toBeGreaterThan(0);
    await pressTextAbove(signOut.element());
    const window = page.getByRole("region", { name: "New message" });
    await userEvent.click(window.getByRole("textbox", { name: "Subject" }));

    // When
    await userEvent.click(window.getByRole("button", { name: "Close" }));

    // Then
    await expect.element(placeTitle("Security")).toHaveFocus();
    expect(box.scrollTop).toBe(scrollTop);
  });
});

/**
 * Every address, and one of the page a frame shows there, or null where none
 * does. The type refuses a list that lacks a route.
 */
const framePages: Record<FileRouteTypes["to"], string | null> = {
  "/": null,
  "/compose": null,
  "/connected-accounts": null,
  "/forgot-password": null,
  "/mail": null,
  "/register": null,
  "/register/complete": null,
  "/reset-password": null,
  "/security": null,
  "/settings": null,
  "/setup": null,
  "/sign-in": null,
  "/two-factor-setup": null,
  "/verify-email": null,
  "/mail/$place": "/mail/all",
  "/mail/$place/$conversationId": `/mail/inbox/${inInbox.id}`,
  "/mail/outbox": "/mail/outbox",
  "/mail/outbox/$id": `/mail/outbox/${saved.id}`,
  "/settings/connected-accounts": "/settings/connected-accounts",
  "/settings/maintenance": "/settings/maintenance",
  "/settings/members": "/settings/members",
  "/settings/registration": "/settings/registration",
  "/settings/restore-notice": "/settings/restore-notice",
  "/settings/security": "/settings/security",
  "/settings/security/two-factor": "/settings/security/two-factor",
  "/settings/system-email": "/settings/system-email",
};

/**
 * What each page of mail and Security reads once it is open. Security opens
 * once it has read the two-factor status, and every other page of settings once
 * it has read all it shows.
 */
const pageReads = [
  "/api/v0/conversations",
  "/api/v0/conversations/{id}",
  "/api/v0/outgoing-messages",
  "/api/v0/outgoing-messages/{id}",
  "/api/v0/sessions",
] as const;

describe("a page in a frame", () => {
  it.each(
    Object.values(framePages).flatMap((address) => {
      if (address === null) return [];
      const cases = [fullSize.width, phoneSize.width].map((width) => ({
        address,
        width,
        reads: "answered",
      }));
      if (address.startsWith("/mail") || address === "/settings/security")
        for (const reads of ["open", "failed"])
          cases.push({ address, width: phoneSize.width, reads });
      // A message the list hasn't brought has no title until it is read.
      return cases.filter(
        (one) => !(one.address === framePages["/mail/outbox/$id"] && one.reads === "open"),
      );
    }),
  )(
    "names the home its keyboard starts at: $address, $width px wide, its reads $reads",
    async ({ address, width, reads }) => {
      // Given
      const { router, server } = await open(fullSize.width);
      // Without a notice, an administrator can open its page only during a
      // restore's maintenance.
      server.session =
        address === framePages["/settings/restore-notice"]
          ? { ...adminSession, underMaintenance: true, maintenanceReason: "restore" }
          : adminSession;
      server.on("GET", "/api/v0/members", () => data({ members: [] }));
      server.on("GET", "/api/v0/registration/settings", () => data(registrationClosed));
      server.on("GET", "/api/v0/maintenance/settings", () => data(restoredMaintenance));
      server.on("GET", "/api/v0/outgoing-messages", () => data({ messages: [saved] }));
      server.on("GET", "/api/v0/outgoing-messages/{id}", () => data(saved));
      await router.options.context.queryClient.invalidateQueries();
      const waiting = held();
      if (reads !== "answered")
        for (const path of pageReads)
          server.on("GET", path, async () => {
            if (reads === "open") await waiting.promise;
            return problem(500, "/api/v0/problems/internal-error");
          });
      await page.viewport(width, fullSize.height);
      const { activeElement } = document;
      if (activeElement instanceof HTMLElement) activeElement.blur();

      // When
      await router.navigate({ to: address });

      // Then
      // Without one, the home of its box is the box itself.
      const box = page.getByRole("region", { name: / page$/ });
      await expect
        .poll(() => homeOf(box.element()), {
          message: "The page names no home: call useFocusHome on its outermost element.",
        })
        .not.toBe(box.element());
      waiting.resolve();
    },
  );
});

describe("a page's title", () => {
  it.each([
    ["shows its ring after a key", () => userEvent.keyboard("{Enter}"), "solid"],
    ["shows no ring after a click", (link: Locator) => userEvent.click(link), "none"],
  ])("%s", async (_, press, outline) => {
    // Given
    await open(fullSize.width);
    await userEvent.click(page.getByRole("button", { name: "ana@example.com" }));
    const settings = page.getByRole("link", { name: "Settings" });
    await expect.element(settings).toBeVisible();
    settings.element().focus();

    // When
    await press(settings);

    // Then
    const title = placeTitle("Security");
    await expect.element(title).toHaveFocus();
    expect(title).toHaveStyle(`outline-style: ${outline}`);
  });

  // A phone's keyboard opens over the page for a focused text field.
  it.each([
    [
      "with a ring round its sentence after a key",
      fullSize.width,
      () => userEvent.keyboard("{ArrowUp}"),
      "solid",
    ],
    [
      "with no ring after a press",
      phoneSize.width,
      () => userEvent.click(placeTitle("Security")),
      "none",
    ],
  ])(
    "has focus on a search's heading, not in its box, until its results come, %s, %s px wide",
    async (_, width, press, outline) => {
      // Given
      const { router, server } = await open(width);
      await router.navigate({ to: "/settings/security" });
      await press();
      const results = holdReads(server, "/api/v0/conversations/search");

      // When
      void router.navigate({
        to: "/mail/$place",
        params: { place: "search" },
        search: { q: "Subject" },
      });

      // Then
      const sentence = page.getByText(/^Searching all mail/);
      await expect.element(placeTitle("Search results")).toHaveFocus();
      expect(sentence).toHaveStyle(`outline-style: ${outline}`);
      results.resolve();
    },
  );

  it("gives focus to a search's results once they come", async () => {
    // Given
    const { router, server } = await open(fullSize.width);
    await router.navigate({ to: "/settings/security" });
    const results = holdReads(server, "/api/v0/conversations/search");
    void router.navigate({
      to: "/mail/$place",
      params: { place: "search" },
      search: { q: "Subject" },
    });
    await expect.element(placeTitle("Search results")).toHaveFocus();

    // When
    results.resolve();

    // Then
    const first = page.getByRole("grid", { name: "Results" }).getByRole("row").first();
    await expect.element(first).toHaveFocus();
  });

  it.each([
    [
      "heading while it loads, with a filter and no words",
      { has: "attachment" },
      () => placeTitle("Search results"),
    ],
    // One more than the API takes.
    [
      "box, with too many words",
      { q: "a".repeat(mostWords + 1) },
      () => page.getByRole("searchbox"),
    ],
  ] as const)("has focus on a search's %s", async (_, search, home) => {
    // Given
    const { router, server } = await open(fullSize.width);
    await router.navigate({ to: "/settings/security" });
    const results = holdReads(server, "/api/v0/conversations/search");

    // When
    void router.navigate({ to: "/mail/$place", params: { place: "search" }, search });

    // Then
    await expect.element(home()).toHaveFocus();
    results.resolve();
  });
});

describe("a page opened by mouse", () => {
  it("goes on from plain text the member pressed, with no ring round the page", async () => {
    // Given
    const { router } = await open(fullSize.width);
    await router.navigate({ to: "/settings/security" });
    const link = page.getByRole("link", { name: "reset your password" });
    await expect.element(link).toBeVisible();

    // When: the words before the link.
    await pressTextAbove(link.element());

    // Then
    await userEvent.keyboard("{ArrowUp}");
    expect(document.activeElement).toBe(document.body);
    await userEvent.keyboard("{Tab}");
    await expect.element(link).toHaveFocus();
  });

  it("goes on from plain text of a search's sentence the member pressed, with no ring round it", async () => {
    // Given
    const { router } = await open(fullSize.width);
    await router.navigate({
      to: "/mail/$place",
      params: { place: "search" },
      search: { q: "Subject" },
    });
    await expect.element(page.getByRole("grid", { name: "Results" })).toBeVisible();
    const sentence = page.getByText(/^Searching all mail/).element();
    const anyone = page.getByRole("button", { name: "anyone" }).element();

    // When: the "from" before "anyone".
    const [{ left, top, height }] = anyone.getClientRects();
    const box = sentence.getBoundingClientRect();
    await userEvent.click(sentence, {
      position: { x: left - 12 - box.left, y: top + height / 2 - box.top },
    });

    // Then
    await userEvent.keyboard("{ArrowUp}");
    expect(sentence).toHaveStyle("outline-style: none");
    await userEvent.keyboard("{Tab}");
    expect(document.activeElement).toBe(anyone);
  });

  it("has focus without a ring", async () => {
    // Given
    await page.viewport(fullSize.width, fullSize.height);
    const starred = conversation(3, { inbox: false, starred: true });
    await renderAt("/mail/inbox", [inInbox, starred]);
    await expect.element(rowOf(inInbox.subject)).toBeVisible();

    // When
    await userEvent.click(page.getByRole("link", { name: "Starred" }));

    // Then
    const row = rowOf(starred.subject);
    await expect.element(row).toHaveFocus();
    expect(row).toHaveStyle("outline-style: none");
  });
});

describe("a page that a link in the page before opened, in a browser that rings unless told", () => {
  const presses = [
    ["without a ring after a click", (link: Locator) => userEvent.click(link), "no ring"],
    [
      "with a ring after a key",
      async (link: Locator) => {
        link.element().focus();
        await userEvent.keyboard("{Enter}");
      },
      undefined,
    ],
  ] as const;

  it.each(presses)("has focus %s", async (_, press, cut) => {
    // Given
    const app = await open(fullSize.width);
    await openPausedRegistration(app);
    ringUnlessTold();

    // When
    await press(page.getByRole("link", { name: "Go to System email" }));

    // Then
    const title = placeTitle("System email");
    await expect.element(title).toHaveFocus();
    expect(focusRingCut(title.element())).toBe(cut);
  });

  it.each(presses)("has focus on its loading view %s", async (_, press, cut) => {
    // Given
    const app = await open(fullSize.width);
    const settings = await holdSystemEmail(app);
    ringUnlessTold();

    // When
    await press(page.getByRole("link", { name: "Go to System email" }));

    // Then
    const loading = page.getByText("Loading...");
    await expect.element(loading).toHaveFocus();
    expect(focusRingCut(loading.element())).toBe(cut);
    settings.resolve();
  });

  it.each(presses)("has focus once its loading view goes %s", async (_, press, cut) => {
    // Given
    const app = await open(fullSize.width);
    const settings = await holdSystemEmail(app);
    ringUnlessTold();
    await press(page.getByRole("link", { name: "Go to System email" }));
    await expect.element(page.getByText("Loading...")).toHaveFocus();

    // When
    settings.resolve();

    // Then
    const title = placeTitle("System email");
    await expect.element(title).toHaveFocus();
    expect(focusRingCut(title.element())).toBe(cut);
  });
});
