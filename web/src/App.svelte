<script lang="ts">
  import AccountForm from './lib/components/AccountForm.svelte';
  import Mailbox from './lib/components/Mailbox.svelte';
  import MailboxCard from './lib/components/MailboxCard.svelte';
  import SettingsView from './lib/components/SettingsView.svelte';
  import Sidebar from './lib/components/Sidebar.svelte';
  import Icon from './lib/components/ui/Icon.svelte';
  import TooltipLayer from './lib/components/ui/TooltipLayer.svelte';
  import { t } from './lib/i18n/index.svelte';
  import { router } from './lib/router.svelte';
  import { app } from './lib/store.svelte';

  let adding = $state(false);
  let initError = $state(false);
  let menuOpen = $state(false);

  const route = $derived(router.route);
  const mailbox = $derived.by(() => {
    const r = route;
    return r.name === 'mailbox' ? app.accounts.find((a) => a.id === r.id) : undefined;
  });
  // Mailbox pages lay themselves out (full-width header, own content
  // column); everything else uses the readable column here.
  const wide = $derived(route.name === 'mailbox');

  // A mailbox that doesn't exist (removed, stale link) → back to the list.
  $effect(() => {
    if (app.loaded && route.name === 'mailbox' && !mailbox) router.go({ name: 'home' });
  });
  // Close the mobile menu on navigation.
  $effect(() => {
    void route;
    menuOpen = false;
  });

  async function init() {
    initError = false;
    try {
      await app.init();
    } catch {
      initError = true;
    }
  }
  void init();
</script>

<div class="app" class:menu-open={menuOpen}>
  <Sidebar onadd={() => (adding = true)} />
  <button class="scrim" type="button" aria-label={t('common.close')} onclick={() => (menuOpen = false)}></button>

  <div class="main">
    <header class="mobile-bar">
      <button type="button" class="icon menu" aria-label={t('nav.menu')} onclick={() => (menuOpen = !menuOpen)}><Icon name="menu" size={20} /></button>
      <strong>MailArchive</strong>
    </header>

    {#if app.loaded && !app.connected}
      <div class="banner" role="alert"><Icon name="alert" /> {t('conn.lost')}</div>
    {/if}

    <main class:wide>
      {#if initError}
        <div class="empty">
          <p class="error">{t('error.network')}</p>
          <button class="primary" type="button" onclick={init}>{t('common.retry')}</button>
        </div>
      {:else if !app.loaded}
        <div class="empty muted">…</div>
      {:else if route.name === 'settings'}
        <SettingsView />
      {:else if route.name === 'mailbox' && mailbox}
        <Mailbox account={mailbox} tab={route.tab} params={route.params} />
      {:else}
        <section>
          <div class="section-head">
            <h2>{t('accounts.title')}</h2>
            {#if app.accounts.length > 0}
              <button class="primary" type="button" onclick={() => (adding = true)}><Icon name="plus" /> {t('accounts.add')}</button>
            {/if}
          </div>
          {#if app.accounts.length === 0}
            <div class="card empty-state">
              <span class="empty-icon"><Icon name="mail" size={22} /></span>
              <h3>{t('accounts.empty.title')}</h3>
              <p>{t('accounts.empty.text')}</p>
              <button class="primary" type="button" onclick={() => (adding = true)}><Icon name="plus" /> {t('accounts.add')}</button>
            </div>
          {:else}
            <div class="list">
              {#each app.accounts as account (account.id)}
                <MailboxCard {account} />
              {/each}
            </div>
          {/if}
        </section>
      {/if}
    </main>
  </div>
</div>

<TooltipLayer />

{#if adding}
  <AccountForm
    onclose={(saved) => {
      adding = false;
      if (saved) router.go({ name: 'mailbox', id: saved.id, tab: 'overview' });
    }}
  />
{/if}

<style>
  .app {
    display: grid;
    grid-template-columns: 16rem 1fr;
    min-height: 100vh;
  }
  .main {
    min-width: 0;
    display: flex;
    flex-direction: column;
  }
  main {
    width: 100%;
    max-width: 62rem;
    margin: 0 auto;
    padding: 1.5rem 1.5rem 3rem;
  }
  main.wide {
    max-width: none;
    padding: 0;
    flex: 1;
    display: flex;
    flex-direction: column;
    min-height: 0;
  }
  .mobile-bar {
    display: none;
  }
  .scrim {
    display: none;
  }
  .banner {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    background: var(--warning-soft);
    color: var(--warning-text);
    padding: 0.55rem 1.5rem;
    font-size: 0.9rem;
  }
  .section-head {
    display: flex;
    justify-content: space-between;
    align-items: center;
    margin-bottom: 1rem;
    gap: 1rem;
  }
  h2 {
    margin: 0;
  }
  .list {
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
  }
  .empty {
    display: flex;
    flex-direction: column;
    align-items: center;
    text-align: center;
    gap: 0.8rem;
    padding: 3rem 1.5rem;
  }
  .empty-state {
    padding: 3.5rem 1.5rem;
  }

  @media (max-width: 860px) {
    .app {
      grid-template-columns: 1fr;
    }
    .mobile-bar {
      display: flex;
      align-items: center;
      gap: 0.6rem;
      padding: 0.6rem 1rem;
      border-bottom: 1px solid var(--border);
      background: var(--surface);
      position: sticky;
      top: 0;
      z-index: 5;
    }
    .menu {
      font-size: 1.2rem;
    }
    .app :global(.sidebar) {
      position: fixed;
      inset: 0 auto 0 0;
      width: 17rem;
      z-index: 30;
      transform: translateX(-100%);
      transition: transform 0.2s ease;
    }
    .app.menu-open :global(.sidebar) {
      transform: none;
    }
    .app.menu-open .scrim {
      display: block;
      position: fixed;
      inset: 0;
      z-index: 20;
      background: rgb(15 23 42 / 0.4);
      border: none;
      border-radius: 0;
    }
    main {
      padding: 1rem 1rem 3rem;
    }
  }
</style>
