import type { Summary } from './api';

/**
 * Share of the server's mails that have an intact archived copy, computed
 * from the exact pending list of the last scan. null if not known yet.
 */
export function archivedShare(s: Summary): { done: number; pct: number } | null {
  if (!s.pendingKnown) return null;
  const done = Math.max(0, s.serverMessages - s.pendingMessages);
  // Never round up to 100 % while anything is missing.
  const pct = s.serverMessages ? Math.floor((done / s.serverMessages) * 100) : 100;
  return { done, pct: s.pendingMessages > 0 ? Math.min(pct, 99) : pct };
}
