/**
 * themeColor returns the colour of the theme's token, e.g. "success" or
 * "account-3" (DESIGN.md "Colour"), as the browser computes it.
 */
export function themeColor(token: string): string {
  const probe = document.createElement("span");
  probe.style.color = `var(--${token})`;
  document.body.append(probe);
  const color = getComputedStyle(probe).color;
  probe.remove();
  return color;
}
