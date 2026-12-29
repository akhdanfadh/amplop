import type { AccountNews } from "@/api/account-data";

/**
 * tell sends news as another tab of this browser does, and returns once a
 * tab that listened last has heard it, so the app has too.
 */
export async function tell(news: AccountNews): Promise<void> {
  const otherTab = new BroadcastChannel("amplop-account");
  const lastTab = new BroadcastChannel("amplop-account");
  const heard = new Promise((resolve) => {
    lastTab.addEventListener("message", resolve, { once: true });
  });
  // oxlint-disable-next-line unicorn/require-post-message-target-origin -- a BroadcastChannel takes no origin.
  otherTab.postMessage(news);
  await heard;
  otherTab.close();
  lastTab.close();
}
