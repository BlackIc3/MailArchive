<script lang="ts">
  import { untrack } from 'svelte';
  import { api, ApiError, type Account, type Hit, type IndexFolder, type IndexStatus } from '../../api';
  import { formatBytes, formatListDate, formatNumber } from '../../format';
  import { i18n, t, tDynamic } from '../../i18n/index.svelte';
  import { router } from '../../router.svelte';
  import { app } from '../../store.svelte';
  import JobStatus from '../JobStatus.svelte';
  import Icon from '../ui/Icon.svelte';
  import AddressInput from './AddressInput.svelte';
  import FilterPill, { closePills } from './FilterPill.svelte';
  import { activeCount, emptyFilters, fromParams, presetRange, toParams, toSearch, type Filters, type Preset } from './filters';
  import { avatarHue, folderIcon, initials } from './look';
  import Reader from './Reader.svelte';

  let { account, params }: { account: Account; params: URLSearchParams } = $props();

  const filters = $derived(fromParams(params));
  const msg = $derived(Number(params.get('msg')) || null);

  let status = $state<IndexStatus | null>(null);
  let folders = $state<IndexFolder[]>([]);
  let hits = $state<Hit[]>([]);
  let total = $state(0);
  let next = $state<string | undefined>();
  let took = $state(0);
  let folderCounts = $state<Record<number, number>>({});
  let allCount = $state(0);
  let loading = $state(false);
  let loadingMore = $state(false);
  let error = $state('');
  let showHelp = $state(false);
  let text = $state('');
  let searchInput: HTMLInputElement | undefined = $state();
  let listEl: HTMLElement | undefined = $state();
  let sentinel: HTMLElement | undefined = $state();

  const ready = $derived(!!status?.exists && !status.needsRebuild);
  const indexJob = $derived(app.jobFor(account.id, ['index', 'index-verify']));
  const indexRunning = $derived(indexJob?.state === 'running');
  const folderMap = $derived(new Map(folders.map((f) => [f.id, f])));
  const nFilters = $derived(activeCount(filters) + (filters.folder ? 1 : 0));
  // Show folders with mail, and their parents (otherwise children would
  // look like they belong to the folder above).
  const visibleFolders = $derived(
    folders.filter(
      (f) => f.count > 0 || (f.delimiter && folders.some((c) => c.count > 0 && c.name.startsWith(f.name + f.delimiter))),
    ),
  );

  // Index status and folders (again after every job).
  $effect(() => {
    void app.folderVersion;
    void loadIndex(account.id);
  });

  async function loadIndex(id: string) {
    try {
      status = await api.indexStatus(id);
      folders = status.exists && !status.needsRebuild ? await api.indexFolders(id) : [];
    } catch {
      status = null;
    }
  }

  // Keep the search box in sync with the URL (back/forward, reset).
  $effect(() => {
    const q = filters.q;
    untrack(() => {
      if (document.activeElement !== searchInput) text = q;
    });
  });

  function update(patch: Partial<Filters>, keepMsg = false) {
    const f = { ...filters, ...patch };
    router.replace({ name: 'mailbox', id: account.id, tab: 'search', params: toParams(f, keepMsg ? msg : null) });
  }

  function select(id: number | null) {
    router.replace({ name: 'mailbox', id: account.id, tab: 'search', params: toParams(filters, id) });
  }

  // Search whenever the criteria change; superseded requests are aborted.
  let ctrl: AbortController | null = null;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const key = $derived(JSON.stringify(toSearch(filters)));
  $effect(() => {
    void key;
    void app.folderVersion;
    if (!ready) return;
    clearTimeout(timer);
    timer = setTimeout(() => void runSearch(), 120);
  });

  async function runSearch() {
    ctrl?.abort();
    ctrl = new AbortController();
    loading = true;
    error = '';
    try {
      const r = await api.search(account.id, toSearch(filters), undefined, 100, ctrl.signal);
      hits = r.hits ?? [];
      total = r.total;
      next = r.next;
      took = r.tookMs;
      folderCounts = r.folderCounts ?? {};
      allCount = r.allCount;
      listEl?.scrollTo({ top: 0 });
    } catch (e) {
      if ((e as Error).name === 'AbortError') return;
      // Never leave an earlier (e.g. unfiltered) result on screen.
      hits = [];
      total = 0;
      next = undefined;
      folderCounts = {};
      error = tDynamic(`error.${e instanceof ApiError ? e.code : 'unknown'}`, 'error.unknown');
    } finally {
      loading = false;
    }
  }

  async function loadMore() {
    if (!next || loadingMore || loading) return;
    loadingMore = true;
    try {
      const r = await api.search(account.id, toSearch(filters), next, 100);
      hits = [...hits, ...(r.hits ?? [])];
      next = r.next;
    } catch (e) {
      error = tDynamic(`error.${e instanceof ApiError ? e.code : 'unknown'}`, 'error.unknown');
    } finally {
      loadingMore = false;
    }
  }

  // Infinite scroll.
  $effect(() => {
    if (!sentinel || !listEl) return;
    const io = new IntersectionObserver((es) => es.some((e) => e.isIntersecting) && void loadMore(), {
      root: listEl,
      rootMargin: '400px',
    });
    io.observe(sentinel);
    return () => io.disconnect();
  });

  let fieldTimer: ReturnType<typeof setTimeout> | undefined;
  /** Filter fields apply while typing (debounced), not only on Enter. */
  function live(patch: Partial<Filters>) {
    clearTimeout(fieldTimer);
    fieldTimer = setTimeout(() => update(patch), 300);
  }
  function commitOnEnter(e: KeyboardEvent, patch: () => Partial<Filters>) {
    if (e.key !== 'Enter') return;
    clearTimeout(fieldTimer);
    update(patch());
    closePills();
  }

  let textTimer: ReturnType<typeof setTimeout> | undefined;
  function onText() {
    clearTimeout(textTimer);
    textTimer = setTimeout(() => update({ q: text }), 180);
  }
  function clearText() {
    clearTimeout(textTimer);
    text = '';
    update({ q: '' });
    searchInput?.focus();
  }

  // --- Browsing -----------------------------------------------------------
  const index = $derived(hits.findIndex((h) => h.id === msg));
  function step(d: 1 | -1) {
    if (!hits.length) return;
    const i = index < 0 ? 0 : Math.min(Math.max(index + d, 0), hits.length - 1);
    const n = hits[i];
    select(n.id);
    document.getElementById(`hit-${n.id}`)?.scrollIntoView({ block: 'nearest' });
    if (i + 10 > hits.length) void loadMore();
  }

  // Keyboard: / search · j/k or arrows browse · Esc close.
  function onKey(e: KeyboardEvent) {
    const target = e.target as HTMLElement;
    const typing = target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.tagName === 'SELECT';
    if (e.key === '/' && !typing) {
      e.preventDefault();
      searchInput?.focus();
      return;
    }
    if (e.key === 'Escape') {
      if (showHelp) showHelp = false;
      else if (typing) target.blur();
      else if (msg) select(null);
      return;
    }
    if (typing || e.metaKey || e.ctrlKey || e.altKey) return;
    if (e.key === 'j' || e.key === 'ArrowDown') {
      e.preventDefault();
      step(1);
    } else if (e.key === 'k' || e.key === 'ArrowUp') {
      e.preventDefault();
      step(-1);
    }
  }

  // --- Labels ---------------------------------------------------------------
  function folderLabel(f: IndexFolder): string {
    if (f.specialUse) {
      const s = tDynamic(`folders.special.${f.specialUse}`, 'error.unknown');
      if (s !== t('error.unknown')) return s;
    }
    return f.delimiter ? f.name.split(f.delimiter).at(-1)! : f.name;
  }
  function depth(f: IndexFolder): number {
    return f.delimiter ? f.name.split(f.delimiter).length - 1 : 0;
  }

  const presets = ['30d', 'year', 'lastYear', 'older'] as const;
  const day = (s: string) => new Intl.DateTimeFormat(i18n.locale, { dateStyle: 'medium' }).format(new Date(`${s}T00:00`));
  const dateValue = $derived.by(() => {
    const f = filters;
    if (!f.after && !f.before) return '';
    for (const p of presets) {
      const r = presetRange(p);
      if (r.after === f.after && r.before === f.before) return t(`filter.preset.${p}`);
    }
    const y = f.after.slice(0, 4);
    if (f.after === `${y}-01-01` && f.before === `${y}-12-31`) return y;
    if (f.after && f.before) return `${day(f.after)} – ${day(f.before)}`;
    return f.after ? t('filter.since', { date: day(f.after) }) : t('filter.until', { date: day(f.before) });
  });
  const mb = (s: string) => formatBytes(parseFloat(s.replace(',', '.')) * 1024 * 1024);
  const sizeValue = $derived.by(() => {
    const { minMB, maxMB } = filters;
    if (minMB && maxMB) return `${mb(minMB)} – ${mb(maxMB)}`;
    if (minMB) return `> ${mb(minMB)}`;
    if (maxMB) return `< ${mb(maxMB)}`;
    return '';
  });
  const sizePresets = [
    { label: '> 1 MB', min: '1', max: '' },
    { label: '> 5 MB', min: '5', max: '' },
    { label: '> 10 MB', min: '10', max: '' },
    { label: '< 100 KB', min: '', max: '0.1' },
  ];
  const textFilters = [
    { key: 'subject', icon: 'heading', label: 'filter.subject', short: 'filter.subjectShort' },
    { key: 'body', icon: 'file-text', label: 'filter.body', short: 'filter.bodyShort' },
    { key: 'file', icon: 'paperclip', label: 'filter.file', short: 'filter.fileShort' },
  ] as const;

  function preset(p: Preset) {
    update(presetRange(p));
    closePills();
  }

  async function buildIndex() {
    error = '';
    try {
      const j = await api.buildIndex(account.id);
      app.jobs[j.id] = j;
    } catch (e) {
      error = tDynamic(`error.${e instanceof ApiError ? e.code : 'unknown'}`, 'error.unknown');
    }
  }

  function senderLabel(h: Hit): string {
    return h.fromName || h.fromAddr || '–';
  }
</script>

<svelte:window onkeydown={onKey} />

{#snippet folderList(compact: boolean)}
  <button type="button" class="folder" class:active={!filters.folder} onclick={() => (update({ folder: null }), compact && closePills())}>
    <Icon name="mail" size={15} />
    <span class="fname">{t('explorer.allFolders')}</span><span class="n">{formatNumber(allCount)}</span>
  </button>
  {#each visibleFolders as f (f.id)}
    {@const n = folderCounts[f.id] ?? 0}
    <button
      type="button"
      class="folder"
      class:active={filters.folder === f.id}
      class:empty={n === 0}
      style:padding-left={`${0.6 + depth(f) * 0.9}rem`}
      data-tip={f.name.includes(f.delimiter || '\u0000') ? f.name : undefined}
      onclick={() => (update({ folder: f.id }), compact && closePills())}
    >
      <Icon name={folderIcon(f)} size={15} />
      <span class="fname">{folderLabel(f)}</span><span class="n">{formatNumber(n)}</span>
    </button>
  {/each}
{/snippet}

<div class="explorer">
  {#if !status}
    <div class="loading-list" aria-busy="true">
      {#each Array(6) as _, i (i)}<span class="skeleton" style:height="3.2rem"></span>{/each}
    </div>
  {:else if !ready}
    <div class="center">
      <div class="card needs">
        <div class="empty-state">
          <span class="empty-icon"><Icon name="search" size={22} /></span>
          <h3>{t('explorer.needsIndex.title')}</h3>
          <p>{t('explorer.needsIndex.text')}</p>
        </div>
        {#if status.needsRebuild}<p class="note"><Icon name="alert" />{t('index.needsRebuild')}</p>{/if}
        {#if indexJob}<JobStatus job={indexJob} />{/if}
        {#if error}<p class="error" role="alert">{error}</p>{/if}
        {#if account.summary.archivedMessages === 0}
          <p class="note"><Icon name="info" />{t('index.archiveFirst')}</p>
        {:else if !indexRunning}
          <div class="needs-actions">
            <button type="button" class="primary" onclick={buildIndex}><Icon name="database" /> {t('index.create')}</button>
            <span class="muted small">{t('index.estimate')}</span>
          </div>
        {/if}
      </div>
    </div>
  {:else}
    <div class="bar">
      <div class="searchrow">
        <div class="search">
          <Icon name="search" size={18} class="lead" />
          <input
            bind:this={searchInput}
            type="search"
            bind:value={text}
            oninput={onText}
            onkeydown={(e) => e.key === 'Enter' && update({ q: text })}
            placeholder={t('explorer.placeholder')}
            aria-label={t('explorer.placeholder')}
            spellcheck="false"
          />
          {#if text}
            <button type="button" class="icon sm clear" aria-label={t('explorer.clearSearch')} data-tip={t('explorer.clearSearch')} onclick={clearText}>
              <Icon name="x" size={16} />
            </button>
          {:else}
            <kbd class="hint" data-tip={t('explorer.focusHint')}>/</kbd>
          {/if}
        </div>
        <button
          type="button"
          class="icon help-btn"
          class:on={showHelp}
          aria-label={t('explorer.help')}
          data-tip={t('explorer.help')}
          aria-expanded={showHelp}
          onclick={() => (showHelp = !showHelp)}><Icon name="help" size={18} /></button
        >
        {#if showHelp}
          <div class="help" role="dialog" aria-label={t('explorer.help')}>
            <div class="help-head">
              <strong>{t('explorer.help')}</strong>
              <button type="button" class="icon sm" aria-label={t('common.close')} onclick={() => (showHelp = false)}><Icon name="x" /></button>
            </div>
            <p class="muted small">{t('explorer.helpIntro')}</p>
            <dl>
              <dt><code>"genaue Wortfolge"</code></dt><dd>{t('explorer.help.phrase')}</dd>
              <dt><code>-wort</code></dt><dd>{t('explorer.help.exclude')}</dd>
              <dt><code>from:max</code> <code>to:erika@web.de</code></dt><dd>{t('explorer.help.address')}</dd>
              <dt><code>subject:</code> <code>body:</code> <code>file:pdf</code></dt><dd>{t('explorer.help.fields')}</dd>
              <dt><code>has:attachment</code></dt><dd>{t('filter.attachments')}</dd>
              <dt><code>after:2019-01-01</code> <code>before:2020-06-30</code></dt><dd>{t('filter.date')}</dd>
              <dt><code>larger:5MB</code> <code>smaller:100KB</code></dt><dd>{t('filter.size')}</dd>
            </dl>
            <p class="keys small muted">
              <kbd>/</kbd> {t('explorer.key.search')} · <kbd>↑</kbd><kbd>↓</kbd> {t('explorer.key.browse')} · <kbd>Esc</kbd> {t('explorer.key.close')}
            </p>
          </div>
        {/if}
      </div>

      <div class="filterrow">
        <div class="pills" role="group" aria-label={t('explorer.filters')}>
          <span class="folder-pill">
            <FilterPill
              id="folder"
              icon="folder"
              label={t('filter.folder')}
              value={filters.folder && folderMap.get(filters.folder) ? folderLabel(folderMap.get(filters.folder)!) : ''}
              active={!!filters.folder}
              onclear={() => update({ folder: null })}
              width={16}
            >
              <div class="folder-pop">{@render folderList(true)}</div>
            </FilterPill>
          </span>
          <FilterPill id="from" icon="user" label={t('filter.from')} value={filters.from} active={!!filters.from} onclear={() => update({ from: '' })} width={22}>
            <AddressInput accountId={account.id} role="from" label={t('filter.from')} value={filters.from} inline onchange={(v) => update({ from: v })} oncommit={closePills} />
          </FilterPill>
          <FilterPill id="to" icon="at" label={t('filter.to')} value={filters.to} active={!!filters.to} onclear={() => update({ to: '' })} width={22}>
            <AddressInput accountId={account.id} role="to" label={t('filter.to')} value={filters.to} inline onchange={(v) => update({ to: v })} oncommit={closePills} />
          </FilterPill>
          <FilterPill id="date" icon="calendar" label={t('filter.date')} value={dateValue} active={!!dateValue} onclear={() => update({ after: '', before: '' })} width={19}>
            <div class="options">
              {#each presets as p (p)}
                {@const r = presetRange(p)}
                {@const on = r.after === filters.after && r.before === filters.before}
                <button type="button" class="option" class:on onclick={() => preset(p)}>
                  {t(`filter.preset.${p}`)}{#if on}<Icon name="check" size={15} />{/if}
                </button>
              {/each}
            </div>
            <div class="range">
              <span class="pop-label">{t('filter.custom')}</span>
              <label class="mini"><span>{t('filter.after')}</span><input type="date" value={filters.after} onchange={(e) => update({ after: e.currentTarget.value })} /></label>
              <label class="mini"><span>{t('filter.before')}</span><input type="date" value={filters.before} onchange={(e) => update({ before: e.currentTarget.value })} /></label>
            </div>
          </FilterPill>
          <FilterPill
            id="att"
            icon="paperclip"
            label={t('filter.attachmentsShort')}
            active={filters.attachments}
            tip={t('filter.attachments')}
            ontoggle={() => update({ attachments: !filters.attachments })}
          />
          <FilterPill id="size" icon="ruler" label={t('filter.size')} value={sizeValue} active={!!sizeValue} onclear={() => update({ minMB: '', maxMB: '' })} width={17}>
            <div class="options">
              {#each sizePresets as sp (sp.label)}
                {@const on = filters.minMB === sp.min && filters.maxMB === sp.max}
                <button type="button" class="option" class:on onclick={() => (update({ minMB: sp.min, maxMB: sp.max }), closePills())}>
                  {sp.label}{#if on}<Icon name="check" size={15} />{/if}
                </button>
              {/each}
            </div>
            <div class="range">
              <span class="pop-label">{t('filter.custom')} (MB)</span>
              <div class="pair">
                <input type="number" min="0" step="0.1" placeholder={t('filter.minSize')} aria-label={t('filter.minSize')} value={filters.minMB} oninput={(e) => live({ minMB: e.currentTarget.value })} onkeydown={(e) => commitOnEnter(e, () => ({ minMB: e.currentTarget.value }))} />
                <span class="muted">–</span>
                <input type="number" min="0" step="0.1" placeholder={t('filter.maxSize')} aria-label={t('filter.maxSize')} value={filters.maxMB} oninput={(e) => live({ maxMB: e.currentTarget.value })} onkeydown={(e) => commitOnEnter(e, () => ({ maxMB: e.currentTarget.value }))} />
              </div>
            </div>
          </FilterPill>
          {#each textFilters as tf (tf.key)}
            {#if filters[tf.key]}
              <FilterPill id={tf.key} icon={tf.icon} label={t(tf.short)} value={filters[tf.key]} active onclear={() => update({ [tf.key]: '' })} width={19}>
                <label class="mini">
                  <span>{t(tf.label)}</span>
                  <input type="text" value={filters[tf.key]} oninput={(e) => live({ [tf.key]: e.currentTarget.value })} onkeydown={(e) => commitOnEnter(e, () => ({ [tf.key]: e.currentTarget.value }))} />
                </label>
              </FilterPill>
            {/if}
          {/each}
          {#if textFilters.some((tf) => !filters[tf.key])}
            <FilterPill id="more" icon="filter" label={t('filter.more')} width={19}>
              {#each textFilters as tf (tf.key)}
                {#if !filters[tf.key]}
                  <label class="mini">
                    <span><Icon name={tf.icon} size={13} /> {t(tf.label)}</span>
                    <input type="text" oninput={(e) => live({ [tf.key]: e.currentTarget.value })} onkeydown={(e) => commitOnEnter(e, () => ({ [tf.key]: e.currentTarget.value }))} />
                  </label>
                {/if}
              {/each}
            </FilterPill>
          {/if}
          {#if nFilters > 0}
            <button type="button" class="ghost sm reset" onclick={() => update({ ...emptyFilters, q: filters.q })}>
              {t('explorer.clear')}
            </button>
          {/if}
        </div>
        <div class="stats">
          {#if error}
            <span class="error">{error}</span>
          {:else}
            <span class="count" data-tip={t('explorer.took', { ms: took })} aria-live="polite">
              {#if loading}<Icon name="loader" size={13} spin />{/if}
              <strong>{formatNumber(total)}</strong>
              {total === 1 ? t('explorer.mail') : t('explorer.mails')}
            </span>
          {/if}
          <button
            type="button"
            class="ghost sm sort"
            data-tip={t('explorer.sortToggle')}
            onclick={() => update({ sort: filters.sort === 'asc' ? 'desc' : 'asc' }, true)}
          >
            <Icon name={filters.sort === 'asc' ? 'sort-asc' : 'sort-desc'} size={15} />
            {filters.sort === 'asc' ? t('explorer.sortOld') : t('explorer.sortNew')}
          </button>
        </div>
      </div>
      {#if status.missing > 0 && !indexRunning}
        <p class="callout info slim">
          <Icon name="info" />
          <span>{t('explorer.indexOutdated', { n: formatNumber(status.missing) })}</span>
          <button type="button" class="link" onclick={buildIndex}>{t('index.update')}</button>
        </p>
      {/if}
      {#if indexRunning && indexJob}<JobStatus job={indexJob} />{/if}
    </div>

    <div class="panes" class:has-msg={!!msg}>
      <nav class="folders" aria-label={t('tab.folders')}>
        {@render folderList(false)}
      </nav>

      <div class="results" bind:this={listEl} aria-busy={loading}>
        {#if !loading && hits.length === 0 && !error}
          <div class="empty-state">
            <span class="empty-icon"><Icon name="search" size={22} /></span>
            <h3>{t('explorer.noResults')}</h3>
            <p>{t('explorer.noResultsHint')}</p>
            {#if nFilters > 0 || filters.q}
              <button type="button" class="secondary sm" onclick={() => update({ ...emptyFilters })}>{t('explorer.clearAll')}</button>
            {/if}
          </div>
        {/if}
        <ul>
          {#each hits as h (h.id)}
            <li>
              <button type="button" id={`hit-${h.id}`} class="hit" class:selected={h.id === msg} class:unread={!h.seen} onclick={() => select(h.id)}>
                <span class="avatar" style:--h={avatarHue(h.fromAddr)} aria-hidden="true">{initials(senderLabel(h))}</span>
                <span class="hit-body">
                  <span class="line1">
                    <span class="from">{senderLabel(h)}</span>
                    {#if h.attachments}<span class="att" aria-label={t('filter.attachmentsShort')}><Icon name="paperclip" size={13} /></span>{/if}
                    <span class="date">{formatListDate(h.date)}</span>
                  </span>
                  <span class="subject">
                    {#if h.flagged}<Icon name="star" size={13} fill class="flag" />{/if}
                    {h.subject || t('reader.noSubject')}
                  </span>
                  <span class="line3">
                    <span class="snippet">{h.snippet}</span>
                    <span class="size">{formatBytes(h.size)}</span>
                  </span>
                </span>
              </button>
            </li>
          {/each}
        </ul>
        {#if next}<div bind:this={sentinel} class="sentinel">{#if loadingMore}<Icon name="loader" spin />{/if}</div>{/if}
      </div>

      <div class="reading">
        {#if msg}
          <Reader
            accountId={account.id}
            docId={msg}
            folders={folderMap}
            onclose={() => select(null)}
            onprev={index > 0 ? () => step(-1) : undefined}
            onnext={index >= 0 && index < hits.length - 1 ? () => step(1) : undefined}
            onsender={(addr) => update({ from: addr }, true)}
          />
        {:else}
          <div class="empty-state grow">
            <span class="empty-icon"><Icon name="mail" size={22} /></span>
            <p>{t('explorer.select')}</p>
            <p class="small keys"><kbd>↑</kbd><kbd>↓</kbd> {t('explorer.key.browse')}</p>
          </div>
        {/if}
      </div>
    </div>
  {/if}
</div>

<style>
  .explorer {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
  }
  .center {
    flex: 1;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 2rem 1rem;
  }
  .loading-list {
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
    padding: 1.25rem;
    max-width: 30rem;
  }
  .needs {
    max-width: 32rem;
    padding-bottom: 1.4rem;
  }
  .needs .empty-state {
    padding: 0.8rem 0.5rem 0;
  }
  .needs-actions {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 0.5rem;
  }

  /* --- Search bar ---------------------------------------------------------- */
  .bar {
    position: relative;
    z-index: 5;
    padding: 0.85rem 1.25rem 0.7rem;
    border-bottom: 1px solid var(--border);
    background: var(--surface);
    display: flex;
    flex-direction: column;
    gap: 0.6rem;
  }
  .searchrow {
    position: relative;
    display: flex;
    gap: 0.4rem;
    align-items: center;
  }
  .search {
    position: relative;
    flex: 1;
    display: flex;
    align-items: center;
  }
  .search :global(.lead) {
    position: absolute;
    left: 0.8rem;
    color: var(--text-muted);
    pointer-events: none;
  }
  .search input {
    height: 2.7rem;
    padding: 0 2.6rem 0 2.6rem;
    font-size: 1rem;
    border-radius: 10px;
    background: var(--surface-2);
  }
  .search input:focus {
    background: var(--surface);
  }
  .search .clear {
    position: absolute;
    right: 0.4rem;
  }
  .hint {
    position: absolute;
    right: 0.75rem;
  }
  .help-btn {
    width: 2.7rem;
    height: 2.7rem;
  }
  .help {
    position: absolute;
    top: calc(100% + 6px);
    right: 0;
    z-index: 30;
    width: min(30rem, calc(100vw - 2rem));
    background: var(--surface);
    border: 1px solid var(--border-strong);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow-lg);
    padding: 0.9rem 1rem 1rem;
    display: flex;
    flex-direction: column;
    gap: 0.6rem;
  }
  .help-head {
    display: flex;
    justify-content: space-between;
    align-items: center;
  }
  .help p {
    margin: 0;
  }
  .help dl {
    display: grid;
    grid-template-columns: auto 1fr;
    gap: 0.4rem 0.9rem;
    margin: 0;
    font-size: 0.87rem;
    align-items: baseline;
  }
  .help dt {
    display: flex;
    flex-wrap: wrap;
    gap: 0.25rem;
  }
  .help dd {
    margin: 0;
    color: var(--text-2);
  }
  .keys {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 0.3rem;
  }

  /* --- Filter row ---------------------------------------------------------- */
  .filterrow {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem 1rem;
  }
  .pills {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.4rem;
    min-width: 0;
  }
  .folder-pill {
    display: none;
  }
  .reset {
    color: var(--accent);
  }
  .stats {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    font-size: 0.88rem;
    color: var(--text-2);
    white-space: nowrap;
  }
  .count {
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
    font-variant-numeric: tabular-nums;
  }
  .sort {
    color: var(--text-2);
  }
  .callout.slim {
    padding: 0.35rem 0.7rem;
    align-items: center;
  }

  /* Popover content */
  .options {
    display: flex;
    flex-direction: column;
    gap: 1px;
  }
  .option {
    justify-content: space-between;
    min-height: 2rem;
    border: none;
    box-shadow: none;
    background: transparent;
    font-weight: 400;
    padding: 0 0.6rem;
    border-radius: var(--radius-sm);
  }
  .option:hover {
    background: var(--surface-3);
  }
  .option.on {
    background: var(--accent-soft);
    color: var(--accent-text);
    font-weight: 600;
  }
  .range {
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
    border-top: 1px solid var(--border);
    padding-top: 0.7rem;
  }
  .pop-label {
    font-size: 0.78rem;
    font-weight: 600;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    color: var(--text-muted);
  }
  .mini {
    gap: 0.25rem;
  }
  .mini > span {
    display: flex;
    align-items: center;
    gap: 0.3rem;
    font-size: 0.85rem;
    font-weight: 600;
  }
  .pair {
    display: flex;
    align-items: center;
    gap: 0.4rem;
  }
  .folder-pop {
    display: flex;
    flex-direction: column;
    gap: 1px;
    max-height: 60vh;
    overflow-y: auto;
  }

  /* --- Panes --------------------------------------------------------------- */
  .panes {
    flex: 1;
    min-height: 0;
    display: grid;
    grid-template-columns: 14rem minmax(20rem, 28rem) 1fr;
  }
  .folders {
    overflow-y: auto;
    border-right: 1px solid var(--border);
    padding: 0.6rem 0.5rem;
    display: flex;
    flex-direction: column;
    gap: 1px;
    background: var(--surface-2);
  }
  .folder {
    justify-content: flex-start;
    gap: 0.55rem;
    min-height: 2rem;
    border: none;
    background: none;
    box-shadow: none;
    padding: 0 0.6rem;
    font-weight: 400;
    font-size: 0.9rem;
    text-align: left;
    border-radius: var(--radius);
    color: var(--text-2);
  }
  .folder :global(.icon) {
    color: var(--text-muted);
  }
  .fname {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .folder:hover {
    background: var(--surface-3);
    color: var(--text);
  }
  .folder.empty:not(.active) {
    opacity: 0.5;
  }
  .folder.active {
    background: var(--accent-soft);
    color: var(--accent-text);
    font-weight: 600;
  }
  .folder.active :global(.icon) {
    color: var(--accent-text);
  }
  .n {
    color: var(--text-muted);
    font-size: 0.8rem;
    font-variant-numeric: tabular-nums;
  }
  .folder.active .n {
    color: inherit;
  }

  .results {
    overflow-y: auto;
    border-right: 1px solid var(--border);
    background: var(--surface);
  }
  .results ul {
    list-style: none;
    margin: 0;
    padding: 0;
  }
  .hit {
    width: 100%;
    display: flex;
    align-items: flex-start;
    justify-content: flex-start;
    gap: 0.7rem;
    min-height: 0;
    text-align: left;
    white-space: normal;
    border: none;
    border-bottom: 1px solid var(--border);
    border-radius: 0;
    background: none;
    box-shadow: none;
    padding: 0.65rem 0.9rem 0.65rem 0.8rem;
    font-weight: 400;
    position: relative;
  }
  .hit:hover {
    background: var(--surface-2);
  }
  .hit.selected {
    background: var(--accent-soft);
  }
  .hit.selected::before {
    content: '';
    position: absolute;
    left: 0;
    top: 0;
    bottom: 0;
    width: 3px;
    background: var(--accent);
  }
  .hit:focus-visible {
    box-shadow: inset var(--focus-ring);
  }
  .avatar {
    display: grid;
    place-items: center;
    width: 2.1rem;
    height: 2.1rem;
    border-radius: 50%;
    flex-shrink: 0;
    font-size: 0.78rem;
    font-weight: 700;
    background: hsl(var(--h) 65% 91%);
    color: hsl(var(--h) 50% 30%);
    margin-top: 0.1rem;
  }
  :global(:root[data-theme='dark']) .avatar {
    background: hsl(var(--h) 30% 24%);
    color: hsl(var(--h) 70% 84%);
  }
  .hit-body {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 0.1rem;
  }
  .line1 {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    font-size: 0.9rem;
  }
  .from {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--text-2);
  }
  .unread .from,
  .unread .subject {
    font-weight: 650;
    color: var(--text);
  }
  .att {
    display: flex;
    color: var(--text-muted);
  }
  .date {
    color: var(--text-muted);
    font-size: 0.8rem;
    white-space: nowrap;
    font-variant-numeric: tabular-nums;
  }
  .unread .date {
    color: var(--accent-text);
    font-weight: 600;
  }
  .subject {
    font-size: 0.9rem;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--text);
  }
  .subject :global(.flag) {
    color: #f59e0b;
    margin: -0.1rem 0.15rem 0 0;
  }
  .line3 {
    display: flex;
    gap: 0.6rem;
    font-size: 0.82rem;
    color: var(--text-muted);
  }
  .snippet {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .size {
    white-space: nowrap;
    font-variant-numeric: tabular-nums;
  }
  .sentinel {
    display: flex;
    justify-content: center;
    padding: 1rem;
    color: var(--text-muted);
  }
  .reading {
    min-width: 0;
    min-height: 0;
    display: flex;
    flex-direction: column;
    background: var(--surface);
  }
  .grow {
    flex: 1;
    justify-content: center;
  }

  @media (max-width: 1380px) {
    .panes {
      grid-template-columns: minmax(18rem, 26rem) 1fr;
    }
    .folders {
      display: none;
    }
    .folder-pill {
      display: contents;
    }
  }
  @media (max-width: 1100px) {
    .panes {
      grid-template-columns: 1fr;
    }
    .panes .reading {
      display: none;
    }
    .panes.has-msg .results {
      display: none;
    }
    .panes.has-msg .reading {
      display: flex;
    }
  }
  @media (max-width: 860px) {
    .bar {
      padding: 0.7rem 1rem 0.6rem;
    }
    .filterrow {
      flex-direction: column;
      align-items: stretch;
    }
    .pills {
      flex-wrap: nowrap;
      overflow-x: auto;
      scrollbar-width: none;
      margin: 0 -1rem;
      padding: 0 1rem;
    }
    .stats {
      justify-content: space-between;
    }
    .hint {
      display: none;
    }
  }
</style>
