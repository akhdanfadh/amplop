// What the "What it does" examples share: each example's top panel keeps
// the height of its tallest state, so trying the example never changes
// its card's height, its neighbour's, or the page below.

// naturalHeight returns the height panel's blocks need, in px: its
// children in flow, the gaps between them, its padding and border. The
// panel itself may be taller, as the cards of a row share its height.
export function naturalHeight(panel: HTMLElement): number {
  const style = getComputedStyle(panel);
  const blocks = ([...panel.children] as HTMLElement[]).filter(
    (block) => getComputedStyle(block).position !== "absolute",
  );
  const px = (value: string) => parseFloat(value) || 0;
  return (
    blocks.reduce((sum, block) => sum + block.offsetHeight, 0) +
    px(style.rowGap) * Math.max(0, blocks.length - 1) +
    px(style.paddingTop) +
    px(style.paddingBottom) +
    px(style.borderTopWidth) +
    px(style.borderBottomWidth)
  );
}

// holdPanel keeps panel at least as tall as tallest returns, in px: the
// example's tallest state, measured while atStart reports that the
// example shows its first state. It measures now, once the fonts have
// loaded, and whenever the cards change width; measured in another
// state, it keeps the height it had. It returns the measure, which the
// example calls once it is back in its first state, so a width change
// made meanwhile is measured then.
export function holdPanel(panel: HTMLElement, tallest: () => number, atStart: () => boolean): () => void {
  const measure = () => {
    if (atStart()) panel.style.minHeight = `${Math.ceil(tallest())}px`;
  };
  measure();
  void document.fonts.ready.then(measure);
  let width = 0;
  const cards = panel.closest(".cards") ?? panel;
  new ResizeObserver(() => {
    if (cards.clientWidth === width) return;
    width = cards.clientWidth;
    measure();
  }).observe(cards);
  return measure;
}
