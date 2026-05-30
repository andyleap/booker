// Minimal site-wide helpers: confirm-on-submit, theme persistence.
(function () {
  'use strict';
  function bind() {
    document.querySelectorAll('form[data-confirm]').forEach(form => {
      form.addEventListener('submit', e => {
        if (!confirm(form.dataset.confirm)) e.preventDefault();
      });
    });
  }
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', bind);
  } else {
    bind();
  }
})();
