<script lang="ts">
  import type { Account } from '../api';
  import { formatBytes, formatNumber } from '../format';
  import { t } from '../i18n/index.svelte';
  import { href } from '../router.svelte';
  import { archivedShare } from '../progress';
  import { app } from '../store.svelte';
  import Icon from './ui/Icon.svelte';

  let { account }: { account: Account } = $props();

  const s = $derived(account.summary);
  const job = $derived(app.jobFor(account.id));
  const running = $derived(job?.state === 'running' ? job : undefined);
  const share = $derived(archivedShare(s));
  const archivedPct = $derived(share?.pct ?? 0);
  const jobPct = $derived.by(() => {
    const p = running?.progress;
    if (!p) return 0;
    if (p.bytesTotal && ['download', 'export', 'verify', 'index'].includes(p.phase ?? ''))
      return Math.floor(((p.bytesDone ?? 0) / p.bytesTotal) * 100);
    return 0;
  });
  const runningText = $derived.by(() => {
    if (!running) return '';
    if (running.kind === 'discover') return t('card.running.discover');
    const key = {
      export: 'card.running.export',
      verify: 'card.running.verify',
      archive: 'card.running.archive',
      index: 'card.running.index',
      'index-verify': 'card.running.index-verify',
    } as const;
    return t(key[running.kind], { pct: jobPct });
  });
</script>

<a class="mbox" href={href({ name: 'mailbox', id: account.id, tab: 'overview' })} aria-label={`${t('card.open')}: ${account.label}`}>
  <span class="avatar" aria-hidden="true">{(account.label || account.email).slice(0, 1).toUpperCase()}</span>
  <div class="main">
    <div class="title">
      <strong>{account.label}</strong>
      {#if account.label !== account.email}<span class="muted small">{account.email}</span>{/if}
    </div>
    <div class="status small">
      {#if running}
        <span class="running"><Icon name="loader" size={13} spin />{runningText}</span>
      {:else if s.lastDiscoveredAt}
        <span>{t('card.summary', { messages: formatNumber(s.serverMessages), size: formatBytes(s.serverBytes) })}</span>
        {#if share}
          <span class="muted">·</span>
          <span class:done={archivedPct === 100}>{t('card.archivedPct', { pct: archivedPct })}</span>
        {/if}
      {:else}
        <span class="muted">{t('card.notAnalyzed')}</span>
      {/if}
      {#if account.broken}<span class="pill warn"><Icon name="alert" size={12} />{t('account.broken')}</span>{/if}
      {#if !account.hasPassword && !account.broken}<span class="pill warn"><Icon name="key" size={12} />{t('connection.password')}: {t('connection.passwordMissing')}</span>{/if}
    </div>
    <div class="bar" aria-hidden="true">
      <div
        class="fill"
        class:active={!!running}
        style:width={`${running ? (running.kind === 'discover' ? 100 : jobPct) : archivedPct}%`}
      ></div>
    </div>
  </div>
  <Icon name="chevron-right" size={20} class="chevron" />
</a>

<style>
  .mbox {
    display: flex;
    align-items: center;
    gap: 1rem;
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    padding: 1rem 1.2rem;
    box-shadow: var(--shadow);
    color: inherit;
    text-decoration: none;
    transition:
      border-color 0.15s,
      transform 0.15s;
  }
  .mbox:hover {
    border-color: var(--accent);
    box-shadow: var(--shadow-md);
  }
  .avatar {
    display: grid;
    place-items: center;
    width: 2.6rem;
    height: 2.6rem;
    border-radius: 10px;
    background: var(--accent-soft);
    color: var(--accent-text);
    font-weight: 700;
    font-size: 1.05rem;
    flex-shrink: 0;
  }
  .main {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
  }
  .title {
    display: flex;
    gap: 0.6rem;
    align-items: baseline;
    flex-wrap: wrap;
  }
  .title strong {
    font-size: 1.05rem;
  }
  .status {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    flex-wrap: wrap;
    color: var(--text-muted);
  }
  .running {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    color: var(--accent-text);
    font-weight: 500;
  }
  .done {
    color: var(--success);
  }
  .warn {
    color: var(--warning-text);
  }
  .bar {
    height: 5px;
    border-radius: 999px;
    background: var(--surface-3);
    overflow: hidden;
  }
  .fill {
    height: 100%;
    background: var(--success);
    border-radius: 999px;
    transition: width 0.4s ease;
  }
  .fill.active {
    background: var(--accent);
  }
  .mbox :global(.chevron) {
    color: var(--text-muted);
    transition: transform 0.15s;
  }
  .mbox:hover :global(.chevron) {
    color: var(--accent);
    transform: translateX(2px);
  }
</style>
