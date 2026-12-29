import type { ReactElement } from "react";
import { WifiOffIcon } from "lucide-react";
import { ConditionBanner } from "@/components/banner";
import { useOnline } from "@/hooks/use-online";

/**
 * OfflineBanner says, while the browser reports no connection, that amplop
 * can't reach its server, and nothing otherwise.
 */
export function OfflineBanner(): ReactElement {
  const online = useOnline();

  return (
    <ConditionBanner tone="warning" label="Offline" icon={WifiOffIcon}>
      {!online &&
        "You're offline. amplop shows what it already loaded and catches up when the connection returns."}
    </ConditionBanner>
  );
}
