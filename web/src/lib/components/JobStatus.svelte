<script lang="ts">
  import { api, type Job } from '../api';
  import { formatBytes, formatDuration, formatNumber } from '../format';
  import { t, tDynamic } from '../i18n/index.svelte';

  let { job }: { job: Job } = $props();

  const p = $derived(job.progress);
  const archive = $derived(job.kind === 'archive');
  const exporting = $derived(job.kind === 'export');
  const verifying = $derived(job.kind === 'verify');
  const indexing = $derived(job.kind === 'index');
  const indexVerify = $derived(job.kind === 'index-verify');
  const downloading = $derived(
    (archive && p.phase === 'download') ||
      (exporting && p.phase === 'export') ||
      (verifying && p.phase === 'verify') ||
      (indexing && p.phase === 'index'),
  );

  const pct = $derived.by(() => {
    if (downloading && p.bytesTotal) return (p.bytesDone ?? 0) / p.bytesTotal;
    if (p.foldersTotal) return (p.foldersDone ?? 0) / p.foldersTotal;
    return 0;
  });

  const headline = $derived.by(() => {
    switch (p.phase) {
      case 'connect':
        return t('job.phase.connect');
      case 'scan':
        return t('job.phase.scan', { done: Math.min((p.foldersDone ?? 0) + 1, p.foldersTotal ?? 0), total: p.foldersTotal ?? 0 });
      case 'plan':
        return t('job.phase.plan', { done: Math.min((p.foldersDone ?? 0) + 1, p.foldersTotal ?? 0), total: p.foldersTotal ?? 0 });
      case 'index-plan':
        return t('job.phase.index-plan');
      case 'index-finish':
        return t('job.phase.index-finish');
      case 'index-verify':
        return t('job.phase.index-verify');
      case 'index':
        return t('job.phase.index', {
          done: formatNumber(p.messagesDone ?? 0),
          total: formatNumber(p.messagesTotal ?? 0),
        });
      case 'verify':
        return t('job.phase.verify', {
          done: formatNumber(p.messagesDone ?? 0),
          total: formatNumber(p.messagesTotal ?? 0),
        });
      case 'export':
        return t('job.phase.export', {
          done: formatNumber(p.messagesDone ?? 0),
          total: formatNumber(p.messagesTotal ?? 0),
        });
      case 'download':
        return t('job.phase.download', {
          done: formatNumber(p.messagesDone ?? 0),
          total: formatNumber(p.messagesTotal ?? 0),
        });
    }
    return '';
  });

  const details = $derived.by(() => {
    if (!downloading) return [];
    const parts = [t('job.bytes', { done: formatBytes(p.bytesDone ?? 0), total: formatBytes(p.bytesTotal ?? 0) })];
    if (p.bytesPerSec) parts.push(t('job.rate', { rate: formatBytes(p.bytesPerSec) }));
    if (p.etaSec && p.bytesPerSec) parts.push(t('job.eta', { eta: formatDuration(p.etaSec) }));
    if (p.connections) parts.push(p.connections === 1 ? t('job.conns1') : t('job.connsN', { n: p.connections }));
    return parts;
  });
</script>

{#if job.state === 'running'}
  <div class="job" aria-live="polite">
    <div class="row">
      <strong>{headline}</strong>
      <button class="link" type="button" onclick={() => api.cancelJob(job.id)} data-tip={archive ? t('job.pauseHint') : undefined}>
        {archive ? t('job.pause') : t('common.cancel')}
      </button>
    </div>
    <div class="bar" role="progressbar" aria-valuemin="0" aria-valuemax="100" aria-valuenow={Math.round(pct * 100)}>
      <div class="fill" class:indeterminate={p.phase === 'connect'} style:width={`${Math.max(pct * 100, 2)}%`}></div>
    </div>
    {#if downloading}
      <div class="row muted small">
        <span>{details.join(' · ')}</span>
        {#if p.alreadyArchived}<span>{t('job.already', { n: formatNumber(p.alreadyArchived) })}</span>{/if}
        {#if exporting && p.current}<span class="current" data-tip={p.current}>{p.current}</span>{/if}
      </div>
      {#if p.failed}
        <div class="small warn" data-tip={p.lastError}>{t('job.failedCount', { n: formatNumber(p.failed) })}</div>
      {/if}
    {:else}
      <div class="row muted small">
        <span class="current" data-tip={p.current}>{p.current ?? ''}</span>
        {#if p.messagesDone}
          <span>{t('job.found', { messages: formatNumber(p.messagesDone), size: formatBytes(p.bytesDone ?? 0) })}</span>
        {/if}
      </div>
    {/if}
  </div>
{:else if job.state === 'failed'}
  <p class="error" role="alert">
    {t('job.state.failed')}: {tDynamic(`error.${job.error?.code}`, 'error.unknown')}
    {#if job.error?.detail}<span class="muted small">({job.error.detail})</span>{/if}
  </p>
{:else if job.state === 'canceled'}
  <p class="muted small">
    {archive ? t('job.archivePaused') : exporting ? t('job.exportPaused') : t('job.state.canceled')}
  </p>
{:else if job.state === 'done' && indexing}
  <div class="small">
    <p class="ok">
      {(p.messagesTotal ?? 0) === 0
        ? t('job.indexUpToDate')
        : t('job.indexDone', { n: formatNumber((p.messagesDone ?? 0) - (p.failed ?? 0)) })}
    </p>
    {#if p.failed}<p class="warn">{t('job.indexFailed', { n: formatNumber(p.failed) })}</p>{/if}
  </div>
{:else if job.state === 'done' && indexVerify}
  <div class="small">
    {#if !p.missing}<p class="ok">{t('job.indexVerifyOk', { n: formatNumber(p.messagesDone ?? 0) })}</p>{/if}
    {#if p.missing}<p class="warn">{t('job.indexVerifyMissing', { n: formatNumber(p.missing) })}</p>{/if}
    {#if p.orphans}<p class="warn">{t('job.indexVerifyOrphans', { n: formatNumber(p.orphans) })}</p>{/if}
  </div>
{:else if job.state === 'done' && verifying}
  <div class="small">
    {#if !p.damaged && !p.failed}
      <p class="ok">{t('job.verifyOk', { n: formatNumber(p.messagesDone ?? 0) })}</p>
    {/if}
    {#if p.damaged}<p class="warn" data-tip={p.lastError}>{t('job.verifyDamaged', { n: formatNumber(p.damaged) })}</p>{/if}
    {#if p.failed}<p class="warn" data-tip={p.lastError}>{t('job.verifyUnreadable', { n: formatNumber(p.failed) })}</p>{/if}
    {#if p.repaired}<p class="ok">{t('job.verifyRepaired', { n: formatNumber(p.repaired) })}</p>{/if}
  </div>
{:else if job.state === 'done' && exporting}
  <div class="small">
    <p class="ok">
      {t('job.exportDone', { n: formatNumber((p.messagesDone ?? 0) - (p.failed ?? 0)) })}
      {#if p.existing}<span class="muted">{t('job.exportExisting', { n: formatNumber(p.existing) })}</span>{/if}
    </p>
    {#if p.failed}<p class="warn" data-tip={p.lastError}>{t('job.exportFailed', { n: formatNumber(p.failed) })}</p>{/if}
  </div>
{:else if job.state === 'done' && archive}
  {#if p.skipped}<p class="warn small">{t('job.skipped', { n: formatNumber(p.skipped) })}</p>{/if}
  <p class="ok small">
    {#if (p.messagesTotal ?? 0) === 0}
      {t('job.archiveUpToDate')}
    {:else}
      {t('job.archiveDone', {
        n: formatNumber((p.messagesDone ?? 0) - (p.failed ?? 0) - (p.skipped ?? 0)),
        size: formatBytes(p.storedBytes ?? 0),
      })}
    {/if}
  </p>
{/if}

<style>
  .job {
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
  }
  .row {
    display: flex;
    justify-content: space-between;
    gap: 1rem;
    flex-wrap: wrap;
  }
  .current {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .bar {
    height: 8px;
    border-radius: 999px;
    background: var(--surface-3);
    overflow: hidden;
  }
  .fill {
    height: 100%;
    background: var(--accent);
    border-radius: 999px;
    transition: width 0.4s ease;
  }
  .indeterminate {
    width: 30% !important;
    animation: slide 1.2s ease-in-out infinite;
  }
  @keyframes slide {
    from {
      margin-left: -30%;
    }
    to {
      margin-left: 100%;
    }
  }
  .warn {
    color: var(--warning-text);
  }
  .ok {
    color: var(--success);
  }
  p {
    margin: 0;
  }
</style>
