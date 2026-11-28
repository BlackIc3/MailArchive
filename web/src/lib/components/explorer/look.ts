import type { IndexFolder } from '../../api';

/** A stable hue per address, for avatars. */
export function avatarHue(addr: string): number {
  let h = 0;
  for (let i = 0; i < addr.length; i++) h = (h * 31 + addr.charCodeAt(i)) >>> 0;
  return h % 360;
}

/** One or two initials of a name ("Anna Schmidt" → "AS", "info@x.de" → "I"). */
export function initials(name: string): string {
  const words = name
    .replace(/<.*>|@.*$/, '')
    .split(/[\s._-]+/)
    .filter((w) => /\p{L}|\p{N}/u.test(w));
  if (words.length === 0) return '?';
  const first = [...words[0]][0] ?? '';
  const last = words.length > 1 ? ([...words[words.length - 1]][0] ?? '') : '';
  return (first + last).toUpperCase();
}

/** Icon name for a folder by its special use (or well-known name). */
export function folderIcon(f: Pick<IndexFolder, 'name' | 'specialUse'>): string {
  switch (f.specialUse) {
    case '\\Inbox':
      return 'inbox';
    case '\\Sent':
      return 'send';
    case '\\Drafts':
      return 'pencil';
    case '\\Trash':
      return 'trash';
    case '\\Junk':
      return 'spam';
    case '\\Archive':
    case '\\All':
      return 'archive';
  }
  return f.name.toUpperCase() === 'INBOX' ? 'inbox' : 'folder';
}
