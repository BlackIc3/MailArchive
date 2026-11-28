<script lang="ts">
  import { api, type AddressSuggestion } from '../../api';
  import { formatNumber } from '../../format';
  import { t } from '../../i18n/index.svelte';
  import Icon from '../ui/Icon.svelte';

  let {
    accountId,
    role,
    value,
    label,
    onchange,
    oncommit,
    inline = false,
  }: {
    accountId: string;
    role: 'from' | 'to';
    value: string;
    label: string;
    onchange: (v: string) => void;
    /** Called after a suggestion was picked or Enter was pressed. */
    oncommit?: () => void;
    /** Suggestions as a list below the field (inside popovers), not floating. */
    inline?: boolean;
  } = $props();

  let text = $state('');
  let open = $state(false);
  let items = $state<AddressSuggestion[]>([]);
  let active = $state(-1);
  let ctrl: AbortController | null = null;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let applyTimer: ReturnType<typeof setTimeout> | undefined;
  const listId = `addr-${Math.random().toString(36).slice(2)}`;

  // Follow outside changes (chip removed, filters reset).
  $effect(() => {
    text = value;
  });

  function query(q: string) {
    clearTimeout(timer);
    timer = setTimeout(async () => {
      ctrl?.abort();
      ctrl = new AbortController();
      try {
        items = q.trim() ? await api.suggest(accountId, q, role, ctrl.signal) : [];
        active = -1;
        open = items.length > 0;
      } catch {
        /* superseded or failed: keep typing */
      }
    }, 120);
  }

  function pick(s: AddressSuggestion) {
    clearTimeout(applyTimer);
    text = s.addr;
    open = false;
    onchange(s.addr);
    oncommit?.();
  }

  function key(e: KeyboardEvent) {
    if (e.key === 'ArrowDown' && items.length) {
      e.preventDefault();
      open = true;
      active = (active + 1) % items.length;
    } else if (e.key === 'ArrowUp' && items.length) {
      e.preventDefault();
      active = active <= 0 ? items.length - 1 : active - 1;
    } else if (e.key === 'Enter') {
      e.preventDefault();
      if (open && active >= 0) pick(items[active]);
      else {
        open = false;
        clearTimeout(applyTimer);
        onchange(text.trim());
        oncommit?.();
      }
    } else if (e.key === 'Escape' && open) {
      e.stopPropagation();
      open = false;
    }
  }
</script>

<label class="field" class:inline>
  <span>{label}</span>
  <div class="wrap">
    <span class="lead" aria-hidden="true"><Icon name={role === 'from' ? 'user' : 'at'} size={15} /></span>
    <input
      type="text"
      bind:value={text}
      placeholder={t('filter.anyone')}
      autocomplete="off"
      spellcheck="false"
      role="combobox"
      aria-expanded={open}
      aria-controls={listId}
      aria-autocomplete="list"
      oninput={() => {
        query(text);
        clearTimeout(applyTimer);
        applyTimer = setTimeout(() => onchange(text.trim()), 400);
      }}
      onkeydown={key}
      onblur={() => {
        setTimeout(() => (open = false), 150);
        if (text.trim() !== value) onchange(text.trim());
      }}
    />
    {#if open}
      <ul id={listId} role="listbox">
        {#each items as s, i (s.addr)}
          <li role="option" aria-selected={i === active}>
            <button type="button" class:active={i === active} onmousedown={(e) => e.preventDefault()} onclick={() => pick(s)}>
              <span class="who">
                {#if s.name}<strong>{s.name}</strong>{/if}
                <span class="addr">{s.addr}</span>
              </span>
              <span class="count" data-tip={t('filter.suggestCount', { sent: formatNumber(s.sent), received: formatNumber(s.received) })}>{formatNumber(s.sent + s.received)}</span>
            </button>
          </li>
        {/each}
      </ul>
    {/if}
  </div>
</label>

<style>
  .field {
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
    font-size: 0.85rem;
  }
  .field > span {
    font-weight: 600;
    font-size: 0.85rem;
  }
  .wrap {
    position: relative;
  }
  .lead {
    position: absolute;
    left: 0.65rem;
    top: calc(var(--control-h) / 2);
    transform: translateY(-50%);
    color: var(--text-muted);
    display: flex;
    pointer-events: none;
  }
  input {
    padding-left: 2.1rem;
  }
  .inline ul {
    position: static;
    margin-top: 0.4rem;
    box-shadow: none;
    border-color: var(--border);
    max-height: 15rem;
  }
  ul {
    position: absolute;
    z-index: 20;
    top: calc(100% + 4px);
    left: 0;
    right: 0;
    margin: 0;
    padding: 0.25rem;
    list-style: none;
    background: var(--surface);
    border: 1px solid var(--border-strong);
    border-radius: var(--radius);
    box-shadow: var(--shadow-lg);
    max-height: 18rem;
    overflow-y: auto;
  }
  li button {
    width: 100%;
    min-height: 0;
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 0.6rem;
    border: none;
    background: none;
    padding: 0.4rem 0.5rem;
    text-align: left;
    font-weight: 400;
    white-space: normal;
    border-radius: var(--radius-sm);
  }
  li button.active,
  li button:hover {
    background: var(--accent-soft);
  }
  .who {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }
  .who strong {
    font-weight: 600;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .addr {
    color: var(--text-muted);
    font-size: 0.8rem;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .count {
    font-size: 0.75rem;
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
  }
</style>
