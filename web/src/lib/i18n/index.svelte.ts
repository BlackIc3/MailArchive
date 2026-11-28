import de, { type MessageKey } from './de';
import en from './en';

export type Lang = 'de' | 'en';
export type { MessageKey };

const dictionaries: Record<Lang, Record<MessageKey, string>> = { de, en };

function browserLang(): Lang {
  return navigator.language?.toLowerCase().startsWith('de') ? 'de' : 'en';
}

let current = $state<Lang>(browserLang());

export const i18n = {
  get lang(): Lang {
    return current;
  },
  set lang(l: Lang) {
    current = l;
    document.documentElement.lang = l;
  },
  /** BCP-47 tag for Intl formatting. */
  get locale(): string {
    return current === 'de' ? 'de-DE' : 'en-GB';
  },
};

/** Translate a key; {name} placeholders are replaced from params. */
export function t(key: MessageKey, params?: Record<string, string | number>): string {
  let s: string = dictionaries[current][key] ?? dictionaries.en[key] ?? key;
  if (params) {
    for (const [k, v] of Object.entries(params)) {
      s = s.replaceAll(`{${k}}`, String(v));
    }
  }
  return s;
}

/** Translate a dynamic key (e.g. from the backend), falling back if unknown. */
export function tDynamic(key: string, fallback: MessageKey, params?: Record<string, string | number>): string {
  return key in dictionaries.de ? t(key as MessageKey, params) : t(fallback, params);
}
