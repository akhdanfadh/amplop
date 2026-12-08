/**
 * fakedTimers are what a fake clock fakes: the timers and the date
 * (fakeClock says why).
 */
export const fakedTimers = [
  "setTimeout",
  "clearTimeout",
  "setInterval",
  "clearInterval",
  "Date",
] as const;
