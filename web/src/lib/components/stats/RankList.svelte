<script lang="ts">
  import { hideTip, showTip } from './tip.svelte';

  export type Rank = { key: string; label: string; sub?: string; value: number; display: string; lines: string[]; href?: string };

  let { items, empty }: { items: Rank[]; empty: string } = $props();
  const max = $derived(Math.max(1, ...items.map((i) => i.value)));
</script>

{#if items.length === 0}
  <p class="muted small">{empty}</p>
{:else}
  <ol>
    {#each items as it (it.key)}
      <li>
        <a
          href={it.href}
          onmousemove={(e) => showTip(e, it.sub ? `${it.label} <${it.sub}>` : it.label, it.lines)}
          onfocus={(e) => showTip(e, it.label, it.lines)}
          onmouseleave={hideTip}
          onblur={hideTip}
        >
          <span class="label">{it.label}{#if it.sub && it.sub !== it.label}<small>{it.sub}</small>{/if}</span>
          <span class="value">{it.display}</span>
          <span class="track" aria-hidden="true"><span class="bar" style:width={`${(it.value / max) * 100}%`}></span></span>
        </a>
      </li>
    {/each}
  </ol>
{/if}

<style>
  ol {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 0.1rem;
  }
  a {
    display: grid;
    grid-template-columns: 1fr auto;
    column-gap: 0.8rem;
    row-gap: 0.25rem;
    padding: 0.35rem 0.5rem;
    border-radius: var(--radius);
    color: inherit;
    text-decoration: none;
  }
  a[href]:hover,
  a:focus-visible {
    background: var(--surface-2);
  }
  .label {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: 0.9rem;
  }
  .label small {
    color: var(--text-muted);
    margin-left: 0.4rem;
    font-size: 0.8rem;
  }
  .value {
    font-size: 0.85rem;
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
  }
  .track {
    grid-column: 1 / -1;
    height: 6px;
  }
  .bar {
    display: block;
    height: 100%;
    min-width: 2px;
    background: var(--accent);
    border-radius: 0 4px 4px 0;
  }
  a:hover .bar {
    background: var(--accent-hover);
  }
</style>
