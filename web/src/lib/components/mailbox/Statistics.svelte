<script lang="ts">
  import { api, ApiError, type Account, type IndexFolder, type IndexStatus, type Stats } from '../../api';
  import { formatBytes, formatListDate, formatNumber } from '../../format';
  import { i18n, t, tDynamic } from '../../i18n/index.svelte';
  import { href, router } from '../../router.svelte';
  import { app } from '../../store.svelte';
  import JobStatus from '../JobStatus.svelte';
  import ColumnChart, { type Column } from '../stats/ColumnChart.svelte';
  import Heatmap from '../stats/Heatmap.svelte';
  import RankList, { type Rank } from '../stats/RankList.svelte';
  import Tooltip from '../stats/Tooltip.svelte';
  import Icon from '../ui/Icon.svelte';
  import { hideTip } from '../stats/tip.svelte';

  let { account, params }: { account: Account; params: URLSearchParams } = $props();

  // The scope lives in the URL, so it survives reloads and back/forward.
  const year = $derived(Number(params.get('year')) || 0);
  const folder = $derived(Number(params.get('folder')) || 0);
  const grain = $derived<'years' | 'months'>(year || params.get('by') === 'months' ? 'months' : 'years');
  const asTable = $derived(params.get('view') === 'table');

  let status = $state<IndexStatus | null>(null);
  let folders = $state<IndexFolder[]>([]);
  let stats = $state<Stats | null>(null);
  let loading = $state(false);
  let error = $state('');

  const ready = $derived(!!status?.exists && !status.needsRebuild);
  const indexJob = $derived(app.jobFor(account.id, ['index', 'index-verify']));
  const indexRunning = $derived(indexJob?.state === 'running');
  const folderMap = $derived(new Map(folders.map((f) => [f.id, f])));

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

  $effect(() => {
    if (!ready) return;
    void app.folderVersion; // refresh after an index update
    const ctrl = new AbortController();
    loading = true;
    error = '';
    api
      .stats(account.id, { year, folder }, ctrl.signal)
      .then((s) => (stats = s))
      .catch((e) => {
        if ((e as Error).name === 'AbortError') return;
        error = tDynamic(`error.${e instanceof ApiError ? e.code : 'unknown'}`, 'error.unknown');
      })
      .finally(() => {
        if (!ctrl.signal.aborted) loading = false;
      });
    return () => ctrl.abort();
  });

  // Leaving the page must not leave a tooltip behind.
  $effect(() => () => hideTip());

  function setParam(k: string, v: string) {
    const p = new URLSearchParams(params);
    if (v) p.set(k, v);
    else p.delete(k);
    router.replace({ name: 'mailbox', id: account.id, tab: 'statistics', params: p });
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

  // --- Links into the search, carrying the current scope -----------------
  const pad = (n: number) => String(n).padStart(2, '0');
  function range(y: number, m?: number): { after: string; before: string } {
    if (!m) return { after: `${y}-01-01`, before: `${y}-12-31` };
    const last = new Date(y, m, 0).getDate();
    return { after: `${y}-${pad(m)}-01`, before: `${y}-${pad(m)}-${pad(last)}` };
  }
  function searchHref(extra: Record<string, string>): string {
    const p = new URLSearchParams();
    if (folder) p.set('folder', String(folder));
    if (year) {
      const r = range(year);
      p.set('after', r.after);
      p.set('before', r.before);
    }
    for (const [k, v] of Object.entries(extra)) p.set(k, v);
    return href({ name: 'mailbox', id: account.id, tab: 'search', params: p });
  }

  const mails = (n: number) => (n === 1 ? t('stats.mailsOne') : t('stats.mails', { n: formatNumber(n) }));
  const monthName = (m: number, style: 'long' | 'short') =>
    new Intl.DateTimeFormat(i18n.locale, { month: style }).format(new Date(2024, m - 1, 1));

  function folderLabel(f: IndexFolder | undefined): string {
    if (!f) return '?';
    const parts = f.delimiter ? f.name.split(f.delimiter) : [f.name];
    if (f.specialUse) {
      const s = tDynamic(`folders.special.${f.specialUse}`, 'error.unknown');
      if (s !== t('error.unknown')) parts[parts.length - 1] = s;
    }
    return parts.join(' / ');
  }

  // --- Derived chart data ------------------------------------------------
  const columns = $derived.by((): Column[] => {
    if (!stats) return [];
    if (grain === 'years') {
      return stats.years.map((b) => ({
        key: b.key,
        value: b.count,
        label: b.key,
        title: b.key,
        lines: [mails(b.count), formatBytes(b.bytes)],
        href: searchHref(range(Number(b.key))),
      }));
    }
    let buckets = stats.months;
    if (year) {
      // A single year always shows January to December.
      const have = new Map(buckets.map((b) => [b.key, b]));
      buckets = Array.from({ length: 12 }, (_, i) => {
        const k = `${year}-${pad(i + 1)}`;
        return have.get(k) ?? { key: k, count: 0, bytes: 0 };
      });
    }
    const many = buckets.length > 24;
    return buckets.map((b) => {
      const [y, m] = b.key.split('-').map(Number);
      return {
        key: b.key,
        value: b.count,
        label: many ? (m === 1 ? `'${String(y).slice(2)}` : '') : monthName(m, 'short'),
        title: `${monthName(m, 'long')} ${y}`,
        lines: [mails(b.count), formatBytes(b.bytes)],
        href: searchHref(range(y, m)),
      };
    });
  });

  function parties(list: Stats['topSenders'], key: 'from' | 'to'): Rank[] {
    return list.map((p) => ({
      key: p.addr,
      label: p.name || p.addr,
      sub: p.name ? p.addr : undefined,
      value: p.count,
      display: formatNumber(p.count),
      lines: [mails(p.count), formatBytes(p.bytes)],
      href: searchHref({ [key]: p.addr }),
    }));
  }
  const senders = $derived(stats ? parties(stats.topSenders, 'from') : []);
  const recipients = $derived(stats ? parties(stats.topRecipients, 'to') : []);
  const folderRanks = $derived(
    (stats?.folders ?? []).slice(0, 10).map(
      (f): Rank => ({
        key: String(f.id),
        label: folderLabel(folderMap.get(f.id)),
        value: f.count,
        display: formatNumber(f.count),
        lines: [mails(f.count), formatBytes(f.bytes)],
        href: searchHref({ folder: String(f.id) }),
      }),
    ),
  );
  const typeRanks = $derived(
    (stats?.attachmentTypes ?? []).map(
      (a): Rank => ({
        key: a.type || '~other',
        label: a.type ? a.type.toUpperCase() : t('stats.types.other'),
        value: a.count,
        display: `${formatNumber(a.count)} · ${formatBytes(a.bytes)}`,
        lines: [`${formatNumber(a.count)} × · ${formatBytes(a.bytes)}`],
        href: a.type && a.type !== '?' ? searchHref({ file: `.${a.type}` }) : undefined,
      }),
    ),
  );

  const period = $derived.by(() => {
    if (!stats?.first || !stats.last) return null;
    const f = new Date(stats.first);
    const l = new Date(stats.last);
    const fmt = new Intl.DateTimeFormat(i18n.locale, { month: 'short', year: 'numeric' });
    const months = Math.max(1, Math.round((l.getTime() - f.getTime()) / (30.44 * 864e5)));
    const span =
      months === 1
        ? t('stats.kpi.periodMonth')
        : months < 24
          ? t('stats.kpi.periodMonths', { n: months })
          : t('stats.kpi.periodSub', { years: new Intl.NumberFormat(i18n.locale, { maximumFractionDigits: 1 }).format(months / 12) });
    return { text: `${fmt.format(f)} – ${fmt.format(l)}`, span };
  });
</script>

<Tooltip />

{#if !status}
  <div class="center muted">…</div>
{:else if !ready}
  <div class="card needs">
    <h3>{t('tab.statistics')}</h3>
    <p class="muted">{t('stats.needsIndex.text')}</p>
    {#if status.needsRebuild}<p class="note">{t('index.needsRebuild')}</p>{/if}
    {#if indexJob}<JobStatus job={indexJob} />{/if}
    {#if account.summary.archivedMessages === 0}
      <p class="note">{t('index.archiveFirst')}</p>
    {:else if !indexRunning}
      <div><button type="button" class="primary" onclick={buildIndex}>{t('index.create')}</button></div>
      <p class="muted small">{t('index.estimate')}</p>
    {/if}
    {#if error}<p class="error">{error}</p>{/if}
  </div>
{:else}
  <div class="scope">
    <label>
      <span class="sr-only">{t('stats.year')}</span>
      <select value={String(year)} onchange={(e) => setParam('year', e.currentTarget.value === '0' ? '' : e.currentTarget.value)}>
        <option value="0">{t('stats.allYears')}</option>
        {#each stats?.yearsAvailable ?? [] as y (y)}<option value={String(y)}>{y}</option>{/each}
      </select>
    </label>
    <label>
      <span class="sr-only">{t('stats.folder')}</span>
      <select value={String(folder)} onchange={(e) => setParam('folder', e.currentTarget.value === '0' ? '' : e.currentTarget.value)}>
        <option value="0">{t('stats.allFolders')}</option>
        {#each folders.filter((f) => f.count > 0) as f (f.id)}<option value={String(f.id)}>{folderLabel(f)}</option>{/each}
      </select>
    </label>
    {#if loading}<span class="muted small">…</span>{/if}
    {#if indexRunning && indexJob}<div class="job"><JobStatus job={indexJob} /></div>{/if}
  </div>

  {#if error}<p class="error">{error}</p>{/if}

  {#if stats}
    <div class="content" class:stale={loading}>
      <div class="kpis">
        <div class="stat">
          <span class="stat-label"><Icon name="mail" size={14} />{t('stats.kpi.mails')}</span>
          <strong>{formatNumber(stats.total)}</strong>
          <small>{formatBytes(stats.bytes)}</small>
        </div>
        <div class="stat">
          <span class="stat-label"><Icon name="paperclip" size={14} />{t('stats.kpi.attachments')}</span>
          <strong>{formatNumber(stats.withAttachments)}</strong>
          <small>
            {t('stats.kpi.attachmentsSub', {
              pct: stats.total ? Math.round((stats.withAttachments / stats.total) * 100) : 0,
              n: formatNumber(stats.attachmentFiles),
              size: formatBytes(stats.attachmentBytes),
            })}
          </small>
        </div>
        <div class="stat">
          <span class="stat-label"><Icon name="user" size={14} />{t('stats.kpi.senders')}</span>
          <strong>{formatNumber(stats.senders)}</strong>
          <small>{t('stats.kpi.sendersSub')}</small>
        </div>
        <div class="stat">
          <span class="stat-label"><Icon name="calendar" size={14} />{t('stats.kpi.period')}</span>
          <strong class="period">{period?.text ?? '–'}</strong>
          <small>{period?.span ?? ''}</small>
        </div>
      </div>

      {#if stats.total === 0}
        <div class="card"><p class="muted">{t('stats.empty')}</p></div>
      {:else}
        <section class="card">
          <div class="head">
            <h3>{t('stats.time.title')}</h3>
            <div class="toggles">
              {#if !year}
                <div class="seg" role="group" aria-label={t('stats.time.title')}>
                  <button type="button" class:on={grain === 'years'} onclick={() => setParam('by', '')}>{t('stats.time.years')}</button>
                  <button type="button" class:on={grain === 'months'} onclick={() => setParam('by', 'months')}>{t('stats.time.months')}</button>
                </div>
              {/if}
              <div class="seg" role="group" aria-label={t('stats.view.table')}>
                <button type="button" class:on={!asTable} onclick={() => setParam('view', '')}>{t('stats.view.chart')}</button>
                <button type="button" class:on={asTable} onclick={() => setParam('view', 'table')}>{t('stats.view.table')}</button>
              </div>
            </div>
          </div>
          {#if asTable}
            <div class="table-wrap">
              <table>
                <thead>
                  <tr><th>{t('stats.col.period')}</th><th class="num">{t('stats.col.mails')}</th><th class="num">{t('stats.col.size')}</th></tr>
                </thead>
                <tbody>
                  {#each columns as c (c.key)}
                    <tr>
                      <td><a href={c.href}>{c.title}</a></td>
                      <td class="num">{formatNumber(c.value)}</td>
                      <td class="num">{c.lines[1]}</td>
                    </tr>
                  {/each}
                </tbody>
              </table>
            </div>
          {:else}
            <ColumnChart {columns} ariaLabel={t('stats.time.title')} />
          {/if}
        </section>

        <div class="two">
          <section class="card">
            <div class="head">
              <h3>{t('stats.senders.title')}</h3>
              <span class="muted small">{t('stats.ownHint')}</span>
            </div>
            <RankList items={senders} empty="–" />
          </section>
          <section class="card">
            <div class="head">
              <h3>{t('stats.recipients.title')}</h3>
              <span class="muted small">{t('stats.ownHint')}</span>
            </div>
            <RankList items={recipients} empty="–" />
          </section>
        </div>

        <section class="card">
          <div class="head">
            <h3>{t('stats.heatmap.title')}</h3>
            <span class="muted small">{t('stats.heatmap.hint')}</span>
          </div>
          <Heatmap data={stats.heatmap} unit={mails} />
        </section>

        <div class="two">
          {#if !folder}
            <section class="card">
              <h3>{t('stats.folders.title')}</h3>
              <RankList items={folderRanks} empty="–" />
            </section>
          {/if}
          <section class="card">
            <h3>{t('stats.types.title')}</h3>
            <RankList items={typeRanks} empty="–" />
          </section>
        </div>

        <section class="card">
          <h3>{t('stats.largest.title')}</h3>
          <ol class="largest">
            {#each stats.largest as h (h.id)}
              <li>
                <a href={searchHref({ msg: String(h.id), minMB: String(Math.floor((h.size / 1048576) * 10) / 10) })}>
                  <span class="size">{formatBytes(h.size)}</span>
                  <span class="subj">{h.subject || '–'}</span>
                  <span class="from muted">{h.fromName || h.fromAddr}</span>
                  <span class="date muted">{formatListDate(h.date)}</span>
                </a>
              </li>
            {/each}
          </ol>
        </section>

        <p class="muted small took">{t('stats.took', { ms: stats.tookMs })}</p>
      {/if}
    </div>
  {/if}
{/if}

<style>
  h3,
  p {
    margin: 0;
  }
  .center {
    text-align: center;
    padding: 3rem;
  }
  .card h3 {
    font-size: 1rem;
    margin: 0;
  }
  .needs {
    max-width: 36rem;
    margin: 2rem auto;
  }
  .scope {
    display: flex;
    align-items: center;
    gap: 0.6rem;
    flex-wrap: wrap;
  }
  .scope select {
    width: auto;
    max-width: 18rem;
  }
  .scope .job {
    flex: 1 1 100%;
  }
  .content {
    display: flex;
    flex-direction: column;
    gap: 1rem;
    transition: opacity 0.15s;
  }
  .content.stale {
    opacity: 0.6;
  }
  .kpis {
    display: grid;
    grid-template-columns: repeat(4, 1fr);
    gap: 0.75rem;
  }
  .stat {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow);
    padding: 0.85rem 1rem;
    display: flex;
    flex-direction: column;
    gap: 0.15rem;
    min-width: 0;
  }
  .stat-label {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    font-size: 0.82rem;
    font-weight: 500;
    color: var(--text-muted);
  }
  .stat strong {
    font-size: 1.5rem;
    font-variant-numeric: tabular-nums;
  }
  .stat strong.period {
    font-size: 1.05rem;
    line-height: 1.3;
    padding: 0.3rem 0 0.2rem;
  }
  .stat small {
    color: var(--text-muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.5rem 1rem;
    flex-wrap: wrap;
  }
  .toggles {
    display: flex;
    gap: 0.5rem;
  }
  .two {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 1rem;
    align-items: start;
  }
  .two > :only-child {
    grid-column: 1 / -1;
  }
  .table-wrap {
    max-height: 22rem;
    overflow: auto;
  }
  table {
    width: 100%;
    border-collapse: collapse;
    font-size: 0.88rem;
  }
  th,
  td {
    text-align: left;
    padding: 0.3rem 0.5rem;
    border-bottom: 1px solid var(--border);
  }
  th {
    position: sticky;
    top: 0;
    background: var(--surface);
    color: var(--text-muted);
    font-weight: 500;
  }
  .num {
    text-align: right;
    font-variant-numeric: tabular-nums;
  }
  .largest {
    list-style: none;
    margin: 0;
    padding: 0;
  }
  .largest a {
    display: grid;
    grid-template-columns: 5rem minmax(0, 1fr) minmax(0, 14rem) 6.5rem;
    gap: 0.8rem;
    padding: 0.4rem 0.5rem;
    border-radius: var(--radius);
    color: inherit;
    text-decoration: none;
    font-size: 0.9rem;
  }
  .largest a:hover {
    background: var(--surface-2);
  }
  .largest span {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .size {
    font-variant-numeric: tabular-nums;
    font-weight: 600;
  }
  .date {
    text-align: right;
  }
  .took {
    text-align: right;
  }
  @media (max-width: 860px) {
    .kpis {
      grid-template-columns: 1fr 1fr;
    }
    .two {
      grid-template-columns: 1fr;
    }
    .largest a {
      grid-template-columns: 4.5rem minmax(0, 1fr);
    }
    .largest .from,
    .largest .date {
      display: none;
    }
  }
</style>
