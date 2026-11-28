<script lang="ts">
  import { untrack } from 'svelte';
  import { api, ApiError, type Account, type AccountInput, type Security } from '../api';
  import { t, tDynamic } from '../i18n/index.svelte';
  import { app } from '../store.svelte';
  import Modal from './Modal.svelte';
  import Icon from './ui/Icon.svelte';

  let { account: accountProp, onclose }: { account?: Account; onclose: (saved?: Account) => void } = $props();

  // The form edits a snapshot of the account taken when it opens.
  const account = untrack(() => accountProp);
  const editing = !!account;

  let email = $state(account?.email ?? '');
  let label = $state(account?.label ?? '');
  let presetId = $state(account?.presetId ?? '');
  let host = $state(account?.server.host ?? '');
  let port = $state(account?.server.port ?? 993);
  let security = $state<Security>(account?.server.security ?? 'tls');
  let username = $state(account?.server.username ?? '');
  let usernameTouched = $state(editing);
  let password = $state('');
  let maxConns = $state<number | null>(account?.maxConns || null);

  let showServer = $state(editing);
  let detectedMsg = $state('');
  let hintKey = $state<string | undefined>(undefined);

  let testing = $state(false);
  let showPw = $state(false);
  let testResult = $state<{ ok: boolean; msg: string } | null>(null);
  let saving = $state(false);
  let error = $state('');
  let warning = $state('');

  const preset = $derived(app.presets.find((p) => p.id === presetId));

  $effect(() => {
    hintKey = preset?.hintKey;
  });

  function applyPreset(id: string) {
    presetId = id;
    const p = app.presets.find((x) => x.id === id);
    if (p) {
      host = p.host;
      port = p.port;
      security = p.security;
      detectedMsg = t('form.detected.preset', { name: p.name });
    } else {
      showServer = true;
      detectedMsg = '';
    }
    testResult = null;
  }

  async function onEmailBlur() {
    if (!usernameTouched) username = email.trim();
    if (editing || !email.includes('@')) return;
    try {
      const s = await api.detect(email);
      presetId = s.presetId ?? '';
      host = s.host;
      port = s.port;
      security = s.security;
      if (s.source === 'preset') {
        const p = app.presets.find((x) => x.id === s.presetId);
        detectedMsg = t('form.detected.preset', { name: p?.name ?? '' });
      } else {
        detectedMsg = t(s.source === 'srv' ? 'form.detected.srv' : 'form.detected.guess');
        showServer = true;
      }
    } catch {
      /* ignore – user can enter settings manually */
    }
  }

  function input(): AccountInput {
    return {
      label: label.trim(),
      email: email.trim(),
      presetId: presetId || undefined,
      server: { host: host.trim(), port: Number(port), security, username: username.trim() },
      password,
      maxConns: maxConns ?? undefined,
    };
  }

  function errText(e: unknown): string {
    if (e instanceof ApiError) {
      const base = tDynamic(`error.${e.code}`, 'error.unknown');
      return e.detail && !['auth_failed', 'password_missing', 'invalid_email'].includes(e.code)
        ? `${base} (${e.detail})`
        : base;
    }
    return t('error.unknown');
  }

  async function test() {
    testing = true;
    testResult = null;
    try {
      const r = await api.testAccount({ ...input(), accountId: account?.id });
      testResult = { ok: true, msg: t('form.testOk', { ms: r.latencyMs }) };
    } catch (e) {
      testResult = { ok: false, msg: errText(e) };
      if (e instanceof ApiError && e.code !== 'auth_failed' && e.code !== 'password_missing') showServer = true;
    } finally {
      testing = false;
    }
  }

  async function save(e: SubmitEvent) {
    e.preventDefault();
    saving = true;
    error = '';
    try {
      const r = editing ? await api.updateAccount(account!.id, input()) : await api.createAccount(input());
      if (!r.passwordPersisted) {
        warning = t('form.passwordNotPersisted');
      }
      await app.reloadAccounts();
      if (r.passwordPersisted) onclose(r.account);
    } catch (err) {
      error = errText(err);
    } finally {
      saving = false;
    }
  }
</script>

<Modal title={editing ? t('form.titleEdit') : t('form.titleAdd')} onclose={() => onclose()}>
  <form id="account-form" onsubmit={save} autocomplete="off">
    <label>
      {t('form.email')}
      <!-- svelte-ignore a11y_autofocus -->
      <input type="email" bind:value={email} onblur={onEmailBlur} required autofocus={!editing} />
    </label>

    <label>
      {t('form.label')}
      <input type="text" bind:value={label} placeholder={t('form.labelPlaceholder')} />
    </label>

    <label>
      {t('form.provider')}
      <select value={presetId} onchange={(e) => applyPreset(e.currentTarget.value)}>
        {#each app.presets as p (p.id)}
          <option value={p.id}>{p.name}</option>
        {/each}
        <option value="">{t('form.providerOther')}</option>
      </select>
    </label>
    {#if detectedMsg}<p class="detected"><Icon name="check" size={14} />{detectedMsg}</p>{/if}
    {#if hintKey}<p class="note"><Icon name="info" />{tDynamic(hintKey, 'error.unknown')}</p>{/if}

    <label>
      {t('form.password')}
      <span class="pw">
        <input
          type={showPw ? 'text' : 'password'}
          bind:value={password}
          required={!editing}
          placeholder={editing ? t('form.passwordKeep') : ''}
          autocomplete="new-password"
          spellcheck="false"
        />
        <button
          type="button"
          class="icon sm"
          aria-label={showPw ? t('form.hidePassword') : t('form.showPassword')}
          data-tip={showPw ? t('form.hidePassword') : t('form.showPassword')}
          onclick={() => (showPw = !showPw)}><Icon name={showPw ? 'eye-off' : 'eye'} size={17} /></button
        >
      </span>
    </label>

    <details bind:open={showServer}>
      <summary>{t('form.server')}</summary>
      <div class="grid">
        <label class="span2">
          {t('form.host')}
          <input type="text" bind:value={host} required />
        </label>
        <label>
          {t('form.port')}
          <input type="number" min="1" max="65535" bind:value={port} required />
        </label>
        <label>
          {t('form.security')}
          <select bind:value={security}>
            <option value="tls">{t('form.security.tls')}</option>
            <option value="starttls">{t('form.security.starttls')}</option>
          </select>
        </label>
        <label class="span2">
          {t('form.username')}
          <input type="text" bind:value={username} oninput={() => (usernameTouched = true)} required />
        </label>
        <label class="span2">
          {t('form.maxConns')}
          <input
            type="number"
            min="1"
            max="16"
            bind:value={maxConns}
            placeholder={preset ? String(preset.maxConns) : '4'}
          />
          <span class="muted small">{t('form.maxConnsHint')}</span>
        </label>
      </div>
    </details>

    <div class="test-row">
      <button type="button" class="secondary" onclick={test} disabled={testing || !host || !email}>
        <Icon name={testing ? 'loader' : 'plug'} spin={testing} />{testing ? t('form.testing') : t('form.test')}
      </button>
      {#if testResult}
        <span class="pill" class:ok={testResult.ok} class:danger={!testResult.ok} role="status">
          <Icon name={testResult.ok ? 'check' : 'alert'} size={13} />{testResult.msg}
        </span>
      {/if}
    </div>

    {#if error}<p class="error" role="alert">{error}</p>{/if}
    {#if warning}<p class="note"><Icon name="alert" />{warning}</p>{/if}
  </form>

  {#snippet footer()}
    {#if warning}
      <button type="button" class="primary" onclick={() => onclose()}>{t('common.close')}</button>
    {:else}
      <button type="button" class="secondary" onclick={() => onclose()}>{t('common.cancel')}</button>
      <button type="submit" form="account-form" class="primary" disabled={saving}>{t('form.save')}</button>
    {/if}
  {/snippet}
</Modal>

<style>
  form {
    display: flex;
    flex-direction: column;
    gap: 0.85rem;
  }
  .grid {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 0.85rem;
    margin-top: 0.8rem;
  }
  .span2 {
    grid-column: span 2;
  }
  details {
    border: 1px solid var(--border);
    border-radius: var(--radius);
    padding: 0.6rem 0.9rem;
  }
  summary {
    cursor: pointer;
    font-weight: 500;
    font-size: 0.9rem;
  }
  .test-row {
    display: flex;
    align-items: center;
    gap: 0.8rem;
    flex-wrap: wrap;
  }
  p {
    margin: -0.4rem 0 0;
  }
  .detected {
    display: flex;
    align-items: center;
    gap: 0.35rem;
    font-size: 0.85rem;
    color: var(--success);
  }
  .pw {
    position: relative;
    display: flex;
    align-items: center;
  }
  .pw input {
    padding-right: 2.6rem;
  }
  .pw button {
    position: absolute;
    right: 0.25rem;
  }
  .test-row .pill {
    white-space: normal;
  }
</style>
