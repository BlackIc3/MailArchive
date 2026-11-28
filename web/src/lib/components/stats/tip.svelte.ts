/** One hover tooltip for all charts of the page (follows the pointer). */
export type Tip = { x: number; y: number; title: string; lines: string[] };

export const tip = $state<{ current: Tip | null }>({ current: null });

export function showTip(e: MouseEvent | FocusEvent, title: string, lines: string[]) {
  let x: number, y: number;
  if (e instanceof MouseEvent && e.clientX) {
    x = e.clientX;
    y = e.clientY;
  } else {
    const r = (e.currentTarget as HTMLElement).getBoundingClientRect();
    x = r.left + r.width / 2;
    y = r.top;
  }
  tip.current = { x, y, title, lines };
}

export function hideTip() {
  tip.current = null;
}
