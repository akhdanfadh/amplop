import { expect, test, type BrowserContext, type Page, type Request } from "@playwright/test";
import { TOTP } from "otpauth";

const setupToken = process.env.CHECK_APP_SETUP_TOKEN ?? "";
const email = "admin@example.com";
const password = "a long password for the check";
/**
 * The title of sign-in's page.
 */
const signIn = { level: 1, name: "Sign in to amplop" };
/**
 * The file that holds sign-in's page, which a tab loads as it first needs it.
 */
const signInCodeUrl = /\/assets\/sign-in-[^/]*\.js$/;
/**
 * The file that holds the layout around it (`routes/_auth.tsx`).
 */
const layoutCodeUrl = /\/assets\/_auth-[^/]*\.js$/;

/**
 * watchBlocks records, in every page and frame of context, each thing the
 * browser blocks under the Content-Security-Policy, and every uncaught
 * error. It returns both lists, which fill as the test goes.
 */
async function watchBlocks(
  context: BrowserContext,
): Promise<{ blocked: string[]; errors: string[] }> {
  const blocked: string[] = [];
  const errors: string[] = [];
  await context.exposeFunction("reportBlocked", (what: string) => blocked.push(what));
  await context.addInitScript(() => {
    document.addEventListener("securitypolicyviolation", (event) => {
      // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- exposeFunction above adds reportBlocked to every page's window, which Window's type cannot know.
      const report = (window as unknown as { reportBlocked: (what: string) => void }).reportBlocked;
      report(
        `${event.effectiveDirective} blocked ${event.blockedURI || "inline"} at ${event.sourceFile}:${event.lineNumber}`,
      );
    });
  });
  context.on("weberror", (error) => errors.push(error.error().message));
  return { blocked, errors };
}

/**
 * codeAfter returns the authenticator code for secret once at least 3
 * seconds of its 30-second step remain, so it is still current when the
 * server checks it.
 */
async function codeAfter(secret: string): Promise<string> {
  const totp = new TOTP({ secret });
  const left = totp.period * 1000 - (Date.now() % (totp.period * 1000));
  if (left < 3000) await new Promise((resolve) => setTimeout(resolve, left));
  return totp.generate();
}

/**
 * open loads path afresh, after a round trip that delivers the current
 * page's block reports before the new page replaces it, and returns once
 * heading, the page's level-1 heading, shows. A page whose load or first
 * read fails shows another heading, so the wait fails the test.
 */
async function open(page: Page, path: string, heading: string): Promise<void> {
  await page.evaluate(() => undefined);
  await page.goto(path);
  await expect(page.getByRole("heading", { level: 1, name: heading, exact: true })).toBeVisible();
}

test("the first administrator sets up the app and two-factor, every page that needs no mail or restore opens, a page kept signed out opens sign-in offline, a sign-out in one tab ends the other, and the browser blocks nothing", async ({
  browser,
  context,
  page,
}) => {
  const { blocked, errors } = await watchBlocks(context);

  // Every page leads to setup until it is done. The page carries the
  // policy: without it, nothing would be blocked and the check would pass.
  const response = await page.goto("/");
  expect(response?.headers()["content-security-policy"]).toContain("script-src");

  const setup = page.getByRole("form", { name: "Create the first administrator" });
  await setup.getByLabel("Setup token", { exact: true }).fill(setupToken);
  await setup.getByLabel("Email address", { exact: true }).fill(email);
  await setup.getByLabel("Password", { exact: true }).fill(password);
  await setup.getByLabel("Confirm password", { exact: true }).fill(password);
  await setup.getByRole("button", { name: "Create administrator" }).click();

  // Setup leads to the two-factor offer, which this walk takes.
  const start = page.getByRole("form", { name: "Start setup" });
  await start.getByLabel("Password", { exact: true }).fill(password);
  await start.getByRole("button", { name: "Continue" }).click();

  // The setup key, shown in groups of four, as a member would copy it.
  const key = await page
    .getByText("Can't scan it? Enter the setup key instead:")
    .locator("xpath=following-sibling::code[1]")
    .textContent();
  const check = page.getByRole("form", { name: "Check the code" });
  await check
    .getByLabel("Authenticator code", { exact: true })
    .fill(await codeAfter((key ?? "").replaceAll(" ", "")));
  await check.getByRole("button", { name: "Continue" }).click();

  await page.getByRole("button", { name: "I've saved these codes" }).click();

  // Two-factor is on, and the app opens on its Security page, whose
  // section says so once it has read the status. The round trip delivers
  // the page's block reports before the next page replaces it.
  await expect(page).toHaveURL(/\/settings\/security$/);
  await expect(page.getByText("On", { exact: true })).toBeVisible();
  await page.evaluate(() => undefined);

  // The site's address opens the inbox, which has read the member's
  // accounts once it says there are none to show; a failed read shows an
  // error there instead.
  await page.goto("/");
  await expect(page).toHaveURL(/\/mail\/inbox$/);
  await expect(page.getByText("Connect your first account")).toBeVisible();

  // Every other page that needs no mail or restore. A conversation, the
  // outbox, and compose with an account need a connected Gmail account, which
  // the check has none of, and the restore notice opens only after a restore.
  await open(page, "/settings/members", "Members");
  // By its text: a list item takes no name from what it holds.
  await expect(page.getByRole("listitem").filter({ hasText: email })).toBeVisible();
  await open(page, "/settings/registration", "Registration");
  await open(page, "/settings/maintenance", "Maintenance");
  await open(page, "/settings/system-email", "System email");
  await open(page, "/settings/connected-accounts", "Connected accounts");
  await open(page, "/settings/security/two-factor", "Two-factor authentication");
  await expect(page.getByText(/backup codes left\./)).toBeVisible();
  // The settings index opens Security.
  await open(page, "/settings", "Security");
  await expect(page).toHaveURL(/\/settings\/security$/);
  await expect(page.getByText("On", { exact: true })).toBeVisible();

  // A page kept signed out, for its unsaved work, gets sign-in's code with the
  // link its banner shows, so a Sign out there opens sign-in also offline. In
  // a browser of its own with a copy of the session, whose cookie goes, so
  // this one's session lives on.
  const keptContext = await browser.newContext({ storageState: await context.storageState() });
  const inKept = await watchBlocks(keptContext);
  const kept = await keptContext.newPage();
  await open(kept, "/settings/system-email", "System email");
  await kept.getByLabel("Server", { exact: true }).fill("smtp.example.com");
  await kept.getByLabel("From address", { exact: true }).fill(email);
  // The code is here once the last script on its way has come: the ones it
  // needs are asked for together with it.
  const loading = new Set<Request>();
  kept.on("request", (request) => loading.add(request));
  kept.on("requestfinished", (request) => loading.delete(request));
  kept.on("requestfailed", (request) => loading.delete(request));
  const keptCode = kept.waitForResponse(signInCodeUrl);
  await keptContext.clearCookies();
  await kept.getByRole("button", { name: "Save only" }).click();
  const asked = kept.getByRole("dialog");
  await asked.getByLabel("Your amplop password", { exact: true }).fill("any password");
  await asked.getByRole("button", { name: "Save only" }).click();
  await expect(kept.getByRole("region", { name: "Signed out" })).toBeVisible();
  await keptCode;
  await expect.poll(() => loading.size).toBe(0);
  await keptContext.setOffline(true);
  await kept.getByRole("button", { name: email }).click();
  await kept.getByRole("button", { name: "Sign out" }).click();
  await kept.getByRole("alertdialog").getByRole("button", { name: "Sign out" }).click();
  await expect(kept.getByRole("heading", signIn)).toBeVisible();
  await kept.evaluate(() => undefined);
  await keptContext.close();
  blocked.push(...inKept.blocked);
  errors.push(...inKept.errors);

  // Signing out in another tab opens sign-in there, and has this one, on
  // Security, open the start page as a new document, which leads to sign-in
  // and keeps nothing of Security's address: it takes that address's entry
  // in the history, so Back does not lead there. The browser fires load for
  // a new document only, never for a move within the app.
  const otherTab = await context.newPage();
  await open(otherTab, "/settings/security", "Security");
  const entries = await page.evaluate(() => window.history.length);
  const newDocument = page.waitForEvent("load");
  // That tab never showed sign-in. Its code comes while the Sign out waits, the
  // page's and its layout's, so sign-in opens as amplop answers: the answer is
  // held until both are here.
  const signInCode = Promise.all([
    otherTab.waitForResponse(signInCodeUrl),
    otherTab.waitForResponse(layoutCodeUrl),
  ]);
  await otherTab.route("**/api/v0/sessions/current", async (route) => {
    if (route.request().method() === "DELETE") await signInCode;
    await route.continue();
  });
  await otherTab
    .getByRole("listitem")
    .filter({ hasText: "This browser" })
    .getByRole("button", { name: "Sign out" })
    .click();
  await expect(otherTab).toHaveURL(/\/sign-in$/);
  await newDocument;
  await expect(otherTab.getByRole("heading", signIn)).toBeVisible();
  await expect(page.getByRole("heading", signIn)).toBeVisible();
  await expect(page).toHaveURL(/\/sign-in\?redirect=%2F$/);
  expect(await page.evaluate(() => window.history.length)).toBe(entries);
  await otherTab.evaluate(() => undefined);

  // Signed out, the visitor's pages.
  await open(page, "/forgot-password", "Reset your password");
  // A new amplop's registration starts closed; the page says so once it
  // has asked the server.
  await open(page, "/register", "Registration is closed");

  // The page reports each block to the test asynchronously; a round trip
  // after the last one delivers every report sent before it.
  await page.evaluate(() => undefined);
  expect(blocked, "blocked by the Content-Security-Policy").toEqual([]);
  expect(errors, "uncaught errors").toEqual([]);
});
