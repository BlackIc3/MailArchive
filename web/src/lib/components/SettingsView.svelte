<script lang="ts">
  import { api, ApiError } from '../api';
  import { t, tDynamic } from '../i18n/index.svelte';
  import { app } from '../store.svelte';
  import Icon from './ui/Icon.svelte';
  import InfoTip from './ui/InfoTip.svelte';

  let root = $state(app.settings?.archiveRoot ?? '');
  let rootMsg = $state<{ ok: boolean; text: string } | null>(null);
  let quitDone = $state(false);

  function errText(e: unknown) {
    return tDynamic(`error.${e instanceof ApiError ? e.code : 'unknown'}`, 'error.unknown');
  }

  async function saveRoot(path: string) {
    rootMsg = null;
    try {
      const s = await api.saveSettings({ archiveRoot: path });
      app.applySettings(s);
      root = s.archiveRoot;
      await app.reloadAccounts();
      rootMsg = { ok: true, text: t('settings.saved') };
    } catch (e) {
      rootMsg = { ok: false, text: errText(e) };
    }
  }

  async function choose() {
    try {
      const r = await api.pickFolder(t('settings.pickerTitle'));
      if (r.path) {
        root = r.path;
        await saveRoot(r.path);
      }
    } catch (e) {
      rootMsg = { ok: false, text: errText(e) };
    }
  }

  async function setLanguage(language: 'auto' | 'de' | 'en') {
    app.applySettings(await api.saveSettings({ language }));
  }

  const themes = [
    { value: 'auto', icon: 'monitor', label: 'settings.theme.auto', tip: 'settings.theme.autoTip' },
    { value: 'light', icon: 'sun', label: 'settings.theme.light' },
    { value: 'dark', icon: 'moon', label: 'settings.theme.dark' },
  ] as const;

  async function setTheme(theme: 'auto' | 'light' | 'dark') {
    app.applySettings(await api.saveSettings({ theme }));
  }

  async function quit() {
    await api.quit().catch(() => {});
    quitDone = true;
  }
</script>

<section class="settings">
  <h2>{t('settings.title')}</h2>

  <div class="card">
    <div class="card-head">
      <span class="card-icon"><Icon name="drive" size={17} /></span>
      <div class="grow">
        <h3>{t('settings.archiveRoot')} <InfoTip text={t('settings.archiveRootHint')} /></h3>
        <p class="sub">{t('settings.archiveRootShort')}</p>
      </div>
    </div>
    <form
      class="row"
      onsubmit={(e) => {
        e.preventDefault();
        void saveRoot(root);
      }}
    >
      <div class="path">
        <span class="lead" aria-hidden="true"><Icon name="folder" size={16} /></span>
        <input type="text" bind:value={root} spellcheck="false" aria-label={t('settings.archiveRoot')} />
      </div>
      {#if root !== app.settings?.archiveRoot}
        <button type="submit" class="primary">{t('form.save')}</button>
      {/if}
      <button type="button" class="secondary" onclick={choose}><Icon name="folder-open" />{t('settings.choose')}</button>
      <button type="button" class="icon" onclick={() => api.openFolder()} aria-label={t('settings.open')} data-tip={t('settings.open')}><Icon name="external" size={17} /></button>
    </form>
    {#if rootMsg}
      <p class="msg" class:ok={rootMsg.ok} class:error={!rootMsg.ok} role="status">
        <Icon name={rootMsg.ok ? 'check' : 'alert'} size={15} />{rootMsg.text}
      </p>
    {/if}
  </div>

  <div class="card">
    <div class="card-head">
      <span class="card-icon"><Icon name="globe" size={17} /></span>
      <h3 class="grow">{t('settings.language')}</h3>
      <div class="seg" role="radiogroup" aria-label={t('settings.language')}>
        {#each [['auto', t('settings.language.autoShort')], ['de', 'Deutsch'], ['en', 'English']] as [value, text] (value)}
          <button
            type="button"
            role="radio"
            aria-checked={app.settings?.language === value}
            class:on={app.settings?.language === value}
            data-tip={value === 'auto' ? t('settings.language.auto') : undefined}
            onclick={() => setLanguage(value as 'auto' | 'de' | 'en')}>{text}</button
          >
        {/each}
      </div>
    </div>
  </div>

  <div class="card">
    <div class="card-head">
      <span class="card-icon"><Icon name={app.settings?.theme === 'dark' ? 'moon' : 'sun'} size={17} /></span>
      <h3 class="grow">{t('settings.theme')}</h3>
      <div class="seg" role="radiogroup" aria-label={t('settings.theme')}>
        {#each themes as th (th.value)}
          <button
            type="button"
            role="radio"
            aria-checked={(app.settings?.theme ?? 'auto') === th.value}
            class:on={(app.settings?.theme ?? 'auto') === th.value}
            data-tip={'tip' in th ? t(th.tip) : undefined}
            onclick={() => setTheme(th.value)}><Icon name={th.icon} size={14} />{t(th.label)}</button
          >
        {/each}
      </div>
    </div>
  </div>

  <div class="card">
    <div class="card-head">
      <span class="card-icon danger"><Icon name="power" size={17} /></span>
      <div class="grow">
        <h3>{t('settings.quit')}</h3>
        <p class="sub">{quitDone ? t('settings.quitDone') : t('settings.quitHint')}</p>
      </div>
      {#if !quitDone}<button type="button" class="danger" onclick={quit}>{t('settings.quitShort')}</button>{/if}
    </div>
  </div>
  <p class="muted small version">{t('settings.version', { version: app.settings?.version ?? '' })}</p>
</section>

<style>
  section {
    display: flex;
    flex-direction: column;
    gap: 1rem;
  }
  h2 {
    margin: 0 0 0.2rem;
    font-size: 1.4rem;
  }
  h3 {
    display: flex;
    align-items: center;
    gap: 0.2rem;
  }
  p {
    margin: 0;
  }
  .sub {
    margin: 0.05rem 0 0;
    font-size: 0.85rem;
    color: var(--text-muted);
  }
  .row {
    display: flex;
    gap: 0.5rem;
    align-items: center;
    flex-wrap: wrap;
  }
  .path {
    position: relative;
    flex: 1;
    min-width: 14rem;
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
  .path input {
    padding-left: 2.2rem;
    font-family: var(--mono);
    font-size: 0.86rem;
  }
  .msg {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    font-size: 0.88rem;
  }
  .ok {
    color: var(--success);
  }
  .card-icon.danger {
    background: var(--danger-soft);
    color: var(--danger);
  }
  .card-head {
    flex-wrap: wrap;
  }
  .version {
    text-align: right;
  }
</style>
