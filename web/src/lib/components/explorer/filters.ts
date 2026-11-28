import type { SearchParams } from '../../api';

/** Explorer state, kept in the URL so back/forward and reload work. */
export interface Filters {
  q: string;
  from: string;
  to: string;
  subject: string;
  body: string;
  file: string;
  folder: number | null;
  after: string;
  before: string;
  attachments: boolean;
  minMB: string;
  maxMB: string;
  sort: 'desc' | 'asc';
}

export const emptyFilters: Filters = {
  q: '',
  from: '',
  to: '',
  subject: '',
  body: '',
  file: '',
  folder: null,
  after: '',
  before: '',
  attachments: false,
  minMB: '',
  maxMB: '',
  sort: 'desc',
};

export function fromParams(p: URLSearchParams): Filters {
  const folder = Number(p.get('folder'));
  return {
    q: p.get('q') ?? '',
    from: p.get('from') ?? '',
    to: p.get('to') ?? '',
    subject: p.get('subject') ?? '',
    body: p.get('body') ?? '',
    file: p.get('file') ?? '',
    folder: Number.isFinite(folder) && folder > 0 ? folder : null,
    after: p.get('after') ?? '',
    before: p.get('before') ?? '',
    attachments: p.get('attachments') === '1',
    minMB: p.get('minMB') ?? '',
    maxMB: p.get('maxMB') ?? '',
    sort: p.get('sort') === 'asc' ? 'asc' : 'desc',
  };
}

export function toParams(f: Filters, msg: number | null): URLSearchParams {
  const p = new URLSearchParams();
  for (const k of ['q', 'from', 'to', 'subject', 'body', 'file', 'after', 'before', 'minMB', 'maxMB'] as const) {
    if (f[k]) p.set(k, f[k]);
  }
  if (f.folder) p.set('folder', String(f.folder));
  if (f.attachments) p.set('attachments', '1');
  if (f.sort === 'asc') p.set('sort', 'asc');
  if (msg) p.set('msg', String(msg));
  return p;
}

export function toSearch(f: Filters): SearchParams {
  const mb = (s: string) => {
    const n = parseFloat(s.replace(',', '.'));
    return Number.isFinite(n) && n > 0 ? Math.round(n * 1024 * 1024) : undefined;
  };
  return {
    q: f.q.trim(),
    from: f.from,
    to: f.to,
    subject: f.subject,
    body: f.body,
    file: f.file,
    folders: f.folder ? [f.folder] : undefined,
    after: f.after,
    before: f.before,
    attachments: f.attachments,
    minSize: mb(f.minMB),
    maxSize: mb(f.maxMB),
    sort: f.sort,
  };
}

/** Number of active filters besides the free text and folder. */
export function activeCount(f: Filters): number {
  return [f.from, f.to, f.subject, f.body, f.file, f.after || f.before, f.attachments, f.minMB || f.maxMB].filter(Boolean)
    .length;
}

function iso(d: Date): string {
  const p = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`;
}

export type Preset = '30d' | 'year' | 'lastYear' | 'older';

export function presetRange(p: Preset): { after: string; before: string } {
  const now = new Date();
  switch (p) {
    case '30d':
      return { after: iso(new Date(now.getTime() - 30 * 86400000)), before: '' };
    case 'year':
      return { after: `${now.getFullYear()}-01-01`, before: '' };
    case 'lastYear':
      return { after: `${now.getFullYear() - 1}-01-01`, before: `${now.getFullYear() - 1}-12-31` };
    case 'older':
      return { after: '', before: iso(new Date(now.getFullYear() - 5, now.getMonth(), now.getDate())) };
  }
}
