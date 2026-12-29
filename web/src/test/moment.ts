/**
 * rewindMoment takes loading, which shows only after a moment (pending-delay in
 * `src/styles.css`), back to when it was drawn, so a slow machine reads the
 * same, and returns pass, which ends that moment.
 */
export function rewindMoment(loading: Element): { pass: () => void } {
  const [delay] = loading.getAnimations();
  if (!delay) throw new Error("no delay");
  delay.pause();
  delay.currentTime = 0;
  return { pass: () => delay.finish() };
}
