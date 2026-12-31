import type { ReactElement } from "react";
import type { RestoreNotice } from "@/api/generated/model";
import { When } from "@/components/when";

/**
 * DataFrom says, inside a sentence, the time the restored data is from: "around
 * 28 Dec 2026, 11:58 pm", or "when the backup was made" where amplop does not know.
 *
 * DESIGN: "around", since the time can be some way from the backup (dataAsOf in
 * the API contract).
 */
export function DataFrom({ notice }: { notice: RestoreNotice }): ReactElement {
  if (!notice.dataAsOf) return <>when the backup was made</>;
  return (
    <>
      around <When iso={notice.dataAsOf} show="day-and-time" />
    </>
  );
}
