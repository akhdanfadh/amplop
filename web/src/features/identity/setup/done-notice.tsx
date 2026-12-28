import type { ReactElement } from "react";
import { NoticeBox } from "@/components/notice-box";
import { useSetup } from "./gate";

/**
 * SetupDoneNotice tells the operator who just created the first
 * administrator, in this tab, to remove the setup token. The two-factor
 * setup card and sign-in, where setup leads, show it until the tab reloads.
 */
export function SetupDoneNotice(): ReactElement | null {
  const { completedHere } = useSetup();
  if (!completedHere) return null;
  return (
    <output className="block">
      <NoticeBox tone="success">
        <strong className="font-semibold">amplop is set up.</strong> Remove{" "}
        <code>AMPLOP_SETUP_TOKEN</code> from the server configuration, then restart the server.
      </NoticeBox>
    </output>
  );
}
