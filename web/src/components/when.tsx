import type { ReactElement } from "react";
import { clockTime, dayDate, isToday } from "@/lib/datetime";

/**
 * When shows iso, a moment the server gave, as amplop writes one (dayDate,
 * clockTime): its day, its day and time, or, with "time-today", the time alone
 * when that is today. The day and the time each stay on one line; a line may
 * end between them, or large text would run out of a phone's page.
 */
export function When({
  iso,
  show,
}: {
  iso: string;
  show: "day" | "day-and-time" | "time-today";
}): ReactElement {
  const at = new Date(iso);
  const withDay = show !== "time-today" || !isToday(at);
  const withTime = show !== "day";
  return (
    <time dateTime={iso}>
      {withDay && (
        <span className="whitespace-nowrap">
          {dayDate.format(at)}
          {withTime && ","}
        </span>
      )}
      {withDay && withTime && " "}
      {withTime && <span className="whitespace-nowrap">{clockTime.format(at)}</span>}
    </time>
  );
}
