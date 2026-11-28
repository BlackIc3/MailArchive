// Typed client for the Go backend (internal/server/api.go).

export type Security = 'tls' | 'starttls';

export interface Server {
  host: string;
  port: number;
  security: Security;
  username: string;
}

export interface Preset {
  id: string;
  name: string;
  domains: string[];
  host: string;
  port: number;
  security: Security;
  hintKey?: string;
  startConns: number;
  maxConns: number;
}

export interface Suggestion {
  presetId?: string;
  host: string;
  port: number;
  security: Security;
  hintKey?: string;
  source: 'preset' | 'srv' | 'guess';
}

export interface Summary {
  folders: number;
  serverMessages: number;
  serverBytes: number;
  archivedMessages: number;
  archivedBytes: number;
  storedBytes: number;
  failedMessages: number;
  lostMessages: number;
  damagedMessages: number;
  /** Exact "not yet archived" from the last server scan (if pendingKnown). */
  pendingKnown: boolean;
  folderErrors: number;
  pendingMessages: number;
  pendingBytes: number;
  lastDiscoveredAt?: string;
  lastSyncedAt?: string;
}

export interface Account {
  id: string;
  label: string;
  email: string;
  presetId?: string;
  server: Server;
  maxConns?: number;
  exportDir?: string;
  /** Set when the mailbox's settings file can't be read. */
  broken?: string;
  createdAt: string;
  hasPassword: boolean;
  summary: Summary;
}

export interface FolderInfo {
  name: string;
  delimiter: string;
  specialUse?: string;
  selectable: boolean;
  uidValidity: number;
  uidNext: number;
  messages: number;
  bytes: number;
  error?: string;
  presentOnServer: boolean;
  archivedMessages: number;
  archivedBytes: number;
  uidsKnown: boolean;
  pendingMessages: number;
  pendingBytes: number;
  failedMessages: number;
  lastDiscoveredAt?: string;
  lastSyncedAt?: string;
}

export interface Progress {
  phase?: string;
  current?: string;
  foldersTotal?: number;
  foldersDone?: number;
  messagesTotal?: number;
  messagesDone?: number;
  bytesTotal?: number;
  bytesDone?: number;
  bytesPerSec?: number;
  etaSec?: number;
  connections?: number;
  alreadyArchived?: number;
  storedBytes?: number;
  failed?: number;
  skipped?: number;
  lastError?: string;
  existing?: number;
  target?: string;
  damaged?: number;
  repaired?: number;
  missing?: number;
  orphans?: number;
}

export interface Job {
  id: string;
  kind: 'discover' | 'archive' | 'export' | 'verify' | 'index' | 'index-verify';
  accountId: string;
  state: 'running' | 'done' | 'failed' | 'canceled';
  progress: Progress;
  error?: { code: string; detail?: string };
  startedAt: string;
  finishedAt?: string;
}

export interface Settings {
  archiveRoot: string;
  language: 'auto' | 'de' | 'en';
  theme: 'auto' | 'light' | 'dark';
  resolvedLanguage: 'de' | 'en';
  version: string;
  /** Development mode (make dev): separate data dir, live reload. */
  dev: boolean;
  defaultExportDir: string;
}

export interface AccountInput {
  label: string;
  email: string;
  presetId?: string;
  server: Server;
  password: string;
  maxConns?: number;
}

export interface IndexStatus {
  exists: boolean;
  needsRebuild?: boolean;
  docs: number;
  sizeBytes: number;
  builtAt?: string;
  missing: number;
  error?: string;
}

export interface IndexFolder {
  id: number;
  name: string;
  delimiter: string;
  specialUse?: string;
  count: number;
}

export interface SearchParams {
  q?: string;
  from?: string;
  to?: string;
  subject?: string;
  body?: string;
  file?: string;
  folders?: number[];
  after?: string; // YYYY-MM-DD
  before?: string; // YYYY-MM-DD (inclusive)
  attachments?: boolean;
  minSize?: number;
  maxSize?: number;
  sort?: 'asc' | 'desc';
}

export interface Hit {
  id: number;
  date: string;
  fromAddr: string;
  fromName: string;
  to: string;
  subject: string;
  snippet: string;
  size: number;
  attachments: number;
  folders: number[];
  seen: boolean;
  flagged: boolean;
}

export interface StatBucket {
  key: string; // "2019" or "2019-03"
  count: number;
  bytes: number;
}

export interface StatParty {
  addr: string;
  name?: string;
  count: number;
  bytes: number;
}

export interface Stats {
  total: number;
  bytes: number;
  withAttachments: number;
  attachmentFiles: number;
  attachmentBytes: number;
  senders: number;
  first?: string;
  last?: string;
  years: StatBucket[];
  months: StatBucket[];
  topSenders: StatParty[];
  topRecipients: StatParty[];
  folders: { id: number; count: number; bytes: number }[];
  heatmap: number[][]; // [weekday Monday=0][hour]
  attachmentTypes: { type: string; count: number; bytes: number }[];
  largest: Hit[];
  yearsAvailable: number[];
  tookMs: number;
}

export interface SearchResult {
  hits: Hit[];
  total: number;
  next?: string;
  tookMs: number;
  folderCounts?: Record<number, number>;
  allCount: number;
}

export interface AddressSuggestion {
  addr: string;
  name?: string;
  sent: number;
  received: number;
}

export interface MailAddress {
  name?: string;
  addr: string;
}

export interface MailPart {
  index: number;
  contentType: string;
  filename?: string;
  contentId?: string;
  size: number;
  attachment: boolean;
  inline: boolean;
}

export interface MessageView {
  id: number;
  folders: number[];
  flags: string[] | null;
  size: number;
  message: {
    subject: string;
    date: string;
    from: MailAddress[] | null;
    to: MailAddress[] | null;
    cc: MailAddress[] | null;
    bcc?: MailAddress[] | null;
    replyTo?: MailAddress[] | null;
    messageId?: string;
    text: string;
    textOnly: boolean;
    truncated: boolean;
    problems?: string[];
  };
  html?: string;
  blockedImages: number;
  attachments: MailPart[];
  fileName: string;
}

/** Error with a stable backend code (translated as error.<code>). */
export class ApiError extends Error {
  constructor(
    public code: string,
    public detail?: string,
    public status?: number,
  ) {
    super(detail ? `${code}: ${detail}` : code);
  }
}

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  let res: Response;
  try {
    res = await fetch(path, {
      method,
      // Always JSON: the backend rejects other content types on writes (CSRF guard).
      headers: { 'Content-Type': 'application/json' },
      body: body === undefined ? (method === 'GET' ? undefined : '{}') : JSON.stringify(body),
    });
  } catch {
    throw new ApiError('network');
  }
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    const e = data?.error ?? {};
    throw new ApiError(e.code ?? 'unknown', e.detail, res.status);
  }
  return data as T;
}

function searchQuery(p: SearchParams, cursor?: string, limit = 100): string {
  const u = new URLSearchParams();
  for (const k of ['q', 'from', 'to', 'subject', 'body', 'file', 'after', 'before'] as const) {
    const v = p[k];
    if (v) u.set(k, v);
  }
  if (p.folders?.length) u.set('folders', p.folders.join(','));
  if (p.attachments) u.set('attachments', '1');
  if (p.minSize) u.set('minSize', String(p.minSize));
  if (p.maxSize) u.set('maxSize', String(p.maxSize));
  if (p.sort === 'asc') u.set('sort', 'asc');
  if (cursor) u.set('cursor', cursor);
  u.set('limit', String(limit));
  return u.toString();
}

/** GET with abort support (superseded searches are cancelled). */
async function requestGet<T>(path: string, signal?: AbortSignal): Promise<T> {
  let res: Response;
  try {
    res = await fetch(path, { signal });
  } catch (e) {
    if ((e as Error).name === 'AbortError') throw e;
    throw new ApiError('network');
  }
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    const e = data?.error ?? {};
    throw new ApiError(e.code ?? 'unknown', e.detail, res.status);
  }
  return data as T;
}

export const api = {
  settings: () => request<Settings>('GET', '/api/settings'),
  saveSettings: (s: Partial<Pick<Settings, 'archiveRoot' | 'language' | 'theme'>>) => request<Settings>('PUT', '/api/settings', s),
  pickFolder: (title: string, start?: string) =>
    request<{ path?: string; canceled?: boolean }>('POST', '/api/settings/pick-folder', { title, start }),
  openFolder: (accountId?: string, exportFolder = false) =>
    request<{ ok: boolean }>('POST', '/api/open', { accountId, export: exportFolder }),
  quit: () => request<{ ok: boolean }>('POST', '/api/quit'),

  providers: () => request<Preset[]>('GET', '/api/providers'),
  detect: (email: string) => request<Suggestion>('POST', '/api/providers/detect', { email }),

  accounts: () => request<Account[]>('GET', '/api/accounts'),
  createAccount: (a: AccountInput) =>
    request<{ account: Account; passwordPersisted: boolean }>('POST', '/api/accounts', a),
  updateAccount: (id: string, a: AccountInput) =>
    request<{ account: Account; passwordPersisted: boolean }>('PUT', `/api/accounts/${id}`, a),
  deleteAccount: (id: string) => request<{ ok: boolean }>('DELETE', `/api/accounts/${id}`),
  testAccount: (a: AccountInput & { accountId?: string }) =>
    request<{ ok: boolean; latencyMs: number }>('POST', '/api/accounts/test', a),
  folders: (id: string) => request<FolderInfo[]>('GET', `/api/accounts/${id}/folders`),
  discover: (id: string) => request<Job>('POST', `/api/accounts/${id}/discover`),
  archive: (id: string) => request<Job>('POST', `/api/accounts/${id}/archive`),
  verify: (id: string) => request<Job>('POST', `/api/accounts/${id}/verify`),
  export: (id: string, destination: string) => request<Job>('POST', `/api/accounts/${id}/export`, { destination }),

  indexStatus: (id: string) => request<IndexStatus>('GET', `/api/accounts/${id}/index`),
  buildIndex: (id: string) => request<Job>('POST', `/api/accounts/${id}/index`),
  verifyIndex: (id: string) => request<Job>('POST', `/api/accounts/${id}/index/verify`),
  removeIndex: (id: string) => request<{ ok: boolean }>('DELETE', `/api/accounts/${id}/index`),
  indexFolders: (id: string) => request<IndexFolder[]>('GET', `/api/accounts/${id}/index/folders`),
  search: (id: string, p: SearchParams, cursor?: string, limit = 100, signal?: AbortSignal) =>
    requestGet<SearchResult>(`/api/accounts/${id}/search?${searchQuery(p, cursor, limit)}`, signal),
  suggest: (id: string, q: string, role: 'from' | 'to', signal?: AbortSignal) =>
    requestGet<AddressSuggestion[]>(`/api/accounts/${id}/suggest?${new URLSearchParams({ q, role, limit: '8' })}`, signal),
  stats: (id: string, scope: { year?: number; folder?: number }, signal?: AbortSignal) => {
    const u = new URLSearchParams();
    if (scope.year) u.set('year', String(scope.year));
    if (scope.folder) u.set('folder', String(scope.folder));
    return requestGet<Stats>(`/api/accounts/${id}/stats?${u}`, signal);
  },
  message: (id: string, doc: number, images = false, signal?: AbortSignal) =>
    requestGet<MessageView>(`/api/accounts/${id}/messages/${doc}${images ? '?images=1' : ''}`, signal),
  partURL: (id: string, doc: number, part: number, download = false) =>
    `/api/accounts/${encodeURIComponent(id)}/messages/${doc}/parts/${part}${download ? '?download=1' : ''}`,
  rawURL: (id: string, doc: number) => `/api/accounts/${encodeURIComponent(id)}/messages/${doc}/raw`,

  jobs: () => request<Job[]>('GET', '/api/jobs'),
  cancelJob: (id: string) => request<{ ok: boolean }>('POST', `/api/jobs/${id}/cancel`),
};
