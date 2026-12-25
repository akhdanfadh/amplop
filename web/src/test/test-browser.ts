import { spawn } from "node:child_process";
import { randomUUID } from "node:crypto";
import { once } from "node:events";
import path from "node:path";
import { setTimeout as sleep } from "node:timers/promises";

declare module "vite-plus/test" {
  interface ProvidedContext {
    /**
     * Whether the browser tests' Chromium is in a container. Missing when
     * vite.config.ts does not provide it.
     */
    browserInContainer?: boolean;
  }
}

/**
 * Whether a run's Chromium is in a container, given the system and the
 * TEST_BROWSER setting: on Linux, unless the setting is "local", which asks
 * for this machine's own, e.g. to watch a test in a headed browser, which a
 * container cannot show.
 */
export function runsInContainer(platform: string, setting: string | undefined): boolean {
  return platform === "linux" && setting !== "local";
}

/**
 * Whether the browser tests and the built-app check (e2e/) run their
 * Chromium in a container instead of on this machine.
 *
 * NOTE: On Linux, Chromium takes an address that comes or goes on any
 * network interface, e.g. when a container starts, for a change of network,
 * and fails every request still waiting for a connection
 * (net::ERR_NETWORK_CHANGED), so test files fail to load. A container has a
 * network of its own, where no address changes. No switch turns this off;
 * drop the container once https://issues.chromium.org/issues/40794310 is
 * fixed. macOS's Chromium leaves out the link-local address a container's
 * start brings.
 */
export const browserInContainer = runsInContainer(process.platform, process.env.TEST_BROWSER);

/**
 * The browser server's port, in the container and on this machine. A
 * program that listens on it on every address would keep Docker from
 * publishing it, so it is no tool's usual port, and below the range Linux
 * gives out by itself, from 32768 (ip_local_port_range, ip(7)).
 */
const port = 24144;

/**
 * The Compose project the browsers' containers run in. Compose calls their
 * network after it, `amplop-test-browser_default`.
 */
export const composeProject = "amplop-test-browser";

/**
 * serverEndpoint makes this run's own endpoint, the URL of its browser
 * server: an address of this machine alone and a random path.
 *
 * DESIGN: the server asks for no password, so the random path keeps out who
 * only finds its port, e.g. a web page
 * (https://playwright.dev/docs/docker, "Remote Connection"). It guards
 * nothing else in the container: what keeps other projects' containers out
 * is the project's own network (scripts/compose.playwright.yaml says why).
 */
function serverEndpoint(): string {
  // Every 127.x.y.z is this machine alone (RFC 1122, section 3.2.1.3), so
  // one made of the process ID, at most 22 bits on Linux (pid_max,
  // proc_sys_kernel(5)), lets runs share a machine.
  const { pid } = process;
  const address = `127.${pid >> 16}.${(pid >> 8) & 255}.${pid & 255}`;
  return `ws://${address}:${port}/${randomUUID()}`;
}

// NOTE: Vitest reads its config twice and loads the global setup apart from
// it, each time with a new copy of this module. The environment is what the
// copies share, so all of them have the first one's endpoint.
if (browserInContainer) process.env.TEST_BROWSER_ENDPOINT ??= serverEndpoint();
const endpoint = process.env.TEST_BROWSER_ENDPOINT ?? "";

/**
 * How Vitest and Playwright Test connect to the browser server in the
 * container, or undefined where they start Chromium themselves.
 * exposeNetwork sends the browser's requests to localhost back to this
 * machine, where the tested pages are served.
 */
export const connectOptions = browserInContainer
  ? { wsEndpoint: endpoint, exposeNetwork: "<loopback>" }
  : undefined;

/**
 * startTestBrowser is the global setup of Vitest's browser project and of
 * Playwright Test. It starts the browser server in a container, and returns
 * once the server answers, with the function that stops it. It does nothing
 * where the tests start Chromium themselves. A TEST_BROWSER it does not know
 * is an error, so a typo shows.
 *
 * DESIGN: Docker Compose, not Testcontainers as in the Go tests. Vitest and
 * Playwright Test read the endpoint from their configs before any container
 * starts, so a port chosen at the start comes too late, and the Node
 * library's cleanup leaves a killed run's browser for about 10 s, or longer
 * beside other runs.
 */
export default async function startTestBrowser(): Promise<(() => Promise<void>) | undefined> {
  // Refused here, not where the setting is read: every vp command, e.g. a
  // build, reads the config, and most use no test browser.
  const setting = process.env.TEST_BROWSER;
  if (setting && setting !== "local") {
    throw new Error(`TEST_BROWSER is "${setting}"; its one value is "local".`);
  }
  if (!browserInContainer) return undefined;

  // Playwright Test's workers read the config again, and see the variables
  // its global setup sets
  // (https://playwright.dev/docs/test-global-setup-teardown, "Option 2").
  process.env.TEST_BROWSER_ENDPOINT = endpoint;

  const { hostname, pathname } = new URL(endpoint);
  const file = path.join(import.meta.dirname, "../../../scripts/compose.playwright.yaml");
  const name = `${composeProject}-${hostname}`;
  const container = spawn(
    "docker",
    [
      "compose",
      // Wins over a COMPOSE_PROJECT_NAME in the shell or a settings file,
      // which would put the browser on that project's network
      // (https://docs.docker.com/compose/how-tos/project-name/).
      "--project-name",
      composeProject,
      "--file",
      file,
      "run",
      "--rm",
      "--no-TTY",
      "--service-ports",
      "--name",
      name,
      "playwright",
    ],
    {
      stdio: ["pipe", "ignore", "inherit"],
      env: {
        ...process.env,
        TEST_BROWSER_ADDRESS: hostname,
        TEST_BROWSER_PORT: String(port),
        TEST_BROWSER_PATH: pathname,
        TEST_BROWSER_USER: `${process.getuid?.()}:${process.getgid?.()}`,
      },
    },
  );
  const ended = once(container, "exit");
  // Docker's command ending early, or missing, ends the wait below.
  const failed = ended.then(
    () => Promise.reject(new Error(notStarted)),
    (cause: unknown) => Promise.reject(new Error(notStarted, { cause })),
  );

  // oxlint-disable-next-line no-await-in-loop -- one try after another.
  while (!(await Promise.race([serverAnswers(), failed]))) {
    // oxlint-disable-next-line no-await-in-loop -- a pause between tries.
    await sleep(100);
  }
  return async () => {
    container.stdin.end();
    await ended;
  };
}

const notStarted =
  "Chromium's container did not start. Docker's own error says why; if Docker is not running, " +
  "start it. Or use this machine's own Chromium: TEST_BROWSER=local " +
  '(web/README.md, "Checks and tests").';

/**
 * Whether the browser server takes a connection yet. Asked at the whole
 * endpoint, so another program on the port, which does not know the random
 * path, is not taken for it.
 */
const serverAnswers = () =>
  new Promise<boolean>((resolve) => {
    const socket = new WebSocket(endpoint);
    socket.addEventListener("open", () => {
      socket.close();
      resolve(true);
    });
    socket.addEventListener("error", () => resolve(false));
  });
