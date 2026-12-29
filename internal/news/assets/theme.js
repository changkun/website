// Before the first paint, so a page does not flash: the theme, whose key the
// home page, the blog and the library share. Only 'light' or 'dark' is a
// choice.
(function () {
  var t = null;
  try { t = localStorage.getItem('theme'); } catch (e) {}
  if (t !== 'light' && t !== 'dark') t = matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
  document.documentElement.setAttribute('data-theme', t);
})();
