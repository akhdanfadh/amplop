import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { cpSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import * as z from "zod";
import { beforeAll, describe, expect, it, onTestFinished } from "vite-plus/test";
import {
  browserInContainer,
  composeProject,
  connectOptions,
  runsInContainer,
} from "./test-browser";

describe("where the browser tests' Chromium runs", () => {
  it.each([
    { platform: "linux", setting: undefined, container: true },
    { platform: "linux", setting: "", container: true },
    { platform: "linux", setting: "local", container: false },
    { platform: "darwin", setting: undefined, container: false },
    { platform: "darwin", setting: "local", container: false },
  ])("$platform with TEST_BROWSER=$setting: container $container", (row) => {
    // When
    const container = runsInContainer(row.platform, row.setting);

    // Then
    expect(container).toBe(row.container);
  });

  it("refuses another TEST_BROWSER, naming the one it takes", async () => {
    // When
    const { run, printed } = startTestRun({ TEST_BROWSER: "locl" });
    const [code] = await once(run, "close");

    // Then
    expect(code).toBe(1);
    expect(printed()).toContain('its one value is "local"');
  });
});

/**
 * A program that starts the browser server as a test run does, and prints
 * its endpoint. It stops the server when its own input ends, which is when a
 * test run would. Playwright Test promises its workers only the variables
 * the global setup sets, so what reading the config left is taken away first.
 */
const testRun = `
  const browser = await import(${JSON.stringify(path.join(import.meta.dirname, "test-browser.ts"))});
  delete process.env.TEST_BROWSER_ENDPOINT;
  const stop = await browser.default();
  console.log(process.env.TEST_BROWSER_ENDPOINT);
  for await (const _ of process.stdin);
  await stop();`;

/**
 * startTestRun runs testRun in a process of its own, with an endpoint of its
 * own and the given settings, and kills it when the test ends. It returns
 * the process, and a function with what it has printed.
 */
function startTestRun(settings: NodeJS.ProcessEnv = {}) {
  const run = spawn(process.execPath, ["--input-type=module", "--eval", testRun], {
    env: { ...process.env, TEST_BROWSER_ENDPOINT: undefined, ...settings },
    stdio: ["pipe", "pipe", "pipe"],
  });
  onTestFinished(() => void run.kill("SIGKILL"));
  let output = "";
  run.stdout.on("data", (text) => (output += String(text)));
  run.stderr.on("data", (text) => (output += String(text)));
  return { run, printed: () => output };
}

/**
 * startedTestRun is startTestRun once the browser server answers. It returns
 * the process, the server's endpoint, and its container's name.
 */
async function startedTestRun(settings?: NodeJS.ProcessEnv) {
  const { run, printed } = startTestRun(settings);
  const ended = once(run, "close").then(() => Promise.reject(new Error(printed())));
  const [text] = await Promise.race([once(run.stdout, "data"), ended]);
  const endpoint = new URL(String(text));
  return { run, endpoint, container: `${composeProject}-${endpoint.hostname}` };
}

/**
 * docker runs a Docker command and returns what it printed.
 */
const docker = (...command: string[]) =>
  execFileSync("docker", command, { encoding: "utf8" }).trim();

/**
 * The names of the machine's containers, stopped ones too.
 */
const containers = () => docker("ps", "--all", "--format", "{{.Names}}").split("\n");

const composeFile = path.join(import.meta.dirname, "../../../scripts/compose.playwright.yaml");

/**
 * How long the image's pull may take: ten minutes, enough for about 1 GB at
 * 15 Mbit/s.
 */
const pullLimitMs = 600_000;

/**
 * temporaryFolder makes an empty folder that goes when the test ends.
 */
function temporaryFolder(): string {
  const folder = mkdtempSync(path.join(tmpdir(), "amplop-test-browser-"));
  onTestFinished(() => rmSync(folder, { recursive: true }));
  return folder;
}

describe.skipIf(!browserInContainer)("the browser's container", () => {
  // With only the unit tests asked for, nothing else has pulled the image,
  // about 1 GB, and the tests' own limits leave no time for it. The pull has
  // a limit of its own, since Vitest's ends the wait but not the command.
  beforeAll(async () => {
    const pull = spawn(
      "docker",
      ["compose", "--file", composeFile, "pull", "--policy", "missing"],
      { stdio: "inherit", timeout: pullLimitMs },
    );
    const [code] = await once(pull, "exit");
    if (code !== 0) throw new Error("The image was not pulled, or not within its limit.");
  }, pullLimitMs + 30_000);

  it("goes before its run ends", { timeout: 30_000 }, async () => {
    // Given
    const { run, container } = await startedTestRun();
    expect(containers()).toContain(container);

    // When
    run.stdin.end();
    const [code] = await once(run, "close");

    // Then
    expect(code).toBe(0);
    expect(containers()).not.toContain(container);
  });

  it("goes when its run is killed", { timeout: 30_000 }, async () => {
    // Given
    const { run, container } = await startedTestRun();
    expect(containers()).toContain(container);

    // When
    run.kill("SIGKILL");

    // Then
    await expect.poll(containers, { timeout: 10_000 }).not.toContain(container);
  });

  it("goes even when the server in it does not stop by itself", { timeout: 30_000 }, async () => {
    // Given
    const copy = temporaryFolder();
    const server = path.join(copy, "web/node_modules/playwright/cli.js");
    mkdirSync(path.dirname(server), { recursive: true });
    writeFileSync(server, `console.log("started"); setInterval(() => {}, 60_000);`);
    const file = path.join(copy, "scripts/compose.playwright.yaml");
    cpSync(composeFile, file);
    const container = `${composeProject}-stand-in-${process.pid}`;
    const compose = ["compose", "--project-name", composeProject, "--file", file];
    const run = spawn(
      "docker",
      [...compose, "run", "--rm", "--no-TTY", "--name", container, "playwright"],
      {
        env: { ...process.env, TEST_BROWSER_USER: `${process.getuid?.()}:${process.getgid?.()}` },
        stdio: ["pipe", "pipe", "inherit"],
      },
    );
    onTestFinished(() => {
      if (containers().includes(container)) docker("rm", "--force", container);
    });
    await once(run.stdout, "data");

    // When
    run.stdin.end();

    // Then
    await expect.poll(containers, { timeout: 10_000 }).not.toContain(container);
  });

  it(
    "gives each run a path of its own, which nothing else can guess",
    { timeout: 30_000 },
    async () => {
      // When
      const { endpoint } = await startedTestRun();

      // Then
      const own = endpoint.pathname.slice(1);
      expect(own).not.toBe(new URL(connectOptions!.wsEndpoint).pathname.slice(1));
      // 122 random bits (RFC 9562, section 5.4).
      expect(own).toEqual(expect.schemaMatching(z.uuidv4()));
    },
  );

  it(
    "runs as who started it, unable to gain more or change its packages, with the memory Chromium needs",
    { timeout: 30_000 },
    async () => {
      // Given
      const { container } = await startedTestRun();

      // When
      const inside = (command: string) => docker("exec", container, "sh", "-c", command);
      const user = inside("echo $(id -u):$(id -g)");
      const status = inside("cat /proc/1/status");
      const packages = inside("test -w /node_modules && echo writable || echo read-only");
      const sharedMemoryKB = Number(inside("df --output=size /dev/shm | tail -1"));

      // Then
      expect(user).toBe(`${process.getuid?.()}:${process.getgid?.()}`);
      // No capability, and none to gain: capabilities(7), "Thread capability
      // sets", and proc_pid_status(5), NoNewPrivs.
      expect(status).toMatch(/^CapBnd:\t0+$/m);
      expect(status).toMatch(/^NoNewPrivs:\t1$/m);
      expect(packages).toBe("read-only");
      // More than Docker gives by itself
      // (https://docs.docker.com/reference/cli/docker/container/run/, "--shm-size").
      expect(sharedMemoryKB).toBeGreaterThan(64 * 1024);
    },
  );

  it(
    "lets only its own network reach this machine through it, whatever project the shell names",
    { timeout: 30_000 },
    async () => {
      // Given
      const settingsFile = path.join(temporaryFolder(), "settings.env");
      writeFileSync(settingsFile, "COMPOSE_PROJECT_NAME=amplop-test-other");
      const { endpoint, container } = await startedTestRun({
        COMPOSE_PROJECT_NAME: "amplop-test-other",
        COMPOSE_ENV_FILES: settingsFile,
      });
      const browser = await chromium.connect(endpoint.href, {
        exposeNetwork: connectOptions!.exposeNetwork,
      });
      onTestFinished(() => browser.close());
      // What listens in it on every address, from Linux's own list
      // (proc_pid_net(5), tcp): the server, and the proxy to this machine that
      // exposeNetwork opens. Docker's own name server listens on 127.0.0.11.
      const sockets = docker("exec", container, "cat", "/proc/net/tcp", "/proc/net/tcp6");
      const listening = Array.from(sockets.matchAll(/ 0+:([0-9A-F]{4}) 0+:0000 0A /g), (match) =>
        String(Number.parseInt(match[1] ?? "", 16)),
      );
      expect(listening.length).toBeGreaterThan(1);
      const networks = (field: string) =>
        docker(
          "inspect",
          "--format",
          `{{range $name, $network := .NetworkSettings.Networks}}{{${field}}} {{end}}`,
          container,
        );
      const address = networks("$network.IPAddress");
      const image = docker("compose", "--file", composeFile, "config", "--images");

      // When
      const reachedFrom = (network: string): unknown => {
        const other = ["run", "--rm", "--network", network, image, "node", "--eval", tryPorts];
        return JSON.parse(docker(...other, address, ...listening));
      };
      const fromItsOwn = reachedFrom(networks("$name"));
      const fromDockers = reachedFrom("bridge");

      // Then
      expect(networks("$name")).toBe("amplop-test-browser_default");
      // The ports can be reached at all, so the empty list below says something.
      expect(fromItsOwn).toEqual(listening);
      expect(fromDockers).toEqual([]);
    },
  );

  it.each([
    {
      name: "Docker is not running",
      settings: { DOCKER_HOST: "unix:///nowhere.sock" },
      why: "nowhere.sock",
    },
    { name: "Docker is not installed", settings: { PATH: "/nowhere" }, why: "ENOENT" },
  ])("ends the run and says why and what to do when $name", async ({ settings, why }) => {
    // When
    const { run, printed } = startTestRun(settings);
    const [code] = await once(run, "close");

    // Then
    expect(code).toBe(1);
    expect(printed()).toContain("Chromium's container did not start.");
    expect(printed()).toContain("TEST_BROWSER=local");
    expect(printed()).toContain(why);
  });

  it("ends the run when another program has its port", { timeout: 30_000 }, async () => {
    // Given
    // No run's own address: a process ID gives at most 127.63.255.255.
    const taken = new URL(connectOptions!.wsEndpoint);
    taken.hostname = `127.250.${(process.pid >> 8) & 255}.${process.pid & 255}`;
    const other = createServer((_, response) => response.end());
    other.listen(Number(taken.port), taken.hostname);
    onTestFinished(() => void other.close());
    await once(other, "listening");

    // When
    const { run, printed } = startTestRun({ TEST_BROWSER_ENDPOINT: taken.href });
    const [code] = await once(run, "close");

    // Then
    expect(code).toBe(1);
    expect(printed()).toContain("Chromium's container did not start.");
  });
});

/**
 * A program that prints which of the ports, its arguments after the address,
 * take a connection. Docker drops what one network sends to another without
 * an answer, so a second without one counts as refused.
 */
const tryPorts = `
  const [address, ...ports] = process.argv.slice(1);
  const takes = (port) => new Promise((resolve) => {
    const socket = require("node:net").connect({ host: address, port, timeout: 1000 });
    const end = (taken) => { socket.destroy(); resolve(taken); };
    socket.on("connect", () => end(true)).on("error", () => end(false)).on("timeout", () => end(false));
  });
  Promise.all(ports.map(takes)).then((taken) =>
    console.log(JSON.stringify(ports.filter((_, i) => taken[i]))));`;
