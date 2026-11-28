<script lang="ts">
  import { untrack } from 'svelte';
  import { api, ApiError, type Account } from '../../api';
  import { formatNumber } from '../../format';
  import { t, tDynamic } from '../../i18n/index.svelte';
  import { href } from '../../router.svelte';
  import { app } from '../../store.svelte';
  import JobStatus from '../JobStatus.svelte';
  import Icon from '../ui/Icon.svelte';

  let { account }: { account: Account } = $props();

  const s = $derived(account.summary);
  const job = $derived(app.jobFor(account.id, ['export']));
  const busy = $derived(app.jobFor(account.id)?.state === 'running');
  let dest = $state(untrack(() => account.exportDir || app.settings?.defaultExportDir || ''));
  let error = $state('');

  // Mirrors export.AccountDir on the backend (approximately – for display).
  const sep = $derived(dest.includes('\\') && !dest.includes('/') ? '\\' : '/');
  const preview = $derived(dest ? `${dest.replace(/[\\/]+$/, '')}${sep}${account.email}${sep}INBOX${sep}….eml` : '');

  function errText(e: unknown) {
    return tDynamic(`error.${e instanceof ApiError ? e.code : 'unknown'}`, 'error.unknown');
  }

  async function choose() {
    error = '';
    try {
      const r = await api.pickFolder(t('export.dest'), dest || undefined);
      if (r.path) dest = r.path;
    } catch (e) {
      error = errText(e);
    }
  }

  async function start() {
    error = '';
    try {
      const j = await api.export(account.id, dest);
      app.jobs[j.id] = j;
    } catch (e) {
      error = errText(e);
    }
  }
</script>

<section class="card">
  <div class="card-head">
    <span class="card-icon"><Icon name="download" size={17} /></span>
    <div class="grow">
      <h3>{t('export.title')}</h3>
      <p class="sub">{t('export.short')}</p>
    </div>
  </div>

  {#if s.archivedMessages === 0}
    <div class="empty-state">
      <span class="empty-icon"><Icon name="archive" size={22} /></span>
      <p>{t('export.notArchived')}</p>
      <a class="button primary" href={href({ name: 'mailbox', id: account.id, tab: 'overview' })}>{t('export.goArchive')}</a>
    </div>
  {:else}
    <ul class="facts">
      <li><Icon name="check" size={15} />{t('export.fact.format')}</li>
      <li><Icon name="shield-check" size={15} />{t('export.safety')}</li>
      <li><Icon name="refresh" size={15} />{t('export.incremental')}</li>
    </ul>

    {#if s.pendingKnown ? s.pendingMessages > 0 : s.serverMessages > s.archivedMessages}
      <p class="note">
        <Icon name="info" />{t('export.partial', { archived: formatNumber(s.archivedMessages), server: formatNumber(s.serverMessages) })}
      </p>
    {/if}

    <div class="field">
      <label for="export-dest">{t('export.dest')}</label>
      <div class="dest">
        <span class="lead" aria-hidden="true"><Icon name="folder" size={16} /></span>
        <input id="export-dest" type="text" bind:value={dest} spellcheck="false" disabled={busy} />
        <button type="button" class="secondary" onclick={choose} disabled={busy}><Icon name="folder-open" />{t('export.choose')}</button>
      </div>
      {#if preview}
        <p class="preview" data-tip={t('export.preview')}><Icon name="file" size={13} /><code>{preview}</code></p>
      {/if}
    </div>

    {#if job}<JobStatus {job} />{/if}
    {#if error}<p class="error" role="alert">{error}</p>{/if}

    <div class="card-foot">
      {#if account.exportDir && !busy}
        <button type="button" class="secondary" onclick={() => api.openFolder(account.id, true).catch((e) => (error = errText(e)))}>
          <Icon name="external" />{t('export.openFolder')}
        </button>
      {/if}
      <button type="button" class="primary" onclick={start} disabled={busy || !dest.trim()}>
        <Icon name="download" />{job?.state === 'done' ? t('export.again') : t('export.start')}
      </button>
    </div>
  {/if}
</section>

<style>
  .sub {
    margin: 0.05rem 0 0;
    font-size: 0.85rem;
    color: var(--text-muted);
  }
  .facts {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
    font-size: 0.9rem;
    color: var(--text-2);
  }
  .facts li {
    display: flex;
    gap: 0.55rem;
    align-items: flex-start;
  }
  .facts :global(.icon) {
    color: var(--success);
    margin-top: 0.2rem;
  }
  .field {
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
  }
  .dest {
    position: relative;
    display: flex;
    gap: 0.5rem;
  }
  .lead {
    position: absolute;
    left: 0.7rem;
    top: 50%;
    transform: translateY(-50%);
    display: flex;
    color: var(--text-muted);
    pointer-events: none;
  }
  .dest input {
    padding-left: 2.2rem;
    font-family: var(--mono);
    font-size: 0.86rem;
  }
  .preview {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    margin: 0;
    font-size: 0.8rem;
    color: var(--text-muted);
    min-width: 0;
    width: fit-content;
    max-width: 100%;
  }
  .preview code {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    background: none;
    padding: 0;
  }
  @media (max-width: 860px) {
    .dest {
      flex-direction: column;
    }
    .lead {
      top: calc(var(--control-h) / 2);
    }
  }
</style>
