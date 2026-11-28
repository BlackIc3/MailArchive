<script lang="ts">
  import type { Account } from '../api';
  import { t, type MessageKey } from '../i18n/index.svelte';
  import { href, mailboxTabs, type MailboxTab } from '../router.svelte';
  import { app } from '../store.svelte';
  import Explorer from './explorer/Explorer.svelte';
  import JobStatus from './JobStatus.svelte';
  import Connection from './mailbox/Connection.svelte';
  import Export from './mailbox/Export.svelte';
  import Overview from './mailbox/Overview.svelte';
  import Statistics from './mailbox/Statistics.svelte';
  import Icon from './ui/Icon.svelte';

  let { account, tab, params }: { account: Account; tab: MailboxTab; params: URLSearchParams } = $props();

  // A running job is shown on every tab; the tab that owns it shows it inline.
  const running = $derived.by(() => {
    const j = app.jobFor(account.id);
    return j?.state === 'running' ? j : undefined;
  });
  const ownedHere = $derived(
    !running ||
      tab === 'overview' ||
      (tab === 'export' && running.kind === 'export') ||
      ((tab === 'search' || tab === 'statistics') && (running.kind === 'index' || running.kind === 'index-verify')),
  );
  const isSearch = $derived(tab === 'search');
  const tabIcons: Record<MailboxTab, string> = {
    overview: 'dashboard',
    search: 'search',
    statistics: 'chart',
    export: 'download',
    connection: 'plug',
  };
</script>

<section class="mailbox" class:search={isSearch}>
  <header>
    <div class="title">
      <h2>{account.label}</h2>
      <p class="muted">{account.email} · {account.server.host}</p>
    </div>
    <nav class="tabs" aria-label={account.label}>
      {#each mailboxTabs as name (name)}
        <a
          href={href({ name: 'mailbox', id: account.id, tab: name })}
          class:active={tab === name}
          aria-current={tab === name ? 'page' : undefined}><Icon name={tabIcons[name]} size={15} /><span>{t(`tab.${name}` as MessageKey)}</span></a
        >
      {/each}
    </nav>
  </header>

  {#if !ownedHere && running}
    <div class="running-elsewhere"><JobStatus job={running} /></div>
  {/if}

  {#if tab === 'search'}
    <Explorer {account} {params} />
  {:else}
    <div class="body">
      {#if tab === 'overview'}
        <Overview {account} />
      {:else if tab === 'statistics'}
        <Statistics {account} {params} />
      {:else if tab === 'export'}
        <Export {account} />
      {:else}
        <Connection {account} />
      {/if}
    </div>
  {/if}
</section>

<style>
  /* One layout for every tab – switching tabs never moves the header. */
  .mailbox {
    display: flex;
    flex-direction: column;
    min-height: 100vh;
  }
  .mailbox.search {
    height: 100vh;
  }
  header {
    display: flex;
    align-items: flex-end;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 0.4rem 1.5rem;
    padding: 0.9rem 1.5rem 0;
    border-bottom: 1px solid var(--border);
    background: var(--surface);
    position: sticky;
    top: 0;
    z-index: 10;
  }
  .title {
    padding-bottom: 0.6rem;
    min-width: 0;
  }
  h2 {
    margin: 0;
    font-size: 1.15rem;
    overflow-wrap: anywhere;
  }
  .title p {
    margin: 0.1rem 0 0;
    font-size: 0.85rem;
    overflow-wrap: anywhere;
  }
  .tabs {
    display: flex;
    gap: 0.2rem;
    overflow-x: auto;
    overflow-y: hidden;
    scrollbar-width: none;
  }
  .tabs a {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    padding: 0.6rem 0.85rem;
    color: var(--text-muted);
    text-decoration: none;
    border-bottom: 2px solid transparent;
    margin-bottom: -1px;
    white-space: nowrap;
    font-weight: 500;
    font-size: 0.92rem;
    border-radius: var(--radius) var(--radius) 0 0;
  }
  .tabs a:hover {
    color: var(--text);
    background: var(--surface-2);
  }
  .tabs a.active {
    color: var(--accent-text);
    font-weight: 600;
    border-bottom-color: var(--accent);
  }
  .body {
    width: 100%;
    max-width: 62rem;
    margin: 0 auto;
    padding: 1.5rem 1.5rem 3rem;
    display: flex;
    flex-direction: column;
    gap: 1rem;
  }
  .running-elsewhere {
    padding: 0.6rem 1.5rem;
    border-bottom: 1px solid var(--border);
    background: var(--surface);
  }
  @media (max-width: 860px) {
    .mailbox,
    .mailbox.search {
      min-height: calc(100vh - 3.2rem);
      height: auto;
    }
    .mailbox.search {
      height: calc(100vh - 3.2rem);
    }
    header {
      padding: 0.7rem 1rem 0;
      top: 3.2rem;
    }
    .body {
      padding: 1rem 1rem 3rem;
    }
  }
</style>
