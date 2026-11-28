// Applies the theme before the first paint (no light flash in dark mode).
// The app's own setting is cached in localStorage by src/lib/theme.ts.
(function () {
  var pref = 'auto';
  try {
    pref = localStorage.getItem('mailarchive.theme') || 'auto';
  } catch (e) {
    /* storage unavailable: follow the OS */
  }
  var dark = pref === 'dark' || (pref !== 'light' && window.matchMedia('(prefers-color-scheme: dark)').matches);
  document.documentElement.dataset.theme = dark ? 'dark' : 'light';
})();
