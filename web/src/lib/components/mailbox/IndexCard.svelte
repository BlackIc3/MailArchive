<script lang="ts">
  import { api, ApiError, type Account, type IndexStatus } from '../../api';
  import { formatBytes, formatDateTime, formatNumber } from '../../format';
  import { t, tDynamic } from '../../i18n/index.svelte';
  import { href } from '../../router.svelte';
  import { app } from '../../store.svelte';
  import JobStatus from '../JobStatus.svelte';
  import Modal from '../Modal.svelte';
  import Icon from '../ui/Icon.svelte';
  import InfoTip from '../ui/InfoTip.svelte';

  let { account }: { account: Account } = $props();

  let status = $state<IndexStatus | null>(null);
  let error = $state('');
  let confirmRemove = $state(false);

  const job = $derived(app.jobFor(account.id, ['index', 'index-verify']));
  const busy = $derived(app.jobFor(account.id)?.state === 'running');
  const archived = $derived(account.summary.archivedMessages);
  const ready = $derived(!!status?.exists && !status.needsRebuild);

  $effect(() => {
    void app.folderVersion; // refresh after jobs
    void load(account.id);
  });

  async function load(id: string) {
    try {
      status = await api.indexStatus(id);
    } catch {
      status = null;
    }
  }

  function errText(e: unknown) {
    return tDynamic(`error.${e instanceof ApiError ? e.code : 'unknown'}`, 'error.unknown');
  }

  async function start(kind: 'build' | 'verify') {
    error = '';
    try {
      const j = kind === 'build' ? await api.buildIndex(account.id) : await api.verifyIndex(account.id);
      app.jobs[j.id] = j;
    } catch (e) {
      error = errText(e);
    }
  }

  async function remove() {
    error = '';
    try {
      await api.removeIndex(account.id);
      confirmRemove = false;
      await load(account.id);
    } catch (e) {
      error = errText(e);
    }
  }
</script>

<section class="card">
  <div class="card-head">
    <span class="card-icon"><Icon name="database" size={17} /></span>
    <div class="grow">
      <h3>{t('index.title')} <InfoTip text={t('index.text')} /></h3>
      <p class="sub">
        {#if ready && status}
          {t('index.ready', { docs: formatNumber(status.docs), size: formatBytes(status.sizeBytes) })}
          {#if status.builtAt}· {t('index.builtAt', { date: formatDateTime(status.builtAt) })}{/if}
        {:else if status?.needsRebuild}
          {t('index.needsRebuild')}
        {:else if archived === 0}
          {t('index.archiveFirst')}
        {:else}
          {t('index.none')} {t('index.estimate')}
        {/if}
      </p>
    </div>
    {#if !busy && status}
      {#if ready && status.missing > 0}
        <span class="pill warn" data-tip={t('index.missing', { n: formatNumber(status.missing) })}>{t('index.missingShort', { n: formatNumber(status.missing) })}</span>
      {:else if ready}
        <span class="pill ok"><Icon name="check" size={13} />{t('index.current')}</span>
      {:else if status.needsRebuild}
        <span class="pill warn">{t('index.outdated')}</span>
      {/if}
    {/if}
  </div>

  {#if job}<JobStatus {job} />{/if}
  {#if error}<p class="error" role="alert">{error}</p>{/if}

  <div class="card-foot">
    {#if status?.exists}
      <button
        type="button"
        class="icon danger-btn"
        onclick={() => (confirmRemove = true)}
        disabled={busy}
        aria-label={t('index.removeTitle')}
        data-tip={t('index.removeTip')}><Icon name="trash" size={17} /></button
      >
      <span class="grow"></span>
      {#if !status.needsRebuild}
        <button type="button" class="secondary" onclick={() => start('verify')} disabled={busy} data-tip={t('index.verifyTip')}>
          <Icon name="shield-check" />{t('index.verify')}
        </button>
      {/if}
      <button
        type="button"
        class={status.missing > 0 || status.needsRebuild ? 'primary' : 'secondary'}
        onclick={() => start('build')}
        disabled={busy}
        data-tip={status.needsRebuild ? undefined : t('index.updateTip')}
      >
        <Icon name="refresh" />{status.needsRebuild ? t('index.create') : t('index.update')}
      </button>
      {#if ready}
        <a class="button primary" href={href({ name: 'mailbox', id: account.id, tab: 'search' })}><Icon name="search" />{t('index.open')}</a>
      {/if}
    {:else}
      <button type="button" class="primary" onclick={() => start('build')} disabled={busy || archived === 0}>
        <Icon name="database" />{t('index.create')}
      </button>
    {/if}
  </div>
</section>

{#if confirmRemove && status}
  <Modal title={t('index.removeTitle')} onclose={() => (confirmRemove = false)}>
    <p>{t('index.removeText', { size: formatBytes(status.sizeBytes) })}</p>
    {#snippet footer()}
      <button class="secondary" type="button" onclick={() => (confirmRemove = false)}>{t('common.cancel')}</button>
      <button class="danger" type="button" onclick={remove}>{t('index.remove')}</button>
    {/snippet}
  </Modal>
{/if}

<style>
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
  .danger-btn:hover:not(:disabled) {
    color: var(--danger);
    background: var(--danger-soft);
  }
  @media (max-width: 860px) {
    .card-foot .grow {
      display: none;
    }
  }
</style>
