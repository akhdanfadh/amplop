import { execFile } from "node:child_process";
import { promisify } from "node:util";

const run = promisify(execFile);

declare module "vite-plus/test/browser" {
  interface BrowserCommands {
    changeAddresses: () => Promise<void>;
  }
}

/**
 * changeAddresses makes an address come and go on this machine, as a
 * container's start and stop do, by creating a Docker network and removing
 * it. A network's address is final at once; a container's takes about 2 s.
 * Where Docker's networks are not this machine's, e.g. Docker without root,
 * nothing changes, for a container either. A run killed between the two
 * commands leaves the network: docker network rm removes it.
 */
export async function changeAddresses(): Promise<void> {
  const name = `amplop-address-change-${process.pid}`;
  await run("docker", ["network", "create", name]);
  await run("docker", ["network", "rm", name]);
}
