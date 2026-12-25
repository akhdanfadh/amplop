import { onTestFinished } from "vite-plus/test";
import { cdp } from "vite-plus/test/browser/context";

/**
 * withFinger gives the page a touch screen, a coarse pointer that cannot
 * hover, for the rest of the running test.
 */
export async function withFinger(): Promise<void> {
  const session = cdp();
  onTestFinished(async () => {
    await session.send("Emulation.setTouchEmulationEnabled", { enabled: false });
  });
  await session.send("Emulation.setTouchEmulationEnabled", { enabled: true });
}
