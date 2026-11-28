<script lang="ts">
  // One tooltip for the whole app: any element with `data-tip="…"` gets a
  // styled tooltip on hover (after a short delay) and on keyboard focus.
  // Icon-only buttons carry the same text as aria-label.
  import { onMount } from 'svelte';

  let text = $state('');
  let x = $state(0);
  let y = $state(0);
  let below = $state(false);
  let el: HTMLDivElement | undefined = $state();
  let target: HTMLElement | null = null;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let lastHide = 0;

  function show(t: HTMLElement) {
    const tip = t.dataset.tip;
    if (!tip) return;
    target = t;
    clearTimeout(timer);
    // Moving from one tooltip to the next shows it at once.
    const delay = Date.now() - lastHide < 400 ? 0 : 450;
    timer = setTimeout(() => {
      if (target !== t || !t.isConnected) return;
      const r = t.getBoundingClientRect();
      text = tip;
      below = r.top < 48;
      x = r.left + r.width / 2;
      y = below ? r.bottom + 8 : r.top - 8;
      requestAnimationFrame(clamp);
    }, delay);
  }

  // Keep the tooltip inside the window horizontally.
  function clamp() {
    if (!el) return;
    const w = el.offsetWidth;
    x = Math.min(Math.max(x, w / 2 + 8), window.innerWidth - w / 2 - 8);
  }

  function hide() {
    clearTimeout(timer);
    if (text) lastHide = Date.now();
    target = null;
    text = '';
  }

  onMount(() => {
    const over = (e: PointerEvent) => {
      if (e.pointerType === 'touch') return;
      const t = (e.target as HTMLElement).closest?.<HTMLElement>('[data-tip]');
      if (t && t !== target) show(t);
      else if (!t && target) hide();
    };
    const focus = (e: FocusEvent) => {
      const t = (e.target as HTMLElement).closest?.<HTMLElement>('[data-tip]');
      if (t && t.matches(':focus-visible')) show(t);
    };
    const key = (e: KeyboardEvent) => e.key === 'Escape' && hide();
    document.addEventListener('pointerover', over);
    document.addEventListener('focusin', focus);
    document.addEventListener('focusout', hide);
    document.addEventListener('pointerdown', hide, true);
    document.addEventListener('keydown', key);
    window.addEventListener('scroll', hide, true);
    window.addEventListener('blur', hide);
    return () => {
      document.removeEventListener('pointerover', over);
      document.removeEventListener('focusin', focus);
      document.removeEventListener('focusout', hide);
      document.removeEventListener('pointerdown', hide, true);
      document.removeEventListener('keydown', key);
      window.removeEventListener('scroll', hide, true);
      window.removeEventListener('blur', hide);
    };
  });
</script>

{#if text}
  <div bind:this={el} class="tip" class:below role="tooltip" style:left={`${x}px`} style:top={`${y}px`}>{text}</div>
{/if}

<style>
  .tip {
    position: fixed;
    z-index: 100;
    transform: translate(-50%, -100%);
    max-width: 20rem;
    padding: 0.3rem 0.55rem;
    border-radius: 6px;
    background: var(--tip-bg);
    color: var(--tip-text);
    font-size: 0.78rem;
    font-weight: 500;
    line-height: 1.35;
    pointer-events: none;
    box-shadow: 0 4px 14px rgb(0 0 0 / 0.18);
    white-space: pre-line;
    animation: fade 0.12s ease-out;
  }
  .tip.below {
    transform: translate(-50%, 0);
  }
  @keyframes fade {
    from {
      opacity: 0;
    }
  }
</style>
