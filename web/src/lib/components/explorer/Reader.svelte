<script lang="ts">
  import { api, ApiError, type IndexFolder, type MailAddress, type MessageView } from '../../api';
  import { formatBytes, formatFullDate } from '../../format';
  import { t, tDynamic } from '../../i18n/index.svelte';
  import Icon from '../ui/Icon.svelte';
  import { avatarHue, initials } from './look';

  let {
    accountId,
    docId,
    folders,
    onclose,
    onprev,
    onnext,
    onsender,
  }: {
    accountId: string;
    docId: number;
    folders: Map<number, IndexFolder>;
    onclose: () => void;
    onprev?: () => void;
    onnext?: () => void;
    /** Show all e-mails from this address. */
    onsender?: (addr: string) => void;
  } = $props();

  let msg = $state<MessageView | null>(null);
  let error = $state('');
  let loading = $state(false);
  let images = $state(false);
  let asText = $state(false);
  let showAllTo = $state(false);
  let ctrl: AbortController | null = null;

  $effect(() => {
    // New message: reset per-message choices.
    void docId;
    images = false;
    asText = false;
    showAllTo = false;
  });

  $effect(() => {
    void load(docId, images);
  });

  async function load(id: number, withImages: boolean) {
    ctrl?.abort();
    ctrl = new AbortController();
    loading = true;
    error = '';
    try {
      msg = await api.message(accountId, id, withImages, ctrl.signal);
    } catch (e) {
      if ((e as Error).name === 'AbortError') return;
      msg = null;
      error = tDynamic(`error.${e instanceof ApiError ? e.code : 'unknown'}`, 'error.unknown');
    } finally {
      loading = false;
    }
  }

  function fmtAddr(a: MailAddress): string {
    return a.name ? `${a.name} <${a.addr}>` : a.addr;
  }

  function folderName(id: number): string {
    const f = folders.get(id);
    if (!f) return '?';
    if (f.specialUse) {
      const special = tDynamic(`folders.special.${f.specialUse}`, 'error.unknown');
      if (special !== t('error.unknown')) return special;
    }
    return f.name;
  }

  /** Splits text into plain and link parts (rendered as text, never HTML). */
  function linkify(text: string): { text: string; href?: string }[] {
    const out: { text: string; href?: string }[] = [];
    const re = /\bhttps?:\/\/[^\s<>"')\]]+/g;
    let last = 0;
    for (const m of text.matchAll(re)) {
      if (m.index! > last) out.push({ text: text.slice(last, m.index) });
      out.push({ text: m[0], href: m[0] });
      last = m.index! + m[0].length;
    }
    if (last < text.length) out.push({ text: text.slice(last) });
    return out;
  }

  // The HTML body runs in a sandboxed frame: no scripts, an opaque origin,
  // and a CSP that only allows our own inline parts (and remote images if
  // the user asked for them).
  const srcdoc = $derived.by(() => {
    if (!msg?.html) return '';
    const remote = images ? ' https: http:' : '';
    return `<!doctype html><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src ${location.origin} data:${remote}; style-src 'unsafe-inline'; font-src data:">
<base target="_blank">
<style>html{background:#fff}body{margin:20px 24px;font:14px/1.5 system-ui,-apple-system,'Segoe UI',sans-serif;color:#111;overflow-wrap:break-word}img{max-width:100%;height:auto}pre{white-space:pre-wrap}</style>
${msg.html}`;
  });

  const isImage = (ct: string) => ['image/png', 'image/jpeg', 'image/gif', 'image/webp', 'image/bmp'].includes(ct);
  const toList = $derived(msg?.message.to ?? []);
</script>

<article class="reader" aria-busy={loading}>
  {#if error}
    <div class="state">
      <div class="empty-state">
        <span class="empty-icon"><Icon name="alert" size={22} /></span>
        <p class="error">{error}</p>
      </div>
    </div>
  {:else if msg}
    {@const m = msg.message}
    {@const sender = m.from?.[0]}
    <div class="toolbar">
      <button type="button" class="icon back" aria-label={t('reader.back')} data-tip={t('reader.back')} onclick={onclose}><Icon name="arrow-left" size={18} /></button>
      <div class="nav">
        <button type="button" class="icon sm" aria-label={t('reader.prev')} data-tip={`${t('reader.prev')} (↑)`} disabled={!onprev} onclick={() => onprev?.()}><Icon name="chevron-up" size={18} /></button>
        <button type="button" class="icon sm" aria-label={t('reader.next')} data-tip={`${t('reader.next')} (↓)`} disabled={!onnext} onclick={() => onnext?.()}><Icon name="chevron-down" size={18} /></button>
      </div>
      <span class="spacer"></span>
      {#if msg.html}
        <div class="seg" role="group" aria-label={t('reader.view')}>
          <button type="button" class:on={!asText} onclick={() => (asText = false)} data-tip={t('reader.showHtmlTip')}><Icon name="code" size={14} /> {t('reader.showHtml')}</button>
          <button type="button" class:on={asText} onclick={() => (asText = true)} data-tip={t('reader.showTextTip')}><Icon name="text" size={14} /> {t('reader.showText')}</button>
        </div>
      {/if}
      <a class="button icon sm" href={api.rawURL(accountId, msg.id)} download={msg.fileName} aria-label={t('reader.download')} data-tip={t('reader.download')}><Icon name="download" size={17} /></a>
      <button type="button" class="icon sm close" aria-label={t('common.close')} data-tip={`${t('common.close')} (Esc)`} onclick={onclose}><Icon name="x" size={18} /></button>
    </div>

    <div class="scroll">
      <header>
        <h2>{m.subject || t('reader.noSubject')}</h2>
        <div class="who">
          <span class="avatar" style:--h={avatarHue(sender?.addr ?? '')} aria-hidden="true">{initials(sender?.name || sender?.addr || '?')}</span>
          <div class="who-main">
            <div class="who-line">
              {#if sender}
                <button type="button" class="link sender" data-tip={t('reader.allFrom')} onclick={() => onsender?.(sender.addr)}>{sender.name || sender.addr}</button>
                {#if sender.name}<span class="muted addr">{sender.addr}</span>{/if}
              {:else}
                <strong>–</strong>
              {/if}
              <span class="date" data-tip={formatBytes(msg.size)}>{m.date && !m.date.startsWith('0001') ? formatFullDate(m.date) : '–'}</span>
            </div>
            <dl>
              {#if toList.length}
                <dt>{t('reader.to')}</dt>
                <dd>
                  {(showAllTo ? toList : toList.slice(0, 3)).map(fmtAddr).join(', ')}
                  {#if toList.length > 3 && !showAllTo}
                    <button type="button" class="link" onclick={() => (showAllTo = true)}>+{toList.length - 3} {t('reader.more')}</button>
                  {/if}
                </dd>
              {/if}
              {#if m.cc?.length}<dt>{t('reader.cc')}</dt><dd>{m.cc.map(fmtAddr).join(', ')}</dd>{/if}
              {#if m.bcc?.length}<dt>{t('reader.bcc')}</dt><dd>{m.bcc.map(fmtAddr).join(', ')}</dd>{/if}
              {#if m.replyTo?.length}<dt>{t('reader.replyTo')}</dt><dd>{m.replyTo.map(fmtAddr).join(', ')}</dd>{/if}
            </dl>
            <div class="tags">
              {#each msg.folders as f (f)}<span class="pill accent"><Icon name="folder" size={12} />{folderName(f)}</span>{/each}
              <span class="pill">{formatBytes(msg.size)}</span>
            </div>
          </div>
        </div>

        {#if msg.attachments.length}
          <ul class="atts" aria-label={t('reader.attachments')}>
            {#each msg.attachments as a (a.index)}
              <li>
                <a href={api.partURL(accountId, msg.id, a.index, true)} download={a.filename || `part-${a.index}`} data-tip={`${t('reader.saveAttachment')} · ${a.contentType}`}>
                  {#if isImage(a.contentType)}
                    <img src={api.partURL(accountId, msg.id, a.index)} alt="" loading="lazy" />
                  {:else}
                    <span class="ext">{(a.filename?.split('.').pop() ?? '').slice(0, 4).toUpperCase() || '·'}</span>
                  {/if}
                  <span class="att-text">
                    <span class="name">{a.filename || a.contentType}</span>
                    <span class="size">{formatBytes(a.size)}</span>
                  </span>
                  <Icon name="download" size={15} class="dl" />
                </a>
              </li>
            {/each}
          </ul>
        {/if}
        {#if msg.blockedImages > 0 && !images && !asText}
          <p class="callout info">
            <Icon name="image" />
            <span>{t('reader.blocked', { n: msg.blockedImages })}</span>
            <button type="button" class="link" onclick={() => (images = true)}>{t('reader.loadImages')}</button>
          </p>
        {/if}
        {#if m.problems?.length}<p class="note" data-tip={m.problems.join('\n')}><Icon name="alert" />{t('reader.problems')}</p>{/if}
        {#if m.truncated}<p class="note"><Icon name="info" />{t('reader.truncated')}</p>{/if}
      </header>

      {#if msg.html && !asText}
        <iframe title={m.subject} sandbox="allow-popups allow-popups-to-escape-sandbox" referrerpolicy="no-referrer" {srcdoc}></iframe>
      {:else}
        <div class="text">{#each linkify(m.text) as part, i (i)}{#if part.href}<a href={part.href} target="_blank" rel="noopener noreferrer">{part.text}</a>{:else}{part.text}{/if}{/each}</div>
      {/if}
    </div>
  {:else}
    <div class="state loading">
      <span class="skeleton" style:height="1.6rem" style:width="70%"></span>
      <span class="skeleton" style:height="2.6rem" style:width="50%"></span>
      <span class="skeleton" style:height="12rem"></span>
    </div>
  {/if}
</article>

<style>
  .reader {
    display: flex;
    flex-direction: column;
    min-height: 0;
    height: 100%;
    background: var(--surface);
  }
  .toolbar {
    display: flex;
    align-items: center;
    gap: 0.35rem;
    padding: 0.45rem 0.75rem;
    border-bottom: 1px solid var(--border);
  }
  .nav {
    display: flex;
    gap: 2px;
  }
  .spacer {
    flex: 1;
  }
  .back {
    display: none;
  }
  .scroll {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
    overflow: auto;
  }
  header {
    padding: 1.1rem 1.5rem 1rem;
    border-bottom: 1px solid var(--border);
    display: flex;
    flex-direction: column;
    gap: 0.85rem;
  }
  h2 {
    margin: 0;
    font-size: 1.3rem;
    line-height: 1.3;
    overflow-wrap: anywhere;
  }
  .who {
    display: flex;
    gap: 0.75rem;
    align-items: flex-start;
  }
  .avatar {
    display: grid;
    place-items: center;
    width: 2.5rem;
    height: 2.5rem;
    border-radius: 50%;
    flex-shrink: 0;
    font-size: 0.9rem;
    font-weight: 700;
    background: hsl(var(--h) 65% 91%);
    color: hsl(var(--h) 50% 30%);
  }
  :global(:root[data-theme='dark']) .avatar {
    background: hsl(var(--h) 30% 24%);
    color: hsl(var(--h) 70% 84%);
  }
  .who-main {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
  }
  .who-line {
    display: flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: 0.2rem 0.5rem;
  }
  .sender {
    font-weight: 600;
    font-size: 0.98rem;
    color: var(--text);
  }
  .sender:hover {
    color: var(--accent);
  }
  .addr {
    font-size: 0.86rem;
    overflow-wrap: anywhere;
  }
  .date {
    margin-left: auto;
    font-size: 0.85rem;
    color: var(--text-muted);
    white-space: nowrap;
  }
  dl {
    display: grid;
    grid-template-columns: max-content 1fr;
    gap: 0.1rem 0.6rem;
    margin: 0;
    font-size: 0.86rem;
    color: var(--text-2);
  }
  dt {
    color: var(--text-muted);
  }
  dd {
    margin: 0;
    overflow-wrap: anywhere;
  }
  .tags {
    display: flex;
    flex-wrap: wrap;
    gap: 0.3rem;
    margin-top: 0.2rem;
  }
  .atts {
    list-style: none;
    margin: 0;
    padding: 0;
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(13rem, 1fr));
    gap: 0.5rem;
  }
  .atts a {
    display: flex;
    align-items: center;
    gap: 0.6rem;
    padding: 0.4rem 0.6rem 0.4rem 0.4rem;
    border: 1px solid var(--border);
    border-radius: var(--radius);
    color: inherit;
    text-decoration: none;
    font-size: 0.85rem;
    transition:
      border-color 0.12s,
      background 0.12s;
  }
  .atts a:hover {
    border-color: var(--accent);
    background: var(--surface-2);
  }
  .atts a :global(.dl) {
    color: var(--text-muted);
    margin-left: auto;
  }
  .atts a:hover :global(.dl) {
    color: var(--accent);
  }
  .atts img,
  .ext {
    width: 2.2rem;
    height: 2.2rem;
    border-radius: 6px;
    object-fit: cover;
    flex-shrink: 0;
  }
  .ext {
    display: grid;
    place-items: center;
    background: var(--accent-soft);
    color: var(--accent-text);
    font-size: 0.66rem;
    font-weight: 700;
    letter-spacing: 0.02em;
  }
  .att-text {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }
  .name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-weight: 500;
  }
  .size {
    color: var(--text-muted);
    font-size: 0.78rem;
  }
  iframe {
    flex: 1;
    width: 100%;
    min-height: 24rem;
    border: none;
    background: #fff;
  }
  .text {
    padding: 1.2rem 1.5rem 2.5rem;
    max-width: 48rem;
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    font-size: 0.95rem;
    line-height: 1.65;
    color: var(--text);
  }
  .text a {
    color: var(--accent);
  }
  .state {
    padding: 2rem;
  }
  .state.loading {
    display: flex;
    flex-direction: column;
    gap: 0.8rem;
    padding: 1.5rem;
  }
  @media (max-width: 1100px) {
    .back {
      display: inline-flex;
    }
    .close {
      display: none;
    }
  }
</style>
