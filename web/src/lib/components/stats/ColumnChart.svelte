<script lang="ts">
  import { formatNumber } from '../../format';
  import { hideTip, showTip } from './tip.svelte';

  export type Column = { key: string; value: number; label: string; title: string; lines: string[]; href?: string };

  let { columns, ariaLabel }: { columns: Column[]; ariaLabel: string } = $props();

  // Thin out axis labels so they never collide on narrow screens.
  let width = $state(0);
  const stride = $derived.by(() => {
    const labelled = columns.filter((c) => c.label).length;
    const longest = Math.max(1, ...columns.map((c) => c.label.length));
    const need = labelled * (longest * 6.5 + 10);
    return width > 0 ? Math.max(1, Math.ceil(need / width)) : 1;
  });
  const shown = $derived.by(() => {
    let i = 0;
    return columns.map((c) => (c.label ? (i++ % stride === 0 ? c.label : '') : ''));
  });

  // A "nice" scale: 0 … top in 3–5 round steps.
  const scale = $derived.by(() => {
    const max = Math.max(1, ...columns.map((c) => c.value));
    const raw = max / 4;
    const p = 10 ** Math.floor(Math.log10(raw));
    const m = raw / p;
    const step = Math.max(1, (m <= 1 ? 1 : m <= 2 ? 2 : m <= 2.5 ? 2.5 : m <= 5 ? 5 : 10) * p);
    const top = Math.ceil(max / step) * step;
    const ticks: number[] = [];
    for (let v = step; v <= top + 1e-9; v += step) ticks.push(v);
    return { top, ticks };
  });
</script>

<div class="chart" role="img" aria-label={ariaLabel}>
  <div class="plot">
    {#each scale.ticks as v (v)}
      <div class="grid" style:bottom={`${(v / scale.top) * 100}%`}><span>{formatNumber(v)}</span></div>
    {/each}
    <div class="cols" class:dense={columns.length > 40}>
      {#each columns as c (c.key)}
        <a
          class="col"
          href={c.href}
          aria-label={`${c.title}: ${c.lines[0] ?? ''}`}
          onmousemove={(e) => showTip(e, c.title, c.lines)}
          onfocus={(e) => showTip(e, c.title, c.lines)}
          onmouseleave={hideTip}
          onblur={hideTip}
        >
          <span class="bar" class:zero={!c.value} style:height={`${(c.value / scale.top) * 100}%`}></span>
        </a>
      {/each}
    </div>
  </div>
  <div class="axis" bind:clientWidth={width}>
    {#each columns as c, i (c.key)}
      <span>{shown[i]}</span>
    {/each}
  </div>
</div>

<style>
  .chart {
    --yaxis: 2.6rem;
    display: flex;
    flex-direction: column;
  }
  .plot {
    position: relative;
    height: 190px;
    margin-left: var(--yaxis);
    border-bottom: 1px solid var(--border-strong);
  }
  .grid {
    position: absolute;
    left: 0;
    right: 0;
    border-top: 1px solid var(--border);
    opacity: 0.7;
  }
  .grid span {
    position: absolute;
    right: calc(100% + 0.45rem);
    transform: translateY(-50%);
    font-size: 0.72rem;
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }
  .cols {
    position: absolute;
    inset: 0;
    display: flex;
    align-items: stretch;
    gap: 2px;
  }
  .col {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: flex-end;
    justify-content: center;
    border-radius: 4px 4px 0 0;
    outline-offset: -2px;
  }
  .col:hover {
    background: color-mix(in srgb, var(--surface-3) 60%, transparent);
  }
  .bar {
    width: 100%;
    max-width: 24px;
    background: var(--accent);
    border-radius: 4px 4px 0 0;
    transition: height 0.25s ease;
  }
  .dense .bar {
    border-radius: 2px 2px 0 0;
  }
  .bar.zero {
    height: 0;
  }
  .col:hover .bar,
  .col:focus-visible .bar {
    background: var(--accent-hover);
  }
  .axis {
    margin-left: var(--yaxis);
    display: flex;
    gap: 2px;
    padding-top: 0.3rem;
  }
  .axis span {
    flex: 1;
    min-width: 0;
    text-align: center;
    font-size: 0.72rem;
    color: var(--text-muted);
    white-space: nowrap;
    overflow: visible;
    font-variant-numeric: tabular-nums;
  }
</style>
