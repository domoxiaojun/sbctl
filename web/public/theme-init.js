(function () {
  try {
    var pref = localStorage.getItem('sbctl-theme') || 'system';
    var dark = pref === 'dark' || (pref !== 'light' && window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches);
    var root = document.documentElement;
    root.classList.toggle('dark', dark);
    root.style.colorScheme = dark ? 'dark' : 'light';
  } catch {
    // ignore storage/media query errors in restricted contexts
  }
})();
