import { expect, onTestFinished } from "vite-plus/test";
import { page, userEvent, type Locator } from "vite-plus/test/browser/context";
import type {
  CurrentSession,
  ListedSessions,
  TotpEnrollment,
  TotpStatus,
  WaitingBackupCodes,
} from "@/api/generated/model";
import { wrongPassword } from "@/features/identity/test/helpers";
import { boxOf } from "@/test/layout";
import type { appRouter } from "@/test/app-router";
import { data, fakeServer, memberSession, type Server } from "@/test/server";

// What the tests of two-factor authentication's pages share: a fake server
// that keeps a two-factor status as amplop's does, and the setup's steps.

const created = 201;
const noContent = 204;

/**
 * The member's password, which starts a setup.
 */
export const password = "correct horse battery staple";

/**
 * The setup key every started setup answers.
 */
export const secret = "JBSWY3DPEHPK3PXP";

/**
 * The backup codes every code check and replacement answers.
 */
export const codes = [
  "AAAAA-BBBB1",
  "AAAAA-BBBB2",
  "AAAAA-BBBB3",
  "AAAAA-BBBB4",
  "AAAAA-BBBB5",
  "AAAAA-BBBB6",
  "AAAAA-BBBB7",
  "AAAAA-BBBB8",
  "AAAAA-BBBB9",
  "AAAAA-BBBB0",
];

/**
 * Until when the server says this session can finish with those codes.
 */
export const codesExpireAt = "2026-11-02T10:15:00Z";

/**
 * What Security says once two-factor authentication turned on.
 */
export const onNotice = "Two-factor authentication is on. Your other browsers are signed out.";

/**
 * The two-factor status while it is off.
 */
export const offStatus: TotpStatus = {
  status: "off",
  backupCodesLeft: 0,
  backupCodesWaiting: false,
  offered: true,
};
const onStatus: TotpStatus = {
  status: "on",
  backupCodesLeft: 10,
  backupCodesWaiting: false,
  offered: false,
};

const enrollment: TotpEnrollment = {
  secret,
  uri: `otpauth://totp/amplop:ana%40example.com?secret=${secret}&issuer=amplop`,
};

const thisBrowser: ListedSessions["sessions"][number] = {
  id: "0193c8a0-0000-7000-8000-000000000001",
  browser: "Firefox",
  os: "Linux",
  signedInAt: "2026-11-01T10:00:00Z",
  signedInFrom: "203.0.113.7",
  lastActiveAt: "2026-11-01T10:00:00Z",
  current: true,
};

const otherBrowser: ListedSessions["sessions"][number] = {
  id: "0193c8a0-0000-7000-8000-000000000002",
  browser: "Safari",
  os: "iOS",
  signedInAt: "2026-11-02T10:00:00Z",
  signedInFrom: "203.0.113.8",
  lastActiveAt: "2026-11-02T10:00:00Z",
  current: false,
};

/**
 * waiting returns the answer that shows the backup codes, with token to
 * finish with.
 */
function waiting(token: string): WaitingBackupCodes {
  return { backupCodes: codes, token, expiresAt: codesExpireAt };
}

/**
 * TotpApi is a fake amplop whose member, ana@example.com, has the
 * two-factor status totp, which its writes change, and role, which the
 * session read answers: a test sets either to change it. server answers
 * the requests; a test adds a route of its own there, e.g. a refusal.
 */
export type TotpApi = {
  server: Server;
  totp: TotpStatus;
  role: CurrentSession["role"];
};

/**
 * totpApi returns a TotpApi for a member with role whose two-factor
 * status is totp. Its server answers two-factor authentication's
 * operations, the session read, which says whether an administrator's is
 * not on, the signed-in browsers, and sign-out, which ends the session.
 */
export function totpApi(totp: TotpStatus, role: CurrentSession["role"] = "member"): TotpApi {
  const server = fakeServer({ ...memberSession, role });
  const api: TotpApi = { server, totp, role };

  server.on("GET", "/api/v0/sessions/current", () =>
    data({
      ...memberSession,
      role: api.role,
      // The app sends an administrator to the setup card until it is on.
      totpRequired: api.role === "admin" && api.totp.status !== "on",
    } satisfies CurrentSession),
  );
  server.on("DELETE", "/api/v0/sessions/current", () => {
    server.session = undefined;
    return new Response(null, { status: noContent });
  });
  server.on("GET", "/api/v0/sessions", () =>
    data({
      maxSessions: 100,
      lastActiveDelaySeconds: 3600,
      // Turning on signs out the other browsers.
      sessions: api.totp.status === "on" ? [thisBrowser] : [thisBrowser, otherBrowser],
    } satisfies ListedSessions),
  );

  server.on("GET", "/api/v0/totp", () => data(api.totp));
  server.on("POST", "/api/v0/totp", ({ body }) => {
    if (
      !(typeof body === "object" && body !== null && "currentPassword" in body) ||
      body.currentPassword !== password
    )
      return wrongPassword();
    api.totp = {
      status: "pending",
      backupCodesLeft: 0,
      backupCodesWaiting: false,
      offered: api.totp.offered,
    };
    return data(enrollment, created);
  });
  server.on("DELETE", "/api/v0/totp/enrollment", () => {
    // A cancel leaves a stopped offer stopped; a turn-off starts it again.
    api.totp = { ...offStatus, offered: api.totp.offered };
    return data(api.totp);
  });
  server.on("POST", "/api/v0/totp/enrollment/code", () => {
    api.totp = { ...api.totp, backupCodesWaiting: true };
    return data(waiting("setup-token"));
  });
  server.on("POST", "/api/v0/totp/enrollment/finish", () => {
    api.totp = onStatus;
    return data(api.totp);
  });
  server.on("POST", "/api/v0/totp/backup-codes", () => {
    api.totp = { ...api.totp, backupCodesWaiting: true };
    return data(waiting("replace-token"));
  });
  server.on("POST", "/api/v0/totp/backup-codes/waiting", () => data(waiting("shown-again-token")));
  server.on("POST", "/api/v0/totp/backup-codes/finish", () => {
    api.totp = onStatus;
    return data(api.totp);
  });
  server.on("POST", "/api/v0/totp/disable", () => {
    api.totp = offStatus;
    return data(api.totp);
  });
  return api;
}

/**
 * off returns a TotpApi where two-factor authentication is off, for a
 * member with role.
 */
export function off(role?: CurrentSession["role"]): TotpApi {
  return totpApi(offStatus, role);
}

/**
 * on returns a TotpApi where two-factor authentication is on with ten
 * backup codes, for a member with role.
 */
export function on(role?: CurrentSession["role"]): TotpApi {
  return totpApi(onStatus, role);
}

/**
 * sent returns the requests api's server got so far, in order, each as
 * "METHOD /path".
 */
export function sent(api: TotpApi): string[] {
  return api.server.requests.map((asked) => `${asked.method} ${asked.url.pathname}`);
}

/**
 * The router a page was opened with.
 */
type Router = Awaited<ReturnType<typeof appRouter>>;

export const passwordField = () => page.getByLabelText("Password", { exact: true });
export const codeField = () => page.getByRole("textbox", { name: "Authenticator code" });

/**
 * endStepEntrance ends the entrance of the step now on screen, 200 ms of
 * sliding in (stepEnterClass), so the next press does not wait it out:
 * Playwright presses only what has stopped moving.
 */
function endStepEntrance(): void {
  for (const animation of document.getAnimations()) {
    if (animation instanceof CSSAnimation && animation.animationName === "enter")
      animation.finish();
  }
}

/**
 * toQr enters the password on the setup's password step.
 */
export async function toQr(): Promise<void> {
  await userEvent.fill(passwordField(), password);
  await userEvent.click(page.getByRole("button", { name: "Continue" }));
  await expect.element(page.getByRole("heading", { name: /Scan this QR code/ })).toHaveFocus();
  endStepEntrance();
}

/**
 * toCodes checks the first code on the QR step.
 */
export async function toCodes(): Promise<void> {
  await userEvent.click(codeField());
  await userEvent.keyboard("123456");
  await userEvent.click(page.getByRole("button", { name: "Continue" }));
  await expect
    .element(page.getByRole("heading", { level: 2, name: "Save your backup codes" }))
    .toHaveFocus();
  endStepEntrance();
}

/**
 * expectWholeCodes checks that every backup code on the page is on one line,
 * inside around, their list when left out, in as many columns as columns says.
 */
export function expectWholeCodes(columns: number, around?: Locator): void {
  const list = page.getByRole("list", { name: "Backup codes" });
  const drawn = list
    .getByRole("listitem")
    .elements()
    .map((code) => {
      const words = document.createRange();
      words.selectNodeContents(code);
      expect(words.getClientRects()).toHaveLength(1);
      expect(words.getBoundingClientRect()).toBeInside(around ?? list);
      return boxOf(code).left;
    });
  expect(drawn).toHaveLength(codes.length);
  expect(new Set(drawn).size).toBe(columns);
}

/**
 * expectNoSidewaysScroll checks that the page fits its width around the backup
 * codes: neither the document nor any box around them that scrolls or hides what
 * is too wide holds more than it has room for. The document alone would not
 * tell: the card hides it, and in a settings page a box inside scrolls.
 */
export function expectNoSidewaysScroll(): void {
  const around: Element[] = [document.documentElement];
  let box = page.getByRole("list", { name: "Backup codes" }).element().parentElement;
  for (; box; box = box.parentElement)
    if (getComputedStyle(box).overflowX !== "visible") around.push(box);
  // More than the document, or this looks at nothing that can tell.
  expect(around.length).toBeGreaterThan(1);
  for (const one of around) expect(one).not.toScrollSideways();
}

/**
 * statusReads returns how many reads of the status api's server got.
 */
export function statusReads(api: TotpApi): number {
  return sent(api).filter((request) => request === "GET /api/v0/totp").length;
}

/**
 * statusRead waits until api's server got more status reads than before,
 * and router's page has the answer of each it still waits for. Nothing on
 * the page says that a read changed nothing.
 */
export async function statusRead(api: TotpApi, router: Router, before: number): Promise<void> {
  await expect.poll(() => statusReads(api)).toBeGreaterThan(before);
  await expect.poll(() => router.options.context.queryClient.isFetching()).toBe(0);
}

/**
 * comeBack shows router's page again, as a member returning to its tab
 * does, until it has read the status afresh: a read still under way is not
 * sent a second time.
 */
export async function comeBack(api: TotpApi, router: Router): Promise<void> {
  const before = statusReads(api);
  await expect
    .poll(() => {
      window.dispatchEvent(new Event("visibilitychange"));
      return statusReads(api);
    })
    .toBeGreaterThan(before);
  await statusRead(api, router, before);
}

/**
 * cancelSetup presses Cancel setup, and again in the dialog that asks.
 */
export async function cancelSetup(): Promise<void> {
  await userEvent.click(page.getByRole("button", { name: "Cancel setup" }));
  await userEvent.click(
    page.getByRole("alertdialog").getByRole("button", { name: "Cancel setup" }),
  );
}

/**
 * watchPage runs look now and after every change to the page, also one that
 * the next change undoes before the screen shows it.
 */
export function watchPage(look: () => void): void {
  const watcher = new MutationObserver(look);
  watcher.observe(document.body, { childList: true, subtree: true, characterData: true });
  onTestFinished(() => watcher.disconnect());
  look();
}

/**
 * drawnUntilSecurity runs act, which ends the task on the two-factor page, and
 * returns the title of each page drawn until Security has focus, with "and the
 * password" where it asks for one. It watches the document, not the frames, so
 * a step that is gone before it is painted counts too; an empty page does not.
 */
export async function drawnUntilSecurity(act: () => Promise<void>): Promise<string[]> {
  const drawn: string[] = [];
  watchPage(() => {
    const title = page.getByRole("heading", { level: 1 }).query()?.textContent;
    if (!title) return;
    const now = passwordField().query() ? `${title} and the password` : title;
    if (drawn.at(-1) !== now) drawn.push(now);
  });
  await act();
  await expect.element(page.getByRole("heading", { level: 1, name: "Security" })).toHaveFocus();
  return drawn;
}
