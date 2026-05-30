// Reader-side helpers: theme switching, progress sync, bookmark add.
(function () {
  'use strict';

  // ---------- Theme ----------
  const THEME_KEY = 'booker.theme';
  const html = document.documentElement;
  const saved = localStorage.getItem(THEME_KEY);
  if (saved) html.setAttribute('data-theme', saved);
  const themeSel = document.getElementById('theme-select');
  if (themeSel) {
    themeSel.value = saved || 'auto';
    themeSel.addEventListener('change', () => {
      const v = themeSel.value;
      html.setAttribute('data-theme', v);
      localStorage.setItem(THEME_KEY, v);
    });
  }

  // ---------- Progress sync ----------
  const layout = document.querySelector('.chapter-layout');
  if (!layout) return;
  const slug = layout.dataset.book;
  const chapter = layout.dataset.chapter;
  const csrf = layout.dataset.csrf;
  const authed = layout.dataset.authed === '1';

  function scrollPct() {
    const h = document.documentElement.scrollHeight - window.innerHeight;
    if (h <= 0) return 0;
    return Math.max(0, Math.min(1, window.scrollY / h));
  }

  let lastSent = -1;
  let pending = false;
  async function sendProgress() {
    const pct = scrollPct();
    if (Math.abs(pct - lastSent) < 0.01) return;
    lastSent = pct;
    const payload = JSON.stringify({ chapter_id: chapter, scroll_pct: pct });
    if (authed) {
      try {
        await fetch('/api/books/' + encodeURIComponent(slug) + '/progress', {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
          body: payload,
          credentials: 'same-origin',
        });
      } catch (e) { /* ignore */ }
    } else {
      localStorage.setItem('booker.progress.' + slug, JSON.stringify({ chapter_id: chapter, scroll_pct: pct }));
    }
  }

  let scrollTimer = null;
  window.addEventListener('scroll', () => {
    if (scrollTimer) return;
    scrollTimer = setTimeout(() => {
      scrollTimer = null;
      sendProgress();
    }, 5000);
  });

  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'hidden') {
      if (authed && navigator.sendBeacon) {
        const blob = new Blob([JSON.stringify({ chapter_id: chapter, scroll_pct: scrollPct() })], { type: 'application/json' });
        navigator.sendBeacon('/api/books/' + encodeURIComponent(slug) + '/progress', blob);
      } else {
        sendProgress();
      }
    }
  });

  // ---------- Bookmark on heading ----------
  if (authed) {
    document.querySelectorAll('.chapter-body :is(h2,h3)').forEach(h => {
      if (!h.id) return;
      const btn = document.createElement('button');
      btn.textContent = '★';
      btn.className = 'bookmark-btn';
      btn.title = 'Bookmark this section';
      btn.style.cssText = 'margin-left:0.5em;font-size:0.7em;cursor:pointer;background:none;border:1px solid var(--border);padding:0 0.3em;border-radius:3px;';
      btn.addEventListener('click', async () => {
        try {
          await fetch('/api/books/' + encodeURIComponent(slug) + '/bookmarks', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
            body: JSON.stringify({ chapter_id: chapter, fragment: '#' + h.id, label: h.textContent.trim() }),
            credentials: 'same-origin',
          });
          btn.textContent = '★ saved';
          setTimeout(() => { btn.textContent = '★'; }, 1500);
        } catch (e) { /* ignore */ }
      });
      h.appendChild(btn);
    });
  }
})();
