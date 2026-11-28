import { i18n } from './i18n/index.svelte';

export function formatNumber(n: number): string {
  return new Intl.NumberFormat(i18n.locale).format(n);
}

export function formatBytes(bytes: number): string {
  if (!bytes) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  const i = Math.min(units.length - 1, Math.floor(Math.log(bytes) / Math.log(1024)));
  const v = bytes / 1024 ** i;
  const digits = i === 0 || v >= 100 ? 0 : 1;
  return `${new Intl.NumberFormat(i18n.locale, { maximumFractionDigits: digits }).format(v)} ${units[i]}`;
}

/** Human duration like "1 Std. 5 Min." / "1 h 5 min"; rounds sensibly. */
export function formatDuration(sec: number): string {
  const de = i18n.lang === 'de';
  const u = de ? { h: 'Std.', m: 'Min.', s: 'Sek.' } : { h: 'h', m: 'min', s: 's' };
  sec = Math.max(0, Math.round(sec));
  if (sec < 60) return `${sec} ${u.s}`;
  const m = Math.round(sec / 60);
  if (m < 60) return `${m} ${u.m}`;
  const h = Math.floor(m / 60);
  const rest = m % 60;
  return rest ? `${h} ${u.h} ${rest} ${u.m}` : `${h} ${u.h}`;
}

export function formatDateTime(iso?: string): string {
  if (!iso) return '';
  return new Intl.DateTimeFormat(i18n.locale, { dateStyle: 'medium', timeStyle: 'short' }).format(new Date(iso));
}

/** Compact date for lists: time today, day+month this year, else full date. */
export function formatListDate(iso: string): string {
  const d = new Date(iso);
  const now = new Date();
  if (d.toDateString() === now.toDateString()) {
    return new Intl.DateTimeFormat(i18n.locale, { hour: '2-digit', minute: '2-digit' }).format(d);
  }
  if (d.getFullYear() === now.getFullYear()) {
    return new Intl.DateTimeFormat(i18n.locale, { day: 'numeric', month: 'short' }).format(d);
  }
  return new Intl.DateTimeFormat(i18n.locale, { day: '2-digit', month: '2-digit', year: 'numeric' }).format(d);
}

export function formatFullDate(iso: string): string {
  return new Intl.DateTimeFormat(i18n.locale, { dateStyle: 'full', timeStyle: 'short' }).format(new Date(iso));
}
