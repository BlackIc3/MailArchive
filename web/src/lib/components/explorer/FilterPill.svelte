<script lang="ts" module>
  // Only one filter popover is open at a time.
  let openId = $state<string | null>(null);
  export function closePills() {
    openId = null;
  }
</script>

<script lang="ts">
  import type { Snippet } from 'svelte';
  import { t } from '../../i18n/index.svelte';
  import Icon from '../ui/Icon.svelte';

  let {
    id,
    icon,
    label,
    value = '',
    active = false,
    tip = '',
    onclear,
    ontoggle,
    width = 18,
    children,
  }: {
    id: string;
    icon: string;
    label: string;
    value?: string;
    active?: boolean;
    tip?: string;
    onclear?: () => void;
    ontoggle?: () => void;
    width?: number; // popover width in rem
    children?: Snippet;
  } = $props();

  let root: HTMLDivElement | undefined = $state();
  let btn: HTMLButtonElement | undefined = $state();
  let pos = $state({ left: 0, top: 0 });
  const open = $derived(openId === id);

  function toggle() {
    if (!children) {
      ontoggle?.();
      return;
    }
    if (open) {
      openId = null;
      return;
    }
    // Fixed position: the pill row may scroll horizontally on small screens.
    const r = btn!.getBoundingClientRect();
    const w = width * parseFloat(getComputedStyle(document.documentElement).fontSize);
    pos = { left: Math.max(8, Math.min(r.left, window.innerWidth - w - 8)), top: r.bottom + 6 };
    openId = id;
  }

  function outside(e: PointerEvent) {
    if (open && root && !root.contains(e.target as Node)) openId = null;
  }
  function key(e: KeyboardEvent) {
    if (open && e.key === 'Escape') {
      e.stopPropagation();
      openId = null;
      btn?.focus();
    }
  }
  // Focus the first field when the popover opens.
  function autofocus(node: HTMLElement) {
    requestAnimationFrame(() => node.querySelector<HTMLElement>('input, select, button')?.focus());
  }
</script>

<svelte:window onpointerdown={outside} onresize={() => open && (openId = null)} />

<div class="wrap" class:active bind:this={root} onkeydown={key} role="presentation">
  <button
    bind:this={btn}
    type="button"
    class="pill-btn"
    aria-expanded={children ? open : undefined}
    aria-haspopup={children ? 'dialog' : undefined}
    aria-pressed={children ? undefined : active}
    data-tip={tip || undefined}
    onclick={toggle}
  >
    <Icon name={active && !children ? 'check' : icon} size={14} />
    <span class="lbl" class:has={!!value}>{label}</span>
    {#if value}<span class="val">{value}</span>{/if}
    {#if children && !(active && onclear)}<Icon name="chevron-down" size={13} class="chev" />{/if}
  </button>
  {#if active && onclear}
    <button type="button" class="clear" aria-label={`${label}: ${t('filter.remove')}`} data-tip={t('filter.remove')} onclick={onclear}>
      <Icon name="x" size={13} />
    </button>
  {/if}
  {#if open && children}
    <div class="pop" role="dialog" aria-label={label} style:left={`${pos.left}px`} style:top={`${pos.top}px`} style:width={`${width}rem`} use:autofocus>
      {@render children()}
    </div>
  {/if}
</div>

<style>
  .wrap {
    display: inline-flex;
    align-items: stretch;
    flex-shrink: 0;
    border: 1px solid var(--border-strong);
    border-radius: 999px;
    background: var(--surface);
    transition:
      background 0.12s,
      border-color 0.12s;
  }
  .wrap:hover {
    border-color: var(--text-muted);
  }
  .wrap.active {
    background: var(--accent-soft);
    border-color: color-mix(in srgb, var(--accent) 45%, transparent);
    color: var(--accent-text);
  }
  .pill-btn {
    min-height: 1.85rem;
    padding: 0 0.7rem;
    gap: 0.35rem;
    border: none;
    border-radius: 999px;
    background: transparent;
    color: inherit;
    font-size: 0.84rem;
    font-weight: 500;
    box-shadow: none;
  }
  .wrap:not(.active) .pill-btn {
    color: var(--text-2);
  }
  .active .pill-btn {
    padding-right: 0.3rem;
  }
  .val {
    font-weight: 600;
    max-width: 14rem;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .lbl.has::after {
    content: ':';
  }
  .lbl.has {
    margin-right: -0.1rem;
  }
  .pill-btn :global(.chev) {
    opacity: 0.7;
    margin-right: -0.15rem;
  }
  .clear {
    min-height: 0;
    width: 1.6rem;
    padding: 0;
    border: none;
    border-radius: 999px;
    background: transparent;
    color: inherit;
    box-shadow: none;
    margin-right: 0.15rem;
    align-self: center;
    height: 1.4rem;
  }
  .clear:hover {
    background: color-mix(in srgb, var(--accent) 18%, transparent);
  }
  .pop {
    position: fixed;
    z-index: 40;
    max-width: calc(100vw - 16px);
    padding: 0.8rem;
    background: var(--surface);
    color: var(--text);
    border: 1px solid var(--border-strong);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow-lg);
    display: flex;
    flex-direction: column;
    gap: 0.7rem;
    animation: pop 0.12s ease-out;
  }
  @keyframes pop {
    from {
      opacity: 0;
      transform: translateY(-4px);
    }
  }
</style>
