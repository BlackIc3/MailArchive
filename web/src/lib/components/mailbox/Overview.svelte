<script lang="ts">
  import { api, ApiError, type Account } from '../../api';
  import { formatBytes, formatDateTime, formatNumber } from '../../format';
  import { t, tDynamic } from '../../i18n/index.svelte';
  import { archivedShare } from '../../progress';
  import { app } from '../../store.svelte';
  import JobStatus from '../JobStatus.svelte';
  import Folders from './Folders.svelte';
  import IndexCard from './IndexCard.svelte';
  import Icon from '../ui/Icon.svelte';
  import InfoTip from '../ui/InfoTip.svelte';

  let { account }: { account: Account } = $props();

  const s = $derived(account.summary);
  const job = $derived(app.jobFor(account.id, ['discover', 'archive', 'verify']));
  const busy = $derived(app.jobFor(account.id)?.state === 'running');
  const share = $derived(archivedShare(s));
  const archivedPct = $derived(share?.pct ?? 0);
  let error = $state('');

  const archiveState = $derived.by((): { text: string; tone: string } | null => {
    if (busy) return null;
    if (!s.lastDiscoveredAt && !s.archivedMessages) return { text: t('card.notAnalyzed'), tone: '' };
    const pending = s.pendingKnown ? s.pendingMessages : Math.max(0, s.serverMessages - s.archivedMessages);
    if (pending > 0) return { text: t('overview.archive.pending', { n: formatNumber(pending) }), tone: 'warn' };
    if (archivedPct === 100) return { text: t('overview.archive.complete'), tone: 'ok' };
    return null;
  });

  async function start(kind: 'discover' | 'archive' | 'verify') {
    error = '';
    try {
      const j =
        kind === 'archive'
          ? await api.archive(account.id)
          : kind === 'verify'
            ? await api.verify(account.id)
            : await api.discover(account.id);
      app.jobs[j.id] = j;
    } catch (e) {
      error = tDynamic(`error.${e instanceof ApiError ? e.code : 'unknown'}`, 'error.unknown');
    }
  }
</script>

{#if !account.hasPassword}
  <p class="note"><Icon name="key" />{t('account.passwordMissing')}</p>
{/if}

<div class="stats">
  <div class="stat">
    <span class="stat-label"><Icon name="server" size={14} />{t('overview.stat.server')}</span>
    {#if s.lastDiscoveredAt}
      <strong>{formatNumber(s.serverMessages)}</strong>
      <small>{formatBytes(s.serverBytes)} · {formatNumber(s.folders)} {t('tab.folders')}</small>
    {:else}
      <strong>–</strong>
      <small>{t('card.notAnalyzed')}</small>
    {/if}
  </div>
  <div class="stat">
    <span class="stat-label"><Icon name="archive" size={14} />{t('overview.stat.archived')}</span>
    {#if share}
      <strong>{formatNumber(share.done)}</strong>
      <div class="bar" role="progressbar" aria-valuenow={archivedPct} aria-valuemin={0} aria-valuemax={100}>
        <div class="fill" class:full={archivedPct === 100} style:width={`${archivedPct}%`}></div>
      </div>
      <small>
        {s.serverMessages ? `${archivedPct} %` : ''}
        {#if s.archivedMessages > share.done}· {t('overview.stat.total', { n: formatNumber(s.archivedMessages) })}{/if}
      </small>
    {:else}
      <strong>{formatNumber(s.archivedMessages)}</strong>
      <small>{t('overview.stat.unknown')}</small>
    {/if}
  </div>
  <div class="stat">
    <span class="stat-label"><Icon name="drive" size={14} />{t('overview.stat.disk')}</span>
    <strong>{formatBytes(s.storedBytes)}</strong>
    {#if s.archivedBytes}
      <small data-tip={t('overview.stat.diskTip', { size: formatBytes(s.archivedBytes) })}>
        {t('overview.stat.compressed', { pct: Math.round((s.storedBytes / s.archivedBytes) * 100) })}
      </small>
    {/if}
  </div>
</div>

<section class="card">
  <div class="card-head">
    <span class="card-icon"><Icon name="archive" size={17} /></span>
    <div class="grow">
      <h3>{t('overview.archive.title')} <InfoTip text={t('overview.archive.text')} /></h3>
      <p class="sub">
        {#if s.lastSyncedAt}
          {t('account.lastArchived', { date: formatDateTime(s.lastSyncedAt) })}
        {:else if s.lastDiscoveredAt}
          {t('account.lastAnalyzed', { date: formatDateTime(s.lastDiscoveredAt) })}
        {:else}
          {t('overview.archive.never')}
        {/if}
      </p>
    </div>
    {#if archiveState}<span class="pill {archiveState.tone}">{#if archiveState.tone === 'ok'}<Icon name="check" size={13} />{/if}{archiveState.text}</span>{/if}
  </div>

  {#if !s.archivedMessages && !busy}<p class="intro">{t('overview.archive.text')}</p>{/if}
  {#if job}<JobStatus {job} />{/if}
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if !busy}
    {#if s.failedMessages}<p class="note"><Icon name="alert" />{t('account.failed', { n: formatNumber(s.failedMessages) })}</p>{/if}
    {#if s.folderErrors}<p class="note"><Icon name="alert" />{t('account.folderErrors', { n: formatNumber(s.folderErrors) })}</p>{/if}
    {#if s.lostMessages}<p class="note"><Icon name="alert" />{t('account.lost', { n: formatNumber(s.lostMessages) })}</p>{/if}
    {#if s.damagedMessages}<p class="note"><Icon name="alert" />{t('account.damaged', { n: formatNumber(s.damagedMessages) })}</p>{/if}
  {/if}

  <div class="card-foot">
    {#if s.archivedMessages > 0}
      <button class="secondary" type="button" onclick={() => start('verify')} disabled={busy} data-tip={t('account.verifyTip')}>
        <Icon name="shield-check" />{t('account.verify')}
      </button>
    {/if}
    <button class="secondary" type="button" onclick={() => start('discover')} disabled={busy || !account.hasPassword} data-tip={t('account.analyzeTip')}>
      <Icon name="refresh" />{s.lastDiscoveredAt ? t('account.reanalyze') : t('account.analyze')}
    </button>
    <button class="primary" type="button" onclick={() => start('archive')} disabled={busy || !account.hasPassword}>
      <Icon name="download" />{s.archivedMessages ? t('account.archiveNew') : t('account.archive')}
    </button>
  </div>
</section>

<IndexCard {account} />

{#if s.lastDiscoveredAt}
  <details class="card folders">
    <summary>
      <span class="card-icon"><Icon name="folder" size={17} /></span>
      <h3>{t('tab.folders')}</h3>
      <span class="pill">{formatNumber(s.folders)}</span>
      <Icon name="chevron-down" class="chev" />
    </summary>
    <Folders {account} />
  </details>
{/if}

<style>
  .stats {
    display: grid;
    grid-template-columns: repeat(3, 1fr);
    gap: 0.75rem;
  }
  .stat {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow);
    padding: 0.9rem 1.1rem;
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
    min-width: 0;
  }
  .stat-label {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    font-size: 0.82rem;
    font-weight: 500;
    color: var(--text-muted);
  }
  .stat strong {
    font-size: 1.6rem;
    line-height: 1.25;
    font-variant-numeric: tabular-nums;
  }
  .stat small {
    color: var(--text-muted);
    font-size: 0.82rem;
    min-height: 1.2em;
    width: fit-content;
  }
  .bar {
    height: 6px;
    border-radius: 999px;
    background: var(--surface-3);
    overflow: hidden;
    margin: 0.2rem 0 0.1rem;
  }
  .fill {
    height: 100%;
    background: var(--accent);
    border-radius: 999px;
  }
  .fill.full {
    background: var(--success);
  }
  h3 {
    display: flex;
    align-items: center;
    gap: 0.2rem;
  }
  .sub {
    margin: 0.05rem 0 0;
    font-size: 0.85rem;
    color: var(--text-muted);
  }
  .intro {
    margin: 0;
    color: var(--text-2);
    font-size: 0.92rem;
  }
  .folders {
    padding: 0;
    gap: 0;
  }
  .folders summary {
    display: flex;
    align-items: center;
    gap: 0.6rem;
    padding: 0.85rem 1.25rem;
    cursor: pointer;
    list-style: none;
    border-radius: var(--radius-lg);
  }
  .folders summary::-webkit-details-marker {
    display: none;
  }
  .folders summary:hover {
    background: var(--surface-2);
  }
  .folders summary h3 {
    margin: 0;
    font-size: 1rem;
  }
  .folders summary :global(.chev) {
    margin-left: auto;
    color: var(--text-muted);
    transition: transform 0.15s;
  }
  .folders[open] summary :global(.chev) {
    transform: rotate(180deg);
  }
  .folders[open] summary {
    border-bottom: 1px solid var(--border);
    border-radius: var(--radius-lg) var(--radius-lg) 0 0;
  }
  .folders :global(> :not(summary)) {
    padding: 0.5rem 1.25rem 1rem;
  }
  @media (max-width: 860px) {
    .stats {
      gap: 0.5rem;
    }
    .stat {
      padding: 0.7rem 0.75rem;
    }
    .stat strong {
      font-size: 1.15rem;
    }
    .stat-label :global(.icon),
    .stat small {
      display: none;
    }
    .card-foot > :global(button) {
      flex: 1;
    }
  }
</style>
