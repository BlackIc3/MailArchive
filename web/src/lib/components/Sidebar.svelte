<script lang="ts">
  import { t } from '../i18n/index.svelte';
  import { archivedShare } from '../progress';
  import { href, router } from '../router.svelte';
  import { app } from '../store.svelte';
  import Icon from './ui/Icon.svelte';

  let { onadd }: { onadd: () => void } = $props();

  const route = $derived(router.route);

  function status(id: string): { text: string; tone: 'run' | 'ok' | 'warn' | 'muted' } {
    const acc = app.accounts.find((a) => a.id === id)!;
    const job = app.jobFor(id);
    if (job?.state === 'running') {
      const p = job.progress;
      const pct = p.bytesTotal ? Math.floor(((p.bytesDone ?? 0) / p.bytesTotal) * 100) : null;
      return { text: pct !== null ? `${pct} %` : '…', tone: 'run' };
    }
    if (acc.broken || !acc.hasPassword) return { text: '!', tone: 'warn' };
    const share = archivedShare(acc.summary);
    if (!share) return { text: '', tone: 'muted' };
    return { text: `${share.pct} %`, tone: share.pct === 100 ? 'ok' : 'muted' };
  }
</script>

<aside class="sidebar">
  <a class="brand" href={href({ name: 'home' })}>
    <img src="/favicon.svg" alt="" width="30" height="30" />
    <span>
      <strong>MailArchive {#if app.settings?.dev}<span class="dev-badge" data-tip=".dev/">DEV</span>{/if}</strong>
      <small>{t('app.tagline')}</small>
    </span>
  </a>

  <nav aria-label={t('nav.accounts')}>
    <a class="section" href={href({ name: 'home' })} class:active={route.name === 'home'}>{t('nav.accounts')}</a>
    <ul>
      {#each app.accounts as acc (acc.id)}
        {@const st = status(acc.id)}
        {@const active = route.name === 'mailbox' && route.id === acc.id}
        <li>
          <a href={href({ name: 'mailbox', id: acc.id, tab: active ? route.tab : 'overview' })} class:active data-tip={acc.email}>
            <span class="avatar" aria-hidden="true">{(acc.label || acc.email).slice(0, 1).toUpperCase()}</span>
            <span class="label">{acc.label}</span>
            {#if st.text}<span class="status {st.tone}">{#if st.tone === 'run'}<Icon name="loader" size={11} spin />{/if}{st.text}</span>{/if}
          </a>
        </li>
      {/each}
    </ul>
    <button type="button" class="ghost add" onclick={onadd}><Icon name="plus" /> {t('accounts.add')}</button>
  </nav>

  <div class="bottom">
    <a href={href({ name: 'settings' })} class:active={route.name === 'settings'}><Icon name="settings" /> {t('nav.settings')}</a>
  </div>
</aside>

<style>
  .sidebar {
    display: flex;
    flex-direction: column;
    gap: 1.4rem;
    padding: 1rem 0.75rem;
    background: var(--surface);
    border-right: 1px solid var(--border);
    height: 100vh;
    position: sticky;
    top: 0;
    overflow-y: auto;
  }
  .brand {
    display: flex;
    align-items: center;
    gap: 0.65rem;
    padding: 0.25rem 0.5rem;
    color: inherit;
    text-decoration: none;
    border-radius: var(--radius);
  }
  .brand > span {
    display: flex;
    flex-direction: column;
    line-height: 1.25;
  }
  .brand strong {
    font-size: 1rem;
  }
  .brand small {
    color: var(--text-muted);
    font-size: 0.78rem;
  }
  .dev-badge {
    display: inline-block;
    margin-left: 0.2rem;
    padding: 0 0.35rem;
    border-radius: 4px;
    background: #f59e0b;
    color: #1f1300;
    font-size: 0.66rem;
    font-weight: 700;
    vertical-align: middle;
  }
  nav {
    display: flex;
    flex-direction: column;
    gap: 0.15rem;
  }
  ul {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  a {
    color: inherit;
    text-decoration: none;
  }
  .section {
    font-size: 0.75rem;
    font-weight: 600;
    text-transform: uppercase;
    letter-spacing: 0.06em;
    color: var(--text-muted);
    padding: 0.3rem 0.6rem 0.4rem;
    border-radius: var(--radius);
  }
  .section:hover,
  .section.active {
    color: var(--text);
  }
  li > a,
  .bottom a {
    display: flex;
    align-items: center;
    gap: 0.6rem;
    min-height: 2.25rem;
    padding: 0.3rem 0.55rem;
    border-radius: var(--radius);
    font-weight: 500;
    font-size: 0.92rem;
    color: var(--text-2);
  }
  li > a:hover,
  .bottom a:hover {
    background: var(--surface-3);
    color: var(--text);
  }
  li > a.active,
  .bottom a.active {
    background: var(--accent-soft);
    color: var(--accent-text);
  }
  .avatar {
    display: grid;
    place-items: center;
    width: 1.6rem;
    height: 1.6rem;
    border-radius: 6px;
    background: var(--surface-3);
    color: var(--text-2);
    font-size: 0.78rem;
    font-weight: 700;
    flex-shrink: 0;
  }
  .active .avatar {
    background: var(--accent);
    color: white;
  }
  .label {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .status {
    display: inline-flex;
    align-items: center;
    gap: 0.25rem;
    font-size: 0.75rem;
    font-weight: 600;
    font-variant-numeric: tabular-nums;
    padding: 0.05rem 0.45rem;
    border-radius: 999px;
    background: var(--surface-3);
    color: var(--text-muted);
  }
  .status.ok {
    background: var(--success-soft);
    color: var(--success);
  }
  .status.run {
    background: var(--accent);
    color: white;
  }
  .status.warn {
    background: var(--warning-soft);
    color: var(--warning-text);
  }
  .add {
    justify-content: flex-start;
    margin-top: 0.25rem;
    padding: 0 0.55rem;
    color: var(--text-muted);
    font-size: 0.9rem;
  }
  .bottom {
    margin-top: auto;
  }
</style>
