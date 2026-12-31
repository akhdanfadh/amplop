import type { ReactElement } from "react";
import { RefreshCwIcon } from "lucide-react";
import { isShown, useReadiness, type ShownReadiness } from "@/api/updating";
import { ConditionBanner } from "@/components/banner";

/**
 * What the banner says at each stage, each a whole message.
 */
const words: Record<ShownReadiness, string> = {
  shown:
    "amplop is starting or updating, so nothing can be loaded or saved. " +
    "Keep this tab open, and you can go on from here once it's ready.",
  long:
    "amplop is taking longer than usual to start or update, so nothing can be loaded or saved. " +
    "Ask your administrator to check amplop's log, and keep this tab open: you can go on from here once it's ready.",
  silent:
    "amplop isn't answering, so nothing can be loaded or saved. " +
    "Ask your administrator to check amplop's log, and keep this tab open: you can go on from here once it's ready.",
};

/**
 * UpdatingBanner says, once amplop's update shows, that nothing can be loaded
 * or saved, and nothing otherwise. place and covering are SessionEndedBanner's:
 * exactly one of the frame's and the compose window's shows at a time.
 */
export function UpdatingBanner({
  place,
  covering,
}: {
  place: "frame" | "window";
  covering: boolean;
}): ReactElement {
  const readiness = useReadiness();
  const here = covering === (place === "window");

  return (
    <ConditionBanner tone="warning" label="Updating" icon={RefreshCwIcon}>
      {here && isShown(readiness) && words[readiness]}
    </ConditionBanner>
  );
}
