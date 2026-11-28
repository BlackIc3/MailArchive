<script lang="ts">
  import { api, ApiError, type Account } from '../../api';
  import { t, tDynamic } from '../../i18n/index.svelte';
  import { router } from '../../router.svelte';
  import { app } from '../../store.svelte';
  import AccountForm from '../AccountForm.svelte';
  import Modal from '../Modal.svelte';
  import Icon from '../ui/Icon.svelte';

  let { account }: { account: Account } = $props();

  let editing = $state(false);
  let confirmDelete = $state(false);
  let error = $state('');
  const busy = $derived(app.jobFor(account.id)?.state === 'running');

  async function remove() {
    error = '';
    try {
      await api.deleteAccount(account.id);
      confirmDelete = false;
      await app.reloadAccounts();
      router.go({ name: 'home' });
    } catch (e) {
      error = tDynamic(`error.${e instanceof ApiError ? e.code : 'unknown'}`, 'error.unknown');
    }
  }
</script>

<section class="card">
  <div class="card-head">
    <span class="card-icon"><Icon name="plug" size={17} /></span>
    <div class="grow">
      <h3>{t('connection.title')}</h3>
      <p class="sub">{account.server.host}</p>
    </div>
    <button type="button" class="secondary" onclick={() => (editing = true)}><Icon name="pencil" />{t('connection.edit')}</button>
  </div>
  <dl>
    <dt><Icon name="mail" size={15} />{t('form.email')}</dt>
    <dd>{account.email}</dd>
    <dt><Icon name="server" size={15} />{t('connection.server')}</dt>
    <dd><code>{account.server.host}:{account.server.port}</code></dd>
    <dt><Icon name="lock" size={15} />{t('connection.security')}</dt>
    <dd>{t(account.server.security === 'tls' ? 'form.security.tls' : 'form.security.starttls')}</dd>
    <dt><Icon name="user" size={15} />{t('connection.username')}</dt>
    <dd>{account.server.username}</dd>
    <dt><Icon name="key" size={15} />{t('connection.password')}</dt>
    <dd>
      {#if account.hasPassword}
        <span class="pill ok"><Icon name="check" size={13} />{t('connection.passwordStored')}</span>
      {:else}
        <span class="pill warn"><Icon name="alert" size={13} />{t('connection.passwordMissing')}</span>
      {/if}
    </dd>
  </dl>
</section>

<section class="card">
  <div class="card-head">
    <span class="card-icon"><Icon name="drive" size={17} /></span>
    <div class="grow">
      <h3>{t('connection.archiveFolder')}</h3>
      <p class="sub">{t('connection.archiveFolderText')}</p>
    </div>
    <button type="button" class="secondary" onclick={() => api.openFolder(account.id)}><Icon name="external" />{t('connection.openFolder')}</button>
  </div>
</section>

<section class="card danger-zone">
  <div class="card-head">
    <span class="card-icon danger"><Icon name="trash" size={17} /></span>
    <div class="grow">
      <h3>{t('connection.danger')}</h3>
      <p class="sub">{t('connection.dangerText')}</p>
    </div>
    <button type="button" class="danger" onclick={() => (confirmDelete = true)} disabled={busy}>{t('account.delete')}</button>
  </div>
</section>

{#if editing}
  <AccountForm {account} onclose={() => (editing = false)} />
{/if}

{#if confirmDelete}
  <Modal title={t('confirm.delete.title')} onclose={() => (confirmDelete = false)}>
    <p>{t('confirm.delete.text', { label: account.label })}</p>
    {#if error}<p class="error" role="alert">{error}</p>{/if}
    {#snippet footer()}
      <button class="secondary" type="button" onclick={() => (confirmDelete = false)}>{t('common.cancel')}</button>
      <button class="danger" type="button" onclick={remove}>{t('confirm.delete.confirm')}</button>
    {/snippet}
  </Modal>
{/if}

<style>
  .sub {
    margin: 0.05rem 0 0;
    font-size: 0.85rem;
    color: var(--text-muted);
  }
  dl {
    display: grid;
    grid-template-columns: max-content 1fr;
    gap: 0.55rem 2rem;
    margin: 0;
    padding-top: 0.2rem;
    border-top: 1px solid var(--border);
    padding-top: 0.9rem;
    font-size: 0.92rem;
  }
  dt {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    color: var(--text-muted);
  }
  dd {
    margin: 0;
    overflow-wrap: anywhere;
    display: flex;
    align-items: center;
  }
  .danger-zone {
    border-color: color-mix(in srgb, var(--danger) 30%, var(--border));
  }
  .card-icon.danger {
    background: var(--danger-soft);
    color: var(--danger);
  }
  @media (max-width: 860px) {
    .card-head {
      flex-wrap: wrap;
    }
    dl {
      grid-template-columns: 1fr;
      gap: 0.1rem;
    }
    dd {
      margin-bottom: 0.5rem;
    }
  }
</style>
