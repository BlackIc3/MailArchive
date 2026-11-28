<script lang="ts">
  // A small (i) next to a heading: the explanation lives in its tooltip, so
  // cards stay short without hiding the "why" from those who want it.
  import Icon from './Icon.svelte';

  let { text }: { text: string } = $props();
</script>

<button type="button" class="info" aria-label={text} data-tip={text}><Icon name="info" size={15} /></button>

<style>
  .info {
    min-height: 0;
    width: 1.5rem;
    height: 1.5rem;
    padding: 0;
    border: none;
    border-radius: 50%;
    background: transparent;
    color: var(--text-muted);
    box-shadow: none;
    vertical-align: middle;
    cursor: help;
  }
  .info:hover {
    color: var(--accent);
    background: var(--accent-soft);
  }
</style>
