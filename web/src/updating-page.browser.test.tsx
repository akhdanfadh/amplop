// The page the Go server sends for a page load on a copy that is not ready.
// It is not the app's, but it copies the app's look and theme rule, and
// only a browser can run its script, so its test sits here. What the server
// sends with it is held by TestUpdatingPage (backend/internal/server/apitests).
import { formatHex } from "culori";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vite-plus/test";
import { cdp } from "vite-plus/test/browser/context";
import logo from "@/components/logo.svg?raw";
import { applyTheme, themeKey } from "@/lib/theme";
import { fakeClock } from "@/test/clock";
import { themeColor } from "@/test/theme-color";
import page from "../../backend/internal/infra/httpapi/updating.html?raw";
import source from "../../backend/internal/infra/httpapi/updating.js?raw";

const root = document.documentElement;

/**
 * The wait between two questions, which the server fills in.
 */
const waitMs = 1000;

/**
 * The address the page asks, which the server fills in too.
 */
const readyAddress = "/ready-check";
const script = source
  .replaceAll("{{seconds}}", String(waitMs / 1000))
  .replaceAll("{{ready}}", readyAddress);

const notReady = () => Promise.resolve(new Response(null, { status: 503 }));
const ready = () => Promise.resolve(new Response(null, { status: 200 }));
const noServer = () => Promise.reject(new TypeError("Failed to fetch"));

/**
 * noAnswer is a question that ends only by its time limit.
 */
const noAnswer: typeof fetch = (_, init) =>
  new Promise((_resolve, reject) => {
    init?.signal?.addEventListener("abort", () => reject(new DOMException("", "TimeoutError")));
  });

afterEach(() => root.classList.remove("dark"));

/**
 * runPage runs the page's script as the browser does when it opens the
 * page. The server and the browser's reload are stand-ins: ask answers the
 * page's questions, and the returned reload counts its loads.
 */
function runPage(ask: typeof fetch) {
  const reload = vi.fn<() => void>();
  // oxlint-disable-next-line typescript/no-implied-eval -- the script is our own file.
  new Function("location", "fetch", script)({ reload }, ask);
  return reload;
}

/**
 * systemTheme makes the browser say that the system is dark or light, until
 * the test ends.
 */
async function systemTheme(value: "dark" | "light") {
  const session = cdp();
  onTestFinished(async () => {
    await session.send("Emulation.setEmulatedMedia", { features: [] });
  });
  await session.send("Emulation.setEmulatedMedia", {
    features: [{ name: "prefers-color-scheme", value }],
  });
}

describe("the page of a copy that is not ready", () => {
  it("goes on asking while amplop is not ready, also after a time with no server", async () => {
    // Given
    const clock = fakeClock();
    const ask = vi
      .fn<typeof fetch>(notReady)
      .mockImplementationOnce(notReady)
      .mockImplementationOnce(noServer);
    const reload = runPage(ask);

    // When
    await clock.advance(5 * waitMs);

    // Then
    expect(ask).toHaveBeenCalledTimes(5);
    expect(ask).toHaveBeenLastCalledWith(readyAddress, expect.anything());
    expect(reload).not.toHaveBeenCalled();
  });

  it("loads its address again once amplop is ready, and only once", async () => {
    // Given
    const clock = fakeClock();
    const ask = vi.fn<typeof fetch>(ready).mockImplementationOnce(notReady);
    const reload = runPage(ask);

    // When
    await clock.advance(10 * waitMs);

    // Then an address that answers with a download, which leaves the page
    // open, is not loaded each second.
    expect(reload).toHaveBeenCalledTimes(1);
    expect(ask).toHaveBeenCalledTimes(2);
  });

  it("gives up a question that nothing answers, and asks again", async () => {
    // Given a time limit on the fake clock: the browser's own runs on the
    // real one.
    const clock = fakeClock();
    vi.spyOn(AbortSignal, "timeout").mockImplementation((ms) => {
      const limit = new AbortController();
      setTimeout(() => limit.abort(), ms);
      return limit.signal;
    });
    const reload = runPage(vi.fn<typeof fetch>(ready).mockImplementationOnce(noAnswer));

    // When
    await clock.advance(60_000);

    // Then
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it.each([
    { picked: "dark", system: "light" },
    { picked: "light", system: "dark" },
  ] as const)("shows the picked $picked theme on a $system system", async ({ picked, system }) => {
    // Given
    fakeClock();
    await systemTheme(system);
    localStorage.setItem(themeKey, picked);

    // When
    runPage(notReady);

    // Then
    expect(root.classList.contains("dark")).toBe(picked === "dark");
  });

  it("follows the system's theme when it changes", async () => {
    // Given
    fakeClock();
    await systemTheme("light");
    runPage(notReady);
    expect(root.classList.contains("dark")).toBe(false);

    // When
    await systemTheme("dark");

    // Then
    await expect.poll(() => root.classList.contains("dark")).toBe(true);
  });

  it("still waits for amplop when the browser blocks storage", async () => {
    // Given
    const clock = fakeClock();
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new DOMException("Blocked", "SecurityError");
    });
    const reload = runPage(ready);

    // When
    await clock.advance(waitMs);

    // Then
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it.each([
    { theme: "light", selector: ":root" },
    { theme: "dark", selector: ".dark" },
  ] as const)("has the app's colours in the $theme theme", ({ theme, selector }) => {
    // Given
    const sheet = new CSSStyleSheet();
    sheet.replaceSync(parsed(page, "text/html").querySelector("style")?.textContent ?? "");
    const rule = [...sheet.cssRules].find(
      (each): each is CSSStyleRule =>
        each instanceof CSSStyleRule && each.selectorText === selector,
    );
    const tokens = [...(rule?.style ?? [])].filter((name) => name.startsWith("--"));
    const used = [...page.matchAll(/var\((--[\w-]+)\)/g)].map((match) => match[1]);
    expect(new Set(tokens)).toEqual(new Set(used));

    // When
    applyTheme(theme);

    // Then
    const own = tokens.map((name) => [name, formatHex(rule?.style.getPropertyValue(name))]);
    const app = tokens.map((name) => [name, formatHex(themeColor(name.slice(2)))]);
    expect(own).toEqual(app);
  });

  it("draws the app's logo", () => {
    // Given
    const app = paths(parsed(logo, "image/svg+xml"));
    expect(app).toHaveLength(2);

    // When
    const own = paths(parsed(page, "text/html"));

    // Then
    expect(own).toEqual(app);
  });
});

/**
 * parsed returns text as a document that is not shown.
 */
function parsed(text: string, type: DOMParserSupportedType): Document {
  return new DOMParser().parseFromString(text, type);
}

/**
 * paths returns the shape of each path of a drawing, in order.
 */
function paths(drawing: Document): (string | null)[] {
  return [...drawing.querySelectorAll("path")].map((path) => path.getAttribute("d"));
}
