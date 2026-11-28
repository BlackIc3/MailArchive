<script lang="ts">
  import { api, type Account, type FolderInfo } from '../../api';
  import { formatBytes, formatNumber } from '../../format';
  import { t, tDynamic } from '../../i18n/index.svelte';
  import { app } from '../../store.svelte';

  let { account }: { account: Account } = $props();

  let folders = $state<FolderInfo[]>([]);
  let loading = $state(true);

  $effect(() => {
    void app.folderVersion; // reload when a job finished or after reconnect
    void load(account.id);
  });

  async function load(id: string) {
    try {
      folders = await api.folders(id);
    } finally {
      loading = false;
    }
  }

  const totals = $derived(
    folders.reduce(
      (acc, f) => {
        if (f.selectable && f.presentOnServer) {
          acc.messages += f.messages;
          acc.bytes += f.bytes;
        }
        acc.archived += f.archivedMessages;
        return acc;
      },
      { messages: 0, bytes: 0, archived: 0 },
    ),
  );

  function specialLabel(su?: string): string {
    return su ? tDynamic(`folders.special.${su}`, 'error.unknown') : '';
  }
  function depth(f: FolderInfo): number {
    return f.delimiter ? f.name.split(f.delimiter).length - 1 : 0;
  }
  function leaf(f: FolderInfo): string {
    return f.delimiter ? f.name.split(f.delimiter).at(-1)! : f.name;
  }
  /** Exact: every mail of the last scan has an intact copy, nothing failed. */
  function complete(f: FolderInfo): boolean {
    return (
      f.selectable && f.presentOnServer && f.uidsKnown && !f.error && f.pendingMessages === 0 && f.failedMessages === 0
    );
  }
  /** Mails currently on the server that are archived. */
  function archivedOnServer(f: FolderInfo): number {
    return f.uidsKnown && !f.error ? Math.max(0, f.messages - f.pendingMessages) : f.archivedMessages;
  }
</script>

{#if !loading && folders.length === 0}
  <p class="muted">{t('folders.empty')}</p>
{:else if folders.length > 0}
  <div class="table-wrap">
    <table>
      <thead>
        <tr>
          <th>{t('folders.name')}</th>
          <th class="num">{t('folders.messages')}</th>
          <th class="num">{t('folders.size')}</th>
          <th class="num">{t('folders.archived')}</th>
        </tr>
      </thead>
      <tbody>
        {#each folders as f (f.name)}
          <tr class:dim={!f.selectable || !f.presentOnServer}>
            <td style:padding-left={`${0.8 + depth(f) * 1.1}rem`}>
              <span data-tip={f.name}>{leaf(f)}</span>
              {#if f.specialUse}<span class="badge">{specialLabel(f.specialUse)}</span>{/if}
              {#if !f.selectable}<span class="muted small">({t('folders.notSelectable')})</span>{/if}
              {#if !f.presentOnServer}<span class="muted small">({t('folders.notOnServer')})</span>{/if}
              {#if f.error}<div class="error small">{f.error}</div>{/if}
            </td>
            <td class="num">{f.selectable ? formatNumber(f.messages) : ''}</td>
            <td class="num">{f.selectable ? formatBytes(f.bytes) : ''}</td>
            <td class="num" class:ok={complete(f)} data-tip={f.archivedMessages > archivedOnServer(f) ? t('overview.stat.total', { n: formatNumber(f.archivedMessages) }) : undefined}>
              {f.selectable && f.presentOnServer ? formatNumber(archivedOnServer(f)) : f.archivedMessages ? formatNumber(f.archivedMessages) : '–'}{complete(f) ? ' ✓' : ''}
            </td>
          </tr>
        {/each}
      </tbody>
      <tfoot>
        <tr>
          <td>{t('folders.total')}</td>
          <td class="num">{formatNumber(totals.messages)}</td>
          <td class="num">{formatBytes(totals.bytes)}</td>
          <td class="num">{formatNumber(totals.archived)}</td>
        </tr>
      </tfoot>
    </table>
  </div>
{/if}

<style>
  .table-wrap {
    overflow-x: auto;
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    background: var(--surface);
  }
  table {
    width: 100%;
    border-collapse: collapse;
    font-size: 0.93rem;
  }
  th,
  td {
    padding: 0.55rem 0.8rem;
    text-align: left;
    border-bottom: 1px solid var(--border);
  }
  th {
    font-weight: 600;
    color: var(--text-muted);
    background: var(--surface-2);
    font-size: 0.82rem;
  }
  .num {
    text-align: right;
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }
  .ok {
    color: var(--success);
  }
  tfoot td {
    font-weight: 600;
    border-bottom: none;
    background: var(--surface-2);
  }
  .dim {
    color: var(--text-muted);
  }
  .badge {
    display: inline-block;
    margin-left: 0.4rem;
    padding: 0.05rem 0.45rem;
    border-radius: 999px;
    background: var(--accent-soft);
    color: var(--accent-text);
    font-size: 0.75rem;
  }
</style>
