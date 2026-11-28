<script lang="ts">
  import type { Snippet } from 'svelte';
  import { t } from '../i18n/index.svelte';
  import Icon from './ui/Icon.svelte';

  let {
    title,
    onclose,
    children,
    footer,
    width = '34rem',
  }: { title: string; onclose: () => void; children: Snippet; footer?: Snippet; width?: string } = $props();

  let dialog: HTMLDialogElement;

  $effect(() => {
    dialog.showModal();
    return () => dialog.close();
  });
</script>

<dialog
  bind:this={dialog}
  style:max-width={width}
  oncancel={(e) => {
    e.preventDefault();
    onclose();
  }}
  aria-labelledby="modal-title"
>
  <header>
    <h2 id="modal-title">{title}</h2>
    <button class="icon sm" type="button" onclick={onclose} aria-label={t('common.close')} data-tip={`${t('common.close')} (Esc)`}><Icon name="x" size={18} /></button>
  </header>
  <div class="body">
    {@render children()}
  </div>
  {#if footer}
    <footer>{@render footer()}</footer>
  {/if}
</dialog>

<style>
  dialog {
    width: calc(100% - 2rem);
    border: none;
    border-radius: var(--radius-lg);
    padding: 0;
    background: var(--surface);
    color: var(--text);
    box-shadow: var(--shadow-lg);
    animation: rise 0.16s ease-out;
  }
  dialog::backdrop {
    background: rgb(15 23 42 / 0.45);
    backdrop-filter: blur(2px);
  }
  @keyframes rise {
    from {
      opacity: 0;
      transform: translateY(8px) scale(0.99);
    }
  }
  header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 1rem 1rem 0.4rem 1.4rem;
  }
  h2 {
    margin: 0;
    font-size: 1.15rem;
  }
  .body {
    padding: 0.6rem 1.4rem 1.2rem;
  }
  footer {
    display: flex;
    gap: 0.6rem;
    justify-content: flex-end;
    padding: 0.9rem 1.4rem;
    border-top: 1px solid var(--border);
    background: var(--surface-2);
    border-radius: 0 0 var(--radius-lg) var(--radius-lg);
  }
</style>
