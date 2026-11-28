// Light/dark theme: "auto" follows the OS (and its changes), "light" and
// "dark" override it. The choice is a backend setting; it's also cached in
// localStorage so public/theme.js can apply it before the first paint.

export type ThemePref = 'auto' | 'light' | 'dark';

const KEY = 'mailarchive.theme';
const media = window.matchMedia('(prefers-color-scheme: dark)');
let pref: ThemePref = 'auto';

function apply() {
  const dark = pref === 'dark' || (pref === 'auto' && media.matches);
  document.documentElement.dataset.theme = dark ? 'dark' : 'light';
}

media.addEventListener('change', apply);

export function setTheme(p: ThemePref | undefined) {
  pref = p === 'light' || p === 'dark' ? p : 'auto';
  try {
    localStorage.setItem(KEY, pref);
  } catch {
    /* storage unavailable: the setting still applies for this page */
  }
  apply();
}
