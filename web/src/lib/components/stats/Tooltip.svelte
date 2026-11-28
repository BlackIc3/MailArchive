<script lang="ts">
  import { tip } from './tip.svelte';

  const t = $derived(tip.current);
  // Flip to the left / below near the window edges.
  const left = $derived(t ? t.x > window.innerWidth - 240 : false);
  const below = $derived(t ? t.y < 90 : false);
</script>

{#if t}
  <div
    class="tip"
    role="tooltip"
    style:left={`${t.x}px`}
    style:top={`${t.y}px`}
    class:left
    class:below
  >
    <strong>{t.title}</strong>
    {#each t.lines as l (l)}<span>{l}</span>{/each}
  </div>
{/if}

<style>
  .tip {
    position: fixed;
    z-index: 50;
    pointer-events: none;
    transform: translate(12px, calc(-100% - 10px));
    background: var(--surface);
    border: 1px solid var(--border-strong);
    border-radius: var(--radius);
    box-shadow: 0 6px 20px rgb(15 23 42 / 0.14);
    padding: 0.4rem 0.6rem;
    display: flex;
    flex-direction: column;
    gap: 0.05rem;
    font-size: 0.82rem;
    max-width: 22rem;
    white-space: nowrap;
  }
  .tip.left {
    transform: translate(calc(-100% - 12px), calc(-100% - 10px));
  }
  .tip.below {
    transform: translate(12px, 16px);
  }
  .tip.left.below {
    transform: translate(calc(-100% - 12px), 16px);
  }
  strong {
    font-weight: 600;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  span {
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
  }
</style>
