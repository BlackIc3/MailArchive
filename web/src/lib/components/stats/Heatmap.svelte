<script lang="ts">
  import { formatNumber } from '../../format';
  import { i18n, t } from '../../i18n/index.svelte';
  import { hideTip, showTip } from './tip.svelte';

  let { data, unit }: { data: number[][]; unit: (n: number) => string } = $props();

  // Monday-first weekday names in the UI language (2024-01-01 is a Monday).
  const days = $derived(
    Array.from({ length: 7 }, (_, i) => {
      const d = new Date(2024, 0, 1 + i);
      return {
        short: new Intl.DateTimeFormat(i18n.locale, { weekday: 'short' }).format(d),
        long: new Intl.DateTimeFormat(i18n.locale, { weekday: 'long' }).format(d),
      };
    }),
  );
  const max = $derived(Math.max(1, ...data.flat()));
  // Sequential scale: one hue, light → dark, 5 steps (0 = empty cell).
  const STEPS = 5;
  function level(n: number): number {
    return n <= 0 ? 0 : Math.min(STEPS, Math.ceil((n / max) * STEPS));
  }
  const hour = (h: number) => `${String(h).padStart(2, '0')}:00`;
</script>

<div class="heat" role="img" aria-label={t('stats.heatmap.title')}>
  <div class="grid">
    {#each data as row, d (d)}
      <span class="day">{days[d].short}</span>
      {#each row as n, h (h)}
        <span
          class="cell l{level(n)}"
          role="presentation"
          onmousemove={(e) => showTip(e, `${days[d].long}, ${hour(h)}–${hour((h + 1) % 24)}`, [unit(n)])}
          onmouseleave={hideTip}
        ></span>
      {/each}
    {/each}
    <span></span>
    {#each Array(24) as _, h (h)}
      <span class="hour">{h % 3 === 0 ? h : ''}</span>
    {/each}
  </div>
  <div class="legend" aria-hidden="true">
    <span>{t('stats.heatmap.less')}</span>
    {#each Array(STEPS + 1) as _, l (l)}<span class="cell l{l}"></span>{/each}
    <span>{t('stats.heatmap.more')}</span>
    <span class="max">max. {formatNumber(max)}</span>
  </div>
</div>

<style>
  .grid {
    display: grid;
    grid-template-columns: 2.4rem repeat(24, minmax(0, 1fr));
    gap: 2px;
  }
  .day,
  .hour {
    font-size: 0.72rem;
    color: var(--text-muted);
    align-self: center;
  }
  .hour {
    text-align: left;
    padding-top: 0.15rem;
    font-variant-numeric: tabular-nums;
  }
  .cell {
    aspect-ratio: 1.4;
    border-radius: 3px;
    min-width: 0;
  }
  @media (max-width: 860px) {
    .grid {
      grid-template-columns: 2rem repeat(24, minmax(0, 1fr));
      gap: 1px;
    }
    .grid .cell {
      aspect-ratio: 0.7;
      border-radius: 2px;
    }
  }
  .grid .cell:hover {
    outline: 2px solid var(--text);
    outline-offset: -1px;
  }
  .l0 {
    background: var(--surface-2);
    box-shadow: inset 0 0 0 1px var(--border);
  }
  .l1 {
    background: color-mix(in oklab, var(--accent) 18%, var(--surface));
  }
  .l2 {
    background: color-mix(in oklab, var(--accent) 36%, var(--surface));
  }
  .l3 {
    background: color-mix(in oklab, var(--accent) 56%, var(--surface));
  }
  .l4 {
    background: color-mix(in oklab, var(--accent) 78%, var(--surface));
  }
  .l5 {
    background: color-mix(in oklab, var(--accent) 100%, black 12%);
  }
  .legend {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: 3px;
    margin-top: 0.6rem;
    font-size: 0.72rem;
    color: var(--text-muted);
  }
  .legend .cell {
    width: 14px;
    min-height: 10px;
    aspect-ratio: auto;
    height: 10px;
  }
  .legend span:not(.cell) {
    margin: 0 0.25rem;
  }
  .legend .max {
    margin-left: 0.8rem;
    font-variant-numeric: tabular-nums;
  }
</style>
