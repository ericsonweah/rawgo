// Synchronous FOUC-prevention initializer for <meta name="color-scheme">.
// Served from /static/theme-init.js to satisfy strict CSP `script-src 'self'`.
try {
  const meta = document.querySelector('meta[name="color-scheme"]');
  const saved = localStorage.getItem('color-scheme');
  if (meta && (saved === 'light' || saved === 'dark')) {
    meta.content = saved;
  }
} catch {
  // Ignore storage restrictions; CSS falls back cleanly to system `light dark`.
}
