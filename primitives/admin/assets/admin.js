// RawGo Admin Progressive Enhancement Runtime (Zero-Dependency Vanilla ESM)
// Drives 1:1 WordPress Core (wp-admin + Block Editor) interactive affordances under strict CSP:
// zero inline styles, zero inline event handlers, 100% class / data-* / aria-* state transitions.

(function initRawGoAdmin() {
  'use strict';

  if (typeof document === 'undefined') return;

  const prefix = document.body?.dataset?.adminPrefix || '/admin';
  const getPageCSRF = () => document.body?.dataset?.rgCsrf || '';
  const getPageEpoch = () =>
    document.querySelector('meta[name="sdspa-epoch"]')?.getAttribute('content') ||
    document.body?.dataset?.rgEpoch ||
    '0';
  const getCurrentUserID = () => document.body?.dataset?.rgUserId || '';
  const getCurrentLayout = () =>
    document.documentElement?.dataset?.sdspaLayout ||
    (document.body?.classList?.contains('is-fullscreen-mode') ? 'wp-fullscreen-editor' : 'wp-admin');

  let navigateAdminSDSPA = (url) => {
    window.location.assign(url);
    return Promise.resolve(false);
  };
  const navigateAdminSPA = (url, opts) => navigateAdminSDSPA(url, opts);
  const pendingModalToasts = [];
  const copyFeedbackTimers = new WeakMap();
  let lastCopyAnnouncement = '';

  function announcePolite(msg) {
    if (!msg) return;
    if (typeof document.ariaNotify === 'function') {
      try {
        document.ariaNotify(msg);
        return;
      } catch {
        // Fall back to live region below
      }
    }
    const liveAnnouncer = document.getElementById('rg-a11y-announcer');
    if (!liveAnnouncer) return;
    liveAnnouncer.textContent = '';
    setTimeout(() => {
      liveAnnouncer.textContent = msg;
    }, 60);
  }

  // 1. Permanent Shell & Dialog Helpers (idempotent across SDSPA outlet & layout swaps)
  const supportsClosedBy =
    typeof HTMLDialogElement !== 'undefined' && 'closedBy' in HTMLDialogElement.prototype;

  function bindDialogsAndShellControls() {
    const pageCSRF = getPageCSRF();
    for (const dlg of document.querySelectorAll('dialog')) {
      if (dlg.dataset.rgDialogBound !== '1') {
        dlg.dataset.rgDialogBound = '1';
        dlg.addEventListener('close', () => {
          dlg.returnValue = '';
        });
        if (!supportsClosedBy && dlg.getAttribute('closedby') === 'any') {
          let downOutside = false;
          const isOutside = (ev) => {
            const rect = dlg.getBoundingClientRect();
            return (
              ev.clientX < rect.left ||
              ev.clientX > rect.right ||
              ev.clientY < rect.top ||
              ev.clientY > rect.bottom
            );
          };
          dlg.addEventListener('pointerdown', (ev) => {
            downOutside = isOutside(ev);
          });
          dlg.addEventListener('pointerup', (ev) => {
            if (downOutside && isOutside(ev)) {
              dlg.close('dismiss');
            }
            downOutside = false;
          });
        }
      }
      if (dlg.dataset.rgAutoOpen === 'true' && typeof dlg.showModal === 'function' && !dlg.open) {
        dlg.showModal();
      }
    }

    for (const btn of document.querySelectorAll('[data-rg-open-drawer]')) {
      if (btn.dataset.rgBound === '1') continue;
      btn.dataset.rgBound = '1';
      btn.addEventListener('click', () => {
        const target = document.getElementById(btn.dataset.rgOpenDrawer || '');
        if (target && typeof target.showModal === 'function' && !target.open) {
          target.showModal();
          btn.setAttribute('aria-expanded', 'true');
          target.addEventListener(
            'close',
            () => {
              btn.setAttribute('aria-expanded', 'false');
            },
            { once: true },
          );
        }
      });
    }

    for (const btn of document.querySelectorAll('[data-rg-close-dialog]')) {
      if (btn.dataset.rgBound === '1') continue;
      btn.dataset.rgBound = '1';
      btn.addEventListener('click', () => {
        const target = document.getElementById(btn.dataset.rgCloseDialog || '');
        if (target && target.open) target.close('cancel');
      });
    }

    for (const pwBtn of document.querySelectorAll('[data-rg-toggle-pw]')) {
      if (pwBtn.dataset.rgBound === '1') continue;
      pwBtn.dataset.rgBound = '1';
      pwBtn.addEventListener('click', () => {
        const inp = document.getElementById(pwBtn.dataset.rgTogglePw || '');
        if (!inp) return;
        const show = inp.type === 'password';
        inp.type = show ? 'text' : 'password';
        pwBtn.setAttribute('aria-label', show ? 'Hide password' : 'Show password');
      });
    }

    const foldBtn = document.querySelector('[data-rg-toggle-sidebar]');
    if (foldBtn && foldBtn.dataset.rgBound !== '1') {
      foldBtn.dataset.rgBound = '1';
      foldBtn.addEventListener('click', async () => {
        const curAttr = document.body.dataset.rgSidebarFolded;
        const autoFolded = window.innerWidth >= 783 && window.innerWidth <= 960 && curAttr !== 'false';
        const currentlyFolded = curAttr === 'true' || autoFolded;
        const nextFolded = !currentlyFolded;
        document.body.dataset.rgSidebarFolded = nextFolded ? 'true' : 'false';
        foldBtn.setAttribute('aria-expanded', String(!nextFolded));
        try {
          const headers = { 'Content-Type': 'application/json', Accept: 'application/json' };
          if (pageCSRF) headers['X-CSRF-Token'] = pageCSRF;
          await fetch(`${prefix}/api/preferences`, {
            method: 'POST',
            headers,
            credentials: 'same-origin',
            body: JSON.stringify({ sidebar_folded: nextFolded }),
          });
        } catch {
          // Non-blocking preference persistence
        }
      });
    }
  }
  bindDialogsAndShellControls();

  // 4. Screen Options & Contextual Help Hanging Tabs (delegated so SDSPA swaps work seamlessly)
  document.addEventListener('click', (ev) => {
    const btn = ev.target.closest?.('[data-rg-screen-tab]');
    if (!btn) return;
    const screenMeta = document.getElementById('screen-meta');
    if (!screenMeta) return;
    const panelId = btn.dataset.rgScreenTab || '';
    const panel = document.getElementById(panelId);
    if (!panel) return;
    const screenTabBtns = Array.from(document.querySelectorAll('[data-rg-screen-tab]'));
    const willOpen = panel.hidden || screenMeta.hidden;
    for (const other of screenTabBtns) {
      const otherPanel = document.getElementById(other.dataset.rgScreenTab || '');
      if (otherPanel) otherPanel.hidden = true;
      other.setAttribute('aria-expanded', 'false');
    }
    if (willOpen) {
      screenMeta.hidden = false;
      panel.hidden = false;
      btn.setAttribute('aria-expanded', 'true');
    } else {
      screenMeta.hidden = true;
    }
  });

  // 5. Dismissible Notices (.notice-dismiss) & Collapsible Postboxes (.handlediv)
  document.addEventListener('click', (ev) => {
    const dismissBtn = ev.target.closest?.('[data-rg-dismiss-notice]');
    if (dismissBtn) {
      dismissBtn.closest('.notice, .rg-alert')?.remove();
      return;
    }
    const postboxBtn = ev.target.closest?.('[data-rg-toggle-postbox]');
    if (postboxBtn) {
      const box = postboxBtn.closest('.postbox');
      if (box) {
        const closed = box.classList.toggle('closed');
        postboxBtn.setAttribute('aria-expanded', String(!closed));
      }
      return;
    }
    const rowToggle = ev.target.closest?.('.toggle-row');
    if (rowToggle) {
      rowToggle.closest('tr')?.classList.toggle('is-expanded');
    }
  });

  // 7. Global Command Palette (Cmd/Ctrl + K)
  const paletteDialog = document.getElementById('rg-cmd-palette');
  const cmdInput = document.getElementById('rg-palette-input') || document.getElementById('rg-cmd-input');
  const cmdResults = document.getElementById('rg-palette-results') || document.getElementById('rg-cmd-results');
  let activeHitIdx = -1;

  function syncPaletteHighlight() {
    if (!cmdResults) return;
    const items = Array.from(cmdResults.querySelectorAll('li[data-hit="true"]'));
    items.forEach((li, i) => {
      if (i === activeHitIdx) {
        li.setAttribute('aria-selected', 'true');
        li.scrollIntoView?.({ block: 'nearest' });
      } else {
        li.removeAttribute('aria-selected');
      }
    });
  }

  async function runPaletteSearch(query) {
    if (!cmdResults) return;
    try {
      const resp = await fetch(`${prefix}/api/search?q=${encodeURIComponent(query || '')}`, {
        headers: { Accept: 'application/json' },
        credentials: 'same-origin',
      });
      if (!resp.ok) return;
      const payload = await resp.json();
      const hits = Array.isArray(payload.results) ? payload.results : [];
      cmdResults.replaceChildren();
      activeHitIdx = hits.length > 0 ? 0 : -1;
      if (hits.length === 0) {
        const empty = document.createElement('li');
        empty.className = 'description';
        empty.textContent = 'No matching items found.';
        cmdResults.appendChild(empty);
        return;
      }
      hits.forEach((hit, idx) => {
        const li = document.createElement('li');
        li.dataset.hit = 'true';
        if (idx === 0) li.setAttribute('aria-selected', 'true');
        const a = document.createElement('a');
        a.href = hit.url || prefix;
        const left = document.createElement('span');
        left.textContent = hit.title || hit.id;
        const right = document.createElement('span');
        right.className = 'description';
        right.textContent = hit.kind || 'item';
        a.append(left, right);
        li.appendChild(a);
        cmdResults.appendChild(li);
      });
    } catch {
      // Graceful fallback
    }
  }

  function openPalette() {
    if (!paletteDialog || typeof paletteDialog.showModal !== 'function') return;
    if (!paletteDialog.open) paletteDialog.showModal();
    if (cmdInput) {
      cmdInput.focus();
      runPaletteSearch(cmdInput.value);
    }
  }

  for (const btn of document.querySelectorAll('[data-rg-open-palette]')) {
    btn.addEventListener('click', openPalette);
  }
  for (const btn of document.querySelectorAll('[data-rg-close-palette]')) {
    btn.addEventListener('click', () => paletteDialog?.close());
  }
  if (cmdInput) {
    let timer = null;
    cmdInput.addEventListener('input', () => {
      clearTimeout(timer);
      timer = setTimeout(() => runPaletteSearch(cmdInput.value), 100);
    });
    cmdInput.addEventListener('keydown', (ev) => {
      if (!cmdResults) return;
      const items = Array.from(cmdResults.querySelectorAll('li[data-hit="true"]'));
      if (items.length === 0) return;
      if (ev.key === 'ArrowDown') {
        ev.preventDefault();
        activeHitIdx = (activeHitIdx + 1) % items.length;
        syncPaletteHighlight();
      } else if (ev.key === 'ArrowUp') {
        ev.preventDefault();
        activeHitIdx = (activeHitIdx - 1 + items.length) % items.length;
        syncPaletteHighlight();
      } else if (ev.key === 'Enter' && activeHitIdx >= 0 && activeHitIdx < items.length) {
        const link = items[activeHitIdx].querySelector('a');
        if (link?.href) {
          ev.preventDefault();
          paletteDialog?.close();
          navigateAdminSDSPA(link.href);
        }
      }
    });
  }
  document.addEventListener('keydown', (ev) => {
    if ((ev.metaKey || ev.ctrlKey) && ev.key.toLowerCase() === 'k') {
      ev.preventDefault();
      openPalette();
    }
  });

  // 8–18. Per-Screen Interactive Controllers (mounted idempotently & disposed cleanly on SDSPA navigations)
  let activeScreenAbort = null;
  let activeLockReleaseFn = null;
  let pendingConfirmTarget = null;

  function disposeActiveScreen() {
    pendingConfirmTarget = null;
    if (activeScreenAbort) {
      activeScreenAbort.abort();
      activeScreenAbort = null;
    }
    if (typeof activeLockReleaseFn === 'function') {
      const relFn = activeLockReleaseFn;
      activeLockReleaseFn = null;
      relFn();
    }
  }

  function mountAdminScreen(root = document, externalSignal = null) {
    if (root === document && !externalSignal) {
      disposeActiveScreen();
      activeScreenAbort = new AbortController();
    } else if (!activeScreenAbort) {
      activeScreenAbort = new AbortController();
    }
    const signal = externalSignal || activeScreenAbort.signal;
    const scopeRoot = root && typeof root.querySelectorAll === 'function' ? root : document;
    const pageCSRF = getPageCSRF();

    bindDialogsAndShellControls();

    const mediaUploader = document.getElementById('rg-media-uploader');
    if (mediaUploader && new URLSearchParams(window.location.search).get('upload') === '1') {
      mediaUploader.hidden = false;
    }
    for (const upBtn of document.querySelectorAll('[data-rg-toggle-uploader]')) {
      if (upBtn.dataset.rgBound === '1') continue;
      upBtn.dataset.rgBound = '1';
      upBtn.addEventListener('click', () => {
        const target = document.getElementById(upBtn.dataset.rgToggleUploader || '');
        if (target) target.hidden = !target.hidden;
      });
    }

  // 8. List Tables: Select-All Checkboxes, Inline Quick Edit (tr.inline-edit-row), & Bulk Edit
  for (const selectAll of document.querySelectorAll('[data-rg-select-all]')) {
    if (selectAll.dataset.rgBound === '1') continue;
    selectAll.dataset.rgBound = '1';
    const targetSpec = selectAll.dataset.rgSelectAll || '';
    const getRowBoxes = () => {
      if (targetSpec.startsWith('.')) return Array.from(document.querySelectorAll(targetSpec));
      if (targetSpec && targetSpec !== 'true') {
        return Array.from(document.querySelectorAll(`input[name="ids"][form="${targetSpec}"], form#${targetSpec} input[name="ids"]`));
      }
      return Array.from(document.querySelectorAll('input[name="ids"]'));
    };
    selectAll.addEventListener('change', () => {
      for (const box of getRowBoxes()) box.checked = selectAll.checked;
      for (const peer of document.querySelectorAll('[data-rg-select-all]')) {
        if (peer !== selectAll) peer.checked = selectAll.checked;
      }
    });
  }

  function closeAllQuickEditRows() {
    for (const openRow of document.querySelectorAll('tr.inline-edit-row:not([hidden]), .rg-dash-comment-reply:not([hidden])')) {
      openRow.hidden = true;
      const parentId = openRow.dataset.parentRow;
      if (parentId) {
        const parentRow = document.getElementById(parentId);
        if (parentRow) parentRow.hidden = false;
      }
    }
    for (const b of document.querySelectorAll('[data-rg-quick-edit-toggle][aria-expanded="true"]')) {
      b.setAttribute('aria-expanded', 'false');
    }
  }

  for (const toggleBtn of document.querySelectorAll('[data-rg-quick-edit-toggle]')) {
    if (toggleBtn.dataset.rgBound === '1') continue;
    toggleBtn.dataset.rgBound = '1';
    toggleBtn.addEventListener('click', () => {
      const rowID = toggleBtn.dataset.rgQuickEditToggle || '';
      const row = document.getElementById(rowID);
      if (!row) return;
      const willOpen = row.hidden;
      closeAllQuickEditRows();
      if (willOpen) {
        const parentId = row.dataset.parentRow;
        if (parentId) {
          const parentRow = document.getElementById(parentId);
          if (parentRow) parentRow.hidden = true;
        }
        row.hidden = false;
        toggleBtn.setAttribute('aria-expanded', 'true');
        row.querySelector('input[name="title"], input[name="name"], textarea')?.focus();
      }
    });
  }

  for (const cancelBtn of document.querySelectorAll('[data-rg-quick-edit-cancel]')) {
    if (cancelBtn.dataset.rgBound === '1') continue;
    cancelBtn.dataset.rgBound = '1';
    cancelBtn.addEventListener('click', () => {
      const rowID = cancelBtn.dataset.rgQuickEditCancel || '';
      const row = document.getElementById(rowID);
      if (row) {
        row.hidden = true;
        const parentId = row.dataset.parentRow;
        if (parentId) {
          const parentRow = document.getElementById(parentId);
          if (parentRow) parentRow.hidden = false;
        }
      }
    });
  }

  function syncBulkTitlesList() {
    const listEl = document.querySelector('[data-rg-bulk-titles]');
    if (!listEl) return;
    listEl.replaceChildren();
    const checked = Array.from(document.querySelectorAll('.rg-cms-row-check:checked'));
    for (const cb of checked) {
      const tr = cb.closest('tr');
      const titleText = tr?.querySelector('.row-title')?.textContent?.trim() || cb.value;
      const item = document.createElement('div');
      item.className = 'ntdelitem';
      item.setAttribute('role', 'listitem');
      const rmBtn = document.createElement('button');
      rmBtn.type = 'button';
      rmBtn.className = 'ntdelbutton';
      rmBtn.setAttribute('aria-label', `Remove "${titleText}" from bulk edit`);
      rmBtn.textContent = '×';
      rmBtn.addEventListener('click', () => {
        cb.checked = false;
        syncBulkTitlesList();
      });
      const span = document.createElement('span');
      span.textContent = titleText;
      item.append(rmBtn, span);
      listEl.appendChild(item);
    }
  }

  const bulkEditPanel = document.getElementById('rg-bulk-edit-panel') || document.querySelector('[data-rg-bulk-edit-panel]');
  const bulkSelects = Array.from(document.querySelectorAll('[data-rg-bulk-action-select]'));
  if (bulkEditPanel && bulkSelects.length > 0) {
    for (const selEl of bulkSelects) {
      if (selEl.dataset.rgBound === '1') continue;
      selEl.dataset.rgBound = '1';
      selEl.addEventListener('change', () => {
        const isEdit = selEl.value === 'edit' || selEl.value === 'bulk_edit';
        for (const peer of bulkSelects) {
          if (peer !== selEl) peer.value = selEl.value;
        }
        if (isEdit) {
          syncBulkTitlesList();
        } else {
          bulkEditPanel.hidden = true;
        }
      });
    }
    for (const cb of document.querySelectorAll('.rg-cms-row-check, [data-rg-select-all=".rg-cms-row-check"]')) {
      if (cb.dataset.rgBulkSyncBound === '1') continue;
      cb.dataset.rgBulkSyncBound = '1';
      cb.addEventListener('change', syncBulkTitlesList);
    }
    const closeBulkBtn = document.querySelector('[data-rg-close-bulk-edit]');
    if (closeBulkBtn && closeBulkBtn.dataset.rgBound !== '1') {
      closeBulkBtn.dataset.rgBound = '1';
      closeBulkBtn.addEventListener('click', () => {
        bulkEditPanel.hidden = true;
        for (const peer of bulkSelects) peer.value = '';
        bulkSelects[0]?.focus();
      });
    }
    const bulkForm = document.getElementById('rg-cms-bulk-form');
    if (bulkForm && bulkForm.dataset.rgBulkEditBound !== '1') {
      bulkForm.dataset.rgBulkEditBound = '1';
      bulkForm.addEventListener('submit', (ev) => {
        const submitter = ev.submitter;
        const activeAction = bulkSelects.find((s) => s.value)?.value || '';
        const isEditAction = activeAction === 'edit' || activeAction === 'bulk_edit';
        const isApplyClick = submitter && (submitter.id === 'doaction' || submitter.id === 'doaction2');
        if (isEditAction && isApplyClick && bulkEditPanel.hidden) {
          ev.preventDefault();
          closeAllQuickEditRows();
          syncBulkTitlesList();
          bulkEditPanel.hidden = false;
          bulkEditPanel.querySelector('select, input, textarea')?.focus();
          return;
        }
        if (!bulkEditPanel.hidden && bulkSelects[0] && !bulkSelects[0].value) {
          bulkSelects[0].value = 'edit';
        }
      });
    }
  }

  // 9. Copy-to-Clipboard, Visibility Password Reveal & Destructive Confirmations
  for (const copyBtn of document.querySelectorAll('[data-rg-copy-target]')) {
    if (copyBtn.hasAttribute('command') || copyBtn.dataset.rgCopyBound === '1') continue;
    copyBtn.dataset.rgCopyBound = '1';
    copyBtn.addEventListener('click', async () => {
      const target = document.getElementById(copyBtn.dataset.rgCopyTarget || '');
      if (!target) return;
      const text = target.value || target.textContent || '';
      const orig = copyBtn.textContent;
      try {
        await navigator.clipboard.writeText(text);
        copyBtn.textContent = 'Copied!';
      } catch {
        target.select?.();
        copyBtn.textContent = 'Selected';
      }
      setTimeout(() => {
        copyBtn.textContent = orig;
      }, 1500);
    });
  }

  const visSelect = document.querySelector('[data-rg-visibility-select]');
  const pwWrap = document.querySelector('[data-rg-password-field]');
  if (visSelect && pwWrap) {
    visSelect.addEventListener('change', () => {
      pwWrap.hidden = visSelect.value !== 'password';
    });
  }

  const confirmDialog = document.getElementById('rg-confirm-dialog');
  const confirmMsgEl = document.getElementById('rg-confirm-message');
  const confirmAcceptBtn = document.getElementById('rg-confirm-accept');

  if (confirmAcceptBtn && confirmDialog) {
    confirmAcceptBtn.addEventListener(
      'click',
      () => {
        const target = pendingConfirmTarget;
        pendingConfirmTarget = null;
        confirmDialog.close('confirm');
        if (!target) return;
        if (target.tagName === 'A' && target.href) {
          navigateAdminSDSPA(target.href);
          return;
        }
        const form = target.form || target.closest('form');
        if (form) {
          target.dataset.rgConfirmedBypass = 'true';
          if (typeof form.requestSubmit === 'function') {
            form.requestSubmit(target);
          } else {
            form.submit();
          }
        } else if (target.tagName === 'BUTTON') {
          target.dataset.rgConfirmedBypass = 'true';
          target.click();
        }
      },
      { signal },
    );
    confirmDialog.addEventListener(
      'close',
      () => {
        if (confirmDialog.returnValue !== 'confirm') {
          pendingConfirmTarget = null;
        }
      },
      { signal },
    );
  }

  document.addEventListener('click', (ev) => {
    const confirmBtn = ev.target.closest?.('button[data-rg-confirm], a[data-rg-confirm]');
    if (!confirmBtn) return;
    if (confirmBtn.dataset.rgConfirmedBypass === 'true') {
      delete confirmBtn.dataset.rgConfirmedBypass;
      return;
    }
    const msg = confirmBtn.dataset.rgConfirm || 'Are you sure?';
    if (confirmDialog && typeof confirmDialog.showModal === 'function') {
      ev.preventDefault();
      pendingConfirmTarget = confirmBtn;
      if (confirmMsgEl) confirmMsgEl.textContent = msg;
      if (!confirmDialog.open) confirmDialog.showModal();
      return;
    }
    if (typeof window.confirm === 'function' && !window.confirm(msg)) {
      ev.preventDefault();
    }
  }, { signal });

  // 10. Post-Interaction Form Validation (:user-invalid + ARIA live sync)
  let supportsUserInvalid = false;
  try {
    supportsUserInvalid = CSS.supports('selector(:user-invalid)');
  } catch {
    supportsUserInvalid = false;
  }

  function linkFieldError(el, shown) {
    const errorId = el.dataset?.error;
    if (!errorId) return;
    const ids = (el.getAttribute('aria-describedby') || '')
      .split(/\s+/)
      .filter((id) => id && id !== errorId);
    if (shown) ids.push(errorId);
    if (ids.length) el.setAttribute('aria-describedby', ids.join(' '));
    else el.removeAttribute('aria-describedby');
  }

  function syncFieldAria(el, shouldAnnounce = false) {
    if (!el?.matches?.('input, select, textarea')) return;
    if (typeof el.checkValidity !== 'function') return;
    const isUserInvalid = supportsUserInvalid ? el.matches(':user-invalid') : !el.validity.valid;
    if (isUserInvalid) {
      el.setAttribute('aria-invalid', 'true');
      if (!supportsUserInvalid) el.classList.add('user-invalid-fallback');
      linkFieldError(el, true);
      if (shouldAnnounce) {
        const lbl = el.labels?.[0]?.textContent?.trim() || el.name || 'Field';
        announcePolite(`${lbl}: ${el.validationMessage || 'Invalid value'}`);
      }
    } else if (el.getAttribute('aria-invalid') !== 'true' || el.validity.valid) {
      el.setAttribute('aria-invalid', 'false');
      el.classList.remove('user-invalid-fallback');
      linkFieldError(el, false);
    }
  }

  document.addEventListener('blur', (ev) => {
    if (ev.target?.matches?.('input, select, textarea') && ev.target.value !== '') {
      syncFieldAria(ev.target, true);
    }
  }, { capture: true, signal });
  document.addEventListener('input', (ev) => {
    if (ev.target?.getAttribute?.('aria-invalid') === 'true') syncFieldAria(ev.target, false);
  }, { signal });

  // 11. Collaborative CRDT Presence & Operation Broadcaster
  const collabForm = document.querySelector('[data-rg-collab-endpoint]');
  let broadcastCollabOp = () => {};
  if (collabForm) {
    const endpoint = collabForm.dataset.rgCollabEndpoint;
    let opTimer = null;
    broadcastCollabOp = (op) => {
      if (!endpoint) return;
      clearTimeout(opTimer);
      opTimer = setTimeout(() => {
        const headers = { 'Content-Type': 'application/json', Accept: 'application/json' };
        if (pageCSRF) headers['X-CSRF-Token'] = pageCSRF;
        fetch(endpoint, {
          method: 'POST',
          headers,
          credentials: 'same-origin',
          body: JSON.stringify(op),
        }).catch(() => {});
      }, 250);
    };
  }

  // 12. Dedicated 1:1 Gutenberg Block Editor Surface + Structured Block Composer
  const blocksTextarea = document.querySelector('textarea[name="blocks_json"]');
  const composerMount = document.querySelector('[data-rg-block-composer]');
  const gbShell = document.querySelector('[data-rg-gutenberg]');
  let insertMediaBlockHook = null;

  if (gbShell) {
    // Header dropdown menus (Preview viewport & Options ⋮)
    const closeAllGbMenus = (exceptId = '') => {
      for (const btn of gbShell.querySelectorAll('[data-rg-gb-menu]')) {
        const menuId = btn.dataset.rgGbMenu || '';
        const menu = document.getElementById(menuId);
        if (menuId !== exceptId && menu) {
          menu.hidden = true;
          btn.setAttribute('aria-expanded', 'false');
        }
      }
    };
    for (const btn of gbShell.querySelectorAll('[data-rg-gb-menu]')) {
      btn.addEventListener('click', (ev) => {
        ev.stopPropagation();
        const menuId = btn.dataset.rgGbMenu || '';
        const menu = document.getElementById(menuId);
        if (!menu) return;
        const willOpen = menu.hidden;
        closeAllGbMenus(menuId);
        menu.hidden = !willOpen;
        btn.setAttribute('aria-expanded', String(willOpen));
      });
    }
    document.addEventListener('click', () => closeAllGbMenus(), { signal });

    // Device Preview Viewport switcher (Desktop / Tablet / Mobile)
    const canvasWrap = gbShell.querySelector('[data-rg-gb-canvas-wrap]');
    for (const vpBtn of gbShell.querySelectorAll('[data-rg-gb-viewport]')) {
      vpBtn.addEventListener('click', () => {
        if (canvasWrap) canvasWrap.dataset.viewport = vpBtn.dataset.rgGbViewport || 'desktop';
        closeAllGbMenus();
      });
    }

    // Fullscreen mode toggle in Options (⋮)
    gbShell.querySelector('[data-rg-gb-fullscreen-toggle]')?.addEventListener('click', () => {
      document.body.classList.toggle('is-fullscreen-mode');
      closeAllGbMenus();
    });

    // Copy all blocks in Options (⋮)
    gbShell.querySelector('[data-rg-gb-copy-blocks]')?.addEventListener('click', async () => {
      if (blocksTextarea) {
        try {
          await navigator.clipboard.writeText(blocksTextarea.value);
          announcePolite('Copied all blocks to clipboard.');
        } catch {
          // Ignore clipboard permissions in headless
        }
      }
      closeAllGbMenus();
    });

    // Left 350px Secondary Sidebar (+ Inserter & Document Overview)
    const secondarySidebar = document.getElementById('rg-gb-secondary-sidebar');
    const inserterPane = document.getElementById('rg-gb-pane-inserter');
    const overviewPane = document.getElementById('rg-gb-pane-overview');
    const inserterBtn = gbShell.querySelector('[data-rg-gb-toggle="inserter"]');
    const overviewBtn = gbShell.querySelector('[data-rg-gb-toggle="overview"]');

    function setLeftPane(which) {
      if (!secondarySidebar) return;
      if (!which) {
        secondarySidebar.hidden = true;
        inserterBtn?.setAttribute('aria-expanded', 'false');
        overviewBtn?.setAttribute('aria-expanded', 'false');
        return;
      }
      const alreadySame =
        !secondarySidebar.hidden &&
        ((which === 'inserter' && inserterPane && !inserterPane.hidden) ||
          (which === 'overview' && overviewPane && !overviewPane.hidden));
      if (alreadySame) {
        setLeftPane('');
        return;
      }
      secondarySidebar.hidden = false;
      if (inserterPane) inserterPane.hidden = which !== 'inserter';
      if (overviewPane) overviewPane.hidden = which !== 'overview';
      inserterBtn?.setAttribute('aria-expanded', String(which === 'inserter'));
      overviewBtn?.setAttribute('aria-expanded', String(which === 'overview'));
    }

    inserterBtn?.addEventListener('click', () => setLeftPane('inserter'));
    overviewBtn?.addEventListener('click', () => setLeftPane('overview'));
    for (const cBtn of gbShell.querySelectorAll('[data-rg-gb-close-secondary]')) {
      cBtn.addEventListener('click', () => setLeftPane(''));
    }

    // Inserter sub-tabs (Blocks / Patterns / Media)
    const inserterTabs = Array.from(gbShell.querySelectorAll('[data-rg-gb-inserter-tab]'));
    for (const tab of inserterTabs) {
      tab.addEventListener('click', () => {
        const target = tab.dataset.rgGbInserterTab;
        for (const t of inserterTabs) t.setAttribute('aria-selected', String(t === tab));
        for (const body of gbShell.querySelectorAll('[data-rg-gb-inserter-body]')) {
          body.hidden = body.dataset.rgGbInserterBody !== target;
        }
      });
    }

    // Overview sub-tabs (List View / Outline)
    const overviewTabs = Array.from(gbShell.querySelectorAll('[data-rg-gb-overview-tab]'));
    for (const tab of overviewTabs) {
      tab.addEventListener('click', () => {
        const target = tab.dataset.rgGbOverviewTab;
        for (const t of overviewTabs) t.setAttribute('aria-selected', String(t === tab));
        for (const body of gbShell.querySelectorAll('[data-rg-gb-overview-body]')) {
          body.hidden = body.dataset.rgGbOverviewBody !== target;
        }
      });
    }

    // Inserter search filter
    const inserterFilter = document.getElementById('rg-gb-inserter-filter');
    inserterFilter?.addEventListener('input', () => {
      const q = inserterFilter.value.trim().toLowerCase();
      for (const tile of gbShell.querySelectorAll('[data-rg-insert-block]')) {
        const label = tile.textContent?.toLowerCase() || '';
        tile.hidden = q !== '' && !label.includes(q);
      }
    });

    // Right 280px Settings Inspector toggle + Post/Block tabs + Pre-Publish Drawer
    const inspector = document.getElementById('rg-gb-inspector');
    const inspectorToggleBtns = Array.from(gbShell.querySelectorAll('[data-rg-gb-toggle="inspector"]'));
    for (const btn of inspectorToggleBtns) {
      btn.addEventListener('click', () => {
        if (!inspector) return;
        const willHide = !inspector.hidden;
        inspector.hidden = willHide;
        for (const b of inspectorToggleBtns) {
          if (b.hasAttribute('aria-pressed')) b.setAttribute('aria-pressed', String(!willHide));
        }
      });
    }

    const inspectorTabs = Array.from(gbShell.querySelectorAll('[data-rg-gb-inspector-tab]'));
    for (const tab of inspectorTabs) {
      tab.addEventListener('click', () => {
        const target = tab.dataset.rgGbInspectorTab;
        for (const t of inspectorTabs) t.setAttribute('aria-selected', String(t === tab));
        for (const body of gbShell.querySelectorAll('[data-rg-gb-inspector-body]')) {
          body.hidden = body.dataset.rgGbInspectorBody !== target;
        }
      });
    }

    const prePubPanel = document.getElementById('rg-gb-prepublish-panel');
    const mainInspPanel = document.getElementById('rg-gb-inspector-main');
    gbShell.querySelector('[data-rg-gb-open-prepublish]')?.addEventListener('click', () => {
      if (inspector) inspector.hidden = false;
      if (prePubPanel) prePubPanel.hidden = false;
      if (mainInspPanel) mainInspPanel.hidden = true;
    });
    gbShell.querySelector('[data-rg-gb-close-prepublish]')?.addEventListener('click', () => {
      if (prePubPanel) prePubPanel.hidden = true;
      if (mainInspPanel) mainInspPanel.hidden = false;
    });
  }

  if (blocksTextarea && composerMount) {
    let blocks = [];
    try {
      blocks = JSON.parse(blocksTextarea.value || '[]');
      if (!Array.isArray(blocks)) blocks = [];
    } catch {
      blocks = [];
    }

    const historyStack = [JSON.stringify(blocks)];
    let historyPos = 0;
    let selectedIdx = -1;

    const customTypes = (composerMount.dataset.rgCustomBlocks || '')
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);
    const standardTypes = [
      'paragraph',
      'heading',
      'quote',
      'code',
      'callout',
      'list',
      'image',
      'table',
      'button',
      'columns',
      'html',
      'markdown',
      'divider',
      'document_library',
    ];
    const allBlockTypes = [...standardTypes, ...customTypes];

    const floatingToolbar = document.getElementById('rg-gb-contextual-toolbar');
    const activeBlockIconEl = document.getElementById('rg-gb-active-block-icon');
    const blockInspectorEl = document.querySelector('[data-rg-gb-block-inspector]');
    const listViewEl = document.querySelector('[data-rg-gb-listview]');
    const wordStatsEl = document.querySelector('[data-rg-word-stats]');
    const outlineEl = document.querySelector('[data-rg-block-outline]');
    const activeCrumbEl = document.querySelector('[data-rg-gb-active-crumb]');

    function countWords(str) {
      return String(str || '').trim().split(/\s+/).filter(Boolean).length;
    }

    function makeDefaultBlock(bType) {
      const nb = { id: `blk_${Date.now()}_${blocks.length + 1}`, type: bType };
      if (bType === 'heading') nb.level = 2;
      if (bType === 'code') nb.language = 'go';
      if (bType === 'callout') nb.tone = 'info';
      if (bType === 'list') nb.items = ['List item'];
      if (bType === 'table') {
        nb.caption = 'Table';
        nb.headers = ['Column 1', 'Column 2'];
        nb.rows = [['Cell 1', 'Cell 2']];
      }
      if (bType === 'button') {
        nb.text = 'Learn more';
        nb.url = '/';
        nb.tone = 'primary';
      }
      if (bType === 'document_library') {
        nb.attrs = { library_slug: '' };
      }
      if (!['divider', 'list', 'image', 'table', 'button', 'columns', 'document_library'].includes(bType)) {
        nb.text = '';
      }
      return nb;
    }

    function pushHistory() {
      const snap = JSON.stringify(blocks);
      if (historyStack[historyPos] === snap) return;
      historyStack.splice(historyPos + 1);
      historyStack.push(snap);
      if (historyStack.length > 40) historyStack.shift();
      historyPos = historyStack.length - 1;
    }

    function syncTextarea(changedBlk, recordUndo = true) {
      blocksTextarea.value = JSON.stringify(blocks, null, 2);
      blocksTextarea.dispatchEvent(new Event('input', { bubbles: true }));
      if (recordUndo) pushHistory();
      updateOverviewAndInspector();
      if (changedBlk?.id) {
        broadcastCollabOp({ kind: 'update_block', block_id: changedBlk.id, text: changedBlk.text || '' });
      }
    }

    function updateOverviewAndInspector() {
      // Word/Character/Read-time stats in Outline
      if (wordStatsEl) {
        let words = 0;
        let chars = 0;
        for (const blk of blocks) {
          const txt = `${blk.text || ''} ${(blk.items || []).join(' ')} ${blk.caption || ''}`.trim();
          words += countWords(txt);
          chars += txt.length;
        }
        const mins = words > 0 ? Math.max(1, Math.ceil(words / 200)) : 0;
        wordStatsEl.innerHTML = '';
        for (const [val, lbl] of [
          [String(chars), 'Characters'],
          [String(words), 'Words'],
          [`${mins} min`, 'Time to read'],
        ]) {
          const d = document.createElement('div');
          const st = document.createElement('strong');
          st.textContent = val;
          const sp = document.createElement('span');
          sp.textContent = lbl;
          d.append(st, sp);
          wordStatsEl.appendChild(d);
        }
      }

      // List View tree
      if (listViewEl) {
        listViewEl.replaceChildren();
        blocks.forEach((blk, idx) => {
          const li = document.createElement('li');
          const btn = document.createElement('button');
          btn.type = 'button';
          if (idx === selectedIdx) btn.setAttribute('aria-current', 'true');
          const title = (blk.type || 'paragraph').replace(/^\w/, (c) => c.toUpperCase());
          const snippet = blk.text ? ` — ${blk.text.slice(0, 28)}` : '';
          btn.textContent = `${title}${snippet}`;
          btn.addEventListener('click', () => selectBlock(idx, true));
          li.appendChild(btn);
          listViewEl.appendChild(li);
        });
      }

      // Heading Outline
      if (outlineEl) {
        outlineEl.replaceChildren();
        blocks.forEach((blk, idx) => {
          if (blk.type !== 'heading') return;
          const li = document.createElement('li');
          const btn = document.createElement('button');
          btn.type = 'button';
          btn.textContent = `H${blk.level || 2} · ${blk.text || '(Untitled heading)'}`;
          btn.addEventListener('click', () => selectBlock(idx, true));
          li.appendChild(btn);
          outlineEl.appendChild(li);
        });
      }

      // Contextual Block Toolbar & Right Block Inspector
      const selBlk = selectedIdx >= 0 && selectedIdx < blocks.length ? blocks[selectedIdx] : null;
      if (floatingToolbar) {
        floatingToolbar.hidden = !selBlk;
        if (selBlk && activeBlockIconEl) {
          activeBlockIconEl.textContent = (selBlk.type || 'P').slice(0, 2).toUpperCase();
        }
      }
      if (activeCrumbEl) {
        activeCrumbEl.textContent = selBlk ? `› ${selBlk.type}` : '';
      }
      if (blockInspectorEl) {
        blockInspectorEl.replaceChildren();
        if (!selBlk) {
          const p = document.createElement('p');
          p.className = 'description';
          p.textContent = 'No block selected.';
          blockInspectorEl.appendChild(p);
        } else {
          const h = document.createElement('div');
          h.className = 'rg-gb-summary-head';
          h.textContent = `${selBlk.type.toUpperCase()} Block`;
          blockInspectorEl.appendChild(h);

          if (selBlk.type === 'heading') {
            const lbl = document.createElement('label');
            lbl.textContent = 'Heading Level ';
            const sel = document.createElement('select');
            for (const lv of [1, 2, 3, 4, 5, 6]) {
              const o = document.createElement('option');
              o.value = String(lv);
              o.textContent = `H${lv}`;
              if ((selBlk.level || 2) === lv) o.selected = true;
              sel.appendChild(o);
            }
            sel.addEventListener('change', () => {
              selBlk.level = Number(sel.value) || 2;
              syncTextarea(selBlk);
              renderBlocks();
            });
            lbl.appendChild(sel);
            blockInspectorEl.appendChild(lbl);
          } else if (selBlk.type === 'code') {
            const lbl = document.createElement('label');
            lbl.textContent = 'Language ';
            const inp = document.createElement('input');
            inp.type = 'text';
            inp.value = selBlk.language || 'go';
            inp.addEventListener('input', () => {
              selBlk.language = inp.value;
              syncTextarea(selBlk);
            });
            lbl.appendChild(inp);
            blockInspectorEl.appendChild(lbl);
          } else if (selBlk.type === 'image') {
            for (const [field, labelTxt] of [
              ['url', 'Image URL'],
              ['alt', 'Alt Text'],
              ['caption', 'Caption'],
            ]) {
              const p = document.createElement('p');
              const lbl = document.createElement('label');
              lbl.textContent = labelTxt;
              const inp = document.createElement('input');
              inp.type = 'text';
              inp.value = selBlk[field] || '';
              inp.addEventListener('input', () => {
                selBlk[field] = inp.value;
                syncTextarea(selBlk);
              });
              p.append(lbl, inp);
              blockInspectorEl.appendChild(p);
            }
          } else if (selBlk.type === 'list') {
            const lbl = document.createElement('label');
            const chk = document.createElement('input');
            chk.type = 'checkbox';
            chk.checked = Boolean(selBlk.ordered);
            chk.addEventListener('change', () => {
              selBlk.ordered = chk.checked;
              syncTextarea(selBlk);
            });
            lbl.append(chk, document.createTextNode(' Ordered list'));
            blockInspectorEl.appendChild(lbl);
          } else if (selBlk.type === 'document_library') {
            const lbl = document.createElement('label');
            lbl.textContent = 'Library Slug ';
            const inp = document.createElement('input');
            inp.type = 'text';
            inp.value = selBlk.attrs?.library_slug || '';
            inp.placeholder = 'e.g. press-kit';
            inp.addEventListener('input', () => {
              selBlk.attrs = { ...(selBlk.attrs || {}), library_slug: inp.value.trim() };
              syncTextarea(selBlk);
              renderBlocks();
            });
            lbl.appendChild(inp);
            blockInspectorEl.appendChild(lbl);
          }
        }
      }
    }

    function selectBlock(idx, focusEditor = false) {
      selectedIdx = idx;
      for (const el of composerMount.querySelectorAll('.rg-gb-block')) {
        const isSel = Number(el.dataset.rgBlockIdx) === idx;
        el.classList.toggle('is-selected', isSel);
        if (isSel && floatingToolbar) {
          el.parentElement?.insertBefore(floatingToolbar, el);
          floatingToolbar.hidden = false;
        }
      }
      updateOverviewAndInspector();
      if (focusEditor) {
        composerMount
          .querySelector(`.rg-gb-block[data-rg-block-idx="${idx}"]`)
          ?.querySelector('textarea, input')
          ?.focus();
      }
    }

    function moveSelectedBlock(delta) {
      if (selectedIdx < 0) return;
      const to = selectedIdx + delta;
      if (to < 0 || to >= blocks.length) return;
      const [moved] = blocks.splice(selectedIdx, 1);
      blocks.splice(to, 0, moved);
      selectedIdx = to;
      syncTextarea(moved);
      renderBlocks();
      selectBlock(to, true);
    }

    floatingToolbar?.addEventListener('click', (ev) => {
      const btn = ev.target.closest?.('[data-rg-toolbar-act]');
      if (!btn || selectedIdx < 0 || selectedIdx >= blocks.length) return;
      const act = btn.dataset.rgToolbarAct;
      const cur = blocks[selectedIdx];
      if (act === 'up') moveSelectedBlock(-1);
      else if (act === 'down') moveSelectedBlock(1);
      else if (act === 'duplicate') {
        const clone = JSON.parse(JSON.stringify(cur));
        clone.id = `blk_${Date.now()}_${blocks.length + 1}`;
        blocks.splice(selectedIdx + 1, 0, clone);
        selectedIdx += 1;
        syncTextarea(clone);
        renderBlocks();
        selectBlock(selectedIdx, true);
      } else if (act === 'insert-after') {
        const nb = makeDefaultBlock('paragraph');
        blocks.splice(selectedIdx + 1, 0, nb);
        selectedIdx += 1;
        syncTextarea(nb);
        renderBlocks();
        selectBlock(selectedIdx, true);
      } else if (act === 'remove') {
        blocks.splice(selectedIdx, 1);
        if (blocks.length === 0) blocks.push(makeDefaultBlock('paragraph'));
        selectedIdx = Math.min(selectedIdx, blocks.length - 1);
        syncTextarea();
        renderBlocks();
        selectBlock(selectedIdx, true);
      } else if (act === 'bold' && typeof cur.text === 'string') {
        cur.text = cur.text ? `**${cur.text}**` : '**bold**';
        syncTextarea(cur);
        renderBlocks();
        selectBlock(selectedIdx, true);
      } else if (act === 'italic' && typeof cur.text === 'string') {
        cur.text = cur.text ? `*${cur.text}*` : '*italic*';
        syncTextarea(cur);
        renderBlocks();
        selectBlock(selectedIdx, true);
      } else if (act === 'link' && typeof cur.text === 'string') {
        cur.text = cur.text ? `[${cur.text}](https://example.com)` : '[Link](https://example.com)';
        syncTextarea(cur);
        renderBlocks();
        selectBlock(selectedIdx, true);
      }
    });

    // Wire Left Inserter tiles, Pattern cards & Undo/Redo buttons
    for (const tile of document.querySelectorAll('[data-rg-insert-block]')) {
      tile.addEventListener('click', () => {
        const bType = tile.dataset.rgInsertBlock || 'paragraph';
        const nb = makeDefaultBlock(bType);
        const at = selectedIdx >= 0 ? selectedIdx + 1 : blocks.length;
        blocks.splice(at, 0, nb);
        selectedIdx = at;
        syncTextarea(nb);
        renderBlocks();
        selectBlock(at, true);
      });
    }
    for (const patBtn of document.querySelectorAll('[data-rg-insert-pattern]')) {
      patBtn.addEventListener('click', () => {
        let patBlocks = [];
        try {
          patBlocks = JSON.parse(patBtn.dataset.rgPatternBlocks || '[]');
        } catch {
          patBlocks = [];
        }
        if (!Array.isArray(patBlocks) || patBlocks.length === 0) return;
        const at = selectedIdx >= 0 ? selectedIdx + 1 : blocks.length;
        const cloned = patBlocks.map((pb, idx) => ({
          ...pb,
          id: `blk_${Date.now()}_${blocks.length + idx + 1}`,
        }));
        blocks.splice(at, 0, ...cloned);
        selectedIdx = at;
        syncTextarea(cloned[0]);
        renderBlocks();
        selectBlock(at, true);
      });
    }

    document.querySelector('[data-rg-gb-undo]')?.addEventListener('click', () => {
      if (historyPos > 0) {
        historyPos--;
        blocks = JSON.parse(historyStack[historyPos]);
        syncTextarea(null, false);
        renderBlocks();
      }
    });
    document.querySelector('[data-rg-gb-redo]')?.addEventListener('click', () => {
      if (historyPos < historyStack.length - 1) {
        historyPos++;
        blocks = JSON.parse(historyStack[historyPos]);
        syncTextarea(null, false);
        renderBlocks();
      }
    });

    insertMediaBlockHook = (media) => {
      const nb = {
        id: `blk_${Date.now()}_${blocks.length + 1}`,
        type: 'image',
        url: media.url,
        alt: media.alt || '',
        caption: media.caption || '',
      };
      blocks.push(nb);
      selectedIdx = blocks.length - 1;
      syncTextarea(nb);
      renderBlocks();
    };

    function renderBlocks() {
      // Detach floatingToolbar before clearing composerMount so it is preserved
      if (floatingToolbar && floatingToolbar.parentElement) {
        floatingToolbar.hidden = true;
        composerMount.parentElement?.insertBefore(floatingToolbar, composerMount);
      }
      composerMount.replaceChildren();
      const list = document.createElement('div');
      list.className = 'rg-gb-block-list';

      blocks.forEach((blk, idx) => {
        if (!blk.id) blk.id = `blk_${idx + 1}`;
        const wrap = document.createElement('div');
        wrap.className = 'rg-gb-block' + (idx === selectedIdx ? ' is-selected' : '');
        wrap.dataset.rgBlockIdx = String(idx);
        wrap.dataset.blockType = blk.type || 'paragraph';

        wrap.addEventListener('focusin', () => {
          if (selectedIdx !== idx) selectBlock(idx, false);
        });
        wrap.addEventListener('click', () => {
          if (selectedIdx !== idx) selectBlock(idx, false);
        });
        wrap.addEventListener('keydown', (ev) => {
          if (ev.altKey && ev.key === 'ArrowUp') {
            ev.preventDefault();
            selectedIdx = idx;
            moveSelectedBlock(-1);
          } else if (ev.altKey && ev.key === 'ArrowDown') {
            ev.preventDefault();
            selectedIdx = idx;
            moveSelectedBlock(1);
          }
        });

        if (blk.type === 'divider') {
          const hr = document.createElement('hr');
          hr.tabIndex = 0;
          wrap.appendChild(hr);
        } else if (blk.type === 'list') {
          const ta = document.createElement('textarea');
          ta.className = 'rg-gb-block-editor-input';
          ta.rows = Math.max(2, (blk.items || []).length);
          ta.placeholder = 'One list item per line...';
          ta.value = Array.isArray(blk.items) ? blk.items.join('\n') : '';
          ta.setAttribute('aria-label', `List block ${idx + 1}`);
          ta.addEventListener('input', () => {
            blk.items = ta.value.split('\n').map((s) => s.trim()).filter(Boolean);
            syncTextarea(blk);
          });
          wrap.appendChild(ta);
        } else if (blk.type === 'image') {
          if (blk.url) {
            const img = document.createElement('img');
            img.src = blk.url;
            img.alt = blk.alt || '';
            wrap.appendChild(img);
          }
          const urlInp = document.createElement('input');
          urlInp.type = 'text';
          urlInp.placeholder = 'Paste image URL or select from Media Library...';
          urlInp.value = blk.url || '';
          urlInp.setAttribute('aria-label', `Image URL ${idx + 1}`);
          urlInp.addEventListener('input', () => {
            blk.url = urlInp.value;
            syncTextarea(blk);
          });
          wrap.appendChild(urlInp);
        } else if (blk.type === 'table') {
          const rowsTa = document.createElement('textarea');
          rowsTa.className = 'rg-gb-block-editor-input';
          rowsTa.rows = 3;
          rowsTa.placeholder = 'Table cells separated by | per row...';
          rowsTa.value = Array.isArray(blk.rows) ? blk.rows.map((r) => (r || []).join(' | ')).join('\n') : '';
          rowsTa.setAttribute('aria-label', `Table block ${idx + 1}`);
          rowsTa.addEventListener('input', () => {
            blk.rows = rowsTa.value
              .split('\n')
              .filter((ln) => ln.trim() !== '')
              .map((ln) => ln.split('|').map((c) => c.trim()));
            syncTextarea(blk);
          });
          wrap.appendChild(rowsTa);
        } else if (blk.type === 'document_library') {
          const embedWrap = document.createElement('div');
          embedWrap.className = 'rg-gb-doclib-embed';
          const badge = document.createElement('strong');
          badge.textContent = 'Document Library Embed';
          const slugInp = document.createElement('input');
          slugInp.type = 'text';
          slugInp.placeholder = 'Enter Document Library slug (e.g. press-kit)...';
          slugInp.value = blk.attrs?.library_slug || '';
          slugInp.setAttribute('aria-label', `Document library slug ${idx + 1}`);
          slugInp.addEventListener('input', () => {
            blk.attrs = { ...(blk.attrs || {}), library_slug: slugInp.value.trim() };
            syncTextarea(blk);
          });
          embedWrap.append(badge, slugInp);
          wrap.appendChild(embedWrap);
        } else {
          const ta = document.createElement('textarea');
          ta.className = 'rg-gb-block-editor-input';
          ta.rows = blk.type === 'code' ? 4 : Math.max(1, Math.ceil((blk.text || '').length / 72));
          ta.placeholder =
            blk.type === 'heading'
              ? 'Heading'
              : blk.type === 'code'
                ? 'Write code...'
                : 'Type / to choose a block';
          ta.value = blk.text || '';
          ta.setAttribute('aria-label', `${blk.type || 'paragraph'} block ${idx + 1}`);
          ta.addEventListener('input', () => {
            blk.text = ta.value;
            syncTextarea(blk);
          });
          ta.addEventListener('keydown', (ev) => {
            if (blk.type === 'paragraph' && ev.key === 'Enter' && !ev.shiftKey && ta.value.startsWith('/')) {
              const cmd = ta.value.slice(1).trim().toLowerCase();
              const match = allBlockTypes.find((t) => t === cmd || t.startsWith(cmd));
              if (match) {
                ev.preventDefault();
                const converted = makeDefaultBlock(match);
                converted.id = blk.id;
                blocks[idx] = converted;
                selectedIdx = idx;
                syncTextarea(converted);
                renderBlocks();
                selectBlock(idx, true);
              }
            }
          });
          wrap.appendChild(ta);
        }

        list.appendChild(wrap);
      });

      composerMount.appendChild(list);
      if (selectedIdx >= 0 && selectedIdx < blocks.length) {
        selectBlock(selectedIdx, false);
      } else {
        updateOverviewAndInspector();
      }
    }

    blocksTextarea.addEventListener('change', () => {
      try {
        const parsed = JSON.parse(blocksTextarea.value || '[]');
        if (Array.isArray(parsed)) {
          blocks = parsed;
          renderBlocks();
        }
      } catch {
        // Ignore partial JSON edits
      }
    });

    renderBlocks();
  }

  // 13. Featured Image Picker Modal (<dialog id="rg-featured-picker-dialog">)
  const featuredDialog = document.getElementById('rg-featured-picker-dialog');
  if (featuredDialog) {
    const featInput = document.getElementById('rg-featured-media-input');
    const featPreview = document.getElementById('rg-featured-preview');
    for (const btn of document.querySelectorAll('[data-rg-open-media-picker]')) {
      btn.addEventListener('click', () => {
        if (typeof featuredDialog.showModal === 'function' && !featuredDialog.open) {
          featuredDialog.showModal();
        }
      });
    }
    featuredDialog.addEventListener('click', (ev) => {
      const card = ev.target.closest?.('[data-rg-pick-media-id]');
      if (!card) return;
      const id = card.dataset.rgPickMediaId || '';
      const name = card.dataset.rgPickMediaName || id;
      const url = card.dataset.rgPickMediaUrl || '';
      if (featInput) {
        featInput.value = id;
        if (featPreview) featPreview.textContent = `Featured: ${name}`;
      } else if (typeof insertMediaBlockHook === 'function') {
        insertMediaBlockHook({ id, url, name });
      }
      featuredDialog.close('picked');
    });
  }

  // 14. Debounced Server Autosave + Cmd/Ctrl+S Shortcut
  const editorForm = document.querySelector('form[data-rg-autosave-form]');
  if (editorForm) {
    const autosaveEndpoint = editorForm.dataset.rgAutosaveEndpoint || '';
    const autosaveIntervalMs = Math.max(5, Number(editorForm.dataset.rgAutosaveInterval) || 30) * 1000;
    const statusBadge = document.querySelector('[data-rg-autosave-status]');
    let isDirty = false;
    let isSubmitting = false;
    let debounceTimer = null;

    async function runAutosave() {
      if (!isDirty || isSubmitting || !autosaveEndpoint) return;
      let parsedBlocks = [];
      try {
        parsedBlocks = JSON.parse(blocksTextarea?.value || '[]');
      } catch {
        parsedBlocks = [];
      }
      const payload = {
        base_revision: Number(editorForm.querySelector('input[name="base_revision"]')?.value || 0),
        title: editorForm.querySelector('input[name="title"]')?.value || '',
        slug: editorForm.querySelector('input[name="slug"]')?.value || '',
        excerpt: document.getElementById('cms-excerpt')?.value || '',
        blocks: parsedBlocks,
        featured_media_id: document.getElementById('rg-featured-media-input')?.value || '',
        fields: collectACFFieldsFromForm(editorForm),
      };
      if (statusBadge) statusBadge.textContent = 'Saving...';
      try {
        const headers = { 'Content-Type': 'application/json', Accept: 'application/json' };
        if (pageCSRF) headers['X-CSRF-Token'] = pageCSRF;
        const resp = await fetch(autosaveEndpoint, {
          method: 'POST',
          headers,
          credentials: 'same-origin',
          body: JSON.stringify(payload),
        });
        if (resp.ok) {
          isDirty = false;
          if (statusBadge) statusBadge.textContent = 'Saved';
        }
      } catch {
        if (statusBadge) statusBadge.textContent = 'Offline';
      }
    }

    editorForm.addEventListener('input', () => {
      isDirty = true;
      clearTimeout(debounceTimer);
      debounceTimer = setTimeout(runAutosave, 3500);
    });
    const autosaveTimerId = setInterval(runAutosave, autosaveIntervalMs);
    signal.addEventListener('abort', () => {
      clearInterval(autosaveTimerId);
      clearTimeout(debounceTimer);
    });
    editorForm.addEventListener('submit', () => {
      isSubmitting = true;
      isDirty = false;
    });
    document.addEventListener('keydown', (ev) => {
      if ((ev.metaKey || ev.ctrlKey) && ev.key.toLowerCase() === 's') {
        ev.preventDefault();
        editorForm.requestSubmit();
      }
    }, { signal });
  }

  // 15. Editorial Assist Co-Pilot in Gutenberg Inspector
  const copilotWrap = document.querySelector('[data-rg-ai-copilot]');
  if (copilotWrap) {
    const outEl = copilotWrap.querySelector('[data-rg-copilot-output]');
    for (const btn of copilotWrap.querySelectorAll('[data-rg-copilot-run]')) {
      btn.addEventListener('click', async () => {
        const title = document.getElementById('cms-title')?.value || '';
        let curBlocks = [];
        try {
          curBlocks = JSON.parse(blocksTextarea?.value || '[]');
        } catch {
          curBlocks = [];
        }
        if (outEl) outEl.textContent = 'Analyzing...';
        try {
          const headers = { 'Content-Type': 'application/json', Accept: 'application/json' };
          if (pageCSRF) headers['X-CSRF-Token'] = pageCSRF;
          const resp = await fetch(`${prefix}/api/ai/assist`, {
            method: 'POST',
            headers,
            credentials: 'same-origin',
            body: JSON.stringify({ task: 'seo_meta', title, blocks: curBlocks }),
          });
          if (resp.ok) {
            const data = await resp.json();
            if (outEl) outEl.textContent = data.summary || (data.notes || []).join(' ') || 'Ready.';
          }
        } catch {
          if (outEl) outEl.textContent = 'Unavailable.';
        }
      });
    }
  }

  // 16. Resumable Chunked Media Uploader
  const uploaderSec = document.querySelector('[data-rg-resumable-uploader]');
  if (uploaderSec) {
    const sessionEndpoint = uploaderSec.dataset.rgUploadInit || `${prefix}/api/media/uploads`;
    const form = uploaderSec.querySelector('form');
    const fileInp = form?.querySelector('input[type="file"]');
    const progressEl = uploaderSec.querySelector('[data-rg-upload-progress]');
    const CHUNK_BYTES = 256 * 1024;

    form?.addEventListener('submit', async (ev) => {
      const file = fileInp?.files?.[0];
      if (!file || typeof window.fetch !== 'function') return;
      ev.preventDefault();
      const headersBase = { Accept: 'application/json' };
      if (pageCSRF) headersBase['X-CSRF-Token'] = pageCSRF;
      try {
        const initResp = await fetch(sessionEndpoint, {
          method: 'POST',
          headers: { ...headersBase, 'Content-Type': 'application/json' },
          credentials: 'same-origin',
          body: JSON.stringify({
            filename: file.name,
            alt_text: form.querySelector('input[name="alt_text"]')?.value || '',
            total_bytes: file.size,
          }),
        });
        const initData = await initResp.json();
        if (!initResp.ok || !initData.session?.id) {
          form.submit();
          return;
        }
        const sessionId = initData.session.id;
        let offset = 0;
        while (offset < file.size) {
          const nextEnd = Math.min(file.size, offset + CHUNK_BYTES);
          const chunkResp = await fetch(
            `${sessionEndpoint}/${encodeURIComponent(sessionId)}/chunk?offset=${offset}`,
            {
              method: 'PATCH',
              headers: { ...headersBase, 'Content-Type': 'application/octet-stream' },
              credentials: 'same-origin',
              body: file.slice(offset, nextEnd),
            },
          );
          if (!chunkResp.ok) throw new Error(`HTTP ${chunkResp.status}`);
          const chunkData = await chunkResp.json();
          offset = Number(chunkData.session?.received_bytes || nextEnd);
          const pct = file.size > 0 ? Math.round((offset / file.size) * 100) : 100;
          if (progressEl) progressEl.textContent = `Uploading ${pct}%...`;
        }
        const doneResp = await fetch(`${sessionEndpoint}/${encodeURIComponent(sessionId)}/complete`, {
          method: 'POST',
          headers: headersBase,
          credentials: 'same-origin',
        });
        const doneData = await doneResp.json();
        if (doneResp.ok && doneData.item?.id) {
          navigateAdminSDSPA(`${prefix}/media?item=${encodeURIComponent(doneData.item.id)}&flash=${encodeURIComponent(`Uploaded ${doneData.item.filename}`)}`);
        }
      } catch {
        if (progressEl) progressEl.textContent = 'Upload interrupted.';
      }
    });
  }

  // 17. Full-Site Editor (/admin/site-editor) Inspector Tabs (Styles / theme.json)
  const siteEditorRoot = document.querySelector('[data-rg-site-editor]');
  if (siteEditorRoot) {
    const seTabs = Array.from(siteEditorRoot.querySelectorAll('[data-rg-se-tab]'));
    for (const tab of seTabs) {
      tab.addEventListener('click', () => {
        const target = tab.dataset.rgSeTab;
        for (const t of seTabs) t.setAttribute('aria-selected', String(t === tab));
        for (const panel of siteEditorRoot.querySelectorAll('[data-rg-se-panel]')) {
          panel.hidden = panel.dataset.rgSePanel !== target;
        }
      });
    }
  }

  // =========================================================================
  // 18. Enterprise CPT Pro + ACF Pro Suite (CSP-Clean Runtime & Visual Builder)
  // =========================================================================

  function moveChildNodePreservingState(container, node, beforeNode = null) {
    if (!container || !node) return;
    if (typeof container.moveBefore === 'function') {
      container.moveBefore(node, beforeNode);
    } else {
      container.insertBefore(node, beforeNode);
    }
  }

  function evaluateACFConditionalGroupsJS(groups, values) {
    if (!Array.isArray(groups) || groups.length === 0) return true;
    return groups.some((andGroup) => {
      if (!Array.isArray(andGroup) || andGroup.length === 0) return false;
      return andGroup.every((rule) => {
        const raw = values ? values[rule.field] : undefined;
        const op = String(rule.operator || '==').trim().toLowerCase();
        const isEmpty =
          raw === undefined ||
          raw === null ||
          raw === false ||
          raw === '' ||
          raw === '0' ||
          raw === 'false' ||
          (Array.isArray(raw) && raw.length === 0);
        if (op === 'empty') return isEmpty;
        if (op === 'not_empty') return !isEmpty;
        const want = String(rule.value ?? '').trim();
        const matchesStr = () => {
          if (typeof raw === 'boolean') {
            return raw
              ? ['1', 'true', 'yes', 'on'].includes(want.toLowerCase())
              : ['0', '', 'false', 'no'].includes(want.toLowerCase());
          }
          if (Array.isArray(raw)) {
            return raw.some((x) => String(x).trim().toLowerCase() === want.toLowerCase());
          }
          const got = String(raw ?? '').trim();
          if (got.toLowerCase() === want.toLowerCase()) return true;
          if ((got === 'true' && want === '1') || (got === '1' && want.toLowerCase() === 'true')) return true;
          if ((got === 'false' && want === '0') || (got === '0' && want.toLowerCase() === 'false')) return true;
          return false;
        };
        if (op === '==') return matchesStr();
        if (op === '!=') return !matchesStr();
        if (op === 'contains') {
          if (Array.isArray(raw)) {
            return raw.some((x) => String(x).toLowerCase().includes(want.toLowerCase()));
          }
          return String(raw ?? '').toLowerCase().includes(want.toLowerCase());
        }
        if (op === 'in') {
          const allowed = want.split(',').map((s) => s.trim().toLowerCase()).filter(Boolean);
          if (Array.isArray(raw)) {
            return raw.some((x) => allowed.includes(String(x).trim().toLowerCase()));
          }
          return allowed.includes(String(raw ?? '').trim().toLowerCase());
        }
        if (op === '>' || op === '<' || op === '>=' || op === '<=') {
          const gn = Number(raw);
          const wn = Number(want);
          if (!Number.isFinite(gn) || !Number.isFinite(wn)) return false;
          if (op === '>') return gn > wn;
          if (op === '<') return gn < wn;
          if (op === '>=') return gn >= wn;
          return gn <= wn;
        }
        if (op === 'matches_regex') {
          if (!want || want.length > 256) return false;
          try {
            return new RegExp(want).test(String(raw ?? ''));
          } catch {
            return false;
          }
        }
        return false;
      });
    });
  }

  function readACFScopeValues(scopeEl) {
    const vals = {};
    for (const fieldWrap of scopeEl.querySelectorAll(':scope > .rg-acf-field[data-acf-field-name]')) {
      const fName = fieldWrap.dataset.acfFieldName;
      const fType = fieldWrap.dataset.acfFieldType;
      if (!fName) continue;
      if (fType === 'true_false') {
        const cb = fieldWrap.querySelector('input[type="checkbox"]');
        vals[fName] = Boolean(cb?.checked);
      } else if (fType === 'checkbox' || fType === 'multiselect' || fType === 'relationship' || fType === 'gallery') {
        vals[fName] = Array.from(fieldWrap.querySelectorAll('input[type="checkbox"]:checked')).map((c) => c.value);
      } else if (fType === 'radio' || fType === 'button_group') {
        const checked = fieldWrap.querySelector('input[type="radio"]:checked');
        vals[fName] = checked ? checked.value : '';
      } else if (fType === 'repeater' || fType === 'flexible_content') {
        const ta = fieldWrap.querySelector('textarea[data-rg-acf-compound-json]');
        try {
          vals[fName] = JSON.parse(ta?.value || '[]');
        } catch {
          vals[fName] = [];
        }
      } else {
        const ctrl = fieldWrap.querySelector('input:not([type="hidden"]), select, textarea');
        vals[fName] = ctrl ? ctrl.value : '';
      }
    }
    return vals;
  }

  function collectACFFieldsFromForm(formEl) {
    const out = {};
    if (!formEl) return out;
    const formID = formEl.id;
    const controls = [
      ...formEl.querySelectorAll('[name^="acf["], [name^="acf_json["], [name^="acf_multi["]'),
      ...(formID
        ? document.querySelectorAll(`[form="${CSS.escape(formID)}"][name^="acf["], [form="${CSS.escape(formID)}"][name^="acf_json["]`)
        : []),
    ];
    for (const el of controls) {
      const nm = el.getAttribute('name') || '';
      if (nm.startsWith('acf[')) {
        const key = nm.slice(4, -1);
        if (el.type === 'checkbox') out[key] = el.checked;
        else if (el.type === 'radio') {
          if (el.checked) out[key] = el.value;
        } else out[key] = el.value;
      } else if (nm.startsWith('acf_json[')) {
        const key = nm.slice(9, -1);
        try {
          out[key] = JSON.parse(el.value || '[]');
        } catch {
          // ignore
        }
      }
    }
    return out;
  }

  function evaluateComputedFormulaClient(formula, values) {
    const src = String(formula || '').trim();
    if (!src) return '';
    // Safe deterministic evaluator for {field}, round/min/max/sum/coalesce/concat/if and + - * /
    const resolveRef = (path) => {
      const parts = String(path || '').trim().split('.');
      let cur = values;
      for (const p of parts) {
        if (cur == null) return 0;
        if (Array.isArray(cur) && p === 'length') return cur.length;
        cur = cur[p];
      }
      if (cur === undefined || cur === null || cur === '') return 0;
      const n = Number(cur);
      return Number.isFinite(n) && String(cur).trim() !== '' ? n : String(cur);
    };
    const expanded = src.replace(/\{([a-zA-Z0-9_.-]+)\}/g, (_, ref) => {
      const v = resolveRef(ref);
      return typeof v === 'number' ? String(v) : JSON.stringify(String(v));
    });
    // Tokenize & recursive-descent evaluate without eval/Function (100% CSP safe)
    const tokens = [];
    let i = 0;
    while (i < expanded.length) {
      const ch = expanded[i];
      if (/\s/.test(ch)) { i += 1; continue; }
      if ('+-*/(),'.includes(ch)) { tokens.push({ t: ch }); i += 1; continue; }
      if (ch === '"' || ch === "'") {
        const q = ch;
        let s = '';
        i += 1;
        while (i < expanded.length && expanded[i] !== q) {
          if (expanded[i] === '\\' && i + 1 < expanded.length) { i += 1; s += expanded[i]; }
          else s += expanded[i];
          i += 1;
        }
        i += 1;
        tokens.push({ t: 'str', v: s });
        continue;
      }
      if (/[0-9.]/.test(ch)) {
        let num = '';
        while (i < expanded.length && /[0-9.]/.test(expanded[i])) { num += expanded[i]; i += 1; }
        tokens.push({ t: 'num', v: Number(num) || 0 });
        continue;
      }
      if (/[a-zA-Z_]/.test(ch)) {
        let id = '';
        while (i < expanded.length && /[a-zA-Z0-9_.]/.test(expanded[i])) { id += expanded[i]; i += 1; }
        tokens.push({ t: 'id', v: id });
        continue;
      }
      i += 1;
    }
    let pos = 0;
    const peek = () => tokens[pos];
    const next = () => tokens[pos++];
    function parseExpr() {
      let left = parseTerm();
      while (peek() && (peek().t === '+' || peek().t === '-')) {
        const op = next().t;
        const right = parseTerm();
        if (op === '+' && (typeof left === 'string' || typeof right === 'string')) {
          left = String(left) + String(right);
        } else {
          left = op === '+' ? (Number(left) || 0) + (Number(right) || 0) : (Number(left) || 0) - (Number(right) || 0);
        }
      }
      return left;
    }
    function parseTerm() {
      let left = parseFactor();
      while (peek() && (peek().t === '*' || peek().t === '/')) {
        const op = next().t;
        const right = Number(parseFactor()) || 0;
        left = op === '*' ? (Number(left) || 0) * right : right === 0 ? 0 : (Number(left) || 0) / right;
      }
      return left;
    }
    function parseFactor() {
      const tok = peek();
      if (!tok) return 0;
      if (tok.t === '-') { next(); return -(Number(parseFactor()) || 0); }
      if (tok.t === '+') { next(); return Number(parseFactor()) || 0; }
      if (tok.t === '(') {
        next();
        const v = parseExpr();
        if (peek()?.t === ')') next();
        return v;
      }
      if (tok.t === 'num' || tok.t === 'str') { next(); return tok.v; }
      if (tok.t === 'id') {
        next();
        const fn = tok.v.toLowerCase();
        if (peek()?.t === '(') {
          next();
          const args = [];
          while (peek() && peek().t !== ')') {
            args.push(parseExpr());
            if (peek()?.t === ',') next();
          }
          if (peek()?.t === ')') next();
          if (fn === 'round') {
            const p = Math.pow(10, Number(args[1] ?? 0));
            return Math.round((Number(args[0]) || 0) * p) / p;
          }
          if (fn === 'min') return Math.min(...args.map((x) => Number(x) || 0));
          if (fn === 'max') return Math.max(...args.map((x) => Number(x) || 0));
          if (fn === 'abs') return Math.abs(Number(args[0]) || 0);
          if (fn === 'concat') return args.map((x) => String(x ?? '')).join('');
          if (fn === 'coalesce') return args.find((x) => x !== '' && x !== 0 && x != null) ?? '';
          if (fn === 'if') return args[0] ? (args[1] ?? '') : (args[2] ?? '');
          return args[0] ?? 0;
        }
        return resolveRef(tok.v);
      }
      next();
      return 0;
    }
    try {
      const out = parseExpr();
      if (typeof out === 'number') {
        return Number.isFinite(out) ? String(Math.round(out * 10000) / 10000) : '0';
      }
      return String(out ?? '');
    } catch {
      return '';
    }
  }

  function refreshAllACFConditionalScopes() {
    for (const scopeEl of document.querySelectorAll('[data-rg-acf-scope]')) {
      const vals = readACFScopeValues(scopeEl);
      for (const compBox of scopeEl.querySelectorAll('[data-rg-acf-computed][data-acf-formula]')) {
        const outEl = compBox.querySelector('[data-rg-acf-computed-out]');
        if (outEl) {
          const res = evaluateComputedFormulaClient(compBox.dataset.acfFormula || '', vals);
          outEl.textContent = res !== '' ? res : '—';
          if (compBox.dataset.rgAcfComputed) vals[compBox.dataset.rgAcfComputed] = res;
        }
      }
      for (const fieldWrap of scopeEl.querySelectorAll(':scope > .rg-acf-field[data-acf-conditions]')) {
        let conds = [];
        try {
          conds = JSON.parse(fieldWrap.dataset.acfConditions || '[]');
        } catch {
          conds = [];
        }
        const visible = evaluateACFConditionalGroupsJS(conds, vals);
        fieldWrap.hidden = !visible;
        for (const inp of fieldWrap.querySelectorAll('input, select, textarea')) {
          if (!visible) {
            if (inp.required) inp.dataset.rgWasRequired = 'true';
            inp.required = false;
          } else if (inp.dataset.rgWasRequired === 'true') {
            inp.required = true;
          }
        }
      }
    }
  }

  document.addEventListener('input', (ev) => {
    if (ev.target?.closest?.('[data-rg-acf-scope]')) refreshAllACFConditionalScopes();
  }, { signal });
  document.addEventListener('change', (ev) => {
    if (ev.target?.closest?.('[data-rg-acf-scope]')) refreshAllACFConditionalScopes();
  }, { signal });
  refreshAllACFConditionalScopes();

  // Accessible :user-invalid <-> aria-invalid bridge (Modern Web Guidance pattern)
  function syncControlAriaValidity(el) {
    if (!el || typeof el.matches !== 'function' || !el.matches('input, select, textarea')) return;
    let userInv = false;
    try {
      userInv = el.matches(':user-invalid');
    } catch {
      userInv = el.classList.contains('user-invalid-fallback');
    }
    const errId = el.dataset?.error || '';
    const errNode = errId ? document.getElementById(errId) : null;
    if (userInv) {
      el.setAttribute('aria-invalid', 'true');
      if (errId && errNode) {
        if (!errNode.textContent.trim()) {
          errNode.textContent = el.validationMessage || 'Please enter a valid value.';
        }
        errNode.hidden = false;
        el.setAttribute('aria-describedby', errId);
      }
    } else if (el.dataset?.rgClientInvalid === 'true' || el.getAttribute('aria-invalid') !== 'true') {
      el.setAttribute('aria-invalid', 'false');
      if (errNode && el.dataset?.rgClientInvalid === 'true') {
        errNode.hidden = true;
      }
      if (errId && el.getAttribute('aria-describedby') === errId) {
        el.removeAttribute('aria-describedby');
      }
    }
    if (userInv) el.dataset.rgClientInvalid = 'true';
  }
  document.addEventListener('blur', (e) => syncControlAriaValidity(e.target), { capture: true, signal });
  document.addEventListener('invalid', (e) => {
    e.target.dataset.rgClientInvalid = 'true';
    syncControlAriaValidity(e.target);
  }, { capture: true, signal });

  // ACF Tabs switching
  for (const tabsWrap of document.querySelectorAll('[data-rg-acf-tabs]')) {
    if (tabsWrap.dataset.rgBound === '1') continue;
    tabsWrap.dataset.rgBound = '1';
    const btns = Array.from(tabsWrap.querySelectorAll('[data-rg-acf-tab-target]'));
    for (const btn of btns) {
      btn.addEventListener('click', () => {
        const targetId = btn.dataset.rgAcfTabTarget;
        for (const b of btns) b.setAttribute('aria-selected', String(b === btn));
        for (const panel of tabsWrap.querySelectorAll(':scope > .rg-acf-tabpanel')) {
          panel.hidden = panel.id !== targetId;
        }
      });
    }
  }

  function createSubFieldCellDOM(sf, initialVal = '') {
    const lbl = document.createElement('label');
    lbl.className = 'rg-acf-sub-cell';
    const sp = document.createElement('span');
    sp.textContent = sf.label || sf.name;
    lbl.appendChild(sp);

    let ctrl;
    if (sf.type === 'textarea' || sf.type === 'code') {
      ctrl = document.createElement('textarea');
      ctrl.rows = 2;
      ctrl.value = initialVal ?? '';
    } else if (sf.type === 'true_false') {
      ctrl = document.createElement('input');
      ctrl.type = 'checkbox';
      ctrl.checked = Boolean(initialVal);
    } else if (sf.type === 'select') {
      ctrl = document.createElement('select');
      for (const ch of sf.choices || []) {
        const opt = document.createElement('option');
        opt.value = ch.value;
        opt.textContent = ch.label;
        if (String(initialVal) === String(ch.value)) opt.selected = true;
        ctrl.appendChild(opt);
      }
    } else {
      ctrl = document.createElement('input');
      ctrl.type = sf.type === 'number' || sf.type === 'range' ? 'number' : sf.type === 'url' ? 'url' : sf.type === 'date' ? 'date' : 'text';
      ctrl.value = initialVal ?? '';
      if (sf.placeholder) ctrl.placeholder = sf.placeholder;
    }
    ctrl.dataset.acfSubInput = sf.name;
    ctrl.dataset.acfSubType = sf.type || 'text';
    lbl.appendChild(ctrl);
    return lbl;
  }

  // ACF Sortable Repeater Controller
  for (const rep of document.querySelectorAll('[data-rg-acf-repeater]')) {
    if (rep.dataset.rgBound === '1') continue;
    rep.dataset.rgBound = '1';
    const jsonTa = rep.querySelector('textarea[data-rg-acf-compound-json]');
    const rowsContainer = rep.querySelector('[data-rg-acf-repeater-rows]');
    const statusEl = rep.querySelector('[data-rg-acf-sort-status]');
    const maxRows = Number(rep.dataset.acfMaxRows || 0);
    const minRows = Number(rep.dataset.acfMinRows || 0);
    let subSpecs = [];
    try {
      subSpecs = JSON.parse(rep.dataset.acfSubfields || '[]');
    } catch {
      subSpecs = [];
    }

    function syncRepeaterJSON() {
      if (!jsonTa || !rowsContainer) return;
      const rows = [];
      const rowEls = Array.from(rowsContainer.querySelectorAll(':scope > [data-rg-acf-row]'));
      rowEls.forEach((rowEl, idx) => {
        const idxBadge = rowEl.querySelector('.rg-acf-row-index');
        if (idxBadge) idxBadge.textContent = String(idx + 1);
        const obj = {};
        for (const inp of rowEl.querySelectorAll('[data-acf-sub-input]')) {
          const key = inp.dataset.acfSubInput;
          const tp = inp.dataset.acfSubType;
          if (tp === 'true_false') obj[key] = inp.checked;
          else if (tp === 'number' || tp === 'range') obj[key] = inp.value === '' ? '' : Number(inp.value);
          else obj[key] = inp.value;
        }
        rows.push(obj);
      });
      jsonTa.value = JSON.stringify(rows);
      jsonTa.dispatchEvent(new Event('input', { bubbles: true }));
    }

    rep.addEventListener('input', (ev) => {
      if (ev.target?.dataset?.acfSubInput) syncRepeaterJSON();
    });
    rep.addEventListener('change', (ev) => {
      if (ev.target?.dataset?.acfSubInput) syncRepeaterJSON();
    });

    rep.querySelector('[data-rg-acf-repeater-add]')?.addEventListener('click', () => {
      if (!rowsContainer) return;
      const curCount = rowsContainer.querySelectorAll(':scope > [data-rg-acf-row]').length;
      if (maxRows > 0 && curCount >= maxRows) return;
      const rowEl = document.createElement('div');
      rowEl.className = 'rg-acf-repeater-row';
      rowEl.dataset.rgAcfRow = 'true';

      const handle = document.createElement('div');
      handle.className = 'rg-acf-row-handle';
      const idxSpan = document.createElement('span');
      idxSpan.className = 'rg-acf-row-index';
      idxSpan.textContent = String(curCount + 1);
      const btns = document.createElement('div');
      btns.className = 'rg-acf-row-btns';
      for (const [act, txt, lbl] of [
        ['up', '↑', 'Move row up'],
        ['down', '↓', 'Move row down'],
      ]) {
        const b = document.createElement('button');
        b.type = 'button';
        b.className = 'button-link';
        b.dataset.rgAcfRowMove = act;
        b.setAttribute('aria-label', lbl);
        b.textContent = txt;
        btns.appendChild(b);
      }
      const rmBtn = document.createElement('button');
      rmBtn.type = 'button';
      rmBtn.className = 'button-link button-link-delete';
      rmBtn.dataset.rgAcfRowRemove = 'true';
      rmBtn.setAttribute('aria-label', 'Remove row');
      rmBtn.textContent = '×';
      btns.appendChild(rmBtn);
      handle.append(idxSpan, btns);

      const cells = document.createElement('div');
      cells.className = 'rg-acf-row-cells';
      for (const sf of subSpecs) {
        cells.appendChild(createSubFieldCellDOM(sf, sf.default_value ?? ''));
      }
      rowEl.append(handle, cells);
      rowsContainer.appendChild(rowEl);
      syncRepeaterJSON();
    });

    rep.addEventListener('click', (ev) => {
      const collapseBtn = ev.target.closest?.('[data-rg-acf-row-collapse]');
      if (collapseBtn) {
        const rowEl = collapseBtn.closest('[data-rg-acf-row]');
        if (rowEl) {
          rowEl.classList.toggle('is-collapsed');
          const collapsedKey = rep.dataset.acfCollapsedField || '';
          if (collapsedKey) {
            const sumSpan = rowEl.querySelector('[data-rg-acf-row-summary]');
            const inp = rowEl.querySelector(`[data-acf-sub-input="${CSS.escape(collapsedKey)}"]`);
            if (sumSpan && inp) sumSpan.textContent = inp.value || '';
          }
        }
        return;
      }
      const cloneBtn = ev.target.closest?.('[data-rg-acf-row-clone]');
      if (cloneBtn && rowsContainer) {
        const curCount = rowsContainer.querySelectorAll(':scope > [data-rg-acf-row]').length;
        if (maxRows > 0 && curCount >= maxRows) return;
        const srcRow = cloneBtn.closest('[data-rg-acf-row]');
        if (srcRow) {
          const cloneRow = srcRow.cloneNode(true);
          const srcInps = srcRow.querySelectorAll('[data-acf-sub-input]');
          const dstInps = cloneRow.querySelectorAll('[data-acf-sub-input]');
          srcInps.forEach((si, idx) => {
            if (dstInps[idx]) {
              if (si.type === 'checkbox') dstInps[idx].checked = si.checked;
              else dstInps[idx].value = si.value;
            }
          });
          srcRow.after(cloneRow);
          syncRepeaterJSON();
        }
        return;
      }
      const moveBtn = ev.target.closest?.('[data-rg-acf-row-move]');
      if (moveBtn && rowsContainer) {
        const rowEl = moveBtn.closest('[data-rg-acf-row]');
        if (!rowEl) return;
        const dir = moveBtn.dataset.rgAcfRowMove;
        if (dir === 'up' && rowEl.previousElementSibling) {
          moveChildNodePreservingState(rowsContainer, rowEl, rowEl.previousElementSibling);
          syncRepeaterJSON();
          moveBtn.focus();
          if (statusEl) statusEl.textContent = `Moved repeater row up`;
        } else if (dir === 'down' && rowEl.nextElementSibling) {
          moveChildNodePreservingState(rowsContainer, rowEl, rowEl.nextElementSibling.nextElementSibling);
          syncRepeaterJSON();
          moveBtn.focus();
          if (statusEl) statusEl.textContent = `Moved repeater row down`;
        }
        return;
      }
      const rmBtn = ev.target.closest?.('[data-rg-acf-row-remove]');
      if (rmBtn && rowsContainer) {
        const curCount = rowsContainer.querySelectorAll(':scope > [data-rg-acf-row]').length;
        if (minRows > 0 && curCount <= minRows) return;
        rmBtn.closest('[data-rg-acf-row]')?.remove();
        syncRepeaterJSON();
      }
    });
  }

  // ACF Flexible Content Multi-Layout Controller
  for (const flex of document.querySelectorAll('[data-rg-acf-flexible]')) {
    if (flex.dataset.rgBound === '1') continue;
    flex.dataset.rgBound = '1';
    const jsonTa = flex.querySelector('textarea[data-rg-acf-compound-json]');
    const blocksContainer = flex.querySelector('[data-rg-acf-flexible-blocks]');
    const picker = flex.querySelector('[data-rg-acf-flex-picker]');
    const statusEl = flex.querySelector('[data-rg-acf-sort-status]');
    let layouts = [];
    try {
      layouts = JSON.parse(flex.dataset.acfLayouts || '[]');
    } catch {
      layouts = [];
    }

    function syncFlexibleJSON() {
      if (!jsonTa || !blocksContainer) return;
      const out = [];
      const blkEls = Array.from(blocksContainer.querySelectorAll(':scope > [data-rg-acf-flex-block]'));
      blkEls.forEach((blkEl, idx) => {
        const badge = blkEl.querySelector('.rg-acf-flex-badge');
        if (badge) badge.textContent = String(idx + 1);
        const obj = { acf_fc_layout: blkEl.dataset.acfLayout || '' };
        for (const inp of blkEl.querySelectorAll('[data-acf-sub-input]')) {
          const key = inp.dataset.acfSubInput;
          const tp = inp.dataset.acfSubType;
          if (tp === 'true_false') obj[key] = inp.checked;
          else if (tp === 'number' || tp === 'range') obj[key] = inp.value === '' ? '' : Number(inp.value);
          else obj[key] = inp.value;
        }
        out.push(obj);
      });
      jsonTa.value = JSON.stringify(out);
      jsonTa.dispatchEvent(new Event('input', { bubbles: true }));
    }

    flex.addEventListener('input', (ev) => {
      if (ev.target?.dataset?.acfSubInput) syncFlexibleJSON();
    });
    flex.addEventListener('change', (ev) => {
      if (ev.target?.dataset?.acfSubInput) syncFlexibleJSON();
    });

    flex.querySelector('[data-rg-acf-flex-add]')?.addEventListener('click', () => {
      if (!blocksContainer || layouts.length === 0) return;
      const layName = picker?.value || layouts[0].name;
      const laySpec = layouts.find((l) => l.name === layName) || layouts[0];
      const curCount = blocksContainer.querySelectorAll(':scope > [data-rg-acf-flex-block]').length;

      const blk = document.createElement('div');
      blk.className = 'rg-acf-flex-block postbox';
      blk.dataset.rgAcfFlexBlock = 'true';
      blk.dataset.acfLayout = laySpec.name;

      const hdr = document.createElement('div');
      hdr.className = 'postbox-header';
      const h3 = document.createElement('h3');
      h3.className = 'hndle';
      const bdg = document.createElement('span');
      bdg.className = 'rg-acf-flex-badge';
      bdg.textContent = String(curCount + 1);
      const code = document.createElement('code');
      code.textContent = laySpec.name;
      h3.append(bdg, document.createTextNode(` ${laySpec.label || laySpec.name} `), code);

      const acts = document.createElement('div');
      acts.className = 'handle-actions';
      for (const [act, txt] of [
        ['up', '↑'],
        ['down', '↓'],
      ]) {
        const b = document.createElement('button');
        b.type = 'button';
        b.className = 'button-link';
        b.dataset.rgAcfFlexMove = act;
        b.textContent = txt;
        acts.appendChild(b);
      }
      const rm = document.createElement('button');
      rm.type = 'button';
      rm.className = 'button-link button-link-delete';
      rm.dataset.rgAcfFlexRemove = 'true';
      rm.textContent = 'Remove';
      acts.appendChild(rm);
      hdr.append(h3, acts);

      const inside = document.createElement('div');
      inside.className = 'inside rg-acf-row-cells';
      for (const sf of laySpec.sub_fields || []) {
        inside.appendChild(createSubFieldCellDOM(sf, sf.default_value ?? ''));
      }
      blk.append(hdr, inside);
      blocksContainer.appendChild(blk);
      syncFlexibleJSON();
    });

    flex.addEventListener('click', (ev) => {
      const cloneFlexBtn = ev.target.closest?.('[data-rg-acf-flex-clone]');
      if (cloneFlexBtn && blocksContainer) {
        const srcBlk = cloneFlexBtn.closest('[data-rg-acf-flex-block]');
        if (srcBlk) {
          const cloneBlk = srcBlk.cloneNode(true);
          const srcInps = srcBlk.querySelectorAll('[data-acf-sub-input]');
          const dstInps = cloneBlk.querySelectorAll('[data-acf-sub-input]');
          srcInps.forEach((si, idx) => {
            if (dstInps[idx]) {
              if (si.type === 'checkbox') dstInps[idx].checked = si.checked;
              else dstInps[idx].value = si.value;
            }
          });
          srcBlk.after(cloneBlk);
          syncFlexibleJSON();
        }
        return;
      }
      const moveBtn = ev.target.closest?.('[data-rg-acf-flex-move]');
      if (moveBtn && blocksContainer) {
        const blkEl = moveBtn.closest('[data-rg-acf-flex-block]');
        if (!blkEl) return;
        const dir = moveBtn.dataset.rgAcfFlexMove;
        if (dir === 'up' && blkEl.previousElementSibling) {
          moveChildNodePreservingState(blocksContainer, blkEl, blkEl.previousElementSibling);
          syncFlexibleJSON();
          moveBtn.focus();
          if (statusEl) statusEl.textContent = 'Moved layout block up';
        } else if (dir === 'down' && blkEl.nextElementSibling) {
          moveChildNodePreservingState(blocksContainer, blkEl, blkEl.nextElementSibling.nextElementSibling);
          syncFlexibleJSON();
          moveBtn.focus();
          if (statusEl) statusEl.textContent = 'Moved layout block down';
        }
        return;
      }
      const rmBtn = ev.target.closest?.('[data-rg-acf-flex-remove]');
      if (rmBtn) {
        rmBtn.closest('[data-rg-acf-flex-block]')?.remove();
        syncFlexibleJSON();
      }
    });
  }

  // ACF Two-Pane Bidirectional Relationship Picker
  for (const rel of document.querySelectorAll('[data-rg-acf-relationship]')) {
    if (rel.dataset.rgBound === '1') continue;
    rel.dataset.rgBound = '1';
    const filterInp = rel.querySelector('[data-rg-acf-rel-filter]');
    const candList = rel.querySelector('[data-rg-acf-rel-candidates]');
    const selList = rel.querySelector('[data-rg-acf-rel-selected]');
    const jsonInp = rel.querySelector('[data-rg-acf-rel-json]');

    function syncRelJSONFromSelected() {
      if (!selList || !jsonInp) return;
      const ids = Array.from(selList.querySelectorAll(':scope > li[data-rel-id]')).map((li) => li.dataset.relId);
      jsonInp.value = JSON.stringify(ids);
      // Reorder candidate checkboxes in DOM order so native form submission preserves ordered IDs too
      if (candList) {
        for (const id of ids) {
          const cb = candList.querySelector(`input[value="${CSS.escape(id)}"]`);
          const li = cb?.closest('li');
          if (li) moveChildNodePreservingState(candList, li, null);
        }
      }
      jsonInp.dispatchEvent(new Event('input', { bubbles: true }));
    }

    filterInp?.addEventListener('input', () => {
      const q = filterInp.value.trim().toLowerCase();
      for (const li of candList?.querySelectorAll('li[data-rel-label]') || []) {
        li.hidden = q !== '' && !(li.dataset.relLabel || '').includes(q);
      }
    });

    candList?.addEventListener('change', (ev) => {
      const cb = ev.target.closest?.('[data-rg-acf-rel-check]');
      if (!cb || !selList) return;
      const id = cb.value;
      const existing = selList.querySelector(`li[data-rel-id="${CSS.escape(id)}"]`);
      if (cb.checked && !existing) {
        const li = document.createElement('li');
        li.dataset.relId = id;
        const sp = document.createElement('span');
        sp.textContent = `${cb.dataset.relTitle || id} (${cb.dataset.relType || 'item'})`;
        const btns = document.createElement('span');
        btns.className = 'rg-acf-rel-item-btns';
        for (const [dir, sym] of [
          ['up', '↑'],
          ['down', '↓'],
        ]) {
          const b = document.createElement('button');
          b.type = 'button';
          b.className = 'button-link';
          b.dataset.rgRelMove = dir;
          b.textContent = sym;
          btns.appendChild(b);
        }
        const rm = document.createElement('button');
        rm.type = 'button';
        rm.className = 'button-link button-link-delete';
        rm.dataset.rgRelRemove = id;
        rm.textContent = '×';
        btns.appendChild(rm);
        li.append(sp, btns);
        selList.appendChild(li);
      } else if (!cb.checked && existing) {
        existing.remove();
      }
      syncRelJSONFromSelected();
    });

    selList?.addEventListener('click', (ev) => {
      const mv = ev.target.closest?.('[data-rg-rel-move]');
      if (mv) {
        const li = mv.closest('li[data-rel-id]');
        if (!li) return;
        if (mv.dataset.rgRelMove === 'up' && li.previousElementSibling) {
          moveChildNodePreservingState(selList, li, li.previousElementSibling);
          syncRelJSONFromSelected();
        } else if (mv.dataset.rgRelMove === 'down' && li.nextElementSibling) {
          moveChildNodePreservingState(selList, li, li.nextElementSibling.nextElementSibling);
          syncRelJSONFromSelected();
        }
        return;
      }
      const rm = ev.target.closest?.('[data-rg-rel-remove]');
      if (rm) {
        const id = rm.dataset.rgRelRemove;
        rm.closest('li[data-rel-id]')?.remove();
        const cb = candList?.querySelector(`input[value="${CSS.escape(id)}"]`);
        if (cb) cb.checked = false;
        syncRelJSONFromSelected();
      }
    });
  }

  // Interactive V11 Recursive Field Group Studio + Split-Pane Preview (/admin/acf/field-groups)
  const builderForm = document.querySelector('form[data-rg-acf-group-builder]');
  if (builderForm) {
    const fieldsTa = document.getElementById('rg-acf-fields-json');
    const locTa = document.getElementById('rg-acf-location-json');
    const fieldsMount = document.getElementById('rg-acf-builder-mount');
    const locMount = document.getElementById('rg-acf-location-mount');
    const previewBox = document.getElementById('rg-acf-live-preview-box');
    const previewStage = document.getElementById('rg-acf-preview-stage');
    const filterInp = builderForm.querySelector('[data-rg-acf-builder-filter]');
    const titleInp = document.getElementById('title');
    const slugInp = document.getElementById('fg-slug');
    const keyInp = document.getElementById('fg-key');

    let fieldTypes = [];
    let studioCtx = {};
    try {
      fieldTypes = JSON.parse(builderForm.dataset.acfFieldTypes || '[]');
    } catch {
      fieldTypes = [{ value: 'text', label: 'Text' }];
    }
    try {
      studioCtx = JSON.parse(builderForm.dataset.acfStudioContext || '{}');
    } catch {
      studioCtx = {};
    }
    if (Array.isArray(studioCtx.field_types) && studioCtx.field_types.length > 0) {
      fieldTypes = studioCtx.field_types;
    }

    const toSlugName = (s) =>
      String(s || '')
        .toLowerCase()
        .replace(/[^a-z0-9]+/g, '_')
        .replace(/^_+|_+$/g, '');

    let slugManual = Boolean(slugInp?.value);
    let keyManual = Boolean(keyInp?.value);
    slugInp?.addEventListener('input', () => { slugManual = true; });
    keyInp?.addEventListener('input', () => { keyManual = true; });
    titleInp?.addEventListener('input', () => {
      const base = toSlugName(titleInp.value);
      if (slugInp && !slugManual) slugInp.value = base.replace(/_/g, '-');
      if (keyInp && !keyManual) keyInp.value = base ? `group_${base}` : '';
    });

    for (const toggleBtn of builderForm.querySelectorAll('[data-rg-acf-toggle-raw]')) {
      toggleBtn.addEventListener('click', () => {
        const target = document.getElementById(toggleBtn.dataset.rgAcfToggleRaw);
        if (target) target.hidden = !target.hidden;
      });
    }
    for (const prevToggle of builderForm.querySelectorAll('[data-rg-acf-toggle-preview]')) {
      prevToggle.addEventListener('click', () => {
        const target = document.getElementById(prevToggle.dataset.rgAcfTogglePreview);
        if (target) target.hidden = !target.hidden;
      });
    }

    let previewMode = 'desktop';
    for (const modeBtn of builderForm.querySelectorAll('[data-rg-acf-preview-mode]')) {
      modeBtn.addEventListener('click', () => {
        previewMode = modeBtn.dataset.rgAcfPreviewMode || 'desktop';
        for (const b of builderForm.querySelectorAll('[data-rg-acf-preview-mode]')) {
          b.setAttribute('aria-selected', String(b === modeBtn));
        }
        if (previewStage) {
          previewStage.className = `rg-acf-preview-stage rg-acf-preview-${previewMode}`;
          renderLivePreview();
        }
      });
    }

    let fieldsState = [];
    let locState = [];
    try {
      fieldsState = JSON.parse(fieldsTa?.value || '[]');
    } catch {
      fieldsState = [];
    }
    try {
      locState = JSON.parse(locTa?.value || '[]');
    } catch {
      locState = [[{ param: 'post_type', operator: '==', value: 'post' }]];
    }

    function syncBuilderJSON() {
      if (fieldsTa) fieldsTa.value = JSON.stringify(fieldsState, null, 2);
      if (locTa) locTa.value = JSON.stringify(locState, null, 2);
      renderLivePreview();
    }

    function renderLivePreview() {
      if (!previewStage || previewBox?.hidden) return;
      previewStage.replaceChildren();
      const scope = document.createElement('div');
      scope.className = 'rg-acf-fields-grid';
      scope.dataset.rgAcfScope = 'true';

      const visibleFields =
        previewMode === 'quick_edit'
          ? fieldsState.filter((f) => f.quick_editable || f.type === 'text' || f.type === 'select' || f.type === 'true_false')
          : fieldsState;

      if (visibleFields.length === 0) {
        const emptyP = document.createElement('p');
        emptyP.className = 'description';
        emptyP.textContent = 'Add fields above to preview interactive layout, validation, formulas, and conditional logic.';
        previewStage.appendChild(emptyP);
        return;
      }

      for (const f of visibleFields) {
        if (f.type === 'tab' || f.type === 'accordion') {
          const hdr = document.createElement('div');
          hdr.className = 'rg-acf-field rg-acf-w-100';
          const st = document.createElement('strong');
          st.textContent = `[${f.type === 'tab' ? 'Tab' : 'Accordion'}] ${f.label || f.name}`;
          hdr.appendChild(st);
          scope.appendChild(hdr);
          continue;
        }
        const widthNum = Number(f.wrapper_width || 100);
        const wCls =
          previewMode === 'sidebar' || previewMode === 'mobile' || previewMode === 'block_inspector'
            ? 'rg-acf-w-100'
            : widthNum <= 25
              ? 'rg-acf-w-25'
              : widthNum <= 34
                ? 'rg-acf-w-33'
                : widthNum <= 50
                  ? 'rg-acf-w-50'
                  : widthNum <= 67
                    ? 'rg-acf-w-66'
                    : widthNum <= 75
                      ? 'rg-acf-w-75'
                      : 'rg-acf-w-100';

        const wrap = document.createElement('div');
        wrap.className = `rg-acf-field ${wCls}`;
        wrap.dataset.acfFieldName = f.name || '';
        wrap.dataset.acfFieldType = f.type || 'text';
        if (Array.isArray(f.conditional_groups) && f.conditional_groups.length > 0) {
          wrap.dataset.acfConditions = JSON.stringify(f.conditional_groups);
        }

        const lblWrap = document.createElement('div');
        lblWrap.className = 'rg-acf-label';
        const lbl = document.createElement('label');
        lbl.textContent = (f.label || f.name || 'Field') + (f.required ? ' *' : '');
        lblWrap.appendChild(lbl);
        if (f.instructions) {
          const desc = document.createElement('p');
          desc.className = 'description';
          desc.textContent = f.instructions;
          lblWrap.appendChild(desc);
        }

        const inpWrap = document.createElement('div');
        inpWrap.className = 'rg-acf-input';
        if (f.type === 'computed') {
          const box = document.createElement('div');
          box.className = 'rg-acf-computed-box';
          box.dataset.rgAcfComputed = f.name || '';
          box.dataset.acfFormula = f.formula || '';
          const out = document.createElement('output');
          out.className = 'rg-acf-computed-val';
          out.dataset.rgAcfComputedOut = 'true';
          out.textContent = '0';
          const code = document.createElement('code');
          code.textContent = f.formula || '{field}';
          box.append(out, code);
          inpWrap.appendChild(box);
        } else if (f.type === 'true_false') {
          const cb = document.createElement('input');
          cb.type = 'checkbox';
          cb.checked = Boolean(f.default_value);
          inpWrap.appendChild(cb);
        } else if (f.type === 'select' || f.type === 'radio' || f.type === 'button_group') {
          const sel = document.createElement('select');
          for (const ch of f.choices || []) {
            const o = document.createElement('option');
            o.value = ch.value;
            o.textContent = ch.label || ch.value;
            sel.appendChild(o);
          }
          inpWrap.appendChild(sel);
        } else if (f.type === 'textarea' || f.type === 'code' || f.type === 'rich_blocks') {
          const ta = document.createElement('textarea');
          ta.rows = 2;
          ta.className = 'large-text';
          ta.placeholder = f.placeholder || '';
          inpWrap.appendChild(ta);
        } else if (f.type === 'repeater') {
          const note = document.createElement('span');
          note.className = 'rg-badge';
          note.textContent = `Repeater (${(f.sub_fields || []).length} sub-fields, mode: ${f.layout_mode || 'table'})`;
          inpWrap.appendChild(note);
        } else if (f.type === 'flexible_content') {
          const note = document.createElement('span');
          note.className = 'rg-badge';
          note.textContent = `Flexible Content (${(f.layouts || []).length} layouts)`;
          inpWrap.appendChild(note);
        } else {
          const inp = document.createElement('input');
          inp.type = f.type === 'number' || f.type === 'range' || f.type === 'rating' ? 'number' : f.type === 'date' ? 'date' : 'text';
          inp.className = 'regular-text';
          inp.value = f.default_value ?? '';
          inp.placeholder = f.placeholder || '';
          inpWrap.appendChild(inp);
        }

        wrap.append(lblWrap, inpWrap);
        scope.appendChild(wrap);
      }
      previewStage.appendChild(scope);
      refreshAllACFConditionalScopes();
    }

    function mkLabeledControl(labelText, ctrlEl, fullSpan = false) {
      const l = document.createElement('label');
      if (fullSpan) l.className = 'rg-acf-full-span';
      const s = document.createElement('span');
      s.textContent = labelText;
      l.append(s, ctrlEl);
      return l;
    }

    function mkTextInput(labelText, val, onChange, placeholder = '', type = 'text', fullSpan = false) {
      const inp = document.createElement('input');
      inp.type = type;
      inp.value = val ?? '';
      inp.placeholder = placeholder;
      inp.addEventListener('input', () => {
        onChange(inp.value);
        syncBuilderJSON();
      });
      return mkLabeledControl(labelText, inp, fullSpan);
    }

    function mkCheckbox(labelText, checked, onChange) {
      const cl = document.createElement('label');
      cl.className = 'inline-check-label';
      const cb = document.createElement('input');
      cb.type = 'checkbox';
      cb.checked = Boolean(checked);
      cb.addEventListener('change', () => {
        onChange(cb.checked);
        syncBuilderJSON();
      });
      cl.append(cb, document.createTextNode(` ${labelText}`));
      return cl;
    }

    // Recursive field slice renderer (used for top-level fields, Group/Repeater sub_fields, Flexible layouts, and Relationship pivot_sub_fields)
    function renderFieldSliceMount(mountEl, listRef, siblingPool, depth = 0) {
      if (!mountEl) return;
      mountEl.replaceChildren();
      const filterNeedle = depth === 0 ? String(filterInp?.value || '').trim().toLowerCase() : '';

      listRef.forEach((f, idx) => {
        const det = document.createElement('details');
        det.className = 'rg-acf-builder-item';
        const hay = `${f.label || ''} ${f.name || ''} ${f.type || ''}`.toLowerCase();
        if (filterNeedle && !hay.includes(filterNeedle)) {
          det.hidden = true;
        }

        const sum = document.createElement('summary');
        const c1 = document.createElement('span');
        c1.textContent = String(idx + 1);
        const c2 = document.createElement('strong');
        c2.textContent = f.label || '(Untitled)';
        const c3 = document.createElement('code');
        c3.textContent = f.name || '';
        const c4 = document.createElement('span');
        c4.textContent = f.type || 'text';
        const c5 = document.createElement('span');
        c5.className = 'description';
        const updateSummaryBadges = () => {
          const flags = [];
          if (f.required) flags.push('Required');
          if (f.unique) flags.push('Unique');
          if (f.index_in_sql) flags.push('SQL Index');
          if (f.show_in_list_table) flags.push('Column');
          if (f.bidirectional_target_field) flags.push(`↔ ${f.bidirectional_target_field}`);
          c5.textContent = flags.join(' · ') || 'Standard';
        };
        updateSummaryBadges();

        // Keyboard Alt+Up / Alt+Down reorder support on summary & details
        det.addEventListener('keydown', (ev) => {
          if (!ev.altKey) return;
          if (ev.key === 'ArrowUp' && idx > 0) {
            ev.preventDefault();
            ev.stopPropagation();
            const [moved] = listRef.splice(idx, 1);
            listRef.splice(idx - 1, 0, moved);
            syncBuilderJSON();
            renderFieldSliceMount(mountEl, listRef, siblingPool, depth);
          } else if (ev.key === 'ArrowDown' && idx < listRef.length - 1) {
            ev.preventDefault();
            ev.stopPropagation();
            const [moved] = listRef.splice(idx, 1);
            listRef.splice(idx + 1, 0, moved);
            syncBuilderJSON();
            renderFieldSliceMount(mountEl, listRef, siblingPool, depth);
          }
        });

        sum.append(c1, c2, c3, c4, c5);

        const body = document.createElement('div');
        body.className = 'rg-acf-builder-body';

        // Action row (Move Up / Move Down / Duplicate / Delete)
        const actionRow = document.createElement('div');
        actionRow.className = 'rg-acf-nested-head';
        const orderBtns = document.createElement('div');
        const upBtn = document.createElement('button');
        upBtn.type = 'button';
        upBtn.className = 'button button-small';
        upBtn.textContent = '↑ Up';
        upBtn.disabled = idx === 0;
        upBtn.addEventListener('click', () => {
          if (idx === 0) return;
          const [m] = listRef.splice(idx, 1);
          listRef.splice(idx - 1, 0, m);
          syncBuilderJSON();
          renderFieldSliceMount(mountEl, listRef, siblingPool, depth);
        });
        const dnBtn = document.createElement('button');
        dnBtn.type = 'button';
        dnBtn.className = 'button button-small';
        dnBtn.textContent = '↓ Down';
        dnBtn.disabled = idx === listRef.length - 1;
        dnBtn.addEventListener('click', () => {
          if (idx >= listRef.length - 1) return;
          const [m] = listRef.splice(idx, 1);
          listRef.splice(idx + 1, 0, m);
          syncBuilderJSON();
          renderFieldSliceMount(mountEl, listRef, siblingPool, depth);
        });
        const dupBtn = document.createElement('button');
        dupBtn.type = 'button';
        dupBtn.className = 'button button-small';
        dupBtn.textContent = 'Duplicate Field';
        dupBtn.addEventListener('click', () => {
          const copy = JSON.parse(JSON.stringify(f));
          copy.name = `${f.name || 'field'}_copy`;
          copy.key = '';
          copy.label = `${f.label || 'Field'} (Copy)`;
          listRef.splice(idx + 1, 0, copy);
          syncBuilderJSON();
          renderFieldSliceMount(mountEl, listRef, siblingPool, depth);
        });
        orderBtns.append(upBtn, document.createTextNode(' '), dnBtn, document.createTextNode(' '), dupBtn);

        const delBtn = document.createElement('button');
        delBtn.type = 'button';
        delBtn.className = 'button-link button-link-delete';
        delBtn.textContent = 'Delete Field';
        delBtn.addEventListener('click', () => {
          listRef.splice(idx, 1);
          syncBuilderJSON();
          renderFieldSliceMount(mountEl, listRef, siblingPool, depth);
        });
        actionRow.append(orderBtns, delBtn);
        body.appendChild(actionRow);

        // 6-Tab Inspector Bar
        const tabDefs = [
          ['general', 'General'],
          ['validation', 'Validation'],
          ['presentation', 'Presentation & Grid'],
          ['conditions', 'Conditional Logic'],
          ['access', 'Access & API'],
          ['indexing', 'Indexing & Columns'],
        ];
        const tabBar = document.createElement('div');
        tabBar.className = 'rg-acf-inspector-tabs';
        tabBar.setAttribute('role', 'tablist');
        const panes = {};
        tabDefs.forEach(([tKey, tLabel], tIdx) => {
          const btn = document.createElement('button');
          btn.type = 'button';
          btn.className = 'rg-acf-inspector-tab';
          btn.setAttribute('role', 'tab');
          btn.setAttribute('aria-selected', String(tIdx === 0));
          btn.textContent = tLabel;
          const pane = document.createElement('div');
          pane.className = 'rg-acf-inspector-pane';
          pane.hidden = tIdx !== 0;
          panes[tKey] = pane;
          btn.addEventListener('click', () => {
            for (const b of tabBar.querySelectorAll('[role="tab"]')) {
              b.setAttribute('aria-selected', String(b === btn));
            }
            for (const [k, p] of Object.entries(panes)) {
              p.hidden = k !== tKey;
            }
          });
          tabBar.appendChild(btn);
        });
        body.appendChild(tabBar);
        for (const p of Object.values(panes)) body.appendChild(p);

        // --- TAB 1: General & Recursive Type-Specific Studio ---
        let nameTouched = Boolean(f.name && !/^custom_field_\d+$/.test(f.name) && !/^sub_field_\d+$/.test(f.name));
        const nameWrap = mkTextInput('Field Name (Slug)', f.name, (v) => {
          nameTouched = true;
          f.name = toSlugName(v);
          c3.textContent = f.name;
        }, 'field_slug');
        const nameInputEl = nameWrap.querySelector('input');

        panes.general.appendChild(
          mkTextInput('Field Label', f.label, (v) => {
            f.label = v;
            c2.textContent = v || '(Untitled)';
            if (!nameTouched && nameInputEl) {
              f.name = toSlugName(v);
              nameInputEl.value = f.name;
              c3.textContent = f.name;
            }
          }, 'e.g. Monthly Recurring Revenue'),
        );
        panes.general.appendChild(nameWrap);

        const typeSel = document.createElement('select');
        for (const ft of fieldTypes) {
          const opt = document.createElement('option');
          opt.value = ft.value;
          opt.textContent = ft.label;
          if (ft.value === (f.type || 'text')) opt.selected = true;
          typeSel.appendChild(opt);
        }
        const typeWarn = document.createElement('span');
        typeWarn.className = 'description rg-acf-full-span';
        typeWarn.hidden = true;
        typeSel.addEventListener('change', () => {
          const prevType = f.type || 'text';
          const nextType = typeSel.value;
          if ((prevType === 'repeater' || prevType === 'flexible_content' || prevType === 'group') && nextType !== prevType) {
            typeWarn.hidden = false;
            typeWarn.textContent = `Note: Converting from compound type "${prevType}" to "${nextType}" — use Tools → Safe Field Migration to coerce stored entries.`;
          } else {
            typeWarn.hidden = true;
          }
          f.type = nextType;
          c4.textContent = f.type;
          syncBuilderJSON();
          renderFieldSliceMount(mountEl, listRef, siblingPool, depth);
        });
        panes.general.appendChild(mkLabeledControl('Field Type', typeSel));
        panes.general.appendChild(mkTextInput('Default Value', f.default_value ?? '', (v) => { f.default_value = v; }));
        panes.general.appendChild(mkTextInput('Instructions', f.instructions ?? '', (v) => { f.instructions = v; }, 'Shown to editors below the label', 'text', true));
        panes.general.appendChild(typeWarn);

        const curType = f.type || 'text';
        // Choices Matrix Editor for choice types
        if (['select', 'multiselect', 'checkbox', 'radio', 'button_group'].includes(curType)) {
          const chBox = document.createElement('div');
          chBox.className = 'rg-acf-nested-box rg-acf-full-span';
          const chHead = document.createElement('div');
          chHead.className = 'rg-acf-nested-head';
          const chTitle = document.createElement('strong');
          chTitle.textContent = 'Visual Choices Matrix';
          const addChBtn = document.createElement('button');
          addChBtn.type = 'button';
          addChBtn.className = 'button button-small';
          addChBtn.textContent = '+ Add Choice';
          chHead.append(chTitle, addChBtn);

          const tbl = document.createElement('table');
          tbl.className = 'rg-acf-choices-table';
          const tbody = document.createElement('tbody');
          tbl.appendChild(tbody);

          const renderChoicesRows = () => {
            tbody.replaceChildren();
            if (!Array.isArray(f.choices)) f.choices = [];
            f.choices.forEach((ch, cIdx) => {
              const tr = document.createElement('tr');
              const tdV = document.createElement('td');
              const iV = document.createElement('input');
              iV.type = 'text';
              iV.placeholder = 'value';
              iV.value = ch.value || '';
              iV.addEventListener('input', () => { ch.value = iV.value; syncBuilderJSON(); });
              tdV.appendChild(iV);

              const tdL = document.createElement('td');
              const iL = document.createElement('input');
              iL.type = 'text';
              iL.placeholder = 'Label';
              iL.value = ch.label || '';
              iL.addEventListener('input', () => { ch.label = iL.value; syncBuilderJSON(); });
              tdL.appendChild(iL);

              const tdRm = document.createElement('td');
              const rm = document.createElement('button');
              rm.type = 'button';
              rm.className = 'button-link button-link-delete';
              rm.textContent = '×';
              rm.addEventListener('click', () => {
                f.choices.splice(cIdx, 1);
                syncBuilderJSON();
                renderChoicesRows();
              });
              tdRm.appendChild(rm);
              tr.append(tdV, tdL, tdRm);
              tbody.appendChild(tr);
            });
          };
          addChBtn.addEventListener('click', () => {
            if (!Array.isArray(f.choices)) f.choices = [];
            f.choices.push({ value: `opt_${f.choices.length + 1}`, label: `Option ${f.choices.length + 1}` });
            syncBuilderJSON();
            renderChoicesRows();
          });

          const bulkTa = document.createElement('textarea');
          bulkTa.rows = 2;
          bulkTa.className = 'large-text code';
          bulkTa.placeholder = 'Bulk paste (one per line: value : Label)';
          const bulkBtn = document.createElement('button');
          bulkBtn.type = 'button';
          bulkBtn.className = 'button button-small';
          bulkBtn.textContent = 'Import Lines into Choices';
          bulkBtn.addEventListener('click', () => {
            const lines = bulkTa.value.split(/\r?\n/).map((s) => s.trim()).filter(Boolean);
            if (!Array.isArray(f.choices)) f.choices = [];
            for (const ln of lines) {
              const parts = ln.split(':');
              const val = toSlugName(parts[0]);
              const lbl = (parts.slice(1).join(':') || parts[0]).trim();
              if (val) f.choices.push({ value: val, label: lbl });
            }
            bulkTa.value = '';
            syncBuilderJSON();
            renderChoicesRows();
          });
          renderChoicesRows();
          chBox.append(chHead, tbl, bulkTa, bulkBtn);
          panes.general.appendChild(chBox);
        }

        // Recursive Group & Repeater Sub-Fields Visual Editor
        if ((curType === 'group' || curType === 'repeater') && depth < 4) {
          if (curType === 'repeater') {
            const modeSel = document.createElement('select');
            for (const [mv, ml] of [['table', 'Table'], ['block', 'Block Cards'], ['row', 'Stacked Rows']]) {
              const o = document.createElement('option');
              o.value = mv;
              o.textContent = ml;
              if ((f.layout_mode || 'table') === mv) o.selected = true;
              modeSel.appendChild(o);
            }
            modeSel.addEventListener('change', () => { f.layout_mode = modeSel.value; syncBuilderJSON(); });
            panes.general.appendChild(mkLabeledControl('Repeater Layout Mode', modeSel));
            panes.general.appendChild(mkTextInput('Min Rows', f.min_rows || '', (v) => { f.min_rows = Number(v) || 0; }, '0', 'number'));
            panes.general.appendChild(mkTextInput('Max Rows', f.max_rows || '', (v) => { f.max_rows = Number(v) || 0; }, '0', 'number'));
            panes.general.appendChild(mkTextInput('Collapsed Summary Sub-Field', f.collapsed_field || '', (v) => { f.collapsed_field = v; }, 'e.g. title'));
            panes.general.appendChild(mkTextInput('Add Row Button Label', f.button_label || '', (v) => { f.button_label = v; }, 'Add Row'));
          }
          const subBox = document.createElement('div');
          subBox.className = 'rg-acf-nested-box rg-acf-full-span';
          const subHead = document.createElement('div');
          subHead.className = 'rg-acf-nested-head';
          const subTitle = document.createElement('strong');
          subTitle.textContent = `${curType === 'repeater' ? 'Repeater' : 'Group'} Sub-Fields`;
          const addSubBtn = document.createElement('button');
          addSubBtn.type = 'button';
          addSubBtn.className = 'button button-small button-primary';
          addSubBtn.textContent = '+ Add Sub-Field';
          subHead.append(subTitle, addSubBtn);
          const subMount = document.createElement('div');
          if (!Array.isArray(f.sub_fields)) f.sub_fields = [];
          addSubBtn.addEventListener('click', () => {
            f.sub_fields.push({ name: `sub_field_${f.sub_fields.length + 1}`, label: `Sub Field ${f.sub_fields.length + 1}`, type: 'text', wrapper_width: 100 });
            syncBuilderJSON();
            renderFieldSliceMount(subMount, f.sub_fields, f.sub_fields, depth + 1);
          });
          renderFieldSliceMount(subMount, f.sub_fields, f.sub_fields, depth + 1);
          subBox.append(subHead, subMount);
          panes.general.appendChild(subBox);
        }

        // Recursive Flexible Content Layouts Visual Editor
        if (curType === 'flexible_content' && depth < 4) {
          panes.general.appendChild(mkTextInput('Add Layout Button Label', f.button_label || '', (v) => { f.button_label = v; }, 'Add Section'));
          const flexBox = document.createElement('div');
          flexBox.className = 'rg-acf-nested-box rg-acf-full-span';
          const flexHead = document.createElement('div');
          flexHead.className = 'rg-acf-nested-head';
          const flexTitle = document.createElement('strong');
          flexTitle.textContent = 'Flexible Content Layouts';
          const addLayBtn = document.createElement('button');
          addLayBtn.type = 'button';
          addLayBtn.className = 'button button-small button-primary';
          addLayBtn.textContent = '+ Add Layout';
          flexHead.append(flexTitle, addLayBtn);
          const layMount = document.createElement('div');
          if (!Array.isArray(f.layouts)) f.layouts = [];

          const renderLayouts = () => {
            layMount.replaceChildren();
            f.layouts.forEach((lay, lIdx) => {
              const lCard = document.createElement('div');
              lCard.className = 'rg-acf-nested-box';
              const lHead = document.createElement('div');
              lHead.className = 'rg-acf-nested-head';
              const lName = mkTextInput('Layout Name', lay.name || '', (v) => { lay.name = toSlugName(v); }, 'hero_section');
              const lLbl = mkTextInput('Layout Label', lay.label || '', (v) => { lay.label = v; }, 'Hero Section');
              const rmLay = document.createElement('button');
              rmLay.type = 'button';
              rmLay.className = 'button-link button-link-delete';
              rmLay.textContent = 'Delete Layout';
              rmLay.addEventListener('click', () => {
                f.layouts.splice(lIdx, 1);
                syncBuilderJSON();
                renderLayouts();
              });
              lHead.append(lLbl, lName, rmLay);
              const lSubMount = document.createElement('div');
              if (!Array.isArray(lay.sub_fields)) lay.sub_fields = [];
              const addLSub = document.createElement('button');
              addLSub.type = 'button';
              addLSub.className = 'button button-small';
              addLSub.textContent = '+ Add Layout Sub-Field';
              addLSub.addEventListener('click', () => {
                lay.sub_fields.push({ name: `field_${lay.sub_fields.length + 1}`, label: `Field ${lay.sub_fields.length + 1}`, type: 'text' });
                syncBuilderJSON();
                renderFieldSliceMount(lSubMount, lay.sub_fields, lay.sub_fields, depth + 1);
              });
              renderFieldSliceMount(lSubMount, lay.sub_fields, lay.sub_fields, depth + 1);
              lCard.append(lHead, lSubMount, addLSub);
              layMount.appendChild(lCard);
            });
          };
          addLayBtn.addEventListener('click', () => {
            f.layouts.push({ name: `layout_${f.layouts.length + 1}`, label: `Layout ${f.layouts.length + 1}`, sub_fields: [] });
            syncBuilderJSON();
            renderLayouts();
          });
          renderLayouts();
          flexBox.append(flexHead, layMount);
          panes.general.appendChild(flexBox);
        }

        // Clone Field Searchable Group Picker (with automatic self-cycle prevention via studioCtx.field_groups)
        if (curType === 'clone') {
          const cloneSel = document.createElement('select');
          const emptyO = document.createElement('option');
          emptyO.value = '';
          emptyO.textContent = '— Select Field Group to Clone —';
          cloneSel.appendChild(emptyO);
          for (const g of studioCtx.field_groups || []) {
            const o = document.createElement('option');
            o.value = g.slug;
            o.textContent = `${g.title} (${g.slug})`;
            if (Array.isArray(f.clone_targets) && f.clone_targets.includes(g.slug)) o.selected = true;
            cloneSel.appendChild(o);
          }
          cloneSel.addEventListener('change', () => {
            f.clone_targets = cloneSel.value ? [cloneSel.value] : [];
            syncBuilderJSON();
          });
          panes.general.appendChild(mkLabeledControl('Clone Source Group (Cycle-Safe)', cloneSel, true));
        }

        // Relational, Pivot & V11 Native Type Specific Settings
        if (curType === 'relationship' || curType === 'post_object') {
          panes.general.appendChild(
            mkTextInput('Target Post Types (CSV)', (f.target_post_types || []).join(', '), (v) => {
              f.target_post_types = v.split(',').map((s) => s.trim()).filter(Boolean);
            }, 'e.g. post, case-study'),
          );
          panes.general.appendChild(mkCheckbox('Allow Inline "+ Quick Create"', f.allow_quick_create, (c) => { f.allow_quick_create = c; }));
          if (curType === 'relationship') {
            panes.general.appendChild(
              mkTextInput('Bidirectional Inverse Field', f.bidirectional_target_field || '', (v) => {
                f.bidirectional_target_field = toSlugName(v);
                updateSummaryBadges();
              }, 'e.g. related_case_studies'),
            );
            const pivBox = document.createElement('div');
            pivBox.className = 'rg-acf-nested-box rg-acf-full-span';
            const pivHead = document.createElement('div');
            pivHead.className = 'rg-acf-nested-head';
            const pivTitle = document.createElement('strong');
            pivTitle.textContent = 'Relationship Edge / Pivot Sub-Fields (e.g. Role, Billing Split)';
            const addPivBtn = document.createElement('button');
            addPivBtn.type = 'button';
            addPivBtn.className = 'button button-small';
            addPivBtn.textContent = '+ Add Pivot Field';
            pivHead.append(pivTitle, addPivBtn);
            const pivMount = document.createElement('div');
            if (!Array.isArray(f.pivot_sub_fields)) f.pivot_sub_fields = [];
            addPivBtn.addEventListener('click', () => {
              f.pivot_sub_fields.push({ name: `pivot_${f.pivot_sub_fields.length + 1}`, label: `Edge Role`, type: 'text' });
              syncBuilderJSON();
              renderFieldSliceMount(pivMount, f.pivot_sub_fields, f.pivot_sub_fields, depth + 1);
            });
            renderFieldSliceMount(pivMount, f.pivot_sub_fields, f.pivot_sub_fields, depth + 1);
            pivBox.append(pivHead, pivMount);
            panes.general.appendChild(pivBox);
          }
        }
        if (curType === 'taxonomy') {
          panes.general.appendChild(mkTextInput('Target Taxonomy', f.target_taxonomy || '', (v) => { f.target_taxonomy = v; }, 'category'));
          panes.general.appendChild(mkCheckbox('Multiple Terms', f.multiple, (c) => { f.multiple = c; }));
          panes.general.appendChild(mkCheckbox('Allow Inline "+ Quick Create"', f.allow_quick_create, (c) => { f.allow_quick_create = c; }));
        }
        if (curType === 'computed') {
          panes.general.appendChild(mkTextInput('Deterministic Formula', f.formula || '', (v) => { f.formula = v; }, 'round({price} * (1 - {discount_pct} / 100), 2)', 'text', true));
        }
        if (curType === 'money') {
          panes.general.appendChild(mkTextInput('Default Currency (ISO 4217)', f.currency_default || 'USD', (v) => { f.currency_default = v.toUpperCase(); }, 'USD'));
          panes.general.appendChild(mkTextInput('Allowed Currencies (CSV)', (f.allowed_currencies || []).join(', '), (v) => {
            f.allowed_currencies = v.split(',').map((s) => s.trim().toUpperCase()).filter(Boolean);
          }, 'USD, EUR, GBP'));
        }
        if (curType === 'rating') {
          panes.general.appendChild(mkTextInput('Max Rating Stars', f.rating_max || 5, (v) => { f.rating_max = Number(v) || 5; }, '5', 'number'));
          panes.general.appendChild(mkCheckbox('Allow Half-Star Increments (0.5)', f.rating_allow_half, (c) => { f.rating_allow_half = c; }));
        }
        if (curType === 'matrix_table') {
          panes.general.appendChild(mkTextInput('Matrix Column Headers (CSV)', (f.matrix_headers || []).join(', '), (v) => {
            f.matrix_headers = v.split(',').map((s) => s.trim()).filter(Boolean);
          }, 'Feature, Starter, Enterprise', 'text', true));
        }

        // --- TAB 2: Validation ---
        panes.validation.appendChild(mkCheckbox('Required Field', f.required, (c) => { f.required = c; updateSummaryBadges(); }));
        panes.validation.appendChild(mkCheckbox('Unique Per Content Type / Scope', f.unique, (c) => { f.unique = c; updateSummaryBadges(); }));
        panes.validation.appendChild(mkTextInput('Minimum Value', f.min ?? '', (v) => { f.min = v === '' ? undefined : Number(v); }, '', 'number'));
        panes.validation.appendChild(mkTextInput('Maximum Value', f.max ?? '', (v) => { f.max = v === '' ? undefined : Number(v); }, '', 'number'));
        panes.validation.appendChild(mkTextInput('Min Character Length', f.min_length || '', (v) => { f.min_length = Number(v) || 0; }, '', 'number'));
        panes.validation.appendChild(mkTextInput('Max Character Length', f.max_length || '', (v) => { f.max_length = Number(v) || 0; }, '', 'number'));
        panes.validation.appendChild(mkTextInput('Validation Regex Pattern', f.validation_regex || '', (v) => { f.validation_regex = v; }, '^[A-Z]{2}-[0-9]{4}$'));
        panes.validation.appendChild(mkTextInput('Custom Validation Error Message', f.validation_message || '', (v) => { f.validation_message = v; }, 'Must match SKU format XX-0000'));

        // --- TAB 3: Presentation & Grid ---
        const widthSel = document.createElement('select');
        for (const wPct of [100, 75, 66, 50, 33, 25]) {
          const o = document.createElement('option');
          o.value = String(wPct);
          o.textContent = `${wPct}% Grid Width`;
          if (Number(f.wrapper_width || 100) === wPct) o.selected = true;
          widthSel.appendChild(o);
        }
        widthSel.addEventListener('change', () => { f.wrapper_width = Number(widthSel.value) || 100; syncBuilderJSON(); });
        panes.presentation.appendChild(mkLabeledControl('Wrapper CSS Grid Width', widthSel));
        panes.presentation.appendChild(mkTextInput('Placeholder', f.placeholder || '', (v) => { f.placeholder = v; }));
        panes.presentation.appendChild(mkTextInput('Prepend Addon', f.prepend || '', (v) => { f.prepend = v; }, '$ or https://'));
        panes.presentation.appendChild(mkTextInput('Append Addon', f.append || '', (v) => { f.append = v; }, 'ms or %'));
        if (curType === 'true_false') {
          panes.presentation.appendChild(mkTextInput('Toggle Label', f.ui_toggle_text || '', (v) => { f.ui_toggle_text = v; }, 'Enabled'));
        }
        if (curType === 'accordion') {
          panes.presentation.appendChild(mkCheckbox('Open Accordion by Default', f.accordion_open, (c) => { f.accordion_open = c; }));
        }

        // --- TAB 4: Visual OR-of-AND Conditional Logic Matrix ---
        const condWrap = document.createElement('div');
        condWrap.className = 'rg-acf-full-span';
        const condMount = document.createElement('div');
        const addCondOrBtn = document.createElement('button');
        addCondOrBtn.type = 'button';
        addCondOrBtn.className = 'button button-small';
        addCondOrBtn.textContent = '+ Add Conditional Rule Group (OR)';

        const renderCondGroups = () => {
          condMount.replaceChildren();
          if (!Array.isArray(f.conditional_groups)) f.conditional_groups = [];
          const candidates = (siblingPool || fieldsState).filter((sib) => sib !== f && sib.name);
          f.conditional_groups.forEach((andGrp, cgIdx) => {
            const grpBox = document.createElement('div');
            grpBox.className = 'rg-acf-cond-or-group';
            andGrp.forEach((rule, crIdx) => {
              const rRow = document.createElement('div');
              rRow.className = 'rg-acf-cond-and-row';

              const fSel = document.createElement('select');
              const defOpt = document.createElement('option');
              defOpt.value = rule.field || '';
              defOpt.textContent = rule.field ? `Field: ${rule.field}` : '— Select Sibling Field —';
              fSel.appendChild(defOpt);
              for (const cand of candidates) {
                const o = document.createElement('option');
                o.value = cand.name;
                o.textContent = `${cand.label || cand.name} (${cand.name})`;
                if (rule.field === cand.name) o.selected = true;
                fSel.appendChild(o);
              }
              fSel.addEventListener('change', () => { rule.field = fSel.value; syncBuilderJSON(); });

              const opSel = document.createElement('select');
              for (const [ov, ol] of [
                ['==', 'equals (==)'],
                ['!=', 'not equals (!=)'],
                ['contains', 'contains'],
                ['in', 'in comma list'],
                ['>', 'greater than (>)'],
                ['<', 'less than (<)'],
                ['>=', 'at least (>=)'],
                ['<=', 'at most (<=)'],
                ['matches_regex', 'matches regex'],
                ['not_empty', 'has any value'],
                ['empty', 'is empty'],
              ]) {
                const o = document.createElement('option');
                o.value = ov;
                o.textContent = ol;
                if ((rule.operator || '==') === ov) o.selected = true;
                opSel.appendChild(o);
              }
              opSel.addEventListener('change', () => { rule.operator = opSel.value; syncBuilderJSON(); });

              const vInp = document.createElement('input');
              vInp.type = 'text';
              vInp.placeholder = 'Compare value';
              vInp.value = rule.value ?? '';
              vInp.addEventListener('input', () => { rule.value = vInp.value; syncBuilderJSON(); });

              const btns = document.createElement('div');
              const andB = document.createElement('button');
              andB.type = 'button';
              andB.className = 'button button-small';
              andB.textContent = 'AND';
              andB.addEventListener('click', () => {
                andGrp.push({ field: candidates[0]?.name || '', operator: '==', value: '' });
                syncBuilderJSON();
                renderCondGroups();
              });
              const rmB = document.createElement('button');
              rmB.type = 'button';
              rmB.className = 'button-link button-link-delete';
              rmB.textContent = '×';
              rmB.addEventListener('click', () => {
                andGrp.splice(crIdx, 1);
                if (andGrp.length === 0) f.conditional_groups.splice(cgIdx, 1);
                syncBuilderJSON();
                renderCondGroups();
              });
              btns.append(andB, document.createTextNode(' '), rmB);
              rRow.append(fSel, opSel, vInp, btns);
              grpBox.appendChild(rRow);
            });
            condMount.appendChild(grpBox);
          });
        };
        addCondOrBtn.addEventListener('click', () => {
          if (!Array.isArray(f.conditional_groups)) f.conditional_groups = [];
          const firstCand = (siblingPool || fieldsState).find((sib) => sib !== f && sib.name);
          f.conditional_groups.push([{ field: firstCand?.name || '', operator: '==', value: '1' }]);
          syncBuilderJSON();
          renderCondGroups();
        });
        renderCondGroups();
        condWrap.append(condMount, addCondOrBtn);
        panes.conditions.appendChild(condWrap);

        // --- TAB 5: Access RBAC & API ---
        panes.access.appendChild(
          mkTextInput('View Roles (empty = all roles)', (f.view_roles || []).join(', '), (v) => {
            f.view_roles = v.split(',').map((s) => s.trim()).filter(Boolean);
          }, 'administrator, editor'),
        );
        panes.access.appendChild(
          mkTextInput('Edit Roles (empty = all editors)', (f.edit_roles || []).join(', '), (v) => {
            f.edit_roles = v.split(',').map((s) => s.trim()).filter(Boolean);
          }, 'administrator'),
        );
        panes.access.appendChild(mkCheckbox('Expose in Headless REST & OpenAPI', f.show_in_rest !== false, (c) => { f.show_in_rest = c; }));
        panes.access.appendChild(mkCheckbox('Expose in Dynamic GraphQL', f.show_in_graphql !== false, (c) => { f.show_in_graphql = c; }));
        panes.access.appendChild(mkCheckbox('Allow Public Theme Binding ({{ post.field.* }})', Boolean(f.public_theme_binding), (c) => { f.public_theme_binding = c; }));

        // --- TAB 6: Indexing, Search & Admin Columns ---
        panes.indexing.appendChild(mkCheckbox('Index in SQL Meta Pushdown Table', Boolean(f.index_in_sql), (c) => { f.index_in_sql = c; updateSummaryBadges(); }));
        panes.indexing.appendChild(mkCheckbox('Include in BM25F + Vector Search', Boolean(f.searchable), (c) => { f.searchable = c; }));
        panes.indexing.appendChild(mkTextInput('BM25F Search Boost Weight', f.search_weight || '', (v) => { f.search_weight = Number(v) || 0; }, 'e.g. 2.5', 'number'));
        panes.indexing.appendChild(mkCheckbox('Show Column in Admin List Table', Boolean(f.show_in_list_table), (c) => { f.show_in_list_table = c; updateSummaryBadges(); }));
        panes.indexing.appendChild(mkCheckbox('Sortable Admin Column', Boolean(f.sortable), (c) => { f.sortable = c; }));
        panes.indexing.appendChild(mkCheckbox('Filterable Dropdown in List Table', Boolean(f.filterable), (c) => { f.filterable = c; }));
        panes.indexing.appendChild(mkCheckbox('Inline Quick Edit', Boolean(f.quick_editable), (c) => { f.quick_editable = c; }));
        panes.indexing.appendChild(mkCheckbox('Batch Bulk Edit', Boolean(f.bulk_editable), (c) => { f.bulk_editable = c; }));

        det.append(sum, body);
        mountEl.appendChild(det);
      });
    }

    function renderBuilderFields() {
      renderFieldSliceMount(fieldsMount, fieldsState, fieldsState, 0);
      renderLivePreview();
    }

    filterInp?.addEventListener('input', () => renderBuilderFields());

    function locationOptionsForParam(param) {
      switch (param) {
        case 'post_type':
        case 'comment':
          return studioCtx.post_types || [];
        case 'options_page':
          return studioCtx.options_pages || [];
        case 'page_template':
          return studioCtx.page_templates || [];
        case 'post_taxonomy':
          return studioCtx.terms || [];
        case 'taxonomy':
          return [{ value: 'all', label: 'All Taxonomies' }, ...(studioCtx.taxonomies || [])];
        case 'post_status':
          return studioCtx.post_statuses || [];
        case 'user_role':
          return studioCtx.roles || [];
        case 'user_form':
          return [
            { value: 'all', label: 'All User & Profile Screens' },
            { value: 'edit', label: 'Edit / Add User Screen' },
            { value: 'profile', label: 'Operator Own Profile' },
          ];
        case 'attachment':
          return [
            { value: 'all', label: 'All Media Attachments' },
            { value: 'image/*', label: 'Images (image/*)' },
            { value: 'application/pdf', label: 'PDF Documents' },
          ];
        case 'nav_menu_item':
          return [
            { value: 'all', label: 'All Navigation Menus' },
            { value: 'primary', label: 'Primary Navigation' },
            { value: 'footer', label: 'Footer Navigation' },
          ];
        case 'block':
          return studioCtx.custom_blocks || [];
        case 'resource':
          return studioCtx.resources || [];
        default:
          return [];
      }
    }

    function renderBuilderLocations() {
      if (!locMount) return;
      locMount.replaceChildren();
      locState.forEach((andGroup, gIdx) => {
        const grpEl = document.createElement('div');
        grpEl.className = 'rg-acf-loc-group';
        andGroup.forEach((rule, rIdx) => {
          const row = document.createElement('div');
          row.className = 'rg-acf-loc-row';

          const pSel = document.createElement('select');
          for (const [val, txt] of [
            ['post_type', 'Post Type'],
            ['page_template', 'Page Template'],
            ['post_status', 'Post Status'],
            ['post_taxonomy', 'Post Taxonomy Term'],
            ['taxonomy', 'Taxonomy Term Screen (Term Meta)'],
            ['user_form', 'User / Profile Screen (User Meta)'],
            ['user_role', 'Current Operator Role'],
            ['attachment', 'Media Attachment (Media Meta)'],
            ['comment', 'Comment Moderation (Comment Meta)'],
            ['nav_menu_item', 'Navigation Menu Item (Menu Meta)'],
            ['options_page', 'Options Page'],
            ['block', 'Custom Block (ACF Block)'],
            ['resource', 'Back-Office Resource Table'],
          ]) {
            const o = document.createElement('option');
            o.value = val;
            o.textContent = txt;
            if (rule.param === val) o.selected = true;
            pSel.appendChild(o);
          }
          pSel.addEventListener('change', () => {
            rule.param = pSel.value;
            const opts = locationOptionsForParam(rule.param);
            if (opts.length > 0) rule.value = opts[0].value;
            syncBuilderJSON();
            renderBuilderLocations();
          });

          const opSel = document.createElement('select');
          for (const [val, txt] of [
            ['==', 'is equal to'],
            ['!=', 'is not equal to'],
          ]) {
            const o = document.createElement('option');
            o.value = val;
            o.textContent = txt;
            if ((rule.operator || '==') === val) o.selected = true;
            opSel.appendChild(o);
          }
          opSel.addEventListener('change', () => {
            rule.operator = opSel.value;
            syncBuilderJSON();
          });

          const opts = locationOptionsForParam(rule.param || 'post_type');
          let valCtrl;
          if (opts.length > 0) {
            valCtrl = document.createElement('select');
            let matched = false;
            for (const opt of opts) {
              const o = document.createElement('option');
              o.value = opt.value;
              o.textContent = opt.label;
              if (rule.value === opt.value) {
                o.selected = true;
                matched = true;
              }
              valCtrl.appendChild(o);
            }
            if (!matched && rule.value) {
              const customO = document.createElement('option');
              customO.value = rule.value;
              customO.textContent = rule.value;
              customO.selected = true;
              valCtrl.appendChild(customO);
            }
            valCtrl.addEventListener('change', () => {
              rule.value = valCtrl.value;
              syncBuilderJSON();
            });
          } else {
            valCtrl = document.createElement('input');
            valCtrl.type = 'text';
            valCtrl.value = rule.value || '';
            valCtrl.placeholder = 'Target slug or rule value';
            valCtrl.addEventListener('input', () => {
              rule.value = valCtrl.value;
              syncBuilderJSON();
            });
          }

          const actWrap = document.createElement('div');
          const andBtn = document.createElement('button');
          andBtn.type = 'button';
          andBtn.className = 'button button-small';
          andBtn.textContent = 'AND';
          andBtn.addEventListener('click', () => {
            andGroup.push({ param: 'post_type', operator: '==', value: 'post' });
            syncBuilderJSON();
            renderBuilderLocations();
          });
          actWrap.appendChild(andBtn);
          if (locState.length > 1 || andGroup.length > 1) {
            const rmBtn = document.createElement('button');
            rmBtn.type = 'button';
            rmBtn.className = 'button-link button-link-delete';
            rmBtn.textContent = ' ×';
            rmBtn.addEventListener('click', () => {
              andGroup.splice(rIdx, 1);
              if (andGroup.length === 0) locState.splice(gIdx, 1);
              syncBuilderJSON();
              renderBuilderLocations();
            });
            actWrap.appendChild(rmBtn);
          }
          row.append(pSel, opSel, valCtrl, actWrap);
          grpEl.appendChild(row);
        });
        locMount.appendChild(grpEl);
      });
    }

    builderForm.querySelector('[data-rg-acf-builder-add]')?.addEventListener('click', () => {
      const n = fieldsState.length + 1;
      fieldsState.push({
        name: `custom_field_${n}`,
        label: `Custom Field ${n}`,
        type: 'text',
        wrapper_width: 100,
      });
      syncBuilderJSON();
      renderBuilderFields();
    });

    builderForm.querySelector('[data-rg-acf-location-add-or]')?.addEventListener('click', () => {
      locState.push([{ param: 'post_type', operator: '==', value: 'post' }]);
      syncBuilderJSON();
      renderBuilderLocations();
    });

    fieldsTa?.addEventListener('change', () => {
      try {
        fieldsState = JSON.parse(fieldsTa.value || '[]');
        renderBuilderFields();
      } catch {
        // ignore partial JSON edit
      }
    });
    locTa?.addEventListener('change', () => {
      try {
        locState = JSON.parse(locTa.value || '[]');
        renderBuilderLocations();
      } catch {
        // ignore partial JSON edit
      }
    });

    renderBuilderFields();
    renderBuilderLocations();
  }

  // Interactive SVG Schema & Relationship Graph (/admin/acf/schema-graph)
  const graphRoot = document.querySelector('[data-rg-schema-graph]');
  if (graphRoot) {
    let snap = { nodes: [], edges: [] };
    try {
      snap = JSON.parse(graphRoot.dataset.rgSchemaJson || '{}');
    } catch {
      snap = { nodes: [], edges: [] };
    }
    const inspBody = graphRoot.querySelector('[data-rg-sg-inspector-body]');
    const sgFilter = document.querySelector('[data-rg-sg-filter]');
    const nodeEls = Array.from(graphRoot.querySelectorAll('[data-rg-sg-node]'));
    const edgeEls = Array.from(graphRoot.querySelectorAll('.rg-sg-edge-group'));

    const selectGraphNode = (nodeId) => {
      const nodeData = (snap.nodes || []).find((n) => n.id === nodeId);
      for (const el of nodeEls) {
        el.classList.toggle('is-selected', el.dataset.rgSgNode === nodeId);
      }
      for (const eg of edgeEls) {
        const connected = eg.dataset.sgFrom === nodeId || eg.dataset.sgTo === nodeId;
        eg.classList.toggle('is-highlighted', connected);
      }
      if (!nodeData || !inspBody) return;
      inspBody.replaceChildren();
      const h3 = document.createElement('h3');
      h3.className = 'rg-sg-insp-title';
      h3.textContent = nodeData.title || nodeData.id;
      const sub = document.createElement('p');
      sub.className = 'description';
      sub.textContent = `${nodeData.kind} · ${nodeData.slug || nodeData.id} · ${nodeData.entry_count || 0} entries`;
      inspBody.append(h3, sub);

      if (Array.isArray(nodeData.fields) && nodeData.fields.length > 0) {
        const chips = document.createElement('div');
        chips.className = 'rg-sg-field-chips';
        for (const fn of nodeData.fields) {
          const c = document.createElement('code');
          c.textContent = fn;
          chips.appendChild(c);
        }
        inspBody.appendChild(chips);
      }

      const acts = document.createElement('div');
      acts.className = 'rg-sg-actions';
      if (nodeData.edit_url) {
        const a = document.createElement('a');
        a.className = 'button button-primary button-small';
        a.href = nodeData.edit_url;
        a.textContent = 'Configure';
        acts.appendChild(a);
      }
      for (const qa of nodeData.quick_actions || []) {
        const a = document.createElement('a');
        a.className = 'button button-small';
        a.href = qa.href;
        a.textContent = qa.label;
        acts.appendChild(a);
      }
      inspBody.appendChild(acts);
    };

    for (const el of nodeEls) {
      el.addEventListener('click', () => selectGraphNode(el.dataset.rgSgNode));
      el.addEventListener('keydown', (ev) => {
        if (ev.key === 'Enter' || ev.key === ' ') {
          ev.preventDefault();
          selectGraphNode(el.dataset.rgSgNode);
        }
      });
    }
    sgFilter?.addEventListener('input', () => {
      const q = sgFilter.value.trim().toLowerCase();
      for (const el of nodeEls) {
        const match = !q || (el.dataset.rgSgHaystack || '').includes(q);
        el.classList.toggle('is-dimmed', !match);
      }
    });
  }

  // CPT Studio Auto-Singular & Slug Generator
  const cptForm = document.querySelector('form[data-rg-cpt-studio-form]');
  if (cptForm) {
    const pluralInp = cptForm.querySelector('[data-rg-cpt-plural]');
    const singInp = cptForm.querySelector('[data-rg-cpt-singular]');
    const slugInp = cptForm.querySelector('[data-rg-cpt-slug]');
    let singTouched = Boolean(singInp?.value);
    let slugTouched = Boolean(slugInp?.value);
    singInp?.addEventListener('input', () => { singTouched = true; });
    slugInp?.addEventListener('input', () => { slugTouched = true; });
    pluralInp?.addEventListener('input', () => {
      const p = pluralInp.value.trim();
      if (singInp && !singTouched) {
        singInp.value = p.endsWith('ies') ? `${p.slice(0, -3)}y` : p.endsWith('s') && p.length > 1 ? p.slice(0, -1) : p;
      }
      if (slugInp && !slugTouched) {
        const sVal = singInp?.value || p;
        slugInp.value = sVal.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '');
      }
    });
  }

  // V11 ColorToken Live Swatch (Zero-Inline-Style SVG `fill` + WCAG 2.2 Contrast)
  for (const ctWrap of document.querySelectorAll('[data-rg-acf-color-token]')) {
    if (ctWrap.dataset.rgBound === '1') continue;
    ctWrap.dataset.rgBound = '1';
    const jsonInp = ctWrap.querySelector('[data-rg-color-token-json]');
    const tokSel = ctWrap.querySelector('[data-rg-color-token-select]');
    const hexInp = ctWrap.querySelector('[data-rg-color-hex]');
    const rectEl = ctWrap.querySelector('[data-rg-color-rect]');
    const wcagBadge = ctWrap.querySelector('[data-rg-color-wcag]');

    const srgbLum = (hex) => {
      const m = /^#?([0-9a-f]{6})$/i.exec(String(hex || '').trim());
      if (!m) return 0;
      const n = parseInt(m[1], 16);
      const ch = [(n >> 16) & 255, (n >> 8) & 255, n & 255].map((v) => {
        const c = v / 255;
        return c <= 0.03928 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4);
      });
      return 0.2126 * ch[0] + 0.7152 * ch[1] + 0.0722 * ch[2];
    };
    const syncColorToken = () => {
      const hex = hexInp?.value || '#2271b1';
      const token = tokSel?.value || 'custom';
      if (rectEl) rectEl.setAttribute('fill', hex);
      if (jsonInp) jsonInp.value = JSON.stringify({ token, hex });
      if (wcagBadge) {
        const l1 = srgbLum(hex);
        const l2 = 1.0; // #ffffff
        const ratio = (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
        const lvl = ratio >= 7 ? 'AAA' : ratio >= 4.5 ? 'AA' : ratio >= 3 ? 'AA Large' : 'Low';
        wcagBadge.textContent = `WCAG ${lvl} (${ratio.toFixed(2)}:1)`;
      }
    };
    tokSel?.addEventListener('change', syncColorToken);
    hexInp?.addEventListener('input', syncColorToken);
  }

  // V11 Key-Value Map Dynamic Rows Controller
  for (const kvWrap of document.querySelectorAll('[data-rg-acf-kv]')) {
    if (kvWrap.dataset.rgBound === '1') continue;
    kvWrap.dataset.rgBound = '1';
    const jsonTa = kvWrap.querySelector('[data-rg-acf-kv-json]');
    const rowsEl = kvWrap.querySelector('[data-rg-acf-kv-rows]');
    const syncKV = () => {
      if (!jsonTa || !rowsEl) return;
      const obj = {};
      for (const r of rowsEl.querySelectorAll('[data-rg-kv-row]')) {
        const k = r.querySelector('[data-rg-kv-key]')?.value?.trim() || '';
        const v = r.querySelector('[data-rg-kv-val]')?.value ?? '';
        if (k) obj[k] = v;
      }
      jsonTa.value = JSON.stringify(obj);
    };
    kvWrap.addEventListener('input', syncKV);
    kvWrap.querySelector('[data-rg-kv-add]')?.addEventListener('click', () => {
      if (!rowsEl) return;
      const row = document.createElement('div');
      row.className = 'rg-acf-kv-row';
      row.dataset.rgKvRow = 'true';
      const kInp = document.createElement('input');
      kInp.type = 'text';
      kInp.placeholder = 'Key';
      kInp.dataset.rgKvKey = 'true';
      const vInp = document.createElement('input');
      vInp.type = 'text';
      vInp.placeholder = 'Value';
      vInp.dataset.rgKvVal = 'true';
      const rm = document.createElement('button');
      rm.type = 'button';
      rm.className = 'button-link button-link-delete';
      rm.dataset.rgKvRemove = 'true';
      rm.textContent = '×';
      row.append(kInp, vInp, rm);
      rowsEl.appendChild(row);
    });
    kvWrap.addEventListener('click', (ev) => {
      const rm = ev.target.closest?.('[data-rg-kv-remove]');
      if (rm) {
        rm.closest('[data-rg-kv-row]')?.remove();
        syncKV();
      }
    });
  }

  // V11 Inline "+ Quick Create" Relational Target Modal Controller
  const qcDialog = document.getElementById('rg-acf-quick-create-dialog');
  const qcForm = document.getElementById('rg-acf-quick-create-form');
  let qcActiveTrigger = null;
  document.addEventListener('click', (ev) => {
    const btn = ev.target.closest?.('[data-rg-acf-quick-create]');
    if (!btn || !qcDialog || !qcForm) return;
    ev.preventDefault();
    qcActiveTrigger = btn;
    const kindInp = qcForm.querySelector('input[name="kind"]');
    const targetInp = qcForm.querySelector('input[name="target_slug"]');
    const titleInp = qcForm.querySelector('input[name="title"]');
    const slugInp = qcForm.querySelector('input[name="slug"]');
    const errEl = document.getElementById('rg-qc-error');
    if (kindInp) kindInp.value = btn.dataset.rgAcfQuickCreate || 'content';
    if (targetInp) targetInp.value = btn.dataset.rgQcTarget || 'post';
    if (titleInp) titleInp.value = '';
    if (slugInp) slugInp.value = '';
    if (errEl) errEl.hidden = true;
    qcDialog.showModal?.();
    titleInp?.focus();
  }, { signal });

  if (qcForm && qcForm.dataset.rgBound !== '1') {
    qcForm.dataset.rgBound = '1';
    qcForm.addEventListener('submit', async (ev) => {
      ev.preventDefault();
      const endpoint = qcForm.dataset.rgQcEndpoint || `${prefix}/api/acf/quick-create`;
      const errEl = document.getElementById('rg-qc-error');
      const fd = new FormData(qcForm);
      const body = {
        kind: String(fd.get('kind') || 'content'),
        target_slug: String(fd.get('target_slug') || 'post'),
        title: String(fd.get('title') || '').trim(),
        slug: String(fd.get('slug') || '').trim(),
      };
      const headers = { Accept: 'application/json', 'Content-Type': 'application/json' };
      const csrf = getPageCSRF() || qcForm.dataset.rgCsrf || '';
      if (csrf) headers['X-CSRF-Token'] = csrf;
      try {
        const resp = await fetch(endpoint, {
          method: 'POST',
          headers,
          credentials: 'same-origin',
          body: JSON.stringify(body),
        });
        const data = await resp.json().catch(() => ({}));
        if (!resp.ok) {
          if (errEl) {
            errEl.hidden = false;
            errEl.textContent = data?.detail || data?.error || `Failed (HTTP ${resp.status})`;
          }
          return;
        }
        const createdId = String(data.id || '');
        const createdLabel = String(data.label || body.title);
        if (qcActiveTrigger?.dataset?.rgQcSelect) {
          const sel = document.getElementById(qcActiveTrigger.dataset.rgQcSelect);
          if (sel && createdId) {
            const o = document.createElement('option');
            o.value = createdId;
            o.textContent = createdLabel;
            o.selected = true;
            sel.appendChild(o);
            sel.dispatchEvent(new Event('change', { bubbles: true }));
          }
        } else if (qcActiveTrigger?.dataset?.rgQcRel) {
          const relWrap = qcActiveTrigger.closest('[data-rg-acf-relationship]');
          const candList = relWrap?.querySelector('[data-rg-acf-rel-candidates]');
          if (candList && createdId) {
            const li = document.createElement('li');
            li.dataset.relLabel = createdLabel.toLowerCase();
            const lbl = document.createElement('label');
            const cb = document.createElement('input');
            cb.type = 'checkbox';
            cb.name = `acf_multi[${qcActiveTrigger.dataset.rgQcRel}]`;
            cb.value = createdId;
            cb.dataset.rgAcfRelCheck = 'true';
            cb.dataset.relTitle = createdLabel;
            cb.dataset.relType = body.target_slug;
            cb.checked = true;
            lbl.append(cb, document.createTextNode(` ${createdLabel}`));
            li.appendChild(lbl);
            candList.appendChild(li);
            cb.dispatchEvent(new Event('change', { bubbles: true }));
          }
        }
        qcDialog?.close?.();
        showAdminToast(`Created "${createdLabel}".`);
      } catch {
        if (errEl) {
          errEl.hidden = false;
          errEl.textContent = 'Network error creating item.';
        }
      }
    });
  }

    // V8 Content Edit Lock Heartbeat & Automatic Release on Unmount
    const lockHost = document.querySelector('[data-rg-lock-type][data-rg-lock-id]');
    if (lockHost) {
      const cType = lockHost.dataset.rgLockType || '';
      const cId = lockHost.dataset.rgLockId || '';
      const hasBanner = Boolean(document.querySelector('[data-rg-lock-banner]'));
      if (cType && cId && !hasBanner) {
        const sendLockReq = (act) => {
          const headers = { 'Content-Type': 'application/json', Accept: 'application/json' };
          const csrf = getPageCSRF();
          if (csrf) headers['X-CSRF-Token'] = csrf;
          fetch(`${prefix}/api/locks/${act}`, {
            method: 'POST',
            headers,
            credentials: 'same-origin',
            keepalive: act === 'release',
            body: JSON.stringify({ content_type: cType, content_id: cId }),
          }).catch(() => {});
        };
        const hbId = setInterval(() => sendLockReq('heartbeat'), 45000);
        signal.addEventListener('abort', () => clearInterval(hbId));
        activeLockReleaseFn = () => sendLockReq('release');
      }
    }

    // =======================================================================
    // 18b. V9 Storage Offload, Virtual Folders, Focal-Point Picker,
    //      Expiring Signed Links & Enterprise Document Library Controllers
    //      (100% AbortSignal-scoped on `signal` & strict CSP compliant)
    // =======================================================================

    // 18b.1 Live SigV4 Connection Probe ([data-storage-probe-btn])
    scopeRoot.addEventListener(
      'click',
      async (ev) => {
        const btn = ev.target.closest?.('[data-storage-probe-btn]');
        if (!btn) return;
        ev.preventDefault();
        const profileId =
          btn.dataset.profileId ||
          (btn.dataset.storageProbeBtn !== 'true' ? btn.dataset.storageProbeBtn : '') ||
          '';
        const endpoint =
          btn.dataset.probeEndpoint ||
          (profileId ? `${prefix}/api/storage/profiles/${encodeURIComponent(profileId)}/probe` : '');
        if (!endpoint) return;

        const resultEl =
          (profileId
            ? scopeRoot.querySelector(`[data-storage-probe-result="${CSS.escape(profileId)}"]`)
            : null) ||
          btn.closest('.postbox, tr, form')?.querySelector('[data-storage-probe-result]') ||
          scopeRoot.querySelector('[data-storage-probe-result]');

        btn.setAttribute('aria-busy', 'true');
        if (resultEl) {
          resultEl.hidden = false;
          resultEl.dataset.probeState = 'loading';
          resultEl.textContent = 'Testing connection (SigV4 probe)...';
        }

        try {
          const headers = {
            Accept: 'application/json',
            'Content-Type': 'application/json',
          };
          const csrf = getPageCSRF();
          if (csrf) headers['X-CSRF-Token'] = csrf;

          const resp = await fetch(endpoint, {
            method: 'POST',
            headers,
            credentials: 'same-origin',
            body: JSON.stringify({ profile_id: profileId }),
            signal,
          });
          const payload = await resp.json().catch(() => ({}));
          const res = payload?.result || payload?.probe || payload || {};
          const ok = resp.ok && res.ok !== false && res.OK !== false;
          const latencyMs = res.latency_ms ?? res.LatencyMs ?? null;
          const sha = String(res.verified_sha256 ?? res.VerifiedSHA256 ?? '').trim();
          const msg = String(
            res.message ?? res.Message ?? payload?.detail ?? payload?.error ?? '',
          ).trim();

          if (ok) {
            const parts = ['Connection verified'];
            if (latencyMs !== null && latencyMs !== undefined && latencyMs !== '') {
              parts.push(`${latencyMs} ms`);
            }
            if (sha) {
              parts.push(`SHA-256 ${sha.slice(0, 12)}…`);
            }
            if (msg && !parts.includes(msg)) {
              parts.push(msg);
            }
            const summary = parts.join(' · ');
            if (resultEl) {
              resultEl.dataset.probeState = 'ok';
              resultEl.textContent = summary;
            }
            showAdminToast(summary);
          } else {
            const failMsg = msg || `Storage probe failed (HTTP ${resp.status})`;
            if (resultEl) {
              resultEl.dataset.probeState = 'error';
              resultEl.textContent = failMsg;
            }
            showAdminToast(failMsg);
          }
        } catch (err) {
          if (err?.name === 'AbortError') return;
          const errText = 'Storage connection probe failed due to network error.';
          if (resultEl) {
            resultEl.dataset.probeState = 'error';
            resultEl.textContent = errText;
          }
          showAdminToast(errText);
        } finally {
          btn.removeAttribute('aria-busy');
        }
      },
      { signal },
    );

    // 18b.2 Batch Storage Maintenance Progressive Form ([data-storage-job-form])
    for (const jobForm of scopeRoot.querySelectorAll('form[data-storage-job-form]')) {
      jobForm.addEventListener(
        'submit',
        async (ev) => {
          ev.preventDefault();
          const rawAction = jobForm.getAttribute('action') || `${prefix}/api/storage/jobs`;
          const statusEl =
            jobForm.querySelector('[data-storage-job-status]') ||
            scopeRoot.querySelector('[data-storage-job-status]');
          const fd = new FormData(jobForm);
          if (ev.submitter?.name) {
            fd.set(ev.submitter.name, ev.submitter.value || '');
          }
          const params = new URLSearchParams();
          const jsonBody = {};
          for (const [k, v] of fd.entries()) {
            const sv = String(v);
            params.append(k, sv);
            jsonBody[k] = sv;
          }

          jobForm.setAttribute('aria-busy', 'true');
          if (statusEl) {
            statusEl.hidden = false;
            statusEl.dataset.jobState = 'running';
            statusEl.textContent = `Running storage maintenance (${jsonBody.action || 'job'})...`;
          }

          try {
            const csrf = getPageCSRF() || jsonBody._csrf || jsonBody.csrf_token || '';
            const baseHeaders = { Accept: 'application/json' };
            if (csrf) baseHeaders['X-CSRF-Token'] = csrf;

            let resp = await fetch(rawAction, {
              method: 'POST',
              headers: {
                ...baseHeaders,
                'Content-Type': 'application/x-www-form-urlencoded; charset=UTF-8',
              },
              body: params.toString(),
              credentials: 'same-origin',
              signal,
            });
            if (resp.status === 400 || resp.status === 415) {
              resp = await fetch(rawAction, {
                method: 'POST',
                headers: {
                  ...baseHeaders,
                  'Content-Type': 'application/json',
                },
                body: JSON.stringify(jsonBody),
                credentials: 'same-origin',
                signal,
              });
            }

            invalidatePrefetchCache();
            const ct = (resp.headers.get('Content-Type') || '').toLowerCase();
            if (ct.includes('text/html')) {
              const htmlText = await resp.text();
              commitNavigationHTML({
                htmlText,
                isPartial: resp.headers.get('X-RawGo-SPA-Partial') === '1',
                finalURL: resp.url || window.location.href,
                status: resp.status,
                historyMode: 'replace',
                preserveFocus: false,
                skipViewTransition: true,
              });
              return;
            }

            const payload = await resp.json().catch(() => ({}));
            const rpt = payload?.report || payload || {};
            if (resp.ok) {
              const act = rpt.action || rpt.Action || jsonBody.action || 'maintenance';
              const processed = rpt.processed ?? rpt.Processed ?? 0;
              const succeeded = rpt.succeeded ?? rpt.Succeeded ?? processed;
              const failed = rpt.failed ?? rpt.Failed ?? 0;
              const summary =
                payload?.message ||
                `Storage ${act} complete: ${succeeded}/${processed} succeeded${failed ? ` (${failed} failed)` : ''}.`;
              if (statusEl) {
                statusEl.dataset.jobState = failed > 0 ? 'warning' : 'ok';
                statusEl.textContent = summary;
              }
              showAdminToast(summary);
            } else {
              const errMsg =
                payload?.detail || payload?.error || payload?.message || `Maintenance failed (HTTP ${resp.status})`;
              if (statusEl) {
                statusEl.dataset.jobState = 'error';
                statusEl.textContent = errMsg;
              }
              showAdminToast(errMsg);
            }
          } catch (err) {
            if (err?.name === 'AbortError') return;
            const errMsg = 'Storage maintenance request failed.';
            if (statusEl) {
              statusEl.dataset.jobState = 'error';
              statusEl.textContent = errMsg;
            }
            showAdminToast(errMsg);
          } finally {
            jobForm.removeAttribute('aria-busy');
          }
        },
        { signal },
      );
    }

    // 18b.3 Virtual Folder Drag-and-Drop & Accessible Bulk Move
    // ([data-draggable-media-id] -> [data-folder-dropzone="<folder-id>"])
    let draggedMediaIds = [];
    const folderMoveEndpointEl = scopeRoot.querySelector('[data-folder-move-endpoint]');
    const resolveFolderMoveEndpoint = () =>
      folderMoveEndpointEl?.dataset?.folderMoveEndpoint || `${prefix}/api/media-folders/move`;

    for (const dragEl of scopeRoot.querySelectorAll('[data-draggable-media-id]')) {
      if (!dragEl.hasAttribute('draggable') && !dragEl.matches('input, select, textarea, form')) {
        dragEl.setAttribute('draggable', 'true');
      }
    }

    function clearFolderDropHighlights() {
      document.documentElement.classList.remove('rg-is-dragging-media');
      for (const el of scopeRoot.querySelectorAll('.is-dragging')) {
        el.classList.remove('is-dragging');
      }
      for (const dz of scopeRoot.querySelectorAll('.is-drop-target')) {
        dz.classList.remove('is-drop-target');
      }
    }

    async function moveMediaItemsToFolder(mediaIds, folderId) {
      const cleanIds = Array.from(
        new Set((Array.isArray(mediaIds) ? mediaIds : []).map((x) => String(x || '').trim()).filter(Boolean)),
      );
      if (cleanIds.length === 0) return false;
      const endpoint = resolveFolderMoveEndpoint();
      const csrf = getPageCSRF();
      const headers = {
        Accept: 'application/json',
        'Content-Type': 'application/json',
      };
      if (csrf) headers['X-CSRF-Token'] = csrf;

      try {
        let resp = await fetch(endpoint, {
          method: 'POST',
          headers,
          credentials: 'same-origin',
          body: JSON.stringify({
            media_ids: cleanIds,
            folder_id: String(folderId ?? ''),
            _csrf: csrf || undefined,
          }),
          signal,
        });
        if (resp.status === 400 || resp.status === 415) {
          const formParams = new URLSearchParams();
          for (const id of cleanIds) formParams.append('media_ids', id);
          formParams.set('folder_id', String(folderId ?? ''));
          if (csrf) formParams.set('_csrf', csrf);
          resp = await fetch(endpoint, {
            method: 'POST',
            headers: {
              Accept: 'application/json',
              'Content-Type': 'application/x-www-form-urlencoded; charset=UTF-8',
              ...(csrf ? { 'X-CSRF-Token': csrf } : {}),
            },
            credentials: 'same-origin',
            body: formParams.toString(),
            signal,
          });
        }
        if (!resp.ok) {
          const errData = await resp.json().catch(() => ({}));
          showAdminToast(errData?.detail || errData?.error || `Unable to move media (HTTP ${resp.status})`);
          return false;
        }
        invalidatePrefetchCache();
        showAdminToast(
          `Moved ${cleanIds.length} media item${cleanIds.length === 1 ? '' : 's'} to ${folderId ? 'folder' : 'Unfiled'}.`,
        );
        await navigateAdminSPA(window.location.href, { replace: true, bypassCache: true });
        return true;
      } catch (err) {
        if (err?.name !== 'AbortError') {
          showAdminToast('Failed to move media items.');
        }
        return false;
      }
    }

    scopeRoot.addEventListener(
      'dragstart',
      (ev) => {
        const itemEl = ev.target.closest?.('[data-draggable-media-id]');
        if (!itemEl) return;
        const primaryId = (itemEl.dataset.draggableMediaId || '').trim();
        if (!primaryId) return;

        const checkedIds = Array.from(
          scopeRoot.querySelectorAll(
            'input[name="media_ids"]:checked, input[name="ids"]:checked, input[data-media-select]:checked',
          ),
        )
          .map((cb) => cb.value.trim())
          .filter(Boolean);

        draggedMediaIds = checkedIds.includes(primaryId) ? checkedIds : [primaryId];
        itemEl.classList.add('is-dragging');
        document.documentElement.classList.add('rg-is-dragging-media');

        if (ev.dataTransfer) {
          ev.dataTransfer.effectAllowed = 'move';
          ev.dataTransfer.setData('text/plain', draggedMediaIds.join(','));
          try {
            ev.dataTransfer.setData('application/x-rawgo-media-ids', JSON.stringify(draggedMediaIds));
          } catch {
            // Safari/older engines may restrict custom MIME types; text/plain + draggedMediaIds cover it
          }
        }
      },
      { signal },
    );

    scopeRoot.addEventListener(
      'dragend',
      () => {
        draggedMediaIds = [];
        clearFolderDropHighlights();
      },
      { signal },
    );

    scopeRoot.addEventListener(
      'dragover',
      (ev) => {
        const dz = ev.target.closest?.('[data-folder-dropzone]');
        if (!dz) return;
        ev.preventDefault();
        if (ev.dataTransfer) ev.dataTransfer.dropEffect = 'move';
        dz.classList.add('is-drop-target');
        dz.closest('.rg-folder-node')?.classList.add('is-drop-target');
      },
      { signal },
    );

    scopeRoot.addEventListener(
      'dragleave',
      (ev) => {
        const dz = ev.target.closest?.('[data-folder-dropzone]');
        if (!dz) return;
        if (ev.relatedTarget && dz.contains(ev.relatedTarget)) return;
        dz.classList.remove('is-drop-target');
        const node = dz.closest('.rg-folder-node');
        if (node && (!ev.relatedTarget || !node.contains(ev.relatedTarget))) {
          node.classList.remove('is-drop-target');
        }
      },
      { signal },
    );

    scopeRoot.addEventListener(
      'drop',
      async (ev) => {
        const dz = ev.target.closest?.('[data-folder-dropzone]');
        if (!dz) return;
        ev.preventDefault();
        const folderId = dz.getAttribute('data-folder-dropzone') ?? '';
        let ids = draggedMediaIds.slice();
        if (ids.length === 0 && ev.dataTransfer) {
          try {
            const rawJson = ev.dataTransfer.getData('application/x-rawgo-media-ids');
            if (rawJson) ids = JSON.parse(rawJson);
          } catch {
            ids = [];
          }
          if (!Array.isArray(ids) || ids.length === 0) {
            const plain = ev.dataTransfer.getData('text/plain') || '';
            ids = plain
              .split(',')
              .map((s) => s.trim())
              .filter(Boolean);
          }
        }
        draggedMediaIds = [];
        clearFolderDropHighlights();
        await moveMediaItemsToFolder(ids, folderId);
      },
      { signal },
    );

    // Progressive keyboard/form fallback for bulk folder move forms
    for (const moveForm of scopeRoot.querySelectorAll(
      'form[data-folder-move-form], form[action$="/api/media-folders/move"]',
    )) {
      moveForm.addEventListener(
        'submit',
        async (ev) => {
          ev.preventDefault();
          const fd = new FormData(moveForm);
          let ids = fd.getAll('media_ids').map((v) => String(v).trim()).filter(Boolean);
          if (ids.length === 0) {
            ids = Array.from(
              scopeRoot.querySelectorAll(
                'input[name="media_ids"]:checked, input[name="ids"]:checked, input[data-media-select]:checked',
              ),
            )
              .map((cb) => cb.value.trim())
              .filter(Boolean);
          }
          const folderId = String(fd.get('folder_id') ?? '');
          await moveMediaItemsToFolder(ids, folderId);
        },
        { signal },
      );
    }

    // 18b.4 CSP-Safe Interactive SVG Focal-Point Picker ([data-focal-picker])
    // Updates input[name="focal_x"], input[name="focal_y"], and [data-focal-svg] circle[cx][cy]
    // with zero inline CSS property or attribute mutations.
    for (const picker of scopeRoot.querySelectorAll('[data-focal-picker]')) {
      if (!picker.hasAttribute('tabindex')) {
        picker.setAttribute('tabindex', '0');
      }
      const hostForm = picker.closest('form') || picker.closest('.postbox, .attachment-info') || scopeRoot;
      const inputX = hostForm.querySelector('input[name="focal_x"]');
      const inputY = hostForm.querySelector('input[name="focal_y"]');
      const svg = picker.querySelector('[data-focal-svg]');
      const circle = svg?.querySelector('circle');
      const lineX = svg?.querySelector('[data-focal-x-line]');
      const lineY = svg?.querySelector('[data-focal-y-line]');
      const readoutEl = hostForm.querySelector('[data-focal-readout]');

      const roundFocal = (val) => {
        const n = Number(val);
        if (!Number.isFinite(n)) return 50;
        return Math.round(Math.min(100, Math.max(0, n)) * 10) / 10;
      };

      const syncFocalUI = (rawX, rawY, notifyInputs = true) => {
        const fx = roundFocal(rawX);
        const fy = roundFocal(rawY);
        if (circle) {
          circle.setAttribute('cx', String(fx));
          circle.setAttribute('cy', String(fy));
        }
        if (lineX) {
          lineX.setAttribute('x1', String(fx));
          lineX.setAttribute('x2', String(fx));
        }
        if (lineY) {
          lineY.setAttribute('y1', String(fy));
          lineY.setAttribute('y2', String(fy));
        }
        if (readoutEl) {
          readoutEl.textContent = `${fx}%, ${fy}%`;
        }
        if (notifyInputs) {
          if (inputX && inputX.value !== String(fx)) {
            inputX.value = String(fx);
            inputX.dispatchEvent(new Event('input', { bubbles: true }));
            inputX.dispatchEvent(new Event('change', { bubbles: true }));
          }
          if (inputY && inputY.value !== String(fy)) {
            inputY.value = String(fy);
            inputY.dispatchEvent(new Event('input', { bubbles: true }));
            inputY.dispatchEvent(new Event('change', { bubbles: true }));
          }
        }
      };

      const updateFromPointerEvent = (ev) => {
        const refBox = picker.querySelector('img') || picker;
        const rect = refBox.getBoundingClientRect();
        if (!rect.width || !rect.height) return;
        const pctX = ((ev.clientX - rect.left) / rect.width) * 100;
        const pctY = ((ev.clientY - rect.top) / rect.height) * 100;
        syncFocalUI(pctX, pctY, true);
      };

      let activePointerId = null;
      picker.addEventListener(
        'pointerdown',
        (ev) => {
          if (ev.button !== 0 && ev.pointerType === 'mouse') return;
          activePointerId = ev.pointerId;
          picker.setPointerCapture?.(ev.pointerId);
          updateFromPointerEvent(ev);
        },
        { signal },
      );
      picker.addEventListener(
        'pointermove',
        (ev) => {
          if (activePointerId === null || ev.pointerId !== activePointerId) return;
          updateFromPointerEvent(ev);
        },
        { signal },
      );
      const endFocalDrag = (ev) => {
        if (activePointerId !== null && ev.pointerId === activePointerId) {
          activePointerId = null;
        }
      };
      picker.addEventListener('pointerup', endFocalDrag, { signal });
      picker.addEventListener('pointercancel', endFocalDrag, { signal });
      picker.addEventListener(
        'click',
        (ev) => {
          // Ensures synthetic click dispatches (e.g. automated tests without pointerdown) also update focal point
          updateFromPointerEvent(ev);
        },
        { signal },
      );
      picker.addEventListener(
        'keydown',
        (ev) => {
          const step = ev.shiftKey ? 5 : 1;
          const curX = roundFocal(inputX?.value ?? circle?.getAttribute('cx') ?? 50);
          const curY = roundFocal(inputY?.value ?? circle?.getAttribute('cy') ?? 50);
          if (ev.key === 'ArrowLeft') {
            ev.preventDefault();
            syncFocalUI(curX - step, curY, true);
          } else if (ev.key === 'ArrowRight') {
            ev.preventDefault();
            syncFocalUI(curX + step, curY, true);
          } else if (ev.key === 'ArrowUp') {
            ev.preventDefault();
            syncFocalUI(curX, curY - step, true);
          } else if (ev.key === 'ArrowDown') {
            ev.preventDefault();
            syncFocalUI(curX, curY + step, true);
          }
        },
        { signal },
      );

      const onManualInput = () => {
        syncFocalUI(inputX?.value ?? 50, inputY?.value ?? 50, false);
      };
      inputX?.addEventListener('input', onManualInput, { signal });
      inputY?.addEventListener('input', onManualInput, { signal });
    }

    // 18b.5 Expiring Signed Link Generator ([data-signed-link-form]) & One-Click Copy ([data-copy-signed-link])
    for (const slForm of scopeRoot.querySelectorAll('form[data-signed-link-form]')) {
      slForm.addEventListener(
        'submit',
        async (ev) => {
          ev.preventDefault();
          const rawAction = slForm.getAttribute('action') || window.location.href;
          const outEl =
            slForm.querySelector('[data-signed-link-output]') ||
            slForm.parentElement?.querySelector('[data-signed-link-output]') ||
            scopeRoot.querySelector('[data-signed-link-output]');
          const fd = new FormData(slForm);
          if (ev.submitter?.name) {
            fd.set(ev.submitter.name, ev.submitter.value || '');
          }
          const params = new URLSearchParams();
          const jsonObj = {};
          for (const [k, v] of fd.entries()) {
            const sv = String(v);
            params.append(k, sv);
            jsonObj[k] = sv;
          }

          slForm.setAttribute('aria-busy', 'true');
          try {
            const csrf = getPageCSRF() || jsonObj._csrf || jsonObj.csrf_token || '';
            const baseHeaders = { Accept: 'application/json' };
            if (csrf) baseHeaders['X-CSRF-Token'] = csrf;

            let resp = await fetch(rawAction, {
              method: 'POST',
              headers: {
                ...baseHeaders,
                'Content-Type': 'application/x-www-form-urlencoded; charset=UTF-8',
              },
              body: params.toString(),
              credentials: 'same-origin',
              signal,
            });
            if (resp.status === 400 || resp.status === 415) {
              resp = await fetch(rawAction, {
                method: 'POST',
                headers: {
                  ...baseHeaders,
                  'Content-Type': 'application/json',
                },
                body: JSON.stringify(jsonObj),
                credentials: 'same-origin',
                signal,
              });
            }

            const data = await resp.json().catch(() => ({}));
            const rawUrl =
              data?.url ||
              data?.signed_url ||
              data?.download_url ||
              data?.link?.url ||
              '';
            if (resp.ok && rawUrl) {
              const resolvedUrl = new URL(rawUrl, window.location.origin).toString();
              if (outEl) {
                outEl.hidden = false;
                if (outEl.matches('input, textarea')) {
                  outEl.value = resolvedUrl;
                } else {
                  outEl.textContent = resolvedUrl;
                }
              }
              const copyBtn =
                slForm.querySelector('[data-copy-signed-link]') ||
                slForm.parentElement?.querySelector('[data-copy-signed-link]') ||
                scopeRoot.querySelector('[data-copy-signed-link]');
              if (copyBtn) copyBtn.hidden = false;
              showAdminToast('Expiring signed download link generated.');
            } else {
              const errMsg =
                data?.detail || data?.error || data?.message || `Failed to create signed link (HTTP ${resp.status})`;
              showAdminToast(errMsg);
            }
          } catch (err) {
            if (err?.name !== 'AbortError') {
              showAdminToast('Network error generating signed download link.');
            }
          } finally {
            slForm.removeAttribute('aria-busy');
          }
        },
        { signal },
      );
    }

    // Modern Web Guidance `copy-button` pattern: WeakMap timer reset, never disable button, VoiceOver dedup
    scopeRoot.addEventListener(
      'click',
      async (ev) => {
        const copyBtn = ev.target.closest?.('[data-copy-signed-link]');
        if (!copyBtn) return;
        ev.preventDefault();
        const targetId = copyBtn.dataset.copySignedLink || '';
        const outEl =
          (targetId && targetId !== 'true' ? document.getElementById(targetId) : null) ||
          copyBtn.closest('form, .postbox, div')?.querySelector('[data-signed-link-output]') ||
          scopeRoot.querySelector('[data-signed-link-output]');
        if (!outEl) return;

        const text = outEl.matches('input, textarea')
          ? outEl.value.trim()
          : (outEl.textContent || '').trim();
        if (!text) return;

        clearTimeout(copyFeedbackTimers.get(copyBtn));
        copyBtn.removeAttribute('data-copied');
        copyBtn.removeAttribute('data-failed');
        const origLabel = copyBtn.dataset.origLabel || copyBtn.textContent || 'Copy Link';
        copyBtn.dataset.origLabel = origLabel;

        let ok = false;
        try {
          await navigator.clipboard.writeText(text);
          ok = true;
        } catch {
          ok = false;
        }

        copyBtn.setAttribute(ok ? 'data-copied' : 'data-failed', '');
        copyBtn.textContent = ok ? 'Copied' : 'Copy failed';

        let announceText = ok ? 'Copied signed link to clipboard' : 'Copy failed';
        if (announceText === lastCopyAnnouncement) {
          announceText += '\u00A0';
        }
        lastCopyAnnouncement = announceText;
        announcePolite(announceText);

        copyFeedbackTimers.set(
          copyBtn,
          setTimeout(() => {
            copyBtn.removeAttribute('data-copied');
            copyBtn.removeAttribute('data-failed');
            copyBtn.textContent = origLabel;
          }, 2000),
        );
      },
      { signal },
    );

    // 18b.6 Document Library Reactive Search, Sort & Bulk .zip Selection
    // ([data-doclib-select-all], [data-doclib-item-check], [data-doclib-zip-btn],
    //  [data-doclib-selected-count], [data-doclib-search], [data-doclib-sort])
    const doclibCollator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });

    function getDoclibItemNodes() {
      const explicit = Array.from(scopeRoot.querySelectorAll('[data-doclib-row]'));
      if (explicit.length > 0) return explicit;
      return [
        ...scopeRoot.querySelectorAll('.rg-doclib-table tbody tr'),
        ...scopeRoot.querySelectorAll('.rg-doclib-cards > *'),
      ];
    }

    function syncDoclibSelectionState() {
      const allChecks = Array.from(scopeRoot.querySelectorAll('[data-doclib-item-check]'));
      if (allChecks.length === 0 && !scopeRoot.querySelector('[data-doclib-zip-btn]')) return;

      const visibleChecks = allChecks.filter((cb) => !cb.closest('[hidden]'));
      const checkedChecks = allChecks.filter((cb) => cb.checked && !cb.closest('[hidden]'));
      const checkedCount = checkedChecks.length;

      for (const cntEl of scopeRoot.querySelectorAll('[data-doclib-selected-count]')) {
        cntEl.textContent = `${checkedCount} selected`;
      }
      for (const zipBtn of scopeRoot.querySelectorAll('[data-doclib-zip-btn]')) {
        const isDisabled = checkedCount === 0;
        zipBtn.disabled = isDisabled;
        zipBtn.setAttribute('aria-disabled', String(isDisabled));
      }
      for (const selAll of scopeRoot.querySelectorAll('[data-doclib-select-all]')) {
        selAll.checked = visibleChecks.length > 0 && checkedCount === visibleChecks.length;
        selAll.indeterminate = checkedCount > 0 && checkedCount < visibleChecks.length;
      }

      // Sync hidden media_ids inputs if [data-doclib-zip-form] wraps only the toolbar and not the checkboxes
      for (const zipForm of scopeRoot.querySelectorAll('form[data-doclib-zip-form]')) {
        const ownsCheckboxes =
          zipForm.querySelector('[data-doclib-item-check]') !== null ||
          (zipForm.id && scopeRoot.querySelector(`[data-doclib-item-check][form="${CSS.escape(zipForm.id)}"]`) !== null);
        if (!ownsCheckboxes) {
          for (const oldHidden of zipForm.querySelectorAll('input[data-rg-synced-zip-id]')) {
            oldHidden.remove();
          }
          for (const cb of checkedChecks) {
            const h = document.createElement('input');
            h.type = 'hidden';
            h.name = 'media_ids';
            h.value = cb.value;
            h.dataset.rgSyncedZipId = '1';
            zipForm.appendChild(h);
          }
        }
      }
    }

    for (const selAll of scopeRoot.querySelectorAll('[data-doclib-select-all]')) {
      selAll.addEventListener(
        'change',
        () => {
          for (const cb of scopeRoot.querySelectorAll('[data-doclib-item-check]')) {
            if (!cb.closest('[hidden]')) {
              cb.checked = selAll.checked;
            }
          }
          syncDoclibSelectionState();
        },
        { signal },
      );
    }

    scopeRoot.addEventListener(
      'change',
      (ev) => {
        if (ev.target?.matches?.('[data-doclib-item-check]')) {
          syncDoclibSelectionState();
        }
      },
      { signal },
    );

    function parseDoclibTimestamp(raw) {
      const s = String(raw ?? '').trim();
      if (!s) return 0;
      if (/^-?\d+(\.\d+)?$/.test(s)) return Number(s);
      return Date.parse(s) || 0;
    }

    function sortDoclibDOM(sortField, direction = 'asc') {
      const cleanField = String(sortField || 'title').trim().toLowerCase();
      const factor = direction === 'desc' || direction === 'descending' ? -1 : 1;
      const containers = [
        ...scopeRoot.querySelectorAll('.rg-doclib-table tbody'),
        ...scopeRoot.querySelectorAll('.rg-doclib-cards'),
      ];
      let totalMoved = 0;

      for (const container of containers) {
        const children = Array.from(container.children).filter(
          (el) => el.hasAttribute('data-doclib-row') || el.tagName === 'TR' || container.classList.contains('rg-doclib-cards'),
        );
        if (children.length <= 1) continue;
        children.sort((a, b) => {
          if (cleanField === 'size_bytes' || cleanField === 'size') {
            const av = Number(a.dataset.sizeBytes ?? a.dataset.value ?? 0) || 0;
            const bv = Number(b.dataset.sizeBytes ?? b.dataset.value ?? 0) || 0;
            if (av !== bv) return factor * (av - bv);
          } else if (cleanField === 'download_count' || cleanField === 'downloads') {
            const av = Number(a.dataset.downloadCount ?? 0) || 0;
            const bv = Number(b.dataset.downloadCount ?? 0) || 0;
            if (av !== bv) return factor * (av - bv);
          } else if (cleanField === 'created_at' || cleanField === 'date') {
            const at = parseDoclibTimestamp(a.dataset.createdAt);
            const bt = parseDoclibTimestamp(b.dataset.createdAt);
            if (at !== bt) return factor * (at - bt);
          }
          const aTitle = a.dataset.title || a.textContent || '';
          const bTitle = b.dataset.title || b.textContent || '';
          return factor * doclibCollator.compare(aTitle.trim(), bTitle.trim());
        });
        // Modern Web Guidance `sortable-table`: reorder existing rows via moveBefore without rebuilding innerHTML
        for (const row of children) {
          moveChildNodePreservingState(container, row, null);
        }
        totalMoved = children.length;
      }
      if (totalMoved > 0) {
        announcePolite(
          `Sorted documents by ${cleanField.replace(/_/g, ' ')}, ${factor > 0 ? 'ascending' : 'descending'}.`,
        );
      }
    }

    for (const searchInp of scopeRoot.querySelectorAll('[data-doclib-search]')) {
      searchInp.addEventListener(
        'input',
        () => {
          const q = searchInp.value.trim().toLowerCase();
          const items = getDoclibItemNodes();
          let visibleCount = 0;
          for (const item of items) {
            const hay = `${item.dataset.title || ''} ${item.textContent || ''}`.toLowerCase();
            const match = q === '' || hay.includes(q);
            item.hidden = !match;
            if (match) visibleCount += 1;
          }
          syncDoclibSelectionState();
          announcePolite(`${visibleCount} document${visibleCount === 1 ? '' : 's'} shown.`);
        },
        { signal },
      );
    }

    for (const sortSel of scopeRoot.querySelectorAll('select[data-doclib-sort], #rg-doclib-sort')) {
      sortSel.addEventListener(
        'change',
        () => {
          const raw = sortSel.value || 'title';
          const dirSel = sortSel.form?.querySelector('#rg-doclib-dir, select[name="dir"]');
          const [field, dir] = raw.includes(':')
            ? raw.split(':')
            : [raw, dirSel?.value || (raw === 'title' ? 'asc' : 'desc')];
          sortDoclibDOM(field, dir);
        },
        { signal },
      );
    }

    for (const dirSel of scopeRoot.querySelectorAll('#rg-doclib-dir')) {
      dirSel.addEventListener(
        'change',
        () => {
          const sortSel = dirSel.form?.querySelector('#rg-doclib-sort, select[name="sort"]');
          sortDoclibDOM(sortSel?.value || 'title', dirSel.value || 'asc');
        },
        { signal },
      );
    }

    scopeRoot.addEventListener(
      'click',
      (ev) => {
        const sortTrigger = ev.target.closest?.(
          '.rg-doclib-table thead th[data-doclib-sort], .rg-doclib-table thead th button[data-doclib-sort-col], .rg-doclib-table thead th[data-sort-col] > button',
        );
        if (!sortTrigger) return;
        ev.preventDefault();
        const th = sortTrigger.closest('th');
        if (!th) return;
        const col =
          th.dataset.doclibSort ||
          sortTrigger.dataset.doclibSortCol ||
          th.dataset.sortCol ||
          'title';
        const nextDir = th.getAttribute('aria-sort') === 'ascending' ? 'descending' : 'ascending';
        const table = th.closest('table');
        for (const h of table?.querySelectorAll('thead th') || []) {
          if (h.hasAttribute('data-doclib-sort')) {
            h.setAttribute('aria-sort', 'none');
            h.classList.remove('sorted', 'asc', 'desc');
            h.classList.add('sortable');
          } else {
            h.removeAttribute('aria-sort');
          }
        }
        th.setAttribute('aria-sort', nextDir);
        if (th.hasAttribute('data-doclib-sort')) {
          th.classList.remove('sortable', 'asc', 'desc');
          th.classList.add('sorted', nextDir === 'descending' ? 'desc' : 'asc');
        }
        sortDoclibDOM(col, nextDir);
      },
      { capture: true, signal },
    );

    syncDoclibSelectionState();

    // =======================================================================
    // 18c. V10 Enterprise Backups, 3-Way CoW Staging & Edge Performance OS
    //      (100% AbortSignal-scoped on `signal` & strict CSP compliant)
    // =======================================================================

    async function sendV10ActionRequest(endpoint, { formParams, jsonBody } = {}) {
      const csrf =
        getPageCSRF() ||
        (jsonBody && (jsonBody._csrf || jsonBody.csrf_token)) ||
        (formParams && (formParams.get('_csrf') || formParams.get('csrf_token'))) ||
        '';
      const baseHeaders = {
        Accept: 'application/json, text/html;q=0.9',
        'X-RawGo-SPA': '1',
        'X-RawGo-SPA-Layout': getCurrentLayout(),
        'X-RawGo-SPA-Outlets': 'adminmenu,wpbody-content',
        'X-RawGo-SPA-Epoch': getPageEpoch(),
        'X-RawGo-SPA-Version': 'admin-v8',
      };
      if (csrf) baseHeaders['X-CSRF-Token'] = csrf;

      const resolvedEndpoint = new URL(endpoint, window.location.origin).toString();
      const isApiPath = new URL(resolvedEndpoint).pathname.startsWith(`${prefix}/api/`);

      if (isApiPath && jsonBody) {
        let resp = await fetch(resolvedEndpoint, {
          method: 'POST',
          headers: {
            ...baseHeaders,
            Accept: 'application/json',
            'Content-Type': 'application/json',
          },
          body: JSON.stringify(jsonBody),
          credentials: 'same-origin',
          redirect: 'follow',
          signal,
        });
        if ((resp.status === 400 || resp.status === 415) && formParams) {
          resp = await fetch(resolvedEndpoint, {
            method: 'POST',
            headers: {
              ...baseHeaders,
              'Content-Type': 'application/x-www-form-urlencoded; charset=UTF-8',
            },
            body: formParams.toString(),
            credentials: 'same-origin',
            redirect: 'follow',
            signal,
          });
        }
        return resp;
      }

      let resp = await fetch(resolvedEndpoint, {
        method: 'POST',
        headers: {
          ...baseHeaders,
          'Content-Type': 'application/x-www-form-urlencoded; charset=UTF-8',
        },
        body: formParams ? formParams.toString() : '',
        credentials: 'same-origin',
        redirect: 'follow',
        signal,
      });
      if ((resp.status === 400 || resp.status === 415) && jsonBody) {
        resp = await fetch(resolvedEndpoint, {
          method: 'POST',
          headers: {
            ...baseHeaders,
            Accept: 'application/json',
            'Content-Type': 'application/json',
          },
          body: JSON.stringify(jsonBody),
          credentials: 'same-origin',
          redirect: 'follow',
          signal,
        });
      }
      return resp;
    }

    function collectFormAndJSON(form, submitter = null) {
      const params = new URLSearchParams();
      const jsonObj = {};
      if (form) {
        const fd = new FormData(form);
        if (submitter?.name) {
          fd.set(submitter.name, submitter.value || '');
        }
        for (const [k, v] of fd.entries()) {
          const sv = String(v);
          params.append(k, sv);
          if (Object.prototype.hasOwnProperty.call(jsonObj, k)) {
            if (Array.isArray(jsonObj[k])) jsonObj[k].push(sv);
            else jsonObj[k] = [jsonObj[k], sv];
          } else {
            jsonObj[k] = sv;
          }
        }
      }
      const csrf = getPageCSRF();
      if (csrf && !params.has('_csrf')) {
        params.set('_csrf', csrf);
        jsonObj._csrf = csrf;
      }
      return { params, jsonObj };
    }

    function setContinuityStatusBanner(state, message) {
      const statusEls = Array.from(scopeRoot.querySelectorAll('[data-continuity-job-status]'));
      for (const el of statusEls) {
        const noticeWrap = el.closest('.rg-continuity-job');
        if (noticeWrap) noticeWrap.hidden = !message;
        el.hidden = !message;
        if (state) el.dataset.jobState = state;
        else delete el.dataset.jobState;
        el.textContent = message || '';
      }
    }

    // 18c.1 Merkle Snapshot Verification Probe ([data-backup-verify-btn] / form.rg-verify-form)
    async function runBackupVerifyProbe(btn) {
      if (!btn) return;
      const snapshotId =
        btn.dataset.snapshotId ||
        (btn.dataset.backupVerifyBtn && btn.dataset.backupVerifyBtn !== 'true'
          ? btn.dataset.backupVerifyBtn
          : '') ||
        '';
      const endpoint =
        btn.dataset.verifyEndpoint ||
        btn.form?.getAttribute('action') ||
        (snapshotId ? `${prefix}/api/backups/${encodeURIComponent(snapshotId)}/verify` : '');
      if (!endpoint) return;

      let resultEl =
        (snapshotId
          ? scopeRoot.querySelector(`[data-backup-verify-result="${CSS.escape(snapshotId)}"]`)
          : null) ||
        btn.closest('.rg-snapshot-card, .postbox, tr, form')?.querySelector('[data-backup-verify-result]');
      if (!resultEl) {
        const host = btn.closest('.rg-snapshot-card, .postbox, td, form') || btn.parentElement;
        if (host) {
          resultEl = document.createElement('span');
          resultEl.dataset.backupVerifyResult = snapshotId || 'active';
          resultEl.setAttribute('role', 'status');
          host.appendChild(resultEl);
        }
      }

      btn.setAttribute('aria-busy', 'true');
      if (resultEl) {
        resultEl.hidden = false;
        resultEl.dataset.verifyState = 'loading';
        resultEl.textContent = 'Verifying RFC 9162 Merkle tree…';
      }

      try {
        const headers = {
          Accept: 'application/json',
          'Content-Type': 'application/json',
        };
        const csrf = getPageCSRF();
        if (csrf) headers['X-CSRF-Token'] = csrf;

        const resp = await fetch(new URL(endpoint, window.location.origin).toString(), {
          method: 'POST',
          headers,
          credentials: 'same-origin',
          body: JSON.stringify({ snapshot_id: snapshotId }),
          signal,
        });
        const payload = await resp.json().catch(() => ({}));
        const rpt = payload?.report || payload?.verification || payload || {};
        const ok = resp.ok && rpt.ok !== false && rpt.OK !== false;
        const verifiedLeaves = Number(rpt.verified_leaves ?? rpt.VerifiedLeaves ?? 0) || 0;
        const computedRoot = String(
          rpt.computed_merkle_root ??
            rpt.ComputedMerkleRoot ??
            rpt.expected_merkle_root ??
            rpt.ExpectedMerkleRoot ??
            rpt.merkle_root ??
            '',
        ).trim();
        const attestationOk = rpt.attestation_ok ?? rpt.AttestationOK;
        const corruptKeys = rpt.missing_or_corrupt_keys ?? rpt.MissingOrCorruptKeys ?? [];
        const serverMsg = String(
          rpt.message ?? rpt.Message ?? payload?.detail ?? payload?.error ?? '',
        ).trim();

        const card = btn.closest('.rg-snapshot-card');
        if (ok) {
          const parts = [
            `Verified ${verifiedLeaves} ${verifiedLeaves === 1 ? 'leaf' : 'leaves'}`,
          ];
          if (computedRoot) {
            parts.push(`Merkle ${computedRoot.slice(0, 12)}…`);
          }
          if (attestationOk === true) {
            parts.push('Attestation OK');
          }
          if (serverMsg && !parts.some((p) => serverMsg.includes(p))) {
            parts.push(serverMsg);
          }
          const summary = parts.join(' · ');
          if (resultEl) {
            resultEl.dataset.verifyState = 'ok';
            resultEl.textContent = summary;
          }
          if (card) {
            card.classList.remove('is-corrupt');
            card.classList.add('is-verified');
          }
          showAdminToast(summary);
        } else {
          const corruptSummary =
            Array.isArray(corruptKeys) && corruptKeys.length > 0
              ? `Corrupt/missing leaves (${corruptKeys.length}): ${corruptKeys.slice(0, 3).join(', ')}`
              : '';
          const failMsg =
            serverMsg || corruptSummary || `Merkle verification failed (HTTP ${resp.status})`;
          if (resultEl) {
            resultEl.dataset.verifyState = 'error';
            resultEl.textContent = failMsg;
          }
          if (card) {
            card.classList.remove('is-verified');
            card.classList.add('is-corrupt');
          }
          showAdminToast(failMsg);
        }
      } catch (err) {
        if (err?.name === 'AbortError') return;
        const errText = 'Backup integrity verification failed due to network error.';
        if (resultEl) {
          resultEl.dataset.verifyState = 'error';
          resultEl.textContent = errText;
        }
        showAdminToast(errText);
      } finally {
        btn.removeAttribute('aria-busy');
      }
    }

    for (const vForm of scopeRoot.querySelectorAll('form.rg-verify-form')) {
      vForm.addEventListener(
        'submit',
        async (ev) => {
          ev.preventDefault();
          const btn = ev.submitter || vForm.querySelector('[data-backup-verify-btn]');
          await runBackupVerifyProbe(btn);
        },
        { signal },
      );
    }

    scopeRoot.addEventListener(
      'click',
      async (ev) => {
        const btn = ev.target.closest?.('[data-backup-verify-btn]');
        if (!btn) return;
        ev.preventDefault();
        await runBackupVerifyProbe(btn);
      },
      { signal },
    );

    // 18c.2 Non-Destructive Restore Dry-Run, Snapshot Create, Atomic Restore & Undo
    // ([data-restore-dryrun-btn], form[data-backup-restore-form], form[data-backup-create-form], [data-backup-undo-btn])
    async function executeBackupRestoreFlow({ form = null, btn = null, dryRun = false } = {}) {
      const { params, jsonObj } = collectFormAndJSON(form, btn);
      const snapshotId =
        btn?.dataset?.snapshotId ||
        String(jsonObj.snapshot_id || jsonObj.id || '').trim();
      if (snapshotId) {
        params.set('snapshot_id', snapshotId);
        jsonObj.snapshot_id = snapshotId;
      }
      if (dryRun) {
        params.set('dry_run', '1');
        jsonObj.dry_run = true;
      }

      const rawAction =
        (dryRun && btn?.dataset?.dryrunEndpoint) ||
        btn?.dataset?.restoreEndpoint ||
        btn?.dataset?.endpoint ||
        form?.getAttribute('action') ||
        `${prefix}/api/backups/restore`;

      const busyTarget = btn || form;
      busyTarget?.setAttribute('aria-busy', 'true');

      const host =
        (btn || form)?.closest('.rg-snapshot-card, .postbox, tr, form') || scopeRoot;
      let inlineChip =
        host.querySelector('[data-restore-result], [data-restore-dryrun-result]') ||
        scopeRoot.querySelector('[data-restore-result]') ||
        (snapshotId
          ? scopeRoot.querySelector(`[data-restore-dryrun-result="${CSS.escape(snapshotId)}"]`)
          : null) ||
        (dryRun
          ? (snapshotId
              ? scopeRoot.querySelector(`[data-backup-verify-result="${CSS.escape(snapshotId)}"]`)
              : null) || host.querySelector('[data-backup-verify-result]')
          : null);

      if (dryRun && !inlineChip && host !== scopeRoot) {
        inlineChip = document.createElement('span');
        inlineChip.dataset.restoreDryrunResult = snapshotId || 'dryrun';
        inlineChip.setAttribute('role', 'status');
        host.appendChild(inlineChip);
      }
      if (dryRun && inlineChip) {
        inlineChip.hidden = false;
        if (inlineChip.hasAttribute('data-backup-verify-result')) {
          inlineChip.dataset.verifyState = 'loading';
        } else {
          inlineChip.dataset.dryrunState = 'loading';
        }
        inlineChip.textContent = 'Running non-destructive restore dry-run…';
      }

      try {
        const resp = await sendV10ActionRequest(rawAction, {
          formParams: params,
          jsonBody: jsonObj,
        });
        const ct = (resp.headers.get('Content-Type') || '').toLowerCase();

        if (!dryRun) {
          invalidatePrefetchCache();
        }

        if (ct.includes('text/html')) {
          const htmlText = await resp.text();
          commitNavigationHTML({
            htmlText,
            isPartial: resp.headers.get('X-RawGo-SPA-Partial') === '1',
            finalURL: resp.url || window.location.href,
            status: resp.status,
            historyMode: 'replace',
            preserveFocus: false,
            skipViewTransition: dryRun,
          });
          if (dryRun) {
            showAdminToast('Dry-run restore evaluation complete.');
          }
          return;
        }

        const payload = await resp.json().catch(() => ({}));
        const rpt = payload?.report || payload?.restore || payload || {};
        if (!resp.ok) {
          const errMsg =
            payload?.detail ||
            payload?.error ||
            payload?.message ||
            `Restore request failed (HTTP ${resp.status})`;
          if (dryRun && inlineChip) {
            if (inlineChip.hasAttribute('data-backup-verify-result')) {
              inlineChip.dataset.verifyState = 'error';
            } else {
              inlineChip.dataset.dryrunState = 'error';
            }
            inlineChip.textContent = errMsg;
          }
          showAdminToast(errMsg);
          return;
        }

        const restoredContent = Number(rpt.restored_content ?? rpt.RestoredContent ?? 0) || 0;
        const restoredMedia = Number(rpt.restored_media ?? rpt.RestoredMedia ?? 0) || 0;
        const restoredResources = Number(rpt.restored_resources ?? rpt.RestoredResources ?? 0) || 0;
        const swapMicros = rpt.swap_duration_micros ?? rpt.SwapDurationMicros ?? null;
        const isDry = Boolean(dryRun || rpt.dry_run || rpt.DryRun);

        if (isDry) {
          const summary =
            payload?.message ||
            `Dry-run ready: ${restoredContent} content, ${restoredMedia} media, ${restoredResources} resources (live state untouched)`;
          if (inlineChip) {
            inlineChip.hidden = false;
            if (inlineChip.hasAttribute('data-backup-verify-result')) {
              inlineChip.dataset.verifyState = 'ok';
            } else {
              inlineChip.dataset.dryrunState = 'ok';
            }
            inlineChip.textContent = summary;
          }
          setContinuityStatusBanner('ok', summary);
          showAdminToast(summary);
          return;
        }

        const durationNote =
          swapMicros !== null && swapMicros !== undefined ? ` in ${swapMicros} µs` : '';
        const restoreSummary =
          payload?.message ||
          `Restored ${restoredContent} content, ${restoredMedia} media, ${restoredResources} resources${durationNote}.`;
        showAdminToast(restoreSummary);
        await navigateAdminSPA(window.location.href, {
          replace: true,
          bypassCache: true,
          refreshAdminBar: true,
        });
      } catch (err) {
        if (err?.name !== 'AbortError') {
          showAdminToast('Backup restore request failed due to network error.');
        }
      } finally {
        busyTarget?.removeAttribute('aria-busy');
      }
    }

    for (const createForm of scopeRoot.querySelectorAll('form[data-backup-create-form]')) {
      createForm.addEventListener(
        'submit',
        async (ev) => {
          ev.preventDefault();
          const rawAction = createForm.getAttribute('action') || `${prefix}/api/backups`;
          const { params, jsonObj } = collectFormAndJSON(createForm, ev.submitter);
          jsonObj.include_media_blobs = Boolean(
            createForm.querySelector('input[name="include_media_blobs"]')?.checked ??
              (jsonObj.include_media_blobs === '1' || jsonObj.include_media_blobs === 'on' || jsonObj.include_media_blobs === 'true'),
          );
          jsonObj.include_resources = Boolean(
            createForm.querySelector('input[name="include_resources"]')?.checked ??
              (jsonObj.include_resources === '1' || jsonObj.include_resources === 'on' || jsonObj.include_resources === 'true'),
          );

          createForm.setAttribute('aria-busy', 'true');
          setContinuityStatusBanner('running', 'Creating Merkle-verified incremental snapshot…');
          try {
            const resp = await sendV10ActionRequest(rawAction, {
              formParams: params,
              jsonBody: jsonObj,
            });
            invalidatePrefetchCache();
            const ct = (resp.headers.get('Content-Type') || '').toLowerCase();
            if (ct.includes('text/html')) {
              const htmlText = await resp.text();
              commitNavigationHTML({
                htmlText,
                isPartial: resp.headers.get('X-RawGo-SPA-Partial') === '1',
                finalURL: resp.url || window.location.href,
                status: resp.status,
                historyMode: 'replace',
                preserveFocus: false,
                skipViewTransition: false,
              });
              return;
            }
            const payload = await resp.json().catch(() => ({}));
            const snap = payload?.snapshot || payload?.manifest || payload || {};
            if (resp.ok) {
              const root = String(snap.merkle_root ?? snap.MerkleRoot ?? '').trim();
              const reused = snap.reused_leaves ?? snap.ReusedLeaves;
              const summary =
                payload?.message ||
                `Snapshot created${root ? ` (Merkle ${root.slice(0, 12)}…)` : ''}${
                  reused !== undefined ? ` · ${reused} leaves deduplicated` : ''
                }.`;
              showAdminToast(summary);
              await navigateAdminSPA(window.location.href, {
                replace: true,
                bypassCache: true,
                refreshAdminBar: true,
              });
            } else {
              const errMsg =
                payload?.detail || payload?.error || payload?.message || `Snapshot failed (HTTP ${resp.status})`;
              setContinuityStatusBanner('error', errMsg);
              showAdminToast(errMsg);
            }
          } catch (err) {
            if (err?.name !== 'AbortError') {
              showAdminToast('Failed to create backup snapshot.');
            }
          } finally {
            createForm.removeAttribute('aria-busy');
          }
        },
        { signal },
      );
    }

    for (const restoreForm of scopeRoot.querySelectorAll('form[data-backup-restore-form]')) {
      restoreForm.addEventListener(
        'submit',
        async (ev) => {
          ev.preventDefault();
          const sub = ev.submitter;
          const isDry =
            Boolean(sub?.hasAttribute('data-restore-dryrun-btn')) ||
            sub?.name === 'dry_run' ||
            Boolean(restoreForm.querySelector('input[name="dry_run"][type="checkbox"]:checked')) ||
            restoreForm.querySelector('input[name="dry_run"][type="hidden"]')?.value === '1' ||
            restoreForm.querySelector('input[name="dry_run"][type="hidden"]')?.value === 'true';
          await executeBackupRestoreFlow({ form: restoreForm, btn: sub, dryRun: isDry });
        },
        { signal },
      );
    }

    scopeRoot.addEventListener(
      'click',
      async (ev) => {
        const dryBtn = ev.target.closest?.('[data-restore-dryrun-btn]');
        if (dryBtn) {
          const parentForm = dryBtn.form || dryBtn.closest('form[data-backup-restore-form]');
          if (parentForm && dryBtn.type === 'submit') {
            // Handled via form[data-backup-restore-form] submit listener (preserving data-rg-confirm if set)
            return;
          }
          if (dryBtn.hasAttribute('data-rg-confirm') && dryBtn.dataset.rgConfirmedBypass !== 'true') {
            return;
          }
          delete dryBtn.dataset.rgConfirmedBypass;
          ev.preventDefault();
          await executeBackupRestoreFlow({
            form: dryBtn.form || dryBtn.closest('form'),
            btn: dryBtn,
            dryRun: true,
          });
          return;
        }

        const undoBtn = ev.target.closest?.('[data-backup-undo-btn]');
        if (!undoBtn) return;
        if (undoBtn.hasAttribute('data-rg-confirm') && undoBtn.dataset.rgConfirmedBypass !== 'true') {
          return;
        }
        delete undoBtn.dataset.rgConfirmedBypass;
        ev.preventDefault();

        const undoForm = undoBtn.form || undoBtn.closest('form');
        const endpoint =
          undoBtn.dataset.undoEndpoint ||
          undoBtn.dataset.endpoint ||
          undoForm?.getAttribute('action') ||
          `${prefix}/api/backups/undo`;
        const { params, jsonObj } = collectFormAndJSON(undoForm, undoBtn);

        undoBtn.setAttribute('aria-busy', 'true');
        try {
          const resp = await sendV10ActionRequest(endpoint, {
            formParams: params,
            jsonBody: jsonObj,
          });
          invalidatePrefetchCache();
          const ct = (resp.headers.get('Content-Type') || '').toLowerCase();
          if (ct.includes('text/html')) {
            const htmlText = await resp.text();
            commitNavigationHTML({
              htmlText,
              isPartial: resp.headers.get('X-RawGo-SPA-Partial') === '1',
              finalURL: resp.url || window.location.href,
              status: resp.status,
              historyMode: 'replace',
              preserveFocus: false,
              skipViewTransition: false,
            });
            return;
          }
          const payload = await resp.json().catch(() => ({}));
          if (resp.ok) {
            const rpt = payload?.report || payload?.restore || payload || {};
            const restoredContent = Number(rpt.restored_content ?? rpt.RestoredContent ?? 0) || 0;
            showAdminToast(
              payload?.message ||
                `Reverted last restore from safety checkpoint (${restoredContent} content items).`,
            );
            await navigateAdminSPA(window.location.href, {
              replace: true,
              bypassCache: true,
              refreshAdminBar: true,
            });
          } else {
            showAdminToast(
              payload?.detail || payload?.error || payload?.message || `Undo restore failed (HTTP ${resp.status})`,
            );
          }
        } catch (err) {
          if (err?.name !== 'AbortError') {
            showAdminToast('Undo restore request failed.');
          }
        } finally {
          undoBtn.removeAttribute('aria-busy');
        }
      },
      { signal },
    );

    // 18c.3 3-Way Staging Diff Selector, Conflict Guard & Active Environment Switcher
    // (input[data-staging-entity-check], [data-staging-select-all], [data-staging-selected-count],
    //  form[data-staging-promote-form], form[data-staging-switch-form])
    let lastStagingConflictBlocked = false;

    function isStagingCheckConflicted(cb) {
      if (!cb) return false;
      if (
        cb.dataset.conflict === 'true' ||
        cb.dataset.conflict === '1' ||
        cb.hasAttribute('data-is-conflict')
      ) {
        return true;
      }
      const card = cb.closest('.rg-diff-entity-card, tr, [data-conflict]');
      if (!card) return false;
      return (
        card.classList.contains('is-conflict') ||
        card.dataset?.conflict === 'true' ||
        card.dataset?.conflict === '1'
      );
    }

    function ensureStagingConflictBanner(promoteForm) {
      let warnEl =
        promoteForm?.querySelector('[data-staging-promote-guard], [data-staging-conflict-warning]') ||
        scopeRoot.querySelector('[data-staging-promote-guard], [data-staging-conflict-warning]');
      if (!warnEl && promoteForm) {
        warnEl = document.createElement('span');
        warnEl.id = promoteForm.id ? `${promoteForm.id}-conflict-msg` : 'rg-staging-conflict-msg';
        warnEl.dataset.stagingPromoteGuard = '1';
        warnEl.setAttribute('role', 'status');
        promoteForm.appendChild(warnEl);
      } else if (warnEl && !warnEl.id) {
        warnEl.id = 'rg-staging-conflict-msg';
      }
      return warnEl;
    }

    function syncStagingSelectionState(announceConflictChange = false) {
      const checks = Array.from(scopeRoot.querySelectorAll('input[data-staging-entity-check]'));
      const countEls = Array.from(scopeRoot.querySelectorAll('[data-staging-selected-count]'));
      const promoteForms = Array.from(scopeRoot.querySelectorAll('form[data-staging-promote-form]'));
      if (checks.length === 0 && countEls.length === 0 && promoteForms.length === 0) return;

      const visibleChecks = checks.filter((cb) => !cb.closest('[hidden]') && !cb.disabled);
      const nonConflictingChecks = visibleChecks.filter((cb) => !isStagingCheckConflicted(cb));
      const checkedChecks = visibleChecks.filter((cb) => cb.checked);
      const checkedNonConflicting = nonConflictingChecks.filter((cb) => cb.checked);
      const checkedCount = checkedChecks.length;

      for (const cntEl of countEls) {
        cntEl.textContent = `${checkedCount} selected`;
      }

      for (const selAll of scopeRoot.querySelectorAll('input[type="checkbox"][data-staging-select-all]')) {
        selAll.checked =
          nonConflictingChecks.length > 0 &&
          checkedNonConflicting.length === nonConflictingChecks.length;
        selAll.indeterminate =
          checkedNonConflicting.length > 0 &&
          checkedNonConflicting.length < nonConflictingChecks.length;
      }

      const allowOverwrite = Boolean(
        scopeRoot.querySelector('input[name="allow_overwrite_conflicts"]:checked'),
      );
      const conflictedChecked = checkedChecks.filter(isStagingCheckConflicted);
      const blockedByConflict = conflictedChecked.length > 0 && !allowOverwrite;

      const promoteBtns = [
        ...scopeRoot.querySelectorAll('[data-staging-promote-btn]'),
        ...scopeRoot.querySelectorAll(
          'form[data-staging-promote-form] button[type="submit"], form[data-staging-promote-form] input[type="submit"]',
        ),
      ];
      const uniqueBtns = Array.from(new Set(promoteBtns));

      const warnEl = blockedByConflict
        ? ensureStagingConflictBanner(promoteForms[0] || null)
        : scopeRoot.querySelector('[data-staging-promote-guard], [data-staging-conflict-warning]');

      if (blockedByConflict) {
        const msg = `${conflictedChecked.length} conflicted ${
          conflictedChecked.length === 1 ? 'change' : 'changes'
        } selected — uncheck conflicts or enable "Allow overwriting conflicting production changes" before promoting.`;
        if (warnEl) {
          warnEl.hidden = false;
          warnEl.textContent = msg;
        }
        for (const btn of uniqueBtns) {
          btn.disabled = true;
          btn.setAttribute('aria-disabled', 'true');
          if (warnEl?.id) btn.setAttribute('aria-describedby', warnEl.id);
        }
        if (announceConflictChange && !lastStagingConflictBlocked) {
          announcePolite(msg);
        }
      } else {
        if (warnEl) {
          warnEl.textContent = '';
          warnEl.hidden = true;
        }
        for (const btn of uniqueBtns) {
          btn.disabled = false;
          btn.removeAttribute('aria-disabled');
          if (warnEl?.id && btn.getAttribute('aria-describedby') === warnEl.id) {
            btn.removeAttribute('aria-describedby');
          }
        }
      }
      lastStagingConflictBlocked = blockedByConflict;

      // Keep detached entity_keys checkboxes mirrored into form[data-staging-promote-form]
      for (const pForm of promoteForms) {
        const ownsChecks =
          pForm.querySelector('input[data-staging-entity-check]') !== null ||
          (pForm.id &&
            scopeRoot.querySelector(
              `input[data-staging-entity-check][form="${CSS.escape(pForm.id)}"]`,
            ) !== null);
        if (!ownsChecks) {
          for (const stale of pForm.querySelectorAll('input[data-rg-synced-entity-key]')) {
            stale.remove();
          }
          for (const cb of checkedChecks) {
            const h = document.createElement('input');
            h.type = 'hidden';
            h.name = cb.name || 'entity_keys';
            h.value = cb.value;
            h.dataset.rgSyncedEntityKey = '1';
            pForm.appendChild(h);
          }
        }
      }
    }

    for (const selAll of scopeRoot.querySelectorAll('[data-staging-select-all]')) {
      if (selAll.matches('input[type="checkbox"]')) {
        selAll.addEventListener(
          'change',
          () => {
            for (const cb of scopeRoot.querySelectorAll('input[data-staging-entity-check]')) {
              if (!cb.closest('[hidden]') && !cb.disabled) {
                cb.checked = selAll.checked ? !isStagingCheckConflicted(cb) : false;
              }
            }
            syncStagingSelectionState(true);
          },
          { signal },
        );
      } else {
        selAll.addEventListener(
          'click',
          (ev) => {
            ev.preventDefault();
            const boxes = Array.from(
              scopeRoot.querySelectorAll('input[data-staging-entity-check]'),
            ).filter((cb) => !cb.closest('[hidden]') && !cb.disabled && !isStagingCheckConflicted(cb));
            const allChecked = boxes.length > 0 && boxes.every((cb) => cb.checked);
            for (const cb of boxes) cb.checked = !allChecked;
            syncStagingSelectionState(true);
          },
          { signal },
        );
      }
    }

    scopeRoot.addEventListener(
      'change',
      (ev) => {
        if (
          ev.target?.matches?.(
            'input[data-staging-entity-check], input[name="allow_overwrite_conflicts"]',
          )
        ) {
          syncStagingSelectionState(true);
        }
      },
      { signal },
    );

    for (const promoteForm of scopeRoot.querySelectorAll('form[data-staging-promote-form]')) {
      promoteForm.addEventListener(
        'submit',
        async (ev) => {
          ev.preventDefault();
          syncStagingSelectionState(true);
          if (lastStagingConflictBlocked) {
            const allowBox = scopeRoot.querySelector('input[name="allow_overwrite_conflicts"]');
            allowBox?.focus();
            showAdminToast(
              'Cannot promote conflicted changes unless "Allow overwriting conflicting production changes" is enabled.',
            );
            return;
          }

          const rawAction = promoteForm.getAttribute('action') || `${prefix}/api/staging/promote`;
          const { params, jsonObj } = collectFormAndJSON(promoteForm, ev.submitter);
          const selectedKeys = params.getAll('entity_keys').filter(Boolean);
          jsonObj.entity_keys = selectedKeys;
          jsonObj.allow_overwrite_conflicts = Boolean(
            scopeRoot.querySelector('input[name="allow_overwrite_conflicts"]:checked'),
          );
          const preserveCheckbox = promoteForm.querySelector(
            'input[type="checkbox"][name="preserve_live_operational_data"]',
          );
          const preserveInp =
            preserveCheckbox ||
            promoteForm.querySelector('input[name="preserve_live_operational_data"]');
          jsonObj.preserve_live_operational_data = preserveCheckbox
            ? preserveCheckbox.checked
            : preserveInp
              ? preserveInp.value !== '0' && preserveInp.value !== 'false'
              : true;

          promoteForm.setAttribute('aria-busy', 'true');
          setContinuityStatusBanner('running', 'Promoting staged changes to Production…');
          try {
            const resp = await sendV10ActionRequest(rawAction, {
              formParams: params,
              jsonBody: jsonObj,
            });
            invalidatePrefetchCache();
            const ct = (resp.headers.get('Content-Type') || '').toLowerCase();
            if (ct.includes('text/html')) {
              const htmlText = await resp.text();
              commitNavigationHTML({
                htmlText,
                isPartial: resp.headers.get('X-RawGo-SPA-Partial') === '1',
                finalURL: resp.url || window.location.href,
                status: resp.status,
                historyMode: 'replace',
                preserveFocus: false,
                skipViewTransition: false,
              });
              return;
            }
            const payload = await resp.json().catch(() => ({}));
            const rpt = payload?.report || payload?.promote || payload || {};
            if (resp.ok) {
              const applied = Number(rpt.applied_count ?? rpt.AppliedCount ?? 0) || 0;
              const preservedComments =
                rpt.preserved_live_comments ?? rpt.PreservedLiveComments ?? null;
              const summary =
                payload?.message ||
                `Promoted ${applied} staged ${applied === 1 ? 'change' : 'changes'} to Production${
                  preservedComments !== null ? ` (${preservedComments} live comments preserved)` : ''
                }.`;
              showAdminToast(summary);
              await navigateAdminSPA(window.location.href, {
                replace: true,
                bypassCache: true,
                refreshAdminBar: true,
              });
            } else {
              const errMsg =
                payload?.detail ||
                payload?.error ||
                payload?.message ||
                `Staging promotion failed (HTTP ${resp.status})`;
              setContinuityStatusBanner('error', errMsg);
              showAdminToast(errMsg);
            }
          } catch (err) {
            if (err?.name !== 'AbortError') {
              showAdminToast('Staging promotion request failed.');
            }
          } finally {
            promoteForm.removeAttribute('aria-busy');
          }
        },
        { signal },
      );
    }

    for (const switchForm of scopeRoot.querySelectorAll('form[data-staging-switch-form]')) {
      switchForm.addEventListener(
        'submit',
        async (ev) => {
          ev.preventDefault();
          const rawAction = switchForm.getAttribute('action') || `${prefix}/api/staging/switch`;
          const { params, jsonObj } = collectFormAndJSON(switchForm, ev.submitter);

          switchForm.setAttribute('aria-busy', 'true');
          try {
            const resp = await sendV10ActionRequest(rawAction, {
              formParams: params,
              jsonBody: jsonObj,
            });
            invalidatePrefetchCache();

            const ct = (resp.headers.get('Content-Type') || '').toLowerCase();
            if (!ct.includes('text/html')) {
              const payload = await resp.json().catch(() => ({}));
              if (!resp.ok) {
                showAdminToast(
                  payload?.detail ||
                    payload?.error ||
                    payload?.message ||
                    `Environment switch failed (HTTP ${resp.status})`,
                );
                return;
              }
              const targetEnv =
                payload?.env_name ||
                payload?.active_env ||
                jsonObj.env ||
                jsonObj.slug ||
                jsonObj.env_id ||
                '';
              showAdminToast(
                payload?.message ||
                  (targetEnv
                    ? `Switched active workspace to Staging (${targetEnv}).`
                    : 'Switched active workspace to Live Production.'),
              );
            }

            await navigateAdminSPA(window.location.href, {
              replace: true,
              bypassCache: true,
              refreshAdminBar: true,
            });
          } catch (err) {
            if (err?.name !== 'AbortError') {
              showAdminToast('Failed to switch active environment.');
            }
          } finally {
            switchForm.removeAttribute('aria-busy');
          }
        },
        { signal },
      );
    }

    syncStagingSelectionState(false);

    // 18c.4 Edge Cache Purge, Warmer, Progressive V10 /api/ Forms & Sortable Telemetry Table
    // ([data-edge-purge-all-btn], form[data-edge-purge-tag-form], [data-edge-warm-btn], .rg-edge-entries-table th[data-edge-sort])
    for (const tagForm of scopeRoot.querySelectorAll('form[data-edge-purge-tag-form]')) {
      tagForm.addEventListener(
        'submit',
        async (ev) => {
          ev.preventDefault();
          const rawAction = tagForm.getAttribute('action') || `${prefix}/api/edge/purge-tags`;
          const { params, jsonObj } = collectFormAndJSON(tagForm, ev.submitter);
          const rawTags = String(jsonObj.tags ?? jsonObj.tag ?? jsonObj.surrogate_key ?? '').trim();
          if (rawTags && !Array.isArray(jsonObj.tags)) {
            jsonObj.tags = rawTags
              .split(/[\s,]+/)
              .map((t) => t.trim())
              .filter(Boolean);
          }

          tagForm.setAttribute('aria-busy', 'true');
          setContinuityStatusBanner('running', 'Purging matching Surrogate-Key routes…');
          try {
            const resp = await sendV10ActionRequest(rawAction, {
              formParams: params,
              jsonBody: jsonObj,
            });
            invalidatePrefetchCache();
            const ct = (resp.headers.get('Content-Type') || '').toLowerCase();
            if (ct.includes('text/html')) {
              const htmlText = await resp.text();
              commitNavigationHTML({
                htmlText,
                isPartial: resp.headers.get('X-RawGo-SPA-Partial') === '1',
                finalURL: resp.url || window.location.href,
                status: resp.status,
                historyMode: 'replace',
                preserveFocus: false,
                skipViewTransition: true,
              });
              return;
            }
            const payload = await resp.json().catch(() => ({}));
            if (resp.ok) {
              const purged =
                payload?.invalidated ??
                payload?.purged ??
                payload?.count ??
                payload?.report?.invalidated ??
                0;
              const summary =
                payload?.message ||
                `Invalidated ${purged} cached ${purged === 1 ? 'entry' : 'entries'} by surrogate tag.`;
              setContinuityStatusBanner('ok', summary);
              showAdminToast(summary);
              await navigateAdminSPA(window.location.href, {
                replace: true,
                bypassCache: true,
                refreshAdminBar: true,
              });
            } else {
              const errMsg =
                payload?.detail || payload?.error || payload?.message || `Tag purge failed (HTTP ${resp.status})`;
              setContinuityStatusBanner('error', errMsg);
              showAdminToast(errMsg);
            }
          } catch (err) {
            if (err?.name !== 'AbortError') {
              showAdminToast('Surrogate-key purge request failed.');
            }
          } finally {
            tagForm.removeAttribute('aria-busy');
          }
        },
        { signal },
      );
    }

    async function executeEdgeWarmOrPurgeAll({ actionBtn = null, hostForm = null, isWarm = false } = {}) {
      const endpoint = isWarm
        ? actionBtn?.dataset?.warmEndpoint ||
          actionBtn?.dataset?.endpoint ||
          hostForm?.getAttribute('action') ||
          `${prefix}/api/edge/warm`
        : actionBtn?.dataset?.purgeEndpoint ||
          actionBtn?.dataset?.endpoint ||
          hostForm?.getAttribute('action') ||
          `${prefix}/api/edge/purge-all`;

      const { params, jsonObj } = collectFormAndJSON(hostForm, actionBtn);
      const busyEl = actionBtn || hostForm;
      busyEl?.setAttribute('aria-busy', 'true');
      setContinuityStatusBanner(
        'running',
        isWarm ? 'Warming public Edge Cache routes…' : 'Purging all Edge Cache entries…',
      );

      try {
        const resp = await sendV10ActionRequest(endpoint, {
          formParams: params,
          jsonBody: jsonObj,
        });
        invalidatePrefetchCache();
        const ct = (resp.headers.get('Content-Type') || '').toLowerCase();
        if (ct.includes('text/html')) {
          const htmlText = await resp.text();
          commitNavigationHTML({
            htmlText,
            isPartial: resp.headers.get('X-RawGo-SPA-Partial') === '1',
            finalURL: resp.url || window.location.href,
            status: resp.status,
            historyMode: 'replace',
            preserveFocus: false,
            skipViewTransition: true,
          });
          return;
        }
        const payload = await resp.json().catch(() => ({}));
        const rpt = payload?.report || payload?.warm || payload || {};
        if (resp.ok) {
          let summary = payload?.message || '';
          if (!summary) {
            if (isWarm) {
              const warmed = rpt.warmed ?? rpt.Warmed ?? 0;
              const crawled = rpt.urls_crawled ?? rpt.URLsCrawled ?? warmed;
              const durMs = rpt.duration_ms ?? rpt.DurationMs ?? null;
              summary = `Warmed ${warmed}/${crawled} Edge Cache routes${
                durMs !== null ? ` in ${durMs} ms` : ''
              }.`;
            } else {
              const count = payload?.purged ?? payload?.count ?? rpt.purged ?? 0;
              summary = `Purged ${count} Edge Cache ${count === 1 ? 'entry' : 'entries'}.`;
            }
          }
          setContinuityStatusBanner('ok', summary);
          showAdminToast(summary);
          await navigateAdminSPA(window.location.href, {
            replace: true,
            bypassCache: true,
            refreshAdminBar: true,
          });
        } else {
          const errMsg =
            payload?.detail ||
            payload?.error ||
            payload?.message ||
            `${isWarm ? 'Cache warm' : 'Purge all'} failed (HTTP ${resp.status})`;
          setContinuityStatusBanner('error', errMsg);
          showAdminToast(errMsg);
        }
      } catch (err) {
        if (err?.name !== 'AbortError') {
          showAdminToast(
            isWarm ? 'Edge cache warmer request failed.' : 'Edge cache purge request failed.',
          );
        }
      } finally {
        busyEl?.removeAttribute('aria-busy');
      }
    }

    for (const warmForm of scopeRoot.querySelectorAll('form.rg-edge-warm-form')) {
      warmForm.addEventListener(
        'submit',
        async (ev) => {
          ev.preventDefault();
          const btn = ev.submitter || warmForm.querySelector('[data-edge-warm-btn]');
          await executeEdgeWarmOrPurgeAll({ actionBtn: btn, hostForm: warmForm, isWarm: true });
        },
        { signal },
      );
    }

    for (const purgeAllForm of scopeRoot.querySelectorAll('form.rg-edge-purge-all-form')) {
      purgeAllForm.addEventListener(
        'submit',
        async (ev) => {
          ev.preventDefault();
          const btn = ev.submitter || purgeAllForm.querySelector('[data-edge-purge-all-btn]');
          await executeEdgeWarmOrPurgeAll({ actionBtn: btn, hostForm: purgeAllForm, isWarm: false });
        },
        { signal },
      );
    }

    // Progressive enhancement for auxiliary V10 /api/ forms (undo, retention, purge-url, edge-config, staging create/sync/delete)
    for (const auxForm of scopeRoot.querySelectorAll(
      'form.rg-backup-undo-form, form.rg-retention-form, form[action$="/api/backups/retention/enforce"], form.rg-staging-create-form, form.rg-edge-purge-url-form, form.rg-edge-config-form, form[action*="/api/staging/"][action$="/sync"], form[action*="/api/staging/"][action$="/delete"], form[action*="/api/backups/"][action$="/delete"]',
    )) {
      auxForm.addEventListener(
        'submit',
        async (ev) => {
          ev.preventDefault();
          const rawAction = auxForm.getAttribute('action') || window.location.href;
          const { params, jsonObj } = collectFormAndJSON(auxForm, ev.submitter);
          for (const cb of auxForm.querySelectorAll('input[type="checkbox"][name]')) {
            jsonObj[cb.name] = cb.checked;
          }
          auxForm.setAttribute('aria-busy', 'true');
          try {
            const resp = await sendV10ActionRequest(rawAction, {
              formParams: params,
              jsonBody: jsonObj,
            });
            invalidatePrefetchCache();
            const ct = (resp.headers.get('Content-Type') || '').toLowerCase();
            if (ct.includes('text/html')) {
              const htmlText = await resp.text();
              commitNavigationHTML({
                htmlText,
                isPartial: resp.headers.get('X-RawGo-SPA-Partial') === '1',
                finalURL: resp.url || window.location.href,
                status: resp.status,
                historyMode: 'replace',
                preserveFocus: false,
                skipViewTransition: false,
              });
              return;
            }
            const payload = await resp.json().catch(() => ({}));
            if (resp.ok) {
              const msg =
                payload?.message ||
                (payload?.environment?.slug
                  ? `Staging environment "${payload.environment.name || payload.environment.slug}" created.`
                  : 'Operation completed.');
              showAdminToast(msg);
              const nextURL = payload?.environment?.slug
                ? `${prefix}/tools-staging?tab=diff&env=${encodeURIComponent(payload.environment.slug)}`
                : window.location.href;
              await navigateAdminSPA(nextURL, {
                replace: !payload?.environment?.slug,
                bypassCache: true,
                refreshAdminBar: true,
              });
            } else {
              showAdminToast(
                payload?.detail || payload?.error || payload?.message || `Action failed (HTTP ${resp.status})`,
              );
            }
          } catch (err) {
            if (err?.name !== 'AbortError') {
              showAdminToast('Request failed due to network error.');
            }
          } finally {
            auxForm.removeAttribute('aria-busy');
          }
        },
        { signal },
      );
    }

    scopeRoot.addEventListener(
      'click',
      async (ev) => {
        const purgeAllBtn = ev.target.closest?.('[data-edge-purge-all-btn]');
        const warmBtn = !purgeAllBtn ? ev.target.closest?.('[data-edge-warm-btn]') : null;
        const actionBtn = purgeAllBtn || warmBtn;
        if (!actionBtn) return;

        const hostForm = actionBtn.form || actionBtn.closest('form');
        if (
          hostForm &&
          actionBtn.type === 'submit' &&
          (hostForm.classList.contains('rg-edge-warm-form') ||
            hostForm.classList.contains('rg-edge-purge-all-form'))
        ) {
          // Handled via form submit listener (preserving data-rg-confirm modal flow)
          return;
        }

        if (actionBtn.hasAttribute('data-rg-confirm') && actionBtn.dataset.rgConfirmedBypass !== 'true') {
          return;
        }
        delete actionBtn.dataset.rgConfirmedBypass;
        ev.preventDefault();

        await executeEdgeWarmOrPurgeAll({
          actionBtn,
          hostForm,
          isWarm: Boolean(warmBtn),
        });
      },
      { signal },
    );

    // Modern Web Guidance `sortable-table` + `move-dom-element-without-losing-state`:
    // Progressive <button type="button" commandfor="..." command="--sort"> inside each sortable <th scope="col">,
    // exclusive aria-sort="ascending"|"descending" on the active <th>, Intl.Collator text comparison,
    // numeric data-value/unit comparison, and atomic Element.prototype.moveBefore() row reordering.
    const edgeTableCollator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });
    const supportsInvokerCommands =
      typeof HTMLButtonElement !== 'undefined' && 'commandForElement' in HTMLButtonElement.prototype;
    const supportsElementMoveBefore =
      typeof Element !== 'undefined' && 'moveBefore' in Element.prototype;

    const NUMERIC_EDGE_SORT_COLS = new Set([
      'hits',
      'bytes',
      'size',
      'size_bytes',
      'render_micros',
      'latency',
      'render',
      'status',
      'status_code',
      'ttl',
      'expires',
    ]);

    function parseEdgeMetricValue(rawText, colKey) {
      const s = String(rawText ?? '').trim();
      if (!s) return 0;
      const cleaned = s.replace(/,/g, '');
      if (/^-?\d+(\.\d+)?$/.test(cleaned)) return Number(cleaned);

      const byteMatch = cleaned.match(/^(-?\d+(?:\.\d+)?)\s*(B|KB|KiB|MB|MiB|GB|GiB)\b/i);
      if (byteMatch) {
        const num = Number(byteMatch[1]);
        const unit = byteMatch[2].toUpperCase();
        const mult =
          unit === 'GB' || unit === 'GIB'
            ? 1024 * 1024 * 1024
            : unit === 'MB' || unit === 'MIB'
              ? 1024 * 1024
              : unit === 'KB' || unit === 'KIB'
                ? 1024
                : 1;
        return num * mult;
      }

      const timeMatch = cleaned.match(/^(-?\d+(?:\.\d+)?)\s*(µs|us|ms|s)\b/i);
      if (timeMatch) {
        const num = Number(timeMatch[1]);
        const unit = timeMatch[2].toLowerCase();
        const mult = unit === 's' ? 1_000_000 : unit === 'ms' ? 1_000 : 1;
        return num * mult;
      }

      if (colKey.includes('expire') || colKey.includes('time') || colKey.includes('date')) {
        const ts = Date.parse(s);
        if (Number.isFinite(ts)) return ts;
      }

      const leadingNum = cleaned.match(/^-?\d+(?:\.\d+)?/);
      return leadingNum ? Number(leadingNum[0]) : NaN;
    }

    let edgeTableSeq = 0;
    for (const edgeTable of scopeRoot.querySelectorAll('table.rg-edge-entries-table, .rg-edge-entries-table')) {
      if (edgeTable.tagName !== 'TABLE') continue;
      edgeTableSeq += 1;
      if (!edgeTable.id) {
        edgeTable.id = `rg-edge-entries-table-${edgeTableSeq}`;
      }
      const tHead = edgeTable.tHead || edgeTable.querySelector('thead');
      const tBody = edgeTable.tBodies?.[0] || edgeTable.querySelector('tbody');
      if (!tHead || !tBody) continue;

      const sortHeaders = Array.from(tHead.querySelectorAll('th[data-edge-sort]'));
      if (sortHeaders.length === 0) continue;

      for (const th of sortHeaders) {
        if (!th.hasAttribute('scope')) {
          th.setAttribute('scope', 'col');
        }
        if (th.getAttribute('aria-sort') === 'none') {
          th.removeAttribute('aria-sort');
        }
        let btn = th.querySelector(':scope > button');
        if (!btn) {
          btn = document.createElement('button');
          btn.type = 'button';
          btn.className = 'rg-edge-sort-btn';
          while (th.firstChild) {
            btn.appendChild(th.firstChild);
          }
          th.appendChild(btn);
        }
        btn.setAttribute('commandfor', edgeTable.id);
        btn.setAttribute('command', '--sort');
      }

      const sortEdgeTableByHeader = (th) => {
        if (!th || !th.hasAttribute('data-edge-sort')) return;
        const colKey = String(th.dataset.edgeSort || '').trim().toLowerCase();
        const camelKey = colKey.replace(/_([a-z])/g, (_, ch) => ch.toUpperCase());
        const direction = th.getAttribute('aria-sort') === 'ascending' ? 'descending' : 'ascending';

        // Exclusive aria-sort on active <th> only; remove from all other headers (never aria-sort="none")
        for (const header of tHead.querySelectorAll('th')) {
          header.removeAttribute('aria-sort');
        }
        th.setAttribute('aria-sort', direction);

        const colIdx =
          typeof th.cellIndex === 'number' && th.cellIndex >= 0
            ? th.cellIndex
            : Array.from(th.parentElement?.children || []).indexOf(th);
        const isNumeric =
          th.dataset.type === 'number' ||
          th.dataset.sortType === 'number' ||
          NUMERIC_EDGE_SORT_COLS.has(colKey);
        const factor = direction === 'ascending' ? 1 : -1;

        const rows = Array.from(tBody.rows || tBody.querySelectorAll(':scope > tr')).filter(
          (row) => !row.classList.contains('no-items'),
        );
        if (rows.length > 1) {
          const decorated = rows.map((row) => {
            const cell = colIdx >= 0 ? row.cells?.[colIdx] : null;
            const rawAttr =
              cell?.dataset?.value ??
              cell?.dataset?.sortValue ??
              (camelKey ? row.dataset?.[camelKey] : undefined);
            const text = String(rawAttr ?? cell?.textContent ?? '').trim();
            const numVal = isNumeric ? parseEdgeMetricValue(text, colKey) : NaN;
            return { row, text, numVal };
          });

          decorated.sort((a, b) => {
            if (isNumeric && Number.isFinite(a.numVal) && Number.isFinite(b.numVal)) {
              if (a.numVal !== b.numVal) return factor * (a.numVal - b.numVal);
            }
            return factor * edgeTableCollator.compare(a.text, b.text);
          });

          for (const { row } of decorated) {
            if (supportsElementMoveBefore) {
              tBody.moveBefore(row, null);
            } else {
              tBody.insertBefore(row, null);
            }
          }
        }

        const btnLabel = (th.querySelector('button')?.textContent || th.textContent || colKey).trim();
        announcePolite(`Sorted by ${btnLabel}, ${direction}, ${rows.length} rows`);
      };

      edgeTable.addEventListener(
        'command',
        (ev) => {
          if (ev.command === '--sort') {
            sortEdgeTableByHeader(ev.source?.closest?.('th[data-edge-sort]'));
          }
        },
        { signal },
      );

      // Fallback when Invoker Commands are unsupported OR when automated callers invoke th.click() directly
      tHead.addEventListener(
        'click',
        (ev) => {
          const th = ev.target.closest?.('th[data-edge-sort]');
          if (!th) return;
          const clickedBtn = ev.target.closest?.('button[command="--sort"]');
          if (clickedBtn && supportsInvokerCommands) {
            return;
          }
          ev.preventDefault();
          sortEdgeTableByHeader(th);
        },
        { signal },
      );
    }
  } // end mountAdminScreen()

  mountAdminScreen();

  // =========================================================================
  // 19. V8 Server-Driven SPA (SDSPA), Keyed DOM Morpher, Reactive Forms & Live SSE
  // =========================================================================

  const isLoginScreen = document.body?.classList?.contains('login');
  if (isLoginScreen) return;

  const PREFETCH_MAX = 24;
  const PREFETCH_TTL_MS = 15000;
  const prefetchCache = new Map();
  const clientStats = {
    navigations: 0,
    partialSwaps: 0,
    layoutSwaps: 0,
    prefetches: 0,
    cacheHits: 0,
    formSubmissions: 0,
    sseEvents: 0,
  };

  function syncAttributes(targetEl, sourceEl) {
    if (!targetEl || !sourceEl) return;
    const nextNames = new Set();
    for (const attr of sourceEl.attributes) {
      if (attr.name === 'style' || attr.name.toLowerCase().startsWith('on')) continue;
      nextNames.add(attr.name);
      if (targetEl.getAttribute(attr.name) !== attr.value) {
        targetEl.setAttribute(attr.name, attr.value);
      }
    }
    for (const attr of Array.from(targetEl.attributes)) {
      if (attr.name === 'data-rg-dialog-bound' || attr.name === 'data-rg-bound') continue;
      if (!nextNames.has(attr.name)) {
        targetEl.removeAttribute(attr.name);
      }
    }
  }

  function nodeIdentityKey(node) {
    if (!node || node.nodeType !== 1) return '';
    if (node.id) return `id:${node.id}`;
    if (node.dataset?.liveKey) return `lk:${node.dataset.liveKey}`;
    return '';
  }

  function morphElementChildren(targetParent, sourceParent, preserveFocus = false) {
    if (!targetParent || !sourceParent) return;
    const activeEl = preserveFocus ? document.activeElement : null;

    // Fast keyed child reconciliation preserving focused search inputs & [data-sdspa-permanent]
    const existingByKey = new Map();
    for (const child of Array.from(targetParent.children)) {
      const k = nodeIdentityKey(child);
      if (k) existingByKey.set(k, child);
    }

    const sourceNodes = Array.from(sourceParent.childNodes);
    let cursor = targetParent.firstChild;

    for (const srcNode of sourceNodes) {
      if (srcNode.nodeType === 3) {
        if (cursor && cursor.nodeType === 3) {
          if (cursor.nodeValue !== srcNode.nodeValue) cursor.nodeValue = srcNode.nodeValue;
          cursor = cursor.nextSibling;
        } else {
          const clone = srcNode.cloneNode(true);
          targetParent.insertBefore(clone, cursor);
        }
        continue;
      }
      if (srcNode.nodeType !== 1) continue;

      const key = nodeIdentityKey(srcNode);
      const matched = key ? existingByKey.get(key) : null;

      if (matched) {
        existingByKey.delete(key);
        if (matched !== cursor) {
          if (typeof targetParent.moveBefore === 'function') {
            targetParent.moveBefore(matched, cursor);
          } else {
            targetParent.insertBefore(matched, cursor);
          }
        } else {
          cursor = cursor.nextSibling;
        }
        if (matched.hasAttribute('data-sdspa-permanent') || matched.hasAttribute('data-live-ignore')) {
          continue;
        }
        if (activeEl && (matched === activeEl || matched.contains(activeEl))) {
          // Preserve active input focus & cursor selection while morphing non-focused siblings inside container
          if (matched !== activeEl) {
            syncAttributes(matched, srcNode);
            morphElementChildren(matched, srcNode, true);
          }
          continue;
        }
        if (matched.outerHTML !== srcNode.outerHTML) {
          syncAttributes(matched, srcNode);
          if (matched.children.length > 0 || srcNode.children.length > 0) {
            // Reset mount markers on mutated subtree so newly replaced buttons re-bind cleanly
            delete matched.dataset.rgBound;
            morphElementChildren(matched, srcNode, preserveFocus);
          } else {
            matched.textContent = srcNode.textContent;
          }
        }
        continue;
      }

      if (
        cursor &&
        cursor.nodeType === 1 &&
        !nodeIdentityKey(cursor) &&
        !cursor.hasAttribute('data-sdspa-permanent') &&
        cursor.tagName === srcNode.tagName
      ) {
        const curEl = cursor;
        cursor = cursor.nextSibling;
        if (activeEl && (curEl === activeEl || curEl.contains(activeEl))) {
          if (curEl !== activeEl) {
            syncAttributes(curEl, srcNode);
            morphElementChildren(curEl, srcNode, true);
          }
          continue;
        }
        syncAttributes(curEl, srcNode);
        delete curEl.dataset.rgBound;
        morphElementChildren(curEl, srcNode, preserveFocus);
        continue;
      }

      const imported = document.importNode(srcNode, true);
      targetParent.insertBefore(imported, cursor);
    }

    while (cursor) {
      const next = cursor.nextSibling;
      if (
        cursor.nodeType === 1 &&
        (cursor.hasAttribute('data-sdspa-permanent') || (activeEl && (cursor === activeEl || cursor.contains(activeEl))))
      ) {
        cursor = next;
        continue;
      }
      cursor.remove();
      cursor = next;
    }
  }

  function applyOOBTemplateElement(tplEl) {
    const selector = tplEl.getAttribute('data-sdspa-oob') || '';
    const mode = (tplEl.getAttribute('data-sdspa-swap') || 'morph').toLowerCase();
    if (!selector) return;
    const target = document.querySelector(selector);
    if (!target) return;
    const fragDoc = new DOMParser().parseFromString(`<body>${tplEl.innerHTML}</body>`, 'text/html');
    if (mode === 'outerhtml' && fragDoc.body.firstElementChild) {
      target.replaceWith(document.importNode(fragDoc.body.firstElementChild, true));
    } else if (mode === 'innerhtml') {
      target.replaceChildren(...Array.from(fragDoc.body.childNodes).map((n) => document.importNode(n, true)));
    } else {
      morphElementChildren(target, fragDoc.body, false);
    }
  }

  function applyRawOOBSwap(selector, mode, htmlStr) {
    if (!selector) return;
    const target = document.querySelector(selector);
    if (!target) return;
    const fragDoc = new DOMParser().parseFromString(`<body>${htmlStr || ''}</body>`, 'text/html');
    const m = String(mode || 'morph').toLowerCase();
    if (m === 'outerhtml' && fragDoc.body.firstElementChild) {
      target.replaceWith(document.importNode(fragDoc.body.firstElementChild, true));
    } else if (m === 'innerhtml') {
      target.replaceChildren(...Array.from(fragDoc.body.childNodes).map((n) => document.importNode(n, true)));
    } else {
      morphElementChildren(target, fragDoc.body, false);
    }
  }

  function isEligibleAdminHref(rawHref) {
    if (!rawHref) return false;
    let u;
    try {
      u = new URL(rawHref, window.location.origin);
    } catch {
      return false;
    }
    if (u.origin !== window.location.origin) return false;
    if (u.pathname !== prefix && !u.pathname.startsWith(`${prefix}/`)) return false;
    if (
      u.pathname.startsWith(`${prefix}/api/`) ||
      u.pathname.startsWith(`${prefix}/assets/`) ||
      u.pathname.startsWith(`${prefix}/preview`) ||
      (u.pathname.startsWith(`${prefix}/staging/`) && /\/preview(\/|$)/i.test(u.pathname)) ||
      u.pathname.startsWith(`${prefix}/delivery/`) ||
      u.pathname.startsWith(`${prefix}/feeds/`) ||
      u.pathname.startsWith(`${prefix}/dl/file/`) ||
      /\/clone-export(\/|$)/i.test(u.pathname) ||
      /\/zip(\/|$)/i.test(u.pathname)
    ) {
      return false;
    }
    return true;
  }

  function invalidatePrefetchCache(urlPrefix = '') {
    if (!urlPrefix) {
      prefetchCache.clear();
      return;
    }
    for (const k of Array.from(prefetchCache.keys())) {
      if (k.includes(urlPrefix)) prefetchCache.delete(k);
    }
  }

  function buildSDSPAHeaders(isPrefetch = false, refreshAdminBar = false) {
    const h = {
      Accept: 'text/html,application/xhtml+xml',
      'X-RawGo-SPA': '1',
      'X-RawGo-SPA-Layout': getCurrentLayout(),
      'X-RawGo-SPA-Epoch': getPageEpoch(),
      'X-RawGo-SPA-Version': 'admin-v8',
    };
    if (!refreshAdminBar) {
      h['X-RawGo-SPA-Outlets'] = 'adminmenu,wpbody-content';
    }
    if (isPrefetch) h['X-RawGo-Prefetch'] = '1';
    return h;
  }

  async function prefetchAdminURL(rawHref) {
    if (!isEligibleAdminHref(rawHref)) return false;
    const u = new URL(rawHref, window.location.origin);
    if (/\/(delete|trash|logout|restore|rollback|duplicate)(\/|$)/i.test(u.pathname)) return false;
    const cacheKey = `${getCurrentLayout()}::${u.pathname}${u.search}`;
    const hit = prefetchCache.get(cacheKey);
    if (hit && Date.now() - hit.ts < PREFETCH_TTL_MS) return true;

    try {
      clientStats.prefetches += 1;
      const resp = await fetch(u.toString(), {
        method: 'GET',
        headers: buildSDSPAHeaders(true),
        credentials: 'same-origin',
      });
      if (!resp.ok || resp.headers.get('X-RawGo-SPA-Reload')) return false;
      const htmlText = await resp.text();
      if (prefetchCache.size >= PREFETCH_MAX) {
        const oldestKey = prefetchCache.keys().next().value;
        prefetchCache.delete(oldestKey);
      }
      prefetchCache.set(cacheKey, {
        ts: Date.now(),
        status: resp.status,
        url: resp.url || u.toString(),
        isPartial: resp.headers.get('X-RawGo-SPA-Partial') === '1',
        title: resp.headers.get('X-RawGo-SPA-Title') || '',
        epoch: resp.headers.get('X-RawGo-SPA-Epoch') || '',
        htmlText,
      });
      return true;
    } catch {
      return false;
    }
  }

  let navSeq = 0;
  let activeNavController = null;

  function routeFocusAfterNavigation(status, preserveFocus) {
    if (preserveFocus) return;
    if (status === 422) {
      const invalidEl = document.querySelector('#wpbody-content [aria-invalid="true"]');
      if (invalidEl && typeof invalidEl.focus === 'function') {
        invalidEl.focus();
        return;
      }
    }
    const mainEl = document.getElementById('rg-main-content') || document.getElementById('wpbody-content');
    if (mainEl && typeof mainEl.focus === 'function') {
      mainEl.focus({ preventScroll: true });
    }
  }

  function commitNavigationHTML({ htmlText, isPartial, finalURL, status, historyMode, preserveFocus, skipViewTransition }) {
    const parsed = new DOMParser().parseFromString(htmlText, 'text/html');
    const nextTitle = parsed.querySelector('title')?.textContent?.trim() || document.title;
    const nextLayout =
      parsed.documentElement?.getAttribute('data-sdspa-layout') ||
      parsed.body?.getAttribute('data-sdspa-layout') ||
      getCurrentLayout();
    const nextEpoch = parsed.querySelector('meta[name="sdspa-epoch"]')?.getAttribute('content');

    const applyDOMMutation = () => {
      if (nextTitle) document.title = nextTitle;
      if (nextEpoch) {
        document.body.dataset.rgEpoch = nextEpoch;
        const metaEp = document.querySelector('meta[name="sdspa-epoch"]');
        if (metaEp) metaEp.setAttribute('content', nextEpoch);
      }

      // Close any open non-permanent modal dialogs before swapping
      for (const openDlg of document.querySelectorAll('dialog[open]')) {
        openDlg.close('navigate');
      }

      if (isPartial && nextLayout === getCurrentLayout()) {
        clientStats.partialSwaps += 1;
        for (const srcOutlet of parsed.querySelectorAll('[data-sdspa-outlet]')) {
          const name = srcOutlet.getAttribute('data-sdspa-outlet');
          const dstOutlet = document.querySelector(`[data-sdspa-outlet="${CSS.escape(name)}"]`);
          if (dstOutlet) {
            morphElementChildren(dstOutlet, srcOutlet, preserveFocus && name === 'wpbody-content');
          }
        }
        for (const tpl of parsed.querySelectorAll('template[data-sdspa-oob]')) {
          applyOOBTemplateElement(tpl);
        }
      } else {
        // Cross-layout swap (e.g. wp-admin <-> wp-fullscreen-editor) or full HTML fallback
        clientStats.layoutSwaps += 1;
        document.documentElement.setAttribute('data-sdspa-layout', nextLayout);
        syncAttributes(document.body, parsed.body);
        morphElementChildren(document.body, parsed.body, false);
      }

      // Keep #wpadminbar permanent while syncing V10 environment & cache indicators when present in response
      for (const barItemId of ['wp-admin-bar-rg-env', 'wp-admin-bar-rg-cache']) {
        const srcItem = parsed.getElementById(barItemId);
        const dstItem = document.getElementById(barItemId);
        if (srcItem && dstItem) {
          syncAttributes(dstItem, srcItem);
          morphElementChildren(dstItem, srcItem, false);
        } else if (srcItem && !dstItem) {
          const rootMenu =
            document.getElementById('wp-admin-bar-root-default') ||
            document.querySelector('#wpadminbar .ab-top-menu');
          if (rootMenu) {
            rootMenu.appendChild(document.importNode(srcItem, true));
          }
        }
      }

      if (historyMode === 'push') {
        window.history.pushState({ sdspa: true, url: finalURL }, '', finalURL);
      } else if (historyMode === 'replace') {
        window.history.replaceState({ sdspa: true, url: finalURL }, '', finalURL);
      }
      if (!preserveFocus && historyMode !== 'none') {
        window.scrollTo(0, 0);
      }

      // Clean up any temporary view-transition hooks, route focus silently before transition paint, and re-mount controllers
      window.RawGoLive?.unmountSubtree?.(document.getElementById('wpbody-content'));
      mountAdminScreen();
      routeFocusAfterNavigation(status, preserveFocus);
    };

    const prefersReduced =
      typeof window.matchMedia === 'function' && window.matchMedia('(prefers-reduced-motion: reduce)').matches;

    if (!skipViewTransition && !prefersReduced && typeof document.startViewTransition === 'function') {
      document.startViewTransition(() => applyDOMMutation());
    } else {
      applyDOMMutation();
    }
  }

  navigateAdminSDSPA = async function navigateImpl(rawURL, opts = {}) {
    if (!isEligibleAdminHref(rawURL)) {
      window.location.assign(rawURL);
      return false;
    }
    const targetURL = new URL(rawURL, window.location.origin);
    const historyMode = opts.replace ? 'replace' : (opts.historyMode ?? 'push');
    const preserveFocus = Boolean(opts.preserveFocus);
    const skipViewTransition = Boolean(opts.skipViewTransition);

    const cacheKey = `${getCurrentLayout()}::${targetURL.pathname}${targetURL.search}`;
    if (!opts.bypassCache) {
      const cached = prefetchCache.get(cacheKey);
      if (cached && Date.now() - cached.ts < PREFETCH_TTL_MS) {
        prefetchCache.delete(cacheKey);
        clientStats.navigations += 1;
        clientStats.cacheHits += 1;
        commitNavigationHTML({
          htmlText: cached.htmlText,
          isPartial: cached.isPartial,
          finalURL: cached.url,
          status: cached.status,
          historyMode,
          preserveFocus,
          skipViewTransition,
        });
        return true;
      }
    }

    if (activeNavController) activeNavController.abort();
    const mySeq = ++navSeq;
    activeNavController = new AbortController();
    const adminBar = document.getElementById('wpadminbar');
    if (adminBar) adminBar.dataset.rgNavLoading = 'true';

    try {
      const resp = await fetch(targetURL.toString(), {
        method: 'GET',
        headers: buildSDSPAHeaders(false, Boolean(opts.refreshAdminBar)),
        credentials: 'same-origin',
        signal: activeNavController.signal,
      });
      if (mySeq !== navSeq) return false;

      if (resp.headers.get('X-RawGo-SPA-Reload')) {
        const loc = resp.headers.get('X-RawGo-SPA-Location') || targetURL.toString();
        window.location.assign(loc);
        return false;
      }
      const finalURL = resp.url || targetURL.toString();
      if (!isEligibleAdminHref(finalURL)) {
        window.location.assign(finalURL);
        return false;
      }

      const ct = (resp.headers.get('Content-Type') || '').toLowerCase();
      if (!ct.includes('text/html')) {
        window.location.assign(finalURL);
        return false;
      }

      const htmlText = await resp.text();
      if (mySeq !== navSeq) return false;
      clientStats.navigations += 1;
      commitNavigationHTML({
        htmlText,
        isPartial: resp.headers.get('X-RawGo-SPA-Partial') === '1',
        finalURL,
        status: resp.status,
        historyMode,
        preserveFocus,
        skipViewTransition,
      });
      return true;
    } catch (err) {
      if (err?.name === 'AbortError') return false;
      window.location.assign(targetURL.toString());
      return false;
    } finally {
      if (mySeq === navSeq && adminBar) {
        delete adminBar.dataset.rgNavLoading;
      }
    }
  };

  // Hover Prefetch (65ms intent delay) & Same-Origin Link Interception
  let hoverTimer = null;
  document.addEventListener('pointerover', (ev) => {
    const a = ev.target.closest?.('a[href]');
    if (
      !a ||
      a.target === '_blank' ||
      a.hasAttribute('download') ||
      a.hasAttribute('data-sdspa-ignore') ||
      a.dataset.sdspa === 'false'
    ) {
      return;
    }
    if (a.closest('[data-doclib-sort]')) return;
    if (!isEligibleAdminHref(a.href)) return;
    clearTimeout(hoverTimer);
    hoverTimer = setTimeout(() => prefetchAdminURL(a.href), 65);
  });

  document.addEventListener('click', (ev) => {
    if (ev.defaultPrevented || ev.button !== 0 || ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey) return;
    const a = ev.target.closest?.('a[href]');
    if (
      !a ||
      a.target === '_blank' ||
      a.hasAttribute('download') ||
      a.hasAttribute('data-sdspa-ignore') ||
      a.dataset.sdspa === 'false'
    ) {
      return;
    }
    if (a.closest('[data-doclib-sort]')) return;
    if (a.hasAttribute('data-rg-confirm')) return;
    if (!isEligibleAdminHref(a.href)) return;

    const u = new URL(a.href, window.location.origin);
    if (u.pathname === window.location.pathname && u.search === window.location.search && u.hash) {
      return;
    }
    ev.preventDefault();
    if (paletteDialog?.open) paletteDialog.close();
    navigateAdminSDSPA(u.toString());
  });

  window.addEventListener('popstate', () => {
    if (isEligibleAdminHref(window.location.href)) {
      navigateAdminSDSPA(window.location.href, { historyMode: 'none', bypassCache: true });
    }
  });

  // Progressive GET & POST Form Submissions + Reactive Live Search/Filter
  let reactiveSearchTimer = null;
  document.addEventListener('input', (ev) => {
    const inp = ev.target;
    if (!inp?.matches?.('input[type="search"], input[name="q"]')) return;
    const form = inp.closest('form[data-rg-reactive-search]');
    if (!form) return;
    clearTimeout(reactiveSearchTimer);
    reactiveSearchTimer = setTimeout(() => {
      const actionURL = new URL(form.getAttribute('action') || window.location.pathname, window.location.origin);
      const fd = new FormData(form);
      const params = new URLSearchParams();
      for (const [k, v] of fd.entries()) {
        if (String(v) !== '') params.set(k, String(v));
      }
      actionURL.search = params.toString();
      navigateAdminSDSPA(actionURL.toString(), {
        historyMode: 'replace',
        preserveFocus: true,
        skipViewTransition: true,
        bypassCache: true,
      });
    }, 180);
  });

  document.addEventListener('change', (ev) => {
    const sel = ev.target;
    if (!sel?.matches?.('select')) return;
    const form = sel.closest('form[data-rg-reactive-filter]');
    if (!form) return;
    const actionURL = new URL(form.getAttribute('action') || window.location.pathname, window.location.origin);
    const fd = new FormData(form);
    const params = new URLSearchParams();
    for (const [k, v] of fd.entries()) {
      if (String(v) !== '') params.set(k, String(v));
    }
    actionURL.search = params.toString();
    navigateAdminSDSPA(actionURL.toString(), {
      historyMode: 'push',
      preserveFocus: false,
      skipViewTransition: true,
      bypassCache: true,
    });
  });

  document.addEventListener('submit', async (ev) => {
    if (ev.defaultPrevented) return;
    const form = ev.target;
    if (!form || form.tagName !== 'FORM' || form.dataset.sdspa === 'false') return;
    const rawAction = form.getAttribute('action') || window.location.href;
    if (!isEligibleAdminHref(rawAction)) return;

    const method = (form.getAttribute('method') || 'get').toUpperCase();
    const enctype = (form.getAttribute('enctype') || '').toLowerCase();
    // Skip file uploads and binary export/zip downloads (.xml / .tar.gz / .csv / .json / .zip)
    if (enctype.includes('multipart/form-data') || form.querySelector('input[type="file"]')) return;
    if (form.hasAttribute('data-doclib-zip-form') || /\/zip(\b|\/|$)/i.test(rawAction)) return;
    if (/\/(export|clone-export)(\b|-|\.|\/|$)/i.test(rawAction)) return;
    if (ev.submitter?.value && /export/i.test(ev.submitter.value)) return;

    ev.preventDefault();
    const fd = new FormData(form);
    if (ev.submitter?.name) {
      fd.set(ev.submitter.name, ev.submitter.value || '');
    }

    if (method === 'GET') {
      const target = new URL(rawAction, window.location.origin);
      const params = new URLSearchParams();
      for (const [k, v] of fd.entries()) {
        if (String(v) !== '') params.set(k, String(v));
      }
      target.search = params.toString();
      await navigateAdminSDSPA(target.toString());
      return;
    }

    // Progressive POST via fetch + automatic 303 follow into SDSPA partial response
    const adminBar = document.getElementById('wpadminbar');
    if (adminBar) adminBar.dataset.rgNavLoading = 'true';
    form.setAttribute('aria-busy', 'true');
    const bodyParams = new URLSearchParams();
    for (const [k, v] of fd.entries()) {
      bodyParams.append(k, String(v));
    }

    try {
      const headers = {
        ...buildSDSPAHeaders(false),
        'Content-Type': 'application/x-www-form-urlencoded; charset=UTF-8',
      };
      const csrf = getPageCSRF();
      if (csrf) headers['X-CSRF-Token'] = csrf;

      const resp = await fetch(new URL(rawAction, window.location.origin).toString(), {
        method: 'POST',
        headers,
        body: bodyParams.toString(),
        credentials: 'same-origin',
        redirect: 'follow',
      });
      invalidatePrefetchCache();
      clientStats.formSubmissions += 1;

      if (resp.headers.get('X-RawGo-SPA-Reload')) {
        window.location.assign(resp.headers.get('X-RawGo-SPA-Location') || window.location.href);
        return;
      }
      const finalURL = resp.url || rawAction;
      if (!isEligibleAdminHref(finalURL)) {
        window.location.assign(finalURL);
        return;
      }
      const ct = (resp.headers.get('Content-Type') || '').toLowerCase();
      if (!ct.includes('text/html')) {
        window.location.assign(finalURL);
        return;
      }
      const htmlText = await resp.text();
      commitNavigationHTML({
        htmlText,
        isPartial: resp.headers.get('X-RawGo-SPA-Partial') === '1',
        finalURL,
        status: resp.status,
        historyMode: resp.redirected ? 'push' : 'replace',
        preserveFocus: false,
        skipViewTransition: false,
      });
    } catch {
      form.submit();
    } finally {
      form.removeAttribute('aria-busy');
      if (adminBar) delete adminBar.dataset.rgNavLoading;
    }
  });

  // Accessible Top-Layer Toast Notifications (popover="manual" per modern-web-guidance)
  function showAdminToast(message) {
    const clean = String(message || '').trim();
    if (!clean) return;
    const toastRegion = document.getElementById('rg-toast-region');
    if (!toastRegion) {
      announcePolite(clean);
      return;
    }

    // Suppress background toasts while a modal dialog is open (flush once closed)
    const openModal = document.querySelector('dialog[open]');
    if (openModal) {
      pendingModalToasts.push(clean);
      openModal.addEventListener(
        'close',
        () => {
          while (pendingModalToasts.length > 0) {
            showAdminToast(pendingModalToasts.shift());
          }
        },
        { once: true },
      );
      return;
    }

    const priorFocus = document.activeElement;
    for (const prevToast of Array.from(toastRegion.querySelectorAll('.rg-admin-toast'))) {
      try {
        prevToast.hidePopover?.();
      } catch {
        // Ignore when Popover API unavailable
      }
      prevToast.remove();
    }
    const toast = document.createElement('div');
    toast.className = 'rg-admin-toast';
    toast.setAttribute('popover', 'manual');

    const textSpan = document.createElement('span');
    textSpan.textContent = clean;

    const closeBtn = document.createElement('button');
    closeBtn.type = 'button';
    closeBtn.className = 'rg-admin-toast-close';
    closeBtn.setAttribute('popovertargetaction', 'hide');
    closeBtn.setAttribute('aria-label', 'Dismiss notification');
    closeBtn.textContent = '×';

    const dismissToast = (manual = false) => {
      const hadFocus = toast.contains(document.activeElement);
      try {
        toast.hidePopover?.();
      } catch {
        // Fallback when Popover API unavailable
      }
      const nextSiblingToast = toast.nextElementSibling || toast.previousElementSibling;
      toast.remove();
      if (manual && hadFocus) {
        if (nextSiblingToast) {
          nextSiblingToast.querySelector('button')?.focus();
        } else if (priorFocus && typeof priorFocus.focus === 'function') {
          priorFocus.focus();
        }
      }
    };

    closeBtn.addEventListener('click', () => dismissToast(true));
    toast.append(textSpan, closeBtn);
    toastRegion.appendChild(toast);

    if (typeof toast.showPopover === 'function') {
      try {
        toast.showPopover();
      } catch {
        toast.classList.add(':popover-open');
      }
    } else {
      toast.classList.add(':popover-open');
    }

    // Announce only visible message text (never control names)
    announcePolite(clean);

    // Auto-dismiss after 6s unless keyboard focus is inside the toast
    const scheduleAutoDismiss = () => {
      setTimeout(() => {
        if (!toast.isConnected) return;
        if (toast.matches(':focus-within')) {
          toast.addEventListener('focusout', () => scheduleAutoDismiss(), { once: true });
          return;
        }
        dismissToast(false);
      }, 6000);
    };
    scheduleAutoDismiss();
  }

  // Real-Time Admin SSE Client (/admin/api/events)
  let adminSSE = null;
  if (typeof window.EventSource === 'function') {
    try {
      adminSSE = new EventSource(`${prefix}/api/events`);

      adminSSE.addEventListener('oob', (e) => {
        clientStats.sseEvents += 1;
        try {
          const msg = JSON.parse(e.data || '{}');
          applyRawOOBSwap(msg.target, msg.swap, msg.html);
        } catch {
          // Ignore malformed frame
        }
      });

      adminSSE.addEventListener('invalidate', (e) => {
        clientStats.sseEvents += 1;
        try {
          const msg = JSON.parse(e.data || '{}');
          invalidatePrefetchCache(msg.url || '');
          // Soft-revalidate current list view when idle (no open Quick Edit or dirty form focus)
          if (
            msg.revalidate &&
            msg.url &&
            window.location.pathname.startsWith(msg.url) &&
            !document.querySelector('tr.inline-edit-row:not([hidden])') &&
            !document.activeElement?.matches?.('input, textarea, select')
          ) {
            navigateAdminSDSPA(window.location.href, {
              historyMode: 'none',
              preserveFocus: true,
              skipViewTransition: true,
              bypassCache: true,
            });
          }
        } catch {
          // Ignore
        }
      });

      const onLockEvent = (e) => {
        clientStats.sseEvents += 1;
        try {
          const msg = JSON.parse(e.data || '{}');
          const rowSel = `[data-rg-content-row="${CSS.escape(`${msg.content_type}:${msg.content_id}`)}"]`;
          const rowEl = document.querySelector(rowSel);
          if (rowEl) {
            const ind = rowEl.querySelector('[data-rg-lock-indicator]');
            const txt = ind?.querySelector('.locked-text');
            const myId = getCurrentUserID();
            if (ind && txt) {
              if (msg.lock && msg.lock.user_id && msg.lock.user_id !== myId) {
                txt.textContent = `${msg.lock.user_name || msg.lock.user_id} is currently editing`;
                ind.hidden = false;
              } else {
                txt.textContent = '';
                ind.hidden = true;
              }
            }
          }
          if (msg.type === 'lock_taken_over' && msg.target_user_id && msg.target_user_id === getCurrentUserID()) {
            showAdminToast(msg.message || 'Another operator took over editing this entry.');
          }
        } catch {
          // Ignore
        }
      };
      adminSSE.addEventListener('lock_updated', onLockEvent);
      adminSSE.addEventListener('lock_taken_over', onLockEvent);

      adminSSE.addEventListener('activity', (e) => {
        clientStats.sseEvents += 1;
        try {
          const msg = JSON.parse(e.data || '{}');
          if (msg.message && (!msg.actor_id || msg.actor_id !== getCurrentUserID())) {
            showAdminToast(msg.message);
          }
        } catch {
          // Ignore
        }
      });

      adminSSE.addEventListener('storage_job', (e) => {
        clientStats.sseEvents += 1;
        try {
          const msg = JSON.parse(e.data || '{}');
          const targetSel = msg.target || '[data-storage-job-status]';
          const statusEl = document.querySelector(targetSel);
          if (statusEl) {
            statusEl.hidden = false;
            const phase = String(msg.swap || '').toLowerCase();
            statusEl.dataset.jobState = phase === 'complete' ? 'ok' : phase || 'running';
            if (msg.html) {
              const frag = new DOMParser().parseFromString(`<body>${msg.html}</body>`, 'text/html');
              const singleRoot =
                frag.body.children.length === 1 && frag.body.firstElementChild?.matches?.(targetSel)
                  ? frag.body.firstElementChild
                  : null;
              if (singleRoot) {
                syncAttributes(statusEl, singleRoot);
                morphElementChildren(statusEl, singleRoot, false);
              } else {
                applyRawOOBSwap(targetSel, 'innerHTML', msg.html);
              }
            } else if (msg.message) {
              statusEl.textContent = msg.message;
            }
          }
          if (msg.revalidate || String(msg.swap || '').toLowerCase() === 'complete') {
            invalidatePrefetchCache();
            if (msg.message) {
              showAdminToast(msg.message);
            }
          } else if (!statusEl && msg.message) {
            showAdminToast(msg.message);
          }
        } catch {
          // Ignore malformed frame
        }
      });

      adminSSE.addEventListener('continuity_job', (e) => {
        clientStats.sseEvents += 1;
        try {
          const msg = JSON.parse(e.data || '{}');
          const targetSel = msg.target || '[data-continuity-job-status]';
          const statusEl = document.querySelector(targetSel);
          const phase = String(msg.swap || msg.status || '').toLowerCase();
          const isComplete =
            phase === 'complete' || phase === 'ok' || phase === 'done' || Boolean(msg.revalidate);
          const isError = phase === 'error' || phase === 'failed';

          if (statusEl) {
            statusEl.hidden = false;
            statusEl.dataset.jobState = isError ? 'error' : isComplete ? 'ok' : phase || 'running';
            if (msg.html) {
              const frag = new DOMParser().parseFromString(`<body>${msg.html}</body>`, 'text/html');
              const singleRoot =
                frag.body.children.length === 1 && frag.body.firstElementChild?.matches?.(targetSel)
                  ? frag.body.firstElementChild
                  : null;
              if (singleRoot) {
                syncAttributes(statusEl, singleRoot);
                morphElementChildren(statusEl, singleRoot, false);
              } else {
                applyRawOOBSwap(targetSel, 'innerHTML', msg.html);
              }
            } else if (msg.message) {
              statusEl.textContent = msg.message;
            }
          }

          if (isComplete || msg.url || msg.message) {
            invalidatePrefetchCache(msg.url || '');
          }
          if (msg.message && (isComplete || isError || !statusEl)) {
            showAdminToast(msg.message);
          }
        } catch {
          // Ignore malformed frame
        }
      });

      const onSessionInvalid = (e) => {
        clientStats.sseEvents += 1;
        try {
          const msg = JSON.parse(e.data || '{}');
          if (!msg.target_user_id || msg.target_user_id === getCurrentUserID() || msg.reload) {
            adminSSE?.close();
            window.location.assign('/login');
          }
        } catch {
          adminSSE?.close();
          window.location.assign('/login');
        }
      };
      adminSSE.addEventListener('epoch_revoked', onSessionInvalid);
      adminSSE.addEventListener('session_expired', onSessionInvalid);

      window.addEventListener('pagehide', () => {
        disposeActiveScreen();
        adminSSE?.close();
      });
    } catch {
      // EventSource optional progressive enhancement
    }
  }

  // V12 & V13 Native <dialog>, Appearance (Themes, Customizer, Menus, Site Editor) & Plugins Enhancements
  // (modern-web-guidance compliant: light-dismiss fallback, returnValue reset, dynamic-sort moveBefore, tabs until-found)
  function bindDialogLifecycle(dlg) {
    if (!dlg || dlg.dataset.rgCloseBound === '1') return;
    dlg.dataset.rgCloseBound = '1';
    dlg.addEventListener('close', () => {
      dlg.returnValue = '';
    });
    if (!('closedBy' in HTMLDialogElement.prototype) && dlg.getAttribute('closedby') === 'any') {
      const outside = (e) => {
        const r = dlg.getBoundingClientRect();
        return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom;
      };
      let pressedOutside = false;
      dlg.addEventListener('pointerdown', (e) => {
        pressedOutside = e.target === dlg && outside(e);
      });
      dlg.addEventListener('pointerup', (e) => {
        if (pressedOutside && e.target === dlg && outside(e)) {
          dlg.close();
        }
        pressedOutside = false;
      });
    }
  }

  for (const dlg of document.querySelectorAll('dialog')) {
    bindDialogLifecycle(dlg);
    if (dlg.dataset.rgAutoOpen === 'true' && typeof dlg.showModal === 'function' && !dlg.open) {
      delete dlg.dataset.rgAutoOpen;
      dlg.showModal();
    }
  }

  function reindexMenuBuilderItems(listEl) {
    if (!listEl) return;
    const form = listEl.closest('form');
    const rows = Array.from(listEl.querySelectorAll(':scope > li.menu-item'));
    rows.forEach((li, idx) => {
      const depthInput = li.querySelector('[data-rg-item-depth]');
      const depth = Math.max(0, Math.min(5, Number(depthInput?.value || li.dataset.depth || 0)));
      li.dataset.depth = String(depth);
      for (let d = 0; d <= 5; d += 1) {
        li.classList.toggle(`menu-item-depth-${d}`, d === depth);
      }
      if (depthInput) depthInput.value = String(depth);
      const subBadge = li.querySelector('.is-submenu');
      if (depth > 0 && !subBadge) {
        const titleWrap = li.querySelector('.item-title');
        if (titleWrap) {
          const sp = document.createElement('span');
          sp.className = 'is-submenu';
          sp.textContent = 'sub item';
          titleWrap.append(' ', sp);
        }
      } else if (depth === 0 && subBadge) {
        subBadge.remove();
      }
      for (const field of li.querySelectorAll('[name^="item_"]')) {
        field.name = field.name.replace(/_\d+$/, `_${idx}`);
      }
    });
    const countInput = form?.querySelector('#rg-menu-item-count');
    if (countInput) countInput.value = String(rows.length);
  }

  document.addEventListener('click', (ev) => {
    // 1. Prev / Next Theme Details modal switcher
    const switchBtn = ev.target.closest?.('[data-rg-switch-dialog]');
    if (switchBtn) {
      const curDlg = switchBtn.closest('dialog');
      const nextDlg = document.getElementById(switchBtn.dataset.rgSwitchDialog);
      if (curDlg?.open) curDlg.close();
      if (nextDlg && typeof nextDlg.showModal === 'function' && !nextDlg.open) {
        bindDialogLifecycle(nextDlg);
        nextDlg.showModal();
      }
      return;
    }

    // 2. Declarative / fallback <dialog> open & close
    const openBtn = ev.target.closest?.('[data-rg-open-dialog]');
    if (openBtn) {
      if ('commandForElement' in HTMLButtonElement.prototype && openBtn.hasAttribute('commandfor')) {
        const targetDlg = document.getElementById(openBtn.getAttribute('commandfor'));
        bindDialogLifecycle(targetDlg);
        return;
      }
      const dlg = document.getElementById(openBtn.dataset.rgOpenDialog);
      if (dlg && typeof dlg.showModal === 'function' && !dlg.open) {
        bindDialogLifecycle(dlg);
        dlg.showModal();
      }
      return;
    }
    const closeBtn = ev.target.closest?.('[data-rg-close-dialog]');
    if (closeBtn) {
      if ('commandForElement' in HTMLButtonElement.prototype && closeBtn.hasAttribute('commandfor')) {
        return;
      }
      const dlg = document.getElementById(closeBtn.dataset.rgCloseDialog);
      if (dlg && typeof dlg.close === 'function' && dlg.open) {
        dlg.close();
      }
      return;
    }

    // 3. Upload Theme / Upload Plugin drawer toggle
    const uploadToggle = ev.target.closest?.('[data-rg-toggle-upload]');
    if (uploadToggle) {
      const drawer = document.getElementById(uploadToggle.dataset.rgToggleUpload);
      if (drawer) {
        const willOpen = drawer.hidden;
        drawer.hidden = !willOpen;
        uploadToggle.setAttribute('aria-expanded', String(willOpen));
      }
      return;
    }

    // 4. Customizer & Site Editor responsive viewport buttons
    const custDev = ev.target.closest?.('[data-rg-cust-device]');
    if (custDev) {
      const root = custDev.closest('[data-rg-customizer]');
      if (root) {
        root.dataset.device = custDev.dataset.rgCustDevice;
        for (const b of root.querySelectorAll('[data-rg-cust-device]')) {
          b.setAttribute('aria-pressed', String(b === custDev));
        }
      }
      return;
    }
    const seDev = ev.target.closest?.('[data-rg-se-device]');
    if (seDev) {
      const root = seDev.closest('[data-rg-site-editor]');
      if (root) {
        root.dataset.device = seDev.dataset.rgSeDevice;
        for (const b of root.querySelectorAll('[data-rg-se-device]')) {
          b.setAttribute('aria-pressed', String(b === seDev));
        }
      }
      return;
    }

    // 5. Menus Select-All & Hierarchical Item Reorder/Indent/Outdent/Remove (`dynamic-sort` moveBefore)
    const selAllMenu = ev.target.closest?.('[data-rg-select-all-menu]');
    if (selAllMenu) {
      const form = selAllMenu.closest('form');
      if (form) {
        const boxes = Array.from(form.querySelectorAll('input[type="checkbox"]'));
        const allChecked = boxes.length > 0 && boxes.every((cb) => cb.checked);
        for (const cb of boxes) cb.checked = !allChecked;
      }
      return;
    }

    const menuMoveBtn = ev.target.closest?.('[data-rg-menu-move]');
    if (menuMoveBtn) {
      const li = menuMoveBtn.closest('li.menu-item');
      const list = li?.parentElement;
      if (!li || !list) return;
      const rows = Array.from(list.querySelectorAll(':scope > li.menu-item'));
      const idx = rows.indexOf(li);
      const dir = menuMoveBtn.dataset.rgMenuMove;
      const moveNode = Object.hasOwn(Element.prototype, 'moveBefore')
        ? (node, ref) => list.moveBefore(node, ref)
        : (node, ref) => list.insertBefore(node, ref);

      if (dir === 'up' && idx > 0) {
        rows.splice(idx, 1);
        rows.splice(idx - 1, 0, li);
        for (const n of rows) moveNode(n, null);
      } else if (dir === 'down' && idx >= 0 && idx < rows.length - 1) {
        rows.splice(idx, 1);
        rows.splice(idx + 1, 0, li);
        for (const n of rows) moveNode(n, null);
      } else if (dir === 'indent' && idx > 0) {
        const prevDepth = Number(rows[idx - 1].dataset.depth || 0);
        const curDepth = Number(li.dataset.depth || 0);
        const nextDepth = Math.min(5, prevDepth + 1, curDepth + 1);
        li.dataset.depth = String(nextDepth);
        const inp = li.querySelector('[data-rg-item-depth]');
        if (inp) inp.value = String(nextDepth);
      } else if (dir === 'outdent') {
        const curDepth = Number(li.dataset.depth || 0);
        const nextDepth = Math.max(0, curDepth - 1);
        li.dataset.depth = String(nextDepth);
        const inp = li.querySelector('[data-rg-item-depth]');
        if (inp) inp.value = String(nextDepth);
      }
      reindexMenuBuilderItems(list);
      const live = document.getElementById('rg-a11y-live');
      if (live) live.textContent = `Updated menu item position (${rows.length} items)`;
      return;
    }

    const menuRemoveBtn = ev.target.closest?.('[data-rg-menu-remove]');
    if (menuRemoveBtn) {
      const li = menuRemoveBtn.closest('li.menu-item');
      const list = li?.parentElement;
      if (li && list) {
        li.remove();
        reindexMenuBuilderItems(list);
      }
      return;
    }

    // 6. Accessible In-Modal Tabs (Plugin Details modal)
    const tabBtn = ev.target.closest?.('[data-rg-tabs] [role="tab"]');
    if (tabBtn) {
      const host = tabBtn.closest('[data-rg-tabs]');
      const targetID = tabBtn.dataset.rgTabTarget;
      for (const t of host.querySelectorAll('[role="tab"]')) {
        t.setAttribute('aria-selected', String(t === tabBtn));
      }
      for (const p of host.querySelectorAll('[role="tabpanel"]')) {
        if (p.id === targetID) {
          p.hidden = false;
          p.setAttribute('tabindex', '0');
        } else {
          p.hidden = 'until-found';
          p.removeAttribute('tabindex');
        }
      }
    }
  });

  // Sync beforematch on hidden="until-found" tabpanels (modern-web-guidance `tabs`)
  document.addEventListener('beforematch', (ev) => {
    const panel = ev.target.closest?.('[data-rg-tabs] [role="tabpanel"]');
    if (!panel) return;
    const host = panel.closest('[data-rg-tabs]');
    const tab = host?.querySelector(`[role="tab"][data-rg-tab-target="${CSS.escape(panel.id)}"]`);
    if (tab) tab.click();
  });

  // Select-all checkboxes on Installed Plugins, live Theme/Plugin filter, Customizer live preview & Menu label sync
  document.addEventListener('input', (ev) => {
    const target = ev.target;
    if (!target) return;

    if (target.matches?.('[data-rg-select-all]')) {
      const fieldName = target.dataset.rgSelectAll;
      const form = target.closest('form') || document;
      for (const cb of form.querySelectorAll(`input[type="checkbox"][name="${CSS.escape(fieldName)}"]`)) {
        cb.checked = target.checked;
      }
      for (const master of form.querySelectorAll(`[data-rg-select-all="${CSS.escape(fieldName)}"]`)) {
        master.checked = target.checked;
      }
      return;
    }

    if (target.matches?.('[data-rg-theme-search]')) {
      const q = target.value.trim().toLowerCase();
      let shown = 0;
      for (const card of document.querySelectorAll('[data-rg-theme-card]')) {
        const ok = !q || String(card.dataset.rgThemeCard || '').includes(q);
        card.hidden = !ok;
        if (ok) shown += 1;
      }
      const badge = document.querySelector('.theme-count');
      if (badge) badge.textContent = String(shown);
      return;
    }

    if (target.matches?.('[data-rg-plugin-search]')) {
      const q = target.value.trim().toLowerCase();
      let shown = 0;
      for (const row of document.querySelectorAll('tr[data-rg-plugin-row]')) {
        const ok = !q || String(row.dataset.rgPluginRow || '').includes(q);
        row.hidden = !ok;
        const updRow = document.querySelector(`tr[data-slug="${CSS.escape(row.dataset.slug)}-update"]`);
        if (updRow) updRow.hidden = !ok;
        if (ok) shown += 1;
      }
      const numEl = document.querySelector('.displaying-num');
      if (numEl) numEl.textContent = `${shown} item(s)`;
      return;
    }

    if (target.matches?.('[data-rg-cust-bind]')) {
      const key = target.dataset.rgCustBind;
      const root = target.closest('[data-rg-customizer]');
      const previewEl = root?.querySelector(`[data-rg-cust-target="${CSS.escape(key)}"]`);
      if (key === 'show-tagline') {
        const tagEl = root?.querySelector('[data-rg-cust-target="tagline"]');
        if (tagEl) tagEl.hidden = !target.checked;
      } else if (previewEl) {
        previewEl.textContent = target.value;
      }
      return;
    }

    if (target.matches?.('[data-rg-item-label-input]')) {
      const li = target.closest('li.menu-item');
      const titleSpan = li?.querySelector('.menu-item-title');
      if (titleSpan) titleSpan.textContent = target.value || '(no label)';
    }
  });

  // V14: Live WordPress Admin Color Scheme preview on /admin/profile
  document.addEventListener('change', (ev) => {
    const radio = ev.target?.closest?.('input[name="admin_color"][data-rg-color-scheme]');
    if (!radio) return;
    const scheme = radio.dataset.rgColorScheme || 'default';
    if (scheme === 'default') {
      delete document.body.dataset.wpColorScheme;
    } else {
      document.body.dataset.wpColorScheme = scheme;
    }
    const grid = radio.closest('.rg-color-schemes-grid') || document;
    for (const opt of grid.querySelectorAll('.color-option')) {
      opt.classList.toggle('selected', opt.contains(radio));
    }
  });

  // V14: Accessible Invoker Commands `--copy` Copy Button (modern-web-guidance `copy-button`)
  const copyTimers = new WeakMap();
  let lastCopyMessage = '';

  function legacyCopyText(text) {
    const prevFocus = document.activeElement;
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.className = 'screen-reader-text';
    document.body.append(ta);
    ta.select();
    try {
      return document.execCommand('copy');
    } catch {
      return false;
    } finally {
      ta.remove();
      prevFocus?.focus?.({ preventScroll: true });
    }
  }

  async function writeClipboardText(text) {
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(text);
        return true;
      }
    } catch {
      // Fall through to legacyCopyText on WebView / permission rejection.
    }
    return legacyCopyText(text);
  }

  async function handleCopyTrigger(btn, target) {
    const rawText = 'value' in target ? target.value : (target.innerText ?? target.textContent ?? '');
    const ok = await writeClipboardText(String(rawText).trim());
    const tip = btn.parentElement?.querySelector('[role="status"]');

    clearTimeout(copyTimers.get(btn));
    delete btn.dataset.copied;
    delete btn.dataset.failed;
    btn.dataset[ok ? 'copied' : 'failed'] = '';

    if (tip) {
      let msg = ok ? 'Copied' : "Couldn't copy";
      if (msg === lastCopyMessage) msg += '\u00A0';
      lastCopyMessage = msg;
      tip.textContent = msg;
    }

    copyTimers.set(btn, setTimeout(() => {
      delete btn.dataset.copied;
      delete btn.dataset.failed;
      if (tip) tip.textContent = '';
    }, 1500));
  }

  if ('CommandEvent' in window) {
    document.addEventListener('command', (ev) => {
      if (!ev.command?.startsWith('--copy')) return;
      const btn = ev.source;
      if (!(btn instanceof HTMLButtonElement)) return;
      ev.preventDefault();
      handleCopyTrigger(btn, ev.target);
    }, true);
  } else {
    document.addEventListener('click', (ev) => {
      if (ev.defaultPrevented) return;
      const btn = ev.target?.closest?.('button[command^="--copy"]');
      if (!btn) return;
      const targetId = btn.getAttribute('commandfor');
      const target = targetId ? document.getElementById(targetId) : null;
      if (!target) return;
      handleCopyTrigger(btn, target);
    });
  }

  // V15: Accordion Expand All / Collapse All (`command="--toggle-all"`, modern-web-guidance `accordion`)
  function handleToggleAllAccordion(btn, accordionEl) {
    if (!btn || !accordionEl) return;
    const expand = btn.getAttribute('aria-expanded') !== 'true';
    for (const details of accordionEl.querySelectorAll(':scope > details')) {
      details.open = expand;
    }
    btn.setAttribute('aria-expanded', String(expand));
  }

  if (Object.hasOwn(HTMLButtonElement.prototype, 'commandForElement')) {
    document.addEventListener('command', (ev) => {
      if (ev.command !== '--toggle-all') return;
      ev.preventDefault();
      handleToggleAllAccordion(ev.source, ev.target);
    }, { capture: true });
  } else {
    document.addEventListener('click', (ev) => {
      const btn = ev.target?.closest?.('button[command="--toggle-all"]');
      if (!btn) return;
      const targetID = btn.getAttribute('commandfor');
      const acc = targetID ? document.getElementById(targetID) : null;
      if (acc) handleToggleAllAccordion(btn, acc);
    });
  }

  document.addEventListener('toggle', (ev) => {
    const details = ev.target;
    if (!(details instanceof HTMLDetailsElement)) return;
    const acc = details.parentElement;
    if (!acc?.id) return;
    const btn = document.querySelector(`button[command="--toggle-all"][commandfor="${CSS.escape(acc.id)}"]`);
    if (!btn) return;
    const items = acc.querySelectorAll(':scope > details');
    btn.setAttribute('aria-expanded', String(Array.prototype.every.call(items, (d) => d.open)));
  }, { capture: true });

  // V15: Interactive Permalink Structure tag toggles + Image Editor proportional dimension sync
  document.addEventListener('click', (ev) => {
    const tagBtn = ev.target?.closest?.('button[data-rg-permalink-tag]');
    if (!tagBtn) return;
    const tag = tagBtn.dataset.rgPermalinkTag || '';
    const customInput = document.getElementById('permalink_structure');
    const customRadio = document.getElementById('custom_selection');
    if (!customInput || !tag) return;
    if (customRadio) customRadio.checked = true;
    let cur = customInput.value.trim();
    if (cur.includes(tag)) {
      cur = cur.replaceAll('/' + tag, '').replaceAll(tag, '');
      if (!cur.startsWith('/')) cur = '/' + cur;
      cur = cur.replace(/\/{2,}/g, '/');
    } else {
      if (!cur.endsWith('/')) cur += '/';
      cur += tag + '/';
    }
    customInput.value = cur;
    for (const b of document.querySelectorAll('button[data-rg-permalink-tag]')) {
      b.setAttribute('aria-pressed', String(cur.includes(b.dataset.rgPermalinkTag || '')));
    }
  });

  document.addEventListener('change', (ev) => {
    const permRadio = ev.target?.closest?.('input[name="permalink_structure"][data-rg-permalink-pattern]');
    if (!permRadio) return;
    const pat = permRadio.dataset.rgPermalinkPattern;
    const customInput = document.getElementById('permalink_structure');
    if (customInput && pat) {
      customInput.value = pat;
      for (const b of document.querySelectorAll('button[data-rg-permalink-tag]')) {
        b.setAttribute('aria-pressed', String(pat.includes(b.dataset.rgPermalinkTag || '')));
      }
    }
  });

  document.addEventListener('input', (ev) => {
    const wInp = ev.target?.closest?.('input[data-rg-scale-w]');
    if (!wInp) return;
    const form = wInp.closest('[data-rg-img-scale-form]');
    const hInp = form?.querySelector('input[data-rg-scale-h]');
    const origW = Number(form?.dataset?.origW || 0);
    const origH = Number(form?.dataset?.origH || 0);
    const nextW = Number(wInp.value || 0);
    if (hInp && origW > 0 && origH > 0 && nextW > 0) {
      hInp.value = String(Math.max(1, Math.round((nextW * origH) / origW)));
    }
  });

  // Instant smooth close on Dashboard "Welcome to RawGo!" banner (#welcome-panel) + Screen Options sync
  document.addEventListener('submit', (ev) => {
    const form = ev.target?.closest?.('form[data-rg-welcome-dismiss-form="true"]');
    if (!form) return;
    ev.preventDefault();
    const panelEl = document.getElementById('welcome-panel');
    if (panelEl) panelEl.hidden = true;
    const screenOptCb = document.querySelector('#screen-options-wrap input[name="visible_widgets"][value="welcome_panel"]');
    if (screenOptCb) screenOptCb.checked = false;
    const body = new URLSearchParams(new FormData(form));
    fetch(form.action, {
      method: 'POST',
      headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
      body: body.toString(),
      credentials: 'same-origin',
    }).catch(() => {});
    announcePolite('Welcome to RawGo banner dismissed. You can re-open it from Screen Options.');
  }, true);

  // ==========================================================================
  // V16/V17: Quick/Bulk Edit Esc & Password Toggle, Media Grid Bulk Select,
  //          Declarative --copy Command Bubble, Safari closedby Fallback & Users
  // ==========================================================================
  function legacyCopyToClipboard(text) {
    const prevFocus = document.activeElement;
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.className = 'screen-reader-text';
    document.body.appendChild(ta);
    ta.select();
    try {
      return document.execCommand('copy');
    } finally {
      ta.remove();
      prevFocus?.focus?.({ preventScroll: true });
    }
  }

  function reportCopyOutcome(button, ok) {
    const tip = button.nextElementSibling?.classList?.contains('rg-copy-tip') ? button.nextElementSibling : null;
    clearTimeout(copyFeedbackTimers.get(button));
    button.removeAttribute('data-copied');
    button.removeAttribute('data-failed');
    let msg = ok ? 'Copied' : 'Copy failed';
    if (msg === lastCopyAnnouncement) msg += '\u00A0';
    lastCopyAnnouncement = msg;
    if (tip) tip.textContent = '';
    void button.offsetWidth;
    button.setAttribute(ok ? 'data-copied' : 'data-failed', '');
    if (tip) {
      requestAnimationFrame(() => {
        tip.textContent = msg;
      });
    } else {
      announcePolite(msg);
    }
    copyFeedbackTimers.set(button, setTimeout(() => {
      button.removeAttribute('data-copied');
      button.removeAttribute('data-failed');
      if (tip) tip.textContent = '';
    }, 2000));
  }

  async function executeDeclarativeCopy(button, target) {
    if (!button || !target) return;
    const text = target.matches('input, textarea') ? target.value : (target.innerText || target.textContent || '').trim();
    if (!text) return;
    try {
      await navigator.clipboard.writeText(text);
      reportCopyOutcome(button, true);
    } catch {
      const ok = legacyCopyToClipboard(text);
      reportCopyOutcome(button, ok);
    }
  }

  document.addEventListener('command', (ev) => {
    if (typeof ev.command === 'string' && ev.command.startsWith('--copy')) {
      executeDeclarativeCopy(ev.source, ev.target);
    }
  }, true);

  if (!('CommandEvent' in window)) {
    document.addEventListener('click', (ev) => {
      if (ev.defaultPrevented) return;
      const copyBtn = ev.target?.closest?.('button[command^="--copy"]');
      if (!copyBtn) return;
      const target = document.getElementById(copyBtn.getAttribute('commandfor') || '');
      if (target) executeDeclarativeCopy(copyBtn, target);
    });
  }

  // Safari fallback for <dialog closedby="any"> light-dismiss
  if (typeof HTMLDialogElement !== 'undefined' && !('closedBy' in HTMLDialogElement.prototype)) {
    let pressedOutsideDialog = null;
    const isOutsideDialogRect = (ev, dlg) => {
      const r = dlg.getBoundingClientRect();
      return ev.clientX < r.left || ev.clientX > r.right || ev.clientY < r.top || ev.clientY > r.bottom;
    };
    document.addEventListener('pointerdown', (ev) => {
      const dlg = ev.target?.closest?.('dialog[closedby="any"]');
      pressedOutsideDialog = dlg && ev.target === dlg && isOutsideDialogRect(ev, dlg) ? dlg : null;
    });
    document.addEventListener('pointerup', (ev) => {
      if (pressedOutsideDialog && ev.target === pressedOutsideDialog && isOutsideDialogRect(ev, pressedOutsideDialog)) {
        pressedOutsideDialog.close();
      }
      pressedOutsideDialog = null;
    });
  }

  // Media Grid Bulk Select state & Shift+Click range selection
  let lastClickedMediaGridIndex = -1;

  function syncMediaGridBulkUI() {
    const gridWrap = document.querySelector('[data-rg-media-grid]');
    if (!gridWrap) return;
    const boxes = Array.from(gridWrap.querySelectorAll('.rg-media-grid-check'));
    let selectedCount = 0;
    for (const cb of boxes) {
      const li = cb.closest('li.attachment');
      if (cb.checked) {
        selectedCount++;
        li?.classList.add('selected');
      } else {
        li?.classList.remove('selected');
      }
    }
    const countEl = document.querySelector('[data-rg-media-bulk-count]');
    if (countEl) countEl.textContent = `${selectedCount} selected`;
    const submitBtn = document.querySelector('[data-rg-media-bulk-submit]');
    if (submitBtn) submitBtn.disabled = selectedCount === 0;
    const liveStatus = document.getElementById('rg-media-live-status');
    if (liveStatus && gridWrap.classList.contains('is-bulk-selecting')) {
      liveStatus.textContent = `${selectedCount} media item${selectedCount === 1 ? '' : 's'} selected`;
    }
  }

  function setMediaGridBulkMode(active) {
    const gridWrap = document.querySelector('[data-rg-media-grid]');
    const toggleBtn = document.querySelector('[data-rg-media-bulk-toggle]');
    const bulkBar = document.querySelector('[data-rg-media-bulk-bar]');
    const stdFilters = document.querySelector('[data-rg-media-standard-filters]');
    if (!gridWrap || !toggleBtn || !bulkBar) return;

    gridWrap.classList.toggle('is-bulk-selecting', active);
    toggleBtn.setAttribute('aria-pressed', String(active));
    toggleBtn.hidden = active;
    if (stdFilters) stdFilters.hidden = active;
    bulkBar.hidden = !active;
    for (const wrap of gridWrap.querySelectorAll('[data-rg-media-grid-check-wrap]')) {
      wrap.hidden = !active;
    }
    if (!active) {
      lastClickedMediaGridIndex = -1;
      for (const cb of gridWrap.querySelectorAll('.rg-media-grid-check')) {
        cb.checked = false;
      }
    }
    syncMediaGridBulkUI();
    const liveStatus = document.getElementById('rg-media-live-status');
    if (liveStatus) {
      liveStatus.textContent = active
        ? 'Bulk select mode enabled. Click thumbnails to select media items.'
        : 'Exited bulk select mode.';
    }
  }

  document.addEventListener('click', (ev) => {
    const bulkToggle = ev.target?.closest?.('[data-rg-media-bulk-toggle]');
    if (bulkToggle) {
      ev.preventDefault();
      setMediaGridBulkMode(true);
      document.querySelector('[data-rg-media-bulk-cancel]')?.focus();
      return;
    }
    const bulkCancel = ev.target?.closest?.('[data-rg-media-bulk-cancel]');
    if (bulkCancel) {
      ev.preventDefault();
      setMediaGridBulkMode(false);
      document.querySelector('[data-rg-media-bulk-toggle]')?.focus();
      return;
    }

    // Intercept grid tile clicks while in Bulk Select mode (including Shift+Click range selection)
    const gridWrap = document.querySelector('[data-rg-media-grid].is-bulk-selecting');
    if (gridWrap) {
      const tile = ev.target?.closest?.('li.attachment');
      if (tile && gridWrap.contains(tile)) {
        const tiles = Array.from(gridWrap.querySelectorAll('li.attachment'));
        const idx = tiles.indexOf(tile);
        const cb = tile.querySelector('.rg-media-grid-check');
        if (cb) {
          if (ev.target !== cb) {
            ev.preventDefault();
            cb.checked = !cb.checked;
          }
          if (ev.shiftKey && lastClickedMediaGridIndex >= 0 && lastClickedMediaGridIndex !== idx) {
            const [lo, hi] = idx > lastClickedMediaGridIndex ? [lastClickedMediaGridIndex, idx] : [idx, lastClickedMediaGridIndex];
            for (let i = lo; i <= hi; i++) {
              const peerCb = tiles[i]?.querySelector('.rg-media-grid-check');
              if (peerCb) peerCb.checked = cb.checked;
            }
          }
          lastClickedMediaGridIndex = idx;
          syncMediaGridBulkUI();
          return;
        }
      }
    }

    // Populate #rg-media-attach-modal hidden media_id before opening
    const attachBtn = ev.target?.closest?.('[data-rg-attach-media-id]');
    if (attachBtn) {
      const mediaID = attachBtn.dataset.rgAttachMediaId || '';
      const mediaTitle = attachBtn.dataset.rgAttachMediaTitle || mediaID;
      const idInp = document.getElementById('rg-attach-media-id-input');
      const lblEl = document.getElementById('rg-attach-media-label');
      if (idInp) idInp.value = mediaID;
      if (lblEl) lblEl.textContent = `Choose a post or page to attach "${mediaTitle}" to:`;
      const dlg = document.getElementById('rg-media-attach-modal');
      if (dlg && !dlg.open && typeof dlg.showModal === 'function') {
        dlg.showModal();
      }
    }
  });

  document.addEventListener('change', (ev) => {
    // Quick Edit Visibility -> conditional Password input reveal
    const qeVis = ev.target?.closest?.('select[data-rg-qe-visibility]');
    if (qeVis) {
      const col = qeVis.closest('fieldset, .inline-edit-col');
      const pwWrap = col?.querySelector('[data-rg-qe-password-wrap]');
      if (pwWrap) pwWrap.hidden = qeVis.value !== 'password';
      return;
    }
    // Users Delete Confirmation: choosing a user in #reassign_user auto-selects "Attribute all content to:"
    const reassignSel = ev.target?.closest?.('select[data-rg-reassign-select]');
    if (reassignSel) {
      const reassignRadio = document.getElementById('delete_option1');
      if (reassignRadio) reassignRadio.checked = true;
      return;
    }
    if (ev.target?.classList?.contains('rg-media-grid-check')) {
      syncMediaGridBulkUI();
    }
  });

  document.addEventListener('focusin', (ev) => {
    if (ev.target?.matches?.('select[data-rg-reassign-select]')) {
      const reassignRadio = document.getElementById('delete_option1');
      if (reassignRadio) reassignRadio.checked = true;
    }
  });

  document.addEventListener('keydown', (ev) => {
    // Attachment Details modal ArrowLeft / ArrowRight navigation
    const attModal = document.getElementById('rg-attachment-modal');
    if (attModal && attModal.open && !ev.altKey && !ev.ctrlKey && !ev.metaKey) {
      const tag = document.activeElement?.tagName || '';
      if (tag !== 'INPUT' && tag !== 'TEXTAREA' && tag !== 'SELECT') {
        if (ev.key === 'ArrowLeft') {
          const prevLink = attModal.querySelector('a[data-rg-att-prev]');
          if (prevLink?.href) {
            ev.preventDefault();
            navigateAdminSDSPA(prevLink.href);
            return;
          }
        } else if (ev.key === 'ArrowRight') {
          const nextLink = attModal.querySelector('a[data-rg-att-next]');
          if (nextLink?.href) {
            ev.preventDefault();
            navigateAdminSDSPA(nextLink.href);
            return;
          }
        }
      }
    }

    if (ev.key === 'Escape') {
      // Close open Quick Edit row on Escape
      const openQE = document.querySelector('tr.inline-edit-row:not([hidden])');
      if (openQE && openQE.contains(document.activeElement)) {
        ev.preventDefault();
        const rowId = openQE.id;
        openQE.hidden = true;
        const parentId = openQE.dataset.parentRow;
        if (parentId) {
          const parentRow = document.getElementById(parentId);
          if (parentRow) parentRow.hidden = false;
          parentRow?.querySelector(`[data-rg-quick-edit-toggle="${rowId}"]`)?.focus();
        }
        return;
      }
      // Close open Bulk Edit panel on Escape
      const openBulk = document.querySelector('#rg-bulk-edit-panel:not([hidden])');
      if (openBulk && openBulk.contains(document.activeElement)) {
        ev.preventDefault();
        openBulk.hidden = true;
        document.getElementById('bulk-action-selector-top')?.focus();
        return;
      }
      // Exit Media Grid Bulk Select mode on Escape
      const bulkGrid = document.querySelector('[data-rg-media-grid].is-bulk-selecting');
      if (bulkGrid) {
        ev.preventDefault();
        setMediaGridBulkMode(false);
        document.querySelector('[data-rg-media-bulk-toggle]')?.focus();
      }
    }
  });

  // V16 Dual-Persona Live Customizer Preview Frame Sync & Admin Mode Switcher (strict CSP: zero inline styles)
  if (document.body?.dataset.rgPreviewFrame === 'true') {
    window.addEventListener('message', (ev) => {
      if (ev.origin !== window.location.origin || !ev.data || typeof ev.data !== 'object') return;
      const msg = ev.data;
      if (msg.type === 'rg-cust-bind') {
        const key = String(msg.key || '');
        if (key === 'show-tagline') {
          const tagEl = document.querySelector('[data-rg-cust-target="tagline"]');
          if (tagEl) tagEl.hidden = !msg.checked;
        } else {
          const targetEl = document.querySelector(`[data-rg-cust-target="${CSS.escape(key)}"]`);
          if (targetEl) targetEl.textContent = String(msg.value || '');
        }
      } else if (msg.type === 'rg-cust-scheme') {
        const scheme = String(msg.scheme || 'system');
        const meta = document.querySelector('meta[name="color-scheme"]');
        if (meta) {
          meta.setAttribute('content', scheme === 'dark' ? 'dark' : scheme === 'light' ? 'light' : 'light dark');
        }
        if (scheme === 'dark' || scheme === 'light') {
          document.documentElement.dataset.rgTheme = scheme;
          document.documentElement.dataset.rawTheme = scheme;
        }
      } else if (msg.type === 'rg-cust-refresh-css') {
        const link = document.getElementById('rg-theme-preview-stylesheet');
        if (link && link.href) {
          const u = new URL(link.href, window.location.origin);
          u.searchParams.set('_hmr', String(Date.now()));
          link.href = u.pathname + u.search;
        }
      }
    });
  } else {
    let custDraftTimer = null;
    document.addEventListener('click', (ev) => {
      const schemeBtn = ev.target.closest?.('[data-rg-cust-scheme]');
      if (!schemeBtn) return;
      const scheme = schemeBtn.dataset.rgCustScheme || 'system';
      const group = schemeBtn.closest('[role="group"]');
      if (group) {
        for (const btn of group.querySelectorAll('[data-rg-cust-scheme]')) {
          btn.setAttribute('aria-pressed', String(btn === schemeBtn));
        }
      }
      const iframe = document.getElementById('rg-customize-preview-iframe');
      if (iframe) {
        iframe.contentWindow?.postMessage({ type: 'rg-cust-scheme', scheme }, window.location.origin);
        const base = iframe.dataset.rgPreviewBase;
        if (base) {
          const u = new URL(base, window.location.origin);
          if (scheme === 'light' || scheme === 'dark') {
            u.searchParams.set('color_scheme', scheme);
          } else {
            u.searchParams.delete('color_scheme');
          }
          iframe.src = u.pathname + u.search;
        }
      }
    });

    document.addEventListener('input', (ev) => {
      const el = ev.target;
      if (!el) return;
      if (el.matches?.('[data-rg-admin-mode-select]')) {
        const mode = el.value || 'light';
        document.documentElement.dataset.rgAdminMode = mode;
        document.body.dataset.rgAdminMode = mode;
        const meta = document.querySelector('meta[name="color-scheme"]');
        if (meta) {
          meta.setAttribute('content', mode === 'dark' ? 'dark' : mode === 'system' ? 'light dark' : 'light');
        }
        return;
      }
      const custForm = el.closest?.('#customize-controls-form');
      if (!custForm) return;
      const iframe = document.getElementById('rg-customize-preview-iframe');
      if (el.dataset?.rgCustBind && iframe?.contentWindow) {
        iframe.contentWindow.postMessage({
          type: 'rg-cust-bind',
          key: el.dataset.rgCustBind,
          value: el.value,
          checked: Boolean(el.checked),
        }, window.location.origin);
      }
      if (el.name && (el.name.endsWith('_color') || el.name === 'additional_css')) {
        clearTimeout(custDraftTimer);
        custDraftTimer = setTimeout(async () => {
          try {
            const fd = new FormData(custForm);
            fd.set('_intent', 'save_draft');
            const res = await fetch(custForm.action, { method: 'POST', body: fd, credentials: 'same-origin' });
            if (res.ok && iframe?.contentWindow) {
              iframe.contentWindow.postMessage({ type: 'rg-cust-refresh-css' }, window.location.origin);
            }
          } catch (_) {
            // Non-blocking draft preview sync
          }
        }, 220);
      }
    });
  }

  // ==========================================================================
  // V18: Revisions Slider, Reading Static-Page Auto-Select & :has() Fallback
  // ==========================================================================
  function parseRevisionStops(slider) {
    const root = slider.closest('[data-rg-revisions-stops]');
    if (!root) return [];
    try {
      const parsed = JSON.parse(root.dataset.rgRevisionsStops || '[]');
      return Array.isArray(parsed) ? parsed : [];
    } catch {
      return [];
    }
  }

  document.addEventListener('input', (ev) => {
    const revSlider = ev.target?.closest?.('input[data-rg-revision-slider]');
    if (!revSlider) return;
    const stops = parseRevisionStops(revSlider);
    const idx = Number(revSlider.value || 0);
    const stop = stops[idx];
    if (!stop) return;
    revSlider.setAttribute('aria-valuetext', `Revision v${stop.revision} by ${stop.author} (${stop.date})`);
    const readout = document.getElementById('rg-revision-slider-readout');
    if (readout) {
      readout.textContent = `Revision v${stop.revision} by ${stop.author} (${stop.date})`;
    }
  });

  document.addEventListener('change', (ev) => {
    const revSlider = ev.target?.closest?.('input[data-rg-revision-slider]');
    if (revSlider) {
      const stops = parseRevisionStops(revSlider);
      const stop = stops[Number(revSlider.value || 0)];
      if (stop?.href) {
        navigateAdminSDSPA(stop.href);
      }
      return;
    }
    const compareTwoCb = ev.target?.closest?.('input[data-rg-rev-compare-two]');
    if (compareTwoCb && compareTwoCb.dataset.rgRevCompareTwo) {
      navigateAdminSDSPA(compareTwoCb.dataset.rgRevCompareTwo);
      return;
    }
    const staticPageSel = ev.target?.closest?.('select[data-rg-static-page-select]');
    if (staticPageSel && staticPageSel.value) {
      const pageRadio = document.getElementById('show_on_front_page');
      if (pageRadio) pageRadio.checked = true;
    }
  });

  // Fallback for .form-table tr:has(:user-invalid) where :has() is unsupported
  if (typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && !CSS.supports('selector(:has(a))')) {
    const syncFormRowError = (target) => {
      const row = target?.closest?.('.form-table tr');
      if (!row) return;
      const hasErr = Boolean(row.querySelector(':user-invalid'));
      row.classList.toggle('has-error-fallback', hasErr);
    };
    document.addEventListener('blur', (ev) => syncFormRowError(ev.target), true);
    document.addEventListener('input', (ev) => syncFormRowError(ev.target));
    document.addEventListener('invalid', (ev) => syncFormRowError(ev.target), true);
  }

  // ==========================================================================
  // V19: General Settings Site Icon Picker + Live Timezone/Date/Time Previews
  // ==========================================================================
  function formatSampleWithGoOrWPTokens(fmt, tzName) {
    const rawFmt = String(fmt || '').trim();
    if (!rawFmt) return '';
    const now = new Date();
    let tz = String(tzName || 'UTC').trim();
    if (/^UTC[+-]/i.test(tz)) {
      tz = 'UTC';
    }
    let year = now.getUTCFullYear();
    let monthIdx = now.getUTCMonth();
    let day = now.getUTCDate();
    let hour24 = now.getUTCHours();
    let minute = now.getUTCMinutes();
    let second = now.getUTCSeconds();

    try {
      if (typeof Temporal !== 'undefined' && Temporal.Now && typeof Temporal.Now.zonedDateTimeISO === 'function') {
        const zdt = Temporal.Now.zonedDateTimeISO(tz);
        year = zdt.year;
        monthIdx = zdt.month - 1;
        day = zdt.day;
        hour24 = zdt.hour;
        minute = zdt.minute;
        second = zdt.second;
      } else {
        const parts = new Intl.DateTimeFormat('en-US', {
          timeZone: tz,
          year: 'numeric',
          month: 'numeric',
          day: 'numeric',
          hour: 'numeric',
          minute: 'numeric',
          second: 'numeric',
          hourCycle: 'h23',
        }).formatToParts(now);
        for (const p of parts) {
          if (p.type === 'year') year = Number(p.value);
          else if (p.type === 'month') monthIdx = Number(p.value) - 1;
          else if (p.type === 'day') day = Number(p.value);
          else if (p.type === 'hour') hour24 = Number(p.value) % 24;
          else if (p.type === 'minute') minute = Number(p.value);
          else if (p.type === 'second') second = Number(p.value);
        }
      }
    } catch {
      // Invalid or manual offset zone falls back to UTC parts cleanly
    }

    const monthsLong = [
      'January', 'February', 'March', 'April', 'May', 'June',
      'July', 'August', 'September', 'October', 'November', 'December',
    ];
    const monthsShort = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
    const pad2 = (n) => String(n).padStart(2, '0');
    const hour12 = hour24 % 12 === 0 ? 12 : hour24 % 12;
    const ampmLower = hour24 >= 12 ? 'pm' : 'am';
    const ampmUpper = hour24 >= 12 ? 'PM' : 'AM';

    if (/(2006|January|Jan|15|04|05|PM|pm)/.test(rawFmt)) {
      return rawFmt
        .replace(/January/g, monthsLong[monthIdx] || 'January')
        .replace(/Jan/g, monthsShort[monthIdx] || 'Jan')
        .replace(/2006/g, String(year))
        .replace(/06/g, String(year).slice(-2))
        .replace(/01/g, pad2(monthIdx + 1))
        .replace(/02/g, pad2(day))
        .replace(/\b2\b/g, String(day))
        .replace(/15/g, pad2(hour24))
        .replace(/03/g, pad2(hour12))
        .replace(/\b3\b/g, String(hour12))
        .replace(/04/g, pad2(minute))
        .replace(/05/g, pad2(second))
        .replace(/PM/g, ampmUpper)
        .replace(/pm/g, ampmLower);
    }

    let out = '';
    for (let i = 0; i < rawFmt.length; i += 1) {
      const ch = rawFmt[i];
      if (ch === '\\' && i + 1 < rawFmt.length) {
        out += rawFmt[i + 1];
        i += 1;
        continue;
      }
      if (ch === 'Y') out += String(year);
      else if (ch === 'y') out += String(year).slice(-2);
      else if (ch === 'F') out += monthsLong[monthIdx] || 'January';
      else if (ch === 'M') out += monthsShort[monthIdx] || 'Jan';
      else if (ch === 'm') out += pad2(monthIdx + 1);
      else if (ch === 'n') out += String(monthIdx + 1);
      else if (ch === 'd') out += pad2(day);
      else if (ch === 'j') out += String(day);
      else if (ch === 'H' || ch === 'G') out += pad2(hour24);
      else if (ch === 'h') out += pad2(hour12);
      else if (ch === 'g') out += String(hour12);
      else if (ch === 'i') out += pad2(minute);
      else if (ch === 's') out += pad2(second);
      else if (ch === 'a') out += ampmLower;
      else if (ch === 'A') out += ampmUpper;
      else out += ch;
    }
    return out;
  }

  function refreshGeneralSettingsLivePreviews() {
    const form = document.getElementById('rg-general-settings-form');
    if (!form) return;
    const tzSel = document.getElementById('timezone_string');
    const tz = tzSel?.value || 'UTC';

    const localTimeCode = document.querySelector('#rg-local-time code');
    if (localTimeCode && !/^UTC[+-]/i.test(tz)) {
      try {
        if (typeof Temporal !== 'undefined' && Temporal.Now && typeof Temporal.Now.zonedDateTimeISO === 'function') {
          const zdt = Temporal.Now.zonedDateTimeISO(tz);
          localTimeCode.textContent = zdt.toLocaleString('sv-SE', {
            year: 'numeric',
            month: '2-digit',
            day: '2-digit',
            hour: '2-digit',
            minute: '2-digit',
            second: '2-digit',
          });
        } else {
          localTimeCode.textContent = formatSampleWithGoOrWPTokens('2006-01-02 15:04:05', tz);
        }
      } catch {
        // Keep server-rendered preview if unsupported
      }
    }

    const checkedDateRadio = form.querySelector('input[name="date_format"]:checked');
    const customDateInput = document.getElementById('date_format_custom');
    const activeDateFmt =
      checkedDateRadio?.value === '__custom__' ? customDateInput?.value || '' : checkedDateRadio?.value || '';
    const datePreview = document.getElementById('rg-date-format-preview');
    if (datePreview && activeDateFmt) {
      datePreview.textContent = formatSampleWithGoOrWPTokens(activeDateFmt, tz);
    }

    const checkedTimeRadio = form.querySelector('input[name="time_format"]:checked');
    const customTimeInput = document.getElementById('time_format_custom');
    const activeTimeFmt =
      checkedTimeRadio?.value === '__custom__' ? customTimeInput?.value || '' : checkedTimeRadio?.value || '';
    const timePreview = document.getElementById('rg-time-format-preview');
    if (timePreview && activeTimeFmt) {
      timePreview.textContent = formatSampleWithGoOrWPTokens(activeTimeFmt, tz);
    }
  }

  document.addEventListener('click', (ev) => {
    const pickBtn = ev.target?.closest?.('[data-rg-pick-site-icon]');
    if (pickBtn) {
      const mediaID = pickBtn.dataset.rgPickSiteIcon || '';
      const mediaURL = pickBtn.dataset.rgPickSiteIconUrl || '';
      const mediaAlt = pickBtn.dataset.rgPickSiteIconAlt || 'Site Icon preview';
      const hiddenInp = document.getElementById('site_icon_media_id');
      const previewWrap = document.getElementById('site-icon-preview');
      const favImg = document.getElementById('rg-site-icon-favicon-img');
      const appImg = document.getElementById('rg-site-icon-app-img');
      const chooseBtn = document.getElementById('choose-from-library-button');
      const removeBtn = document.getElementById('js-remove-site-icon');
      if (hiddenInp) hiddenInp.value = mediaID;
      if (favImg) {
        favImg.src = mediaURL;
        favImg.alt = mediaAlt;
      }
      if (appImg) appImg.src = mediaURL;
      if (previewWrap) previewWrap.hidden = false;
      if (chooseBtn) chooseBtn.textContent = 'Change Site Icon';
      if (removeBtn) removeBtn.hidden = false;
      const modal = document.getElementById('rg-site-icon-modal');
      if (modal && typeof modal.close === 'function' && modal.open) {
        modal.close();
      }
      return;
    }

    const clearBtn = ev.target?.closest?.('[data-rg-clear-site-icon]');
    if (clearBtn) {
      const hiddenInp = document.getElementById('site_icon_media_id');
      const previewWrap = document.getElementById('site-icon-preview');
      const chooseBtn = document.getElementById('choose-from-library-button');
      if (hiddenInp) hiddenInp.value = '';
      if (previewWrap) previewWrap.hidden = true;
      if (chooseBtn) chooseBtn.textContent = 'Choose a Site Icon';
      clearBtn.hidden = true;
    }
  });

  document.addEventListener('input', (ev) => {
    const t = ev.target;
    if (!t) return;
    if (t.id === 'date_format_custom') {
      const customRadio = document.getElementById('date_format_custom_radio');
      if (customRadio) customRadio.checked = true;
      refreshGeneralSettingsLivePreviews();
    } else if (t.id === 'time_format_custom') {
      const customRadio = document.getElementById('time_format_custom_radio');
      if (customRadio) customRadio.checked = true;
      refreshGeneralSettingsLivePreviews();
    } else if (t.id === 'blogname') {
      const tabLbl = document.querySelector('.rg-site-icon-tab-label');
      if (tabLbl) tabLbl.textContent = t.value || 'RawGo';
    }
  });

  document.addEventListener('change', (ev) => {
    const t = ev.target;
    if (!t) return;
    if (
      t.id === 'timezone_string' ||
      t.matches?.('input[data-rg-date-format-radio], input[data-rg-time-format-radio]')
    ) {
      if (t.matches?.('input[data-rg-date-format-radio]') && t.value !== '__custom__') {
        const customDateInput = document.getElementById('date_format_custom');
        if (customDateInput) customDateInput.value = t.value;
      }
      if (t.matches?.('input[data-rg-time-format-radio]') && t.value !== '__custom__') {
        const customTimeInput = document.getElementById('time_format_custom');
        if (customTimeInput) customTimeInput.value = t.value;
      }
      refreshGeneralSettingsLivePreviews();
    }
  });

  // ==========================================================================
  // V20: Editor Permalink Slug Box, Classic Visibility, Widgets & User-New PW
  // ==========================================================================
  function slugifyClientToken(raw) {
    return String(raw || '')
      .toLowerCase()
      .trim()
      .replace(/[^a-z0-9]+/g, '-')
      .replace(/^-+|-+$/g, '');
  }

  function syncEditorSlugValue(nextSlug) {
    const clean = slugifyClientToken(nextSlug);
    const disp = document.getElementById('editable-post-name');
    if (disp && clean) disp.textContent = clean;
    const inlineInp = document.getElementById('rg-inline-slug-input');
    if (inlineInp && clean) inlineInp.value = clean;
    for (const field of document.querySelectorAll('input[name="slug"]')) {
      field.value = clean;
      field.dataset.rgManualSlug = '1';
    }
  }

  function evaluateClientPasswordStrength(pw, username, email) {
    const str = String(pw || '');
    if (!str) return { slug: 'empty', label: '', isWeak: false };
    let classes = 0;
    if (/[a-z]/.test(str)) classes += 1;
    if (/[A-Z]/.test(str)) classes += 1;
    if (/[0-9]/.test(str)) classes += 1;
    if (/[^a-zA-Z0-9]/.test(str)) classes += 1;
    const uniqueCount = new Set(Array.from(str)).size;
    const low = str.toLowerCase();
    const uLow = String(username || '').trim().toLowerCase();
    const eLocal = String(email || '').trim().toLowerCase().split('@')[0] || '';
    const penalized =
      (uLow.length >= 3 && low.includes(uLow)) || (eLocal.length >= 3 && low.includes(eLocal));

    if (str.length < 8 || uniqueCount < 4) {
      return { slug: 'very-weak', label: 'Very weak', isWeak: true };
    }
    if (penalized || str.length < 10 || classes < 2) {
      return { slug: 'weak', label: 'Weak', isWeak: true };
    }
    if (str.length < 14 || classes < 3) {
      return { slug: 'medium', label: 'Medium', isWeak: false };
    }
    return { slug: 'strong', label: 'Strong', isWeak: false };
  }

  function generateClientRandomPassword(len = 20) {
    const alphabet = 'abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789!@#$%^&*()-_=+';
    const bytes = new Uint8Array(len);
    if (typeof crypto !== 'undefined' && typeof crypto.getRandomValues === 'function') {
      crypto.getRandomValues(bytes);
    } else {
      for (let i = 0; i < len; i += 1) bytes[i] = Math.floor(Math.random() * 256);
    }
    let out = '';
    for (let i = 0; i < len; i += 1) {
      out += alphabet[bytes[i] % alphabet.length];
    }
    return out;
  }

  function refreshUserPasswordMeter() {
    const pwInput = document.getElementById('user_pass');
    const meter = document.getElementById('pass-strength-result');
    if (!pwInput || !meter) return;
    const uVal = document.getElementById('user_login')?.value || '';
    const eVal = document.getElementById('email')?.value || '';
    const res = evaluateClientPasswordStrength(pwInput.value, uVal, eVal);
    if (res.slug === 'empty') {
      meter.hidden = true;
      meter.dataset.strength = 'empty';
      meter.textContent = '';
    } else {
      meter.hidden = false;
      meter.dataset.strength = res.slug;
      meter.textContent = res.label;
    }
    const weakRow = document.getElementById('rg-pw-weak-row');
    const weakCb = document.getElementById('pw_weak');
    if (weakRow) {
      weakRow.hidden = !res.isWeak;
    }
    if (weakCb) {
      weakCb.required = Boolean(res.isWeak && pwInput.value.length > 0);
    }
  }

  function refreshClassicVisibilityDisplay() {
    const disp = document.getElementById('post-visibility-display');
    if (!disp) return;
    const checkedVis = document.querySelector('input[data-rg-classic-vis]:checked');
    const vis = checkedVis?.value || 'public';
    const pwSpan = document.getElementById('password-span');
    const stickySpan = document.getElementById('sticky-span');
    const stickyCb = document.getElementById('sticky');
    if (pwSpan) pwSpan.hidden = vis !== 'password';
    if (stickySpan) stickySpan.hidden = vis !== 'public';
    if (vis === 'private') disp.textContent = 'Private';
    else if (vis === 'password') disp.textContent = 'Password protected';
    else if (stickyCb?.checked) disp.textContent = 'Public, Sticky';
    else disp.textContent = 'Public';
  }

  document.addEventListener('click', (ev) => {
    const editSlugBtn = ev.target?.closest?.('[data-rg-slug-edit-btn]');
    if (editSlugBtn) {
      const editor = document.getElementById('rg-inline-slug-editor');
      const btnWrap = document.getElementById('edit-slug-buttons');
      const inp = document.getElementById('rg-inline-slug-input');
      const disp = document.getElementById('editable-post-name');
      if (editor && inp) {
        inp.value = disp?.textContent || inp.value;
        editor.hidden = false;
        editSlugBtn.setAttribute('aria-expanded', 'true');
        if (btnWrap) btnWrap.hidden = true;
        inp.focus();
        inp.select?.();
      }
      return;
    }

    const okSlugBtn = ev.target?.closest?.('[data-rg-slug-ok-btn]');
    if (okSlugBtn) {
      const editor = document.getElementById('rg-inline-slug-editor');
      const btnWrap = document.getElementById('edit-slug-buttons');
      const editBtn = document.querySelector('[data-rg-slug-edit-btn]');
      const inp = document.getElementById('rg-inline-slug-input');
      if (inp && inp.value.trim()) {
        syncEditorSlugValue(inp.value);
      }
      if (editor) editor.hidden = true;
      if (btnWrap) btnWrap.hidden = false;
      if (editBtn) {
        editBtn.setAttribute('aria-expanded', 'false');
        editBtn.focus();
      }
      return;
    }

    const cancelSlugBtn = ev.target?.closest?.('[data-rg-slug-cancel-btn]');
    if (cancelSlugBtn) {
      const editor = document.getElementById('rg-inline-slug-editor');
      const btnWrap = document.getElementById('edit-slug-buttons');
      const editBtn = document.querySelector('[data-rg-slug-edit-btn]');
      if (editor) editor.hidden = true;
      if (btnWrap) btnWrap.hidden = false;
      if (editBtn) {
        editBtn.setAttribute('aria-expanded', 'false');
        editBtn.focus();
      }
      return;
    }

    const expandAllWdg = ev.target?.closest?.('[data-rg-widgets-expand-all]');
    if (expandAllWdg) {
      for (const d of document.querySelectorAll('[data-rg-widget-area-details]')) d.open = true;
      return;
    }
    const collapseAllWdg = ev.target?.closest?.('[data-rg-widgets-collapse-all]');
    if (collapseAllWdg) {
      for (const d of document.querySelectorAll('[data-rg-widget-area-details]')) d.open = false;
      return;
    }

    const genPwBtn = ev.target?.closest?.('[data-rg-generate-pw]');
    if (genPwBtn) {
      const targetID = genPwBtn.dataset.rgGeneratePw || 'user_pass';
      const pwInp = document.getElementById(targetID);
      if (pwInp) {
        pwInp.value = generateClientRandomPassword(20);
        pwInp.type = 'text';
        const toggleBtn = document.querySelector(`[data-rg-toggle-pw="${CSS.escape(targetID)}"]`);
        if (toggleBtn) {
          toggleBtn.setAttribute('aria-pressed', 'true');
          toggleBtn.textContent = 'Hide';
        }
        refreshUserPasswordMeter();
        pwInp.focus();
      }
      return;
    }

    const togglePwBtn = ev.target?.closest?.('[data-rg-toggle-pw]');
    if (togglePwBtn) {
      const targetID = togglePwBtn.dataset.rgTogglePw || 'user_pass';
      const pwInp = document.getElementById(targetID);
      if (pwInp) {
        const showPlain = pwInp.type === 'password';
        pwInp.type = showPlain ? 'text' : 'password';
        togglePwBtn.setAttribute('aria-pressed', String(showPlain));
        togglePwBtn.textContent = showPlain ? 'Hide' : 'Show';
      }
    }
  });

  document.addEventListener('keydown', (ev) => {
    if (ev.target?.id === 'rg-inline-slug-input' && !ev.isComposing) {
      if (ev.key === 'Enter') {
        ev.preventDefault();
        document.querySelector('[data-rg-slug-ok-btn]')?.click();
      } else if (ev.key === 'Escape') {
        ev.preventDefault();
        document.querySelector('[data-rg-slug-cancel-btn]')?.click();
      }
    }
  });

  document.addEventListener('input', (ev) => {
    const t = ev.target;
    if (!t) return;
    if (t.id === 'user_pass' || t.id === 'user_login' || t.id === 'email') {
      refreshUserPasswordMeter();
    } else if ((t.id === 'cms-title' || t.id === 'title') && document.getElementById('editable-post-name')) {
      const slugField = document.querySelector('input[name="slug"]');
      if (slugField && !slugField.value && slugField.dataset.rgManualSlug !== '1') {
        const preview = slugifyClientToken(t.value);
        if (preview) {
          const disp = document.getElementById('editable-post-name');
          if (disp) disp.textContent = preview;
        }
      }
    } else if (t.matches?.('input[data-rg-slug-field]')) {
      t.dataset.rgManualSlug = '1';
      const disp = document.getElementById('editable-post-name');
      if (disp && t.value.trim()) disp.textContent = slugifyClientToken(t.value);
    }
  });

  document.addEventListener('change', (ev) => {
    const t = ev.target;
    if (!t) return;
    if (t.matches?.('input[data-rg-classic-vis]') || t.id === 'sticky') {
      refreshClassicVisibilityDisplay();
    } else if (t.id === 'post_status') {
      const stDisp = document.getElementById('post-status-display');
      if (stDisp) stDisp.textContent = t.value;
    }
  });

  // ==========================================================================
  // V21: Media -> Add New Multi-File Dropzone Queue & Copy Attachment URL
  // ==========================================================================
  async function uploadMediaNewFileList(form, fileList) {
    const files = Array.from(fileList || []).filter(Boolean);
    if (files.length === 0 || typeof window.fetch !== 'function') return;
    const queueEl = document.getElementById('media-items');
    if (!queueEl) return;
    const initEndpoint = form.dataset.rgUploadInit || `${prefix}/api/media/uploads`;
    const csrfVal = form.querySelector('input[name="_csrf"]')?.value || pageCSRF || '';
    const headersBase = { Accept: 'application/json' };
    if (csrfVal) headersBase['X-CSRF-Token'] = csrfVal;
    const CHUNK_BYTES = 256 * 1024;

    for (const file of files) {
      const row = document.createElement('div');
      row.className = 'media-item rg-media-new-row';
      const titleWrap = document.createElement('div');
      titleWrap.className = 'filename new';
      const strong = document.createElement('strong');
      strong.textContent = file.name;
      titleWrap.appendChild(strong);
      const prog = document.createElement('progress');
      prog.className = 'rg-upload-progress';
      prog.max = 100;
      prog.value = 0;
      prog.setAttribute('aria-label', `Upload progress for ${file.name}`);
      const actionsWrap = document.createElement('div');
      actionsWrap.className = 'rg-media-new-item-actions';
      actionsWrap.appendChild(prog);
      row.append(titleWrap, actionsWrap);
      queueEl.prepend(row);

      try {
        const initResp = await fetch(initEndpoint, {
          method: 'POST',
          headers: { ...headersBase, 'Content-Type': 'application/json' },
          credentials: 'same-origin',
          body: JSON.stringify({ filename: file.name, total_bytes: file.size }),
        });
        const initData = await initResp.json();
        if (!initResp.ok || !initData.session?.id) {
          throw new Error(initData.detail || 'Upload session failed');
        }
        const sid = initData.session.id;
        let offset = 0;
        while (offset < file.size) {
          const end = Math.min(file.size, offset + CHUNK_BYTES);
          const chunkResp = await fetch(`${initEndpoint}/${encodeURIComponent(sid)}/chunk?offset=${offset}`, {
            method: 'PATCH',
            headers: { ...headersBase, 'Content-Type': 'application/octet-stream' },
            credentials: 'same-origin',
            body: file.slice(offset, end),
          });
          if (!chunkResp.ok) throw new Error(`HTTP ${chunkResp.status}`);
          const chunkData = await chunkResp.json();
          offset = Number(chunkData.session?.received_bytes || end);
          prog.value = file.size > 0 ? Math.round((offset / file.size) * 100) : 100;
        }
        const doneResp = await fetch(`${initEndpoint}/${encodeURIComponent(sid)}/complete`, {
          method: 'POST',
          headers: headersBase,
          credentials: 'same-origin',
        });
        const doneData = await doneResp.json();
        if (!doneResp.ok || !doneData.item?.id) {
          throw new Error('Finalize failed');
        }
        const item = doneData.item;
        actionsWrap.textContent = '';
        if (String(item.mime_type || '').startsWith('image/') && item.url) {
          const thumb = document.createElement('img');
          thumb.className = 'pinkynail';
          thumb.src = item.url;
          thumb.alt = item.filename || '';
          thumb.width = 48;
          thumb.height = 48;
          row.prepend(thumb);
        }
        const copyWrap = document.createElement('span');
        copyWrap.className = 'rg-copy-wrap';
        const copyBtn = document.createElement('button');
        copyBtn.type = 'button';
        copyBtn.className = 'button button-small copy-attachment-url';
        copyBtn.dataset.rgCopyUrl = item.url || '';
        copyBtn.textContent = 'Copy URL to clipboard';
        const tip = document.createElement('span');
        tip.className = 'rg-copy-tip';
        tip.setAttribute('role', 'status');
        copyWrap.append(copyBtn, tip);

        const editLink = document.createElement('a');
        editLink.className = 'edit-attachment button button-small';
        editLink.href = `${prefix}/media?item=${encodeURIComponent(item.id)}`;
        editLink.textContent = 'Edit';
        actionsWrap.append(copyWrap, editLink);
      } catch {
        actionsWrap.textContent = 'Upload failed — try Browser Uploader.';
      }
    }
  }

  document.addEventListener('click', async (ev) => {
    const copyUrlBtn = ev.target?.closest?.('[data-rg-copy-url]');
    if (!copyUrlBtn) return;
    const rawURL = copyUrlBtn.dataset.rgCopyUrl || '';
    if (!rawURL) return;
    const absURL = rawURL.startsWith('http') ? rawURL : `${window.location.origin}${rawURL}`;
    try {
      await navigator.clipboard?.writeText(absURL);
      const tip = copyUrlBtn.parentElement?.querySelector('.rg-copy-tip');
      if (tip) {
        clearTimeout(copyFeedbackTimers.get(copyUrlBtn));
        tip.textContent = 'Copied!';
        copyFeedbackTimers.set(
          copyUrlBtn,
          setTimeout(() => {
            tip.textContent = '';
          }, 2000),
        );
      }
    } catch {
      // Clipboard API unavailable in insecure context
    }
  });

  document.addEventListener('change', (ev) => {
    const inp = ev.target;
    if (inp?.id === 'plupload-browse-button') {
      const form = inp.closest('[data-rg-media-new-uploader]');
      if (form && inp.files?.length) {
        uploadMediaNewFileList(form, inp.files);
      }
    }
  });

  document.addEventListener('dragover', (ev) => {
    const dz = ev.target?.closest?.('[data-rg-dropzone]');
    if (!dz) return;
    ev.preventDefault();
    dz.classList.add('is-dragover');
  });
  document.addEventListener('dragleave', (ev) => {
    const dz = ev.target?.closest?.('[data-rg-dropzone]');
    if (!dz) return;
    if (!dz.contains(ev.relatedTarget)) dz.classList.remove('is-dragover');
  });
  document.addEventListener('drop', (ev) => {
    const dz = ev.target?.closest?.('[data-rg-dropzone]');
    if (!dz) return;
    ev.preventDefault();
    dz.classList.remove('is-dragover');
    const form = dz.closest('[data-rg-media-new-uploader]');
    if (form && ev.dataTransfer?.files?.length) {
      uploadMediaNewFileList(form, ev.dataTransfer.files);
    }
  });

  // Exclusive <details name="..."> fallback for browsers lacking HTMLDetailsElement.prototype.name
  if (typeof HTMLDetailsElement !== 'undefined' && !Object.hasOwn(HTMLDetailsElement.prototype, 'name')) {
    document.addEventListener('toggle', (ev) => {
      const details = ev.target;
      if (!(details instanceof HTMLDetailsElement) || !details.open || !details.hasAttribute('name')) return;
      const groupName = details.getAttribute('name');
      for (const other of document.querySelectorAll('details[name]')) {
        if (other !== details && other.getAttribute('name') === groupName) {
          other.open = false;
        }
      }
    }, { capture: true });
  }

    // Sync Customizer <input type="color" data-rg-color-sync="..."> <-> hex text inputs
  document.addEventListener('input', (ev) => {
    const picker = ev.target?.closest?.('input[type="color"][data-rg-color-sync]');
    if (picker) {
      const targetId = picker.getAttribute('data-rg-color-sync');
      const textInput = targetId ? document.getElementById(targetId) : null;
      if (textInput) {
        textInput.value = picker.value;
      }
      return;
    }
    const textField = ev.target;
    if (textField?.id && /^#[0-9a-fA-F]{6}$/.test(textField.value.trim())) {
      const linkedPicker = document.querySelector(`input[type="color"][data-rg-color-sync="${textField.id}"]`);
      if (linkedPicker) {
        linkedPicker.value = textField.value.trim().toLowerCase();
      }
    }
  });

  // Zero-dependency progressive enhancement for `<input type="checkbox" switch>` when native `.switch` is absent
  const enhanceSwitchInputs = (root = document) => {
    if (typeof HTMLInputElement === 'undefined' || 'switch' in HTMLInputElement.prototype) return;
    for (const sw of root.querySelectorAll?.('input[type="checkbox"][switch]') || []) {
      if (!sw.hasAttribute('role')) {
        sw.setAttribute('role', 'switch');
      }
      sw.setAttribute('aria-checked', String(Boolean(sw.checked)));
    }
  };
  enhanceSwitchInputs(document);
  document.addEventListener('change', (ev) => {
    const sw = ev.target;
    if (sw instanceof HTMLInputElement && sw.type === 'checkbox' && sw.hasAttribute('switch') && sw.getAttribute('role') === 'switch') {
      sw.setAttribute('aria-checked', String(Boolean(sw.checked)));
    }
  });
  document.addEventListener('sdspa:load', () => enhanceSwitchInputs(document));

  // Copy target text (`[data-rg-copy-target="element-id"]`) for Synced Block shortcodes & Recovery Mode links
  document.addEventListener('click', async (ev) => {
    const copyBtn = ev.target?.closest?.('[data-rg-copy-target]');
    if (!copyBtn) return;
    const targetId = copyBtn.getAttribute('data-rg-copy-target');
    const targetEl = targetId ? document.getElementById(targetId) : null;
    const text = targetEl?.textContent?.trim() || '';
    if (!text) return;
    try {
      await navigator.clipboard?.writeText(text);
      showAdminToast('Copied to clipboard.');
    } catch {
      // Clipboard API unavailable in insecure context
    }
  });

  // Clear custom validity & aria-invalid on active typing (`input`), and auto-fill untouched Font Family slug
  document.addEventListener('input', (ev) => {
    const el = ev.target;
    if (el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement || el instanceof HTMLSelectElement) {
      el.setCustomValidity?.('');
      if (el.getAttribute('aria-invalid') === 'true') {
        el.removeAttribute('aria-invalid');
      }
    }
    if (el instanceof HTMLInputElement && el.id === 'ff-name') {
      const slugInput = document.getElementById('ff-slug');
      if (slugInput instanceof HTMLInputElement && slugInput.dataset.userEdited !== '1') {
        slugInput.value = el.value
          .toLowerCase()
          .replace(/[^a-z0-9]+/g, '-')
          .replace(/^-+|-+$/g, '');
      }
    }
    if (el instanceof HTMLInputElement && el.id === 'ff-slug') {
      el.dataset.userEdited = el.value.trim() ? '1' : '0';
    }
  });

  // V29: DataViews Toolbar (layout/density toggles, focusgroup roving-tabindex fallback) & Sortable Tables
  const dvSortCollator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });
  function sortDataViewTableBy(button) {
    const th = button.closest('th');
    const table = button.closest('table');
    if (!th || !table || !table.tHead || !table.tBodies[0]) return;
    const tbody = table.tBodies[0];
    const direction = th.getAttribute('aria-sort') === 'ascending' ? 'descending' : 'ascending';
    for (const header of table.tHead.rows[0].cells) {
      header.removeAttribute('aria-sort');
    }
    th.setAttribute('aria-sort', direction);
    const factor = direction === 'ascending' ? 1 : -1;
    const colIdx = th.cellIndex;
    const isNum = th.dataset.type === 'number';
    const keyed = Array.from(tbody.rows).map((row) => {
      const cell = row.cells[colIdx];
      const raw = cell ? (cell.dataset.value ?? cell.textContent.trim()) : '';
      return { row, raw };
    });
    keyed.sort((a, b) => (
      factor * (isNum ? (Number(a.raw) || 0) - (Number(b.raw) || 0) : dvSortCollator.compare(a.raw, b.raw))
    ));
    for (const entry of keyed) {
      if (typeof tbody.moveBefore === 'function') {
        tbody.moveBefore(entry.row, null);
      } else {
        tbody.appendChild(entry.row);
      }
    }
    const liveStatus = document.getElementById('rg-dv-live-status');
    if (liveStatus) {
      liveStatus.textContent = `Sorted by ${button.textContent.trim()}, ${direction}, ${keyed.length} rows`;
    }
  }

  function wireV29DataViewsAndToolbars(root = document) {
    for (const table of root.querySelectorAll('table.rg-dv-table')) {
      if (table.dataset.rgSortWired === '1') continue;
      table.dataset.rgSortWired = '1';
      table.addEventListener('command', (ev) => {
        if (ev.command === '--sort' && ev.source instanceof HTMLButtonElement) {
          sortDataViewTableBy(ev.source);
        }
      });
      if (!('commandForElement' in HTMLButtonElement.prototype) && table.tHead) {
        for (const btn of table.tHead.querySelectorAll('button[command="--sort"]')) {
          btn.addEventListener('click', () => sortDataViewTableBy(btn));
        }
      }
    }
    if (!('focusGroup' in HTMLElement.prototype)) {
      for (const bar of root.querySelectorAll('[role="toolbar"][focusgroup]')) {
        if (bar.dataset.rgFocusgroupWired === '1') continue;
        bar.dataset.rgFocusgroupWired = '1';
        const items = Array.from(bar.querySelectorAll('button'));
        items.forEach((b, i) => { b.tabIndex = i === 0 ? 0 : -1; });
        bar.addEventListener('focusin', (ev) => {
          if (items.includes(ev.target)) {
            items.forEach((b) => { b.tabIndex = b === ev.target ? 0 : -1; });
          }
        });
        bar.addEventListener('keydown', (ev) => {
          const curIdx = items.indexOf(document.activeElement);
          if (curIdx < 0 || items.length === 0) return;
          const vertical = bar.getAttribute('aria-orientation') === 'vertical';
          const rtl = getComputedStyle(bar).direction === 'rtl';
          const steps = vertical
            ? { ArrowDown: 1, ArrowUp: -1 }
            : { ArrowRight: rtl ? -1 : 1, ArrowLeft: rtl ? 1 : -1 };
          let nextIdx = -1;
          if (ev.key in steps) {
            nextIdx = (curIdx + steps[ev.key] + items.length) % items.length;
          } else if (ev.key === 'Home') {
            nextIdx = 0;
          } else if (ev.key === 'End') {
            nextIdx = items.length - 1;
          }
          if (nextIdx >= 0) {
            ev.preventDefault();
            items[nextIdx].focus();
          }
        });
      }
    }
  }

  document.addEventListener('click', (ev) => {
    const btn = ev.target instanceof Element ? ev.target.closest('[data-rg-dv-layout], [data-rg-dv-density]') : null;
    if (!(btn instanceof HTMLButtonElement)) return;
    const stage = document.getElementById('rg-dataviews-stage');
    if (!stage) return;
    const group = btn.closest('[role="group"]');
    if (group) {
      for (const peer of group.querySelectorAll('button[aria-pressed]')) {
        peer.setAttribute('aria-pressed', peer === btn ? 'true' : 'false');
      }
    }
    const liveStatus = document.getElementById('rg-dv-live-status');
    if (btn.dataset.rgDvLayout) {
      stage.dataset.layout = btn.dataset.rgDvLayout;
      if (liveStatus) liveStatus.textContent = `Layout switched to ${btn.dataset.rgDvLayout}`;
    } else if (btn.dataset.rgDvDensity) {
      const den = btn.dataset.rgDvDensity;
      stage.dataset.density = den;
      stage.classList.remove('rg-dv-density-compact', 'rg-dv-density-comfortable', 'rg-dv-density-spacious');
      stage.classList.add(`rg-dv-density-${den}`);
      if (liveStatus) liveStatus.textContent = `Density switched to ${den}`;
    }
  });

  wireV29DataViewsAndToolbars(document);
  document.addEventListener('rg:sdspa-navigated', () => wireV29DataViewsAndToolbars(document));

  // V30: Switch ARIA role fallback (`switch`) & synchronized `:user-invalid` <-> `aria-invalid` / `data-error` bridge (`accessible-error-announcement`)
  const v30ErrorFlagged = new WeakSet();
  const v30ErrorAnnounced = new WeakSet();
  let v30AnnounceTimer;

  function linkFieldErrorID(el, shown) {
    const errorId = el.dataset ? el.dataset.error : '';
    if (!errorId) return;
    const ids = (el.getAttribute('aria-describedby') || '').split(/\s+/).filter((id) => id && id !== errorId);
    if (shown) ids.push(errorId);
    if (ids.length > 0) {
      el.setAttribute('aria-describedby', ids.join(' '));
    } else {
      el.removeAttribute('aria-describedby');
    }
  }

  function syncV30FieldAriaInvalid(el, announce = false) {
    if (!(el instanceof HTMLElement) || !el.matches('input, select, textarea')) return;
    if (!el.dataset.error) return;
    let isInvalid = false;
    if (typeof CSS !== 'undefined' && CSS.supports && CSS.supports('selector(:user-invalid)')) {
      isInvalid = el.matches(':user-invalid');
    } else if ('validity' in el && el.validity) {
      isInvalid = !el.validity.valid && el.dataset.rgDirty === '1';
      el.classList.toggle('user-invalid-fallback', isInvalid);
    }
    if (isInvalid) {
      if (announce && !v30ErrorAnnounced.has(el)) {
        const errNode = document.getElementById(el.dataset.error);
        const announcer = document.getElementById('rg-v30-error-announcer');
        if (errNode && announcer) {
          clearTimeout(v30AnnounceTimer);
          announcer.textContent = '';
          v30AnnounceTimer = setTimeout(() => {
            announcer.textContent = (errNode.textContent || '').trim();
          }, 400);
        }
        v30ErrorAnnounced.add(el);
      }
      el.setAttribute('aria-invalid', 'true');
      linkFieldErrorID(el, true);
      v30ErrorFlagged.add(el);
    } else if (v30ErrorFlagged.has(el) || el.getAttribute('aria-invalid') !== 'true') {
      el.setAttribute('aria-invalid', 'false');
      linkFieldErrorID(el, false);
      v30ErrorFlagged.delete(el);
      v30ErrorAnnounced.delete(el);
    }
  }

  function wireV30SwitchesAndValidation(root = document) {
    if (typeof HTMLInputElement !== 'undefined' && !('switch' in HTMLInputElement.prototype)) {
      for (const sw of root.querySelectorAll('input[type="checkbox"][switch]')) {
        if (!sw.hasAttribute('role')) {
          sw.setAttribute('role', 'switch');
        }
      }
    }
    for (const fld of root.querySelectorAll('[data-error]')) {
      syncV30FieldAriaInvalid(fld, false);
    }
  }

  document.addEventListener('blur', (ev) => {
    if (ev.target instanceof HTMLElement && ev.target.dataset && ev.target.dataset.error) {
      ev.target.dataset.rgDirty = '1';
      syncV30FieldAriaInvalid(ev.target, true);
    }
  }, true);
  document.addEventListener('change', (ev) => {
    if (ev.target instanceof HTMLElement && ev.target.dataset && ev.target.dataset.error) {
      ev.target.dataset.rgDirty = '1';
      syncV30FieldAriaInvalid(ev.target, true);
    }
  }, true);
  document.addEventListener('input', (ev) => {
    if (ev.target instanceof HTMLElement && ev.target.dataset && ev.target.dataset.error) {
      syncV30FieldAriaInvalid(ev.target, false);
    }
  });
  document.addEventListener('invalid', (ev) => {
    if (ev.target instanceof HTMLElement && ev.target.dataset && ev.target.dataset.error) {
      ev.target.dataset.rgDirty = '1';
      v30ErrorAnnounced.add(ev.target);
      syncV30FieldAriaInvalid(ev.target, false);
    }
  }, true);

  wireV30SwitchesAndValidation(document);
  document.addEventListener('rg:sdspa-navigated', () => wireV30SwitchesAndValidation(document));

  // V33 WebAuthn Passkeys Controller (Login Conditional UI + Profile Registration/Signal API)
  function isValidUnpaddedBase64URL(val) {
    return typeof val === 'string' && val.length > 0 && val.length % 4 !== 1 && /^[A-Za-z0-9_-]+$/.test(val);
  }
  function b64urlToUint8(str) {
    const pad = str.length % 4 === 0 ? '' : '='.repeat(4 - (str.length % 4));
    const bin = atob(str.replace(/-/g, '+').replace(/_/g, '/') + pad);
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i += 1) out[i] = bin.charCodeAt(i);
    return out;
  }
  function bufToB64url(buf) {
    const bytes = new Uint8Array(buf);
    let bin = '';
    for (let i = 0; i < bytes.length; i += 1) bin += String.fromCharCode(bytes[i]);
    return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
  }
  function parseCreationOpts(jsonOpts) {
    if (typeof PublicKeyCredential !== 'undefined' && PublicKeyCredential.parseCreationOptionsFromJSON) {
      return PublicKeyCredential.parseCreationOptionsFromJSON(jsonOpts);
    }
    return {
      ...jsonOpts,
      challenge: b64urlToUint8(jsonOpts.challenge),
      user: { ...jsonOpts.user, id: b64urlToUint8(jsonOpts.user.id) },
      excludeCredentials: (jsonOpts.excludeCredentials || []).map((c) => ({ ...c, id: b64urlToUint8(c.id) })),
    };
  }
  function parseRequestOpts(jsonOpts) {
    if (typeof PublicKeyCredential !== 'undefined' && PublicKeyCredential.parseRequestOptionsFromJSON) {
      return PublicKeyCredential.parseRequestOptionsFromJSON(jsonOpts);
    }
    return {
      ...jsonOpts,
      challenge: b64urlToUint8(jsonOpts.challenge),
      allowCredentials: (jsonOpts.allowCredentials || []).map((c) => ({ ...c, id: b64urlToUint8(c.id) })),
    };
  }
  function serializeCredentialJSON(cred) {
    if (cred && typeof cred.toJSON === 'function') return cred.toJSON();
    const r = cred.response;
    if (r.attestationObject) {
      return {
        id: cred.id,
        rawId: bufToB64url(cred.rawId),
        type: cred.type,
        response: {
          clientDataJSON: bufToB64url(r.clientDataJSON),
          attestationObject: bufToB64url(r.attestationObject),
          transports: typeof r.getTransports === 'function' ? r.getTransports() : [],
        },
      };
    }
    return {
      id: cred.id,
      rawId: bufToB64url(cred.rawId),
      type: cred.type,
      response: {
        clientDataJSON: bufToB64url(r.clientDataJSON),
        authenticatorData: bufToB64url(r.authenticatorData),
        signature: bufToB64url(r.signature),
        userHandle: r.userHandle ? bufToB64url(r.userHandle) : '',
      },
    };
  }

  async function detectPasskeyCapabilities() {
    if (typeof window === 'undefined' || !window.PublicKeyCredential) {
      return { conditionalGet: false, passkeyPlatformAuthenticator: false };
    }
    if (typeof PublicKeyCredential.getClientCapabilities === 'function') {
      try {
        const caps = await PublicKeyCredential.getClientCapabilities();
        return {
          conditionalGet: Boolean(caps.conditionalGet),
          passkeyPlatformAuthenticator: Boolean(caps.passkeyPlatformAuthenticator),
        };
      } catch {
        return { conditionalGet: false, passkeyPlatformAuthenticator: false };
      }
    }
    let conditionalGet = false;
    let passkeyPlatformAuthenticator = false;
    try {
      if (PublicKeyCredential.isConditionalMediationAvailable) {
        conditionalGet = await PublicKeyCredential.isConditionalMediationAvailable();
      }
      if (PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable) {
        passkeyPlatformAuthenticator = await PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable();
      }
    } catch {
      // Ignore feature-detection errors
    }
    return { conditionalGet, passkeyPlatformAuthenticator };
  }

  async function syncSignalAcceptedCredentials(rpId, userId, credIds) {
    if (typeof window === 'undefined' || !window.PublicKeyCredential || !PublicKeyCredential.signalAllAcceptedCredentials) return;
    if (!rpId || !isValidUnpaddedBase64URL(userId) || !credIds.every(isValidUnpaddedBase64URL)) {
      console.warn('SignalAllAcceptedCredentials skipped: server rpId and unpadded Base64URL IDs required.');
      return;
    }
    try {
      await PublicKeyCredential.signalAllAcceptedCredentials({
        rpId,
        userId,
        allAcceptedCredentialIds: credIds,
      });
    } catch (e) {
      console.warn('SignalAllAcceptedCredentials sync warning:', e);
    }
  }

  let passkeyConditionalAbort = null;

  async function wireV33PasskeysUI() {
    const caps = await detectPasskeyCapabilities();

    // 1. Login form (`/admin/login`): Conditional UI + explicit button trigger
    const loginForm = document.getElementById('loginform');
    const loginBtn = document.getElementById('rg-login-passkey-btn');
    const loginStatus = document.getElementById('rg-login-passkey-status');
    if (loginForm && loginBtn && typeof window.PublicKeyCredential !== 'undefined') {
      const adminPfx = loginForm.getAttribute('data-rg-login-prefix') || '/admin';
      const csrfIn = loginForm.querySelector('input[name="_csrf"]');
      const redirIn = loginForm.querySelector('input[name="redirect_to"]');
      const remIn = loginForm.querySelector('input[name="rememberme"]');
      const userIn = document.getElementById('user_login');
      const csrfTok = csrfIn ? csrfIn.value : '';
      loginBtn.hidden = false;

      const verifyLoginAssertion = async (publicKeyOpts, serverRpId, ticket, cred) => {
        const encoded = serializeCredentialJSON(cred);
        try {
          const vRes = await fetch(`${adminPfx}/login/passkey/verify`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrfTok },
            body: JSON.stringify({
              ...encoded,
              ceremony_ticket: ticket,
              rememberme: Boolean(remIn && remIn.checked),
              redirect_to: redirIn ? redirIn.value : adminPfx,
            }),
          });
          if (!vRes.ok) {
            if (vRes.status === 404 && PublicKeyCredential.signalUnknownCredential && serverRpId && isValidUnpaddedBase64URL(encoded.id)) {
              try {
                await PublicKeyCredential.signalUnknownCredential({ rpId: serverRpId, credentialId: encoded.id });
              } catch (sigErr) {
                console.warn('signalUnknownCredential warning:', sigErr);
              }
            }
            if (loginStatus) loginStatus.textContent = 'Passkey verification failed. Try another passkey or enter your password.';
            return;
          }
          const data = await vRes.json();
          window.location.assign(data.redirect_to || adminPfx);
        } catch {
          if (loginStatus) loginStatus.textContent = 'Network error while verifying passkey.';
        }
      };

      const startConditionalGet = async () => {
        if (!caps.conditionalGet) return;
        passkeyConditionalAbort = new AbortController();
        try {
          const optRes = await fetch(`${adminPfx}/login/passkey/options`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrfTok },
            body: JSON.stringify({}),
          });
          if (!optRes.ok) return;
          const { publicKey: rawOpts, ceremony_ticket: ticket } = await optRes.json();
          const publicKey = parseRequestOpts(rawOpts);
          const cred = await navigator.credentials.get({
            publicKey,
            mediation: 'conditional',
            signal: passkeyConditionalAbort.signal,
          });
          if (cred) await verifyLoginAssertion(publicKey, rawOpts.rpId, ticket, cred);
        } catch (err) {
          if (err && (err.name === 'NotAllowedError' || err.name === 'AbortError')) return;
        }
      };

      if (!loginBtn.dataset.rgBound) {
        loginBtn.dataset.rgBound = '1';
        loginBtn.addEventListener('click', async () => {
          if (passkeyConditionalAbort) {
            passkeyConditionalAbort.abort();
            passkeyConditionalAbort = null;
          }
          passkeyConditionalAbort = new AbortController();
          let rawOpts = null;
          let ticket = '';
          try {
            const optRes = await fetch(`${adminPfx}/login/passkey/options`, {
              method: 'POST',
              headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrfTok },
              body: JSON.stringify({ username: userIn ? userIn.value : '' }),
            });
            if (!optRes.ok) return;
            const parsed = await optRes.json();
            rawOpts = parsed.publicKey;
            ticket = parsed.ceremony_ticket;
          } catch {
            return;
          }
          const publicKey = parseRequestOpts(rawOpts);
          let cred = null;
          try {
            cred = await navigator.credentials.get({ publicKey, signal: passkeyConditionalAbort.signal });
          } catch (err) {
            if (err && (err.name === 'NotAllowedError' || err.name === 'AbortError')) {
              startConditionalGet();
              return;
            }
            return;
          }
          if (cred) await verifyLoginAssertion(publicKey, rawOpts.rpId, ticket, cred);
        });
        startConditionalGet();
      }
    }

    // 2. Profile Passkey Management (`/admin/profile#passkeys-section`)
    const pkRoot = document.querySelector('[data-rg-passkeys-root="1"]');
    if (pkRoot) {
      const rpId = pkRoot.getAttribute('data-rg-passkey-rpid') || '';
      const userId = pkRoot.getAttribute('data-rg-passkey-userid') || '';
      const rawAccepted = pkRoot.getAttribute('data-rg-accepted-creds') || '';
      const acceptedIds = rawAccepted ? rawAccepted.split(',').filter(Boolean) : [];
      const createBtn = document.getElementById('rg-create-passkey-btn');
      const statusEl = document.getElementById('rg-passkey-status');
      const nickIn = document.getElementById('rg-passkey-nickname');

      if (!caps.passkeyPlatformAuthenticator && createBtn) {
        createBtn.hidden = true;
      }
      if (!pkRoot.dataset.rgSynced) {
        pkRoot.dataset.rgSynced = '1';
        syncSignalAcceptedCredentials(rpId, userId, acceptedIds);
      }

      if (createBtn && !createBtn.dataset.rgBound) {
        createBtn.dataset.rgBound = '1';
        createBtn.addEventListener('click', async () => {
          const pfx = document.body.getAttribute('data-admin-prefix') || '/admin';
          const csrf = document.body.getAttribute('data-rg-csrf') || '';
          let rawOpts = null;
          let ticket = '';
          try {
            const oRes = await fetch(`${pfx}/api/profile/passkeys/register-options`, {
              method: 'POST',
              headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
              body: JSON.stringify({ promotion: false }),
            });
            if (!oRes.ok) return;
            const payload = await oRes.json();
            rawOpts = payload.publicKey;
            ticket = payload.ceremony_ticket;
          } catch {
            return;
          }
          const publicKey = parseCreationOpts(rawOpts);
          let cred = null;
          try {
            cred = await navigator.credentials.create({ publicKey });
          } catch (err) {
            if (err && err.name === 'InvalidStateError' && statusEl) {
              statusEl.textContent = 'A passkey is already registered on this device/account.';
            }
            return;
          }
          if (!cred) return;
          const encoded = serializeCredentialJSON(cred);
          const serverRpId = rawOpts && rawOpts.rp ? rawOpts.rp.id : rpId;
          try {
            const vRes = await fetch(`${pfx}/api/profile/passkeys/register-verify`, {
              method: 'POST',
              headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
              body: JSON.stringify({
                ...encoded,
                ceremony_ticket: ticket,
                nickname: nickIn ? nickIn.value : '',
              }),
            });
            if (!vRes.ok) {
              if (PublicKeyCredential.signalUnknownCredential && serverRpId && isValidUnpaddedBase64URL(encoded.id)) {
                try {
                  await PublicKeyCredential.signalUnknownCredential({ rpId: serverRpId, credentialId: encoded.id });
                } catch (sigErr) {
                  console.warn('signalUnknownCredential warning:', sigErr);
                }
              }
              if (statusEl) statusEl.textContent = 'Server could not verify passkey registration.';
              return;
            }
            window.location.reload();
          } catch {
            if (PublicKeyCredential.signalUnknownCredential && serverRpId && isValidUnpaddedBase64URL(encoded.id)) {
              try {
                await PublicKeyCredential.signalUnknownCredential({ rpId: serverRpId, credentialId: encoded.id });
              } catch (sigErr) {
                console.warn('signalUnknownCredential warning:', sigErr);
              }
            }
          }
        });
      }
    }
  }

  wireV33PasskeysUI();
  document.addEventListener('rg:sdspa-navigated', () => wireV33PasskeysUI());

  // V35 Controls: `slider` aria-valuetext/output sync & `ime-safe-enter-submit` on live probe textarea
  function wireV35AdminControls() {
    document.querySelectorAll('input[type="range"][data-v35-slider]').forEach((slider) => {
      if (slider.getAttribute('data-v35-bound') === '1') return;
      slider.setAttribute('data-v35-bound', '1');
      const row = slider.closest('.rg-v35-slider-row');
      const out = row ? row.querySelector('[data-v35-slider-output]') : null;
      const sync = () => {
        const maxVal = slider.max || '100';
        if (out) out.textContent = `${slider.value} / ${maxVal}`;
        slider.setAttribute('aria-valuetext', `${slider.value} out of ${maxVal}`);
      };
      sync();
      slider.addEventListener('input', sync);
    });

    document.querySelectorAll('textarea[data-v35-enter-submit]').forEach((ta) => {
      if (ta.getAttribute('data-v35-bound') === '1') return;
      ta.setAttribute('data-v35-bound', '1');
      const form = ta.form || ta.closest('form');
      ta.addEventListener('keydown', (event) => {
        if (event.key === 'Enter' && !event.shiftKey) {
          event.preventDefault();
          if (event.isComposing || event.keyCode === 229) {
            return;
          }
          if (form && typeof form.requestSubmit === 'function') {
            form.requestSubmit();
          }
        }
      });
    });
  }

  wireV35AdminControls();
  document.addEventListener('rg:sdspa-navigated', () => wireV35AdminControls());

  // V36 `child-state-based-styling` & `card` fallback for older engines lacking `selector(:has(*))`
  function wireV36HasFallbacks() {
    if (typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && CSS.supports('selector(:has(*))')) {
      return;
    }
    document.querySelectorAll('.rg-v36-gate-toggle').forEach((toggle) => {
      if (toggle.getAttribute('data-v36-bound') === '1') return;
      toggle.setAttribute('data-v36-bound', '1');
      const card = toggle.closest('.rg-v36-gate-card');
      if (!card) return;
      toggle.addEventListener('change', (e) => {
        card.classList.toggle('is-active', Boolean(e.target.checked));
      });
    });
    document.querySelectorAll('.rg-v36-choice-card > input[type="radio"]').forEach((radio) => {
      if (radio.getAttribute('data-v36-bound') === '1') return;
      radio.setAttribute('data-v36-bound', '1');
      radio.addEventListener('change', () => {
        const form = radio.form || document;
        form.querySelectorAll('.rg-v36-choice-card').forEach((lbl) => {
          const inp = lbl.querySelector('input[type="radio"]');
          lbl.classList.toggle('is-selected', Boolean(inp && inp.checked));
        });
      });
    });
  }

  wireV36HasFallbacks();
  document.addEventListener('rg:sdspa-navigated', () => wireV36HasFallbacks());

  // V37 `validate-input-after-interaction`: sync `aria-invalid` + dynamic `aria-describedby` (`data-error`)
  // only while invalid, polite live-region announcements, and WeakMap fallback when `:user-invalid` is absent.
  const v37DirtyState = new WeakMap();
  const v37Flagged = new WeakSet();
  const v37Announced = new WeakSet();
  let v37Announcer = null;
  let v37AnnounceTimer = null;
  let v37AnnouncedField = null;

  function ensureV37Announcer() {
    if (v37Announcer || typeof document === 'undefined' || !document.body) return v37Announcer;
    v37Announcer = document.createElement('div');
    v37Announcer.setAttribute('aria-live', 'polite');
    v37Announcer.className = 'screen-reader-text';
    document.body.appendChild(v37Announcer);
    return v37Announcer;
  }

  function linkV37Error(el, shown) {
    const errorId = el && el.dataset ? el.dataset.error : '';
    if (!errorId) return;
    const ids = (el.getAttribute('aria-describedby') || '').split(/\s+/).filter((id) => id && id !== errorId);
    if (shown) ids.push(errorId);
    if (ids.length) el.setAttribute('aria-describedby', ids.join(' '));
    else el.removeAttribute('aria-describedby');
  }

  function announceV37Error(el) {
    const errorId = el && el.dataset ? el.dataset.error : '';
    const errNode = errorId ? document.getElementById(errorId) : null;
    const live = ensureV37Announcer();
    if (!errNode || !live) return;
    const labelTxt = el.labels && el.labels[0] ? `${el.labels[0].textContent.trim()}: ` : '';
    clearTimeout(v37AnnounceTimer);
    live.textContent = '';
    v37AnnouncedField = el;
    v37AnnounceTimer = setTimeout(() => {
      live.textContent = labelTxt + errNode.textContent.replace(/\s+/g, ' ').trim();
    }, 450);
  }

  function syncV37FieldAria(el, announce = false) {
    if (!el || typeof el.matches !== 'function' || !el.matches('.rg-v37-form input, .rg-v37-form select, .rg-v37-form textarea')) {
      return;
    }
    const supportsUserInvalid = typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && CSS.supports('selector(:user-invalid)');
    let invalid = false;
    if (supportsUserInvalid) {
      invalid = el.matches(':user-invalid');
    } else {
      const st = v37DirtyState.get(el);
      if (st && st.hasInteracted && st.hasBlurred && el.validity) {
        invalid = !el.validity.valid;
        el.classList.toggle('user-invalid-fallback', invalid);
        el.classList.toggle('user-valid-fallback', !invalid);
      }
    }
    if (invalid) {
      if (announce && !v37Announced.has(el)) {
        announceV37Error(el);
        v37Announced.add(el);
      }
      el.setAttribute('aria-invalid', 'true');
      linkV37Error(el, true);
      v37Flagged.add(el);
    } else if (v37Flagged.has(el) || el.getAttribute('aria-invalid') !== 'true') {
      el.setAttribute('aria-invalid', 'false');
      linkV37Error(el, false);
      v37Flagged.delete(el);
      v37Announced.delete(el);
      if (v37AnnouncedField === el && v37Announcer) {
        clearTimeout(v37AnnounceTimer);
        v37Announcer.textContent = '';
      }
    }
  }

  function wireV37ValidationSync() {
    document.querySelectorAll('.rg-v37-form input, .rg-v37-form select, .rg-v37-form textarea').forEach((el) => {
      syncV37FieldAria(el, false);
    });
  }

  document.addEventListener('blur', (e) => {
    if (e.target && e.target.closest && e.target.closest('.rg-v37-form')) {
      const st = v37DirtyState.get(e.target) || { hasInteracted: false, hasBlurred: false };
      st.hasBlurred = true;
      v37DirtyState.set(e.target, st);
      syncV37FieldAria(e.target, true);
    }
  }, true);

  document.addEventListener('input', (e) => {
    if (e.target && e.target.closest && e.target.closest('.rg-v37-form')) {
      const st = v37DirtyState.get(e.target) || { hasInteracted: false, hasBlurred: false };
      st.hasInteracted = true;
      v37DirtyState.set(e.target, st);
      syncV37FieldAria(e.target, false);
    }
  });

  document.addEventListener('invalid', (e) => {
    if (e.target && e.target.closest && e.target.closest('.rg-v37-form')) {
      v37DirtyState.set(e.target, { hasInteracted: true, hasBlurred: true });
      v37Announced.add(e.target);
      syncV37FieldAria(e.target, false);
    }
  }, true);

  wireV37ValidationSync();
  document.addEventListener('rg:sdspa-navigated', () => wireV37ValidationSync());

  // V38 `single-line-overflow`: ResizeObserver `.truncated` class fallback (`scrollWidth > clientWidth`)
  // so engines without scroll-driven animations / container style queries still reveal truncated labels.
  let v38TruncObserver = null;
  function wireV38SingleLineOverflow() {
    if (typeof ResizeObserver === 'undefined') return;
    if (!v38TruncObserver) {
      v38TruncObserver = new ResizeObserver((entries) => {
        for (const entry of entries) {
          const el = entry.target;
          el.classList.toggle('truncated', el.scrollWidth > el.clientWidth);
        }
      });
    }
    document.querySelectorAll('.rg-v38-trunc-label').forEach((el) => {
      if (el.getAttribute('data-v38-observed') === '1') return;
      el.setAttribute('data-v38-observed', '1');
      el.classList.toggle('truncated', el.scrollWidth > el.clientWidth);
      v38TruncObserver.observe(el);
    });
  }

  wireV38SingleLineOverflow();
  document.addEventListener('rg:sdspa-navigated', () => wireV38SingleLineOverflow());

  // V39 `highlight-text-ranges`: network search-replace dry-run previews register server-computed UTF-16
  // ranges with the CSS Custom Highlight API; engines without it fall back to <mark> wrapping via textContent.
  function parseV39Ranges(raw) {
    const out = [];
    for (const part of String(raw || '').split(',')) {
      const [a, b] = part.split('-').map((n) => Number.parseInt(n, 10));
      if (Number.isInteger(a) && Number.isInteger(b) && a < b) out.push([a, b]);
    }
    return out;
  }

  function wireV39SearchReplaceHighlights() {
    const supportsHighlights = typeof CSS !== 'undefined' && 'highlights' in CSS && typeof Highlight === 'function';
    if (supportsHighlights) {
      // Clear only this screen's highlight names so stale ranges never persist after navigation.
      CSS.highlights.delete('rg-v39-sr-before');
      CSS.highlights.delete('rg-v39-sr-after');
    }
    const snippets = document.querySelectorAll('.rg-v39-sr-snippet[data-rg-sr-ranges]');
    if (!snippets.length) return;
    const beforeRanges = [];
    const afterRanges = [];
    for (const el of snippets) {
      if (el.dataset.rgSrMarked === '1') continue;
      const kind = el.dataset.rgSrKind === 'after' ? 'after' : 'before';
      const spans = parseV39Ranges(el.dataset.rgSrRanges);
      const textNode = el.firstChild;
      if (!spans.length || !textNode || textNode.nodeType !== Node.TEXT_NODE) continue;
      const text = textNode.textContent;
      if (supportsHighlights) {
        for (const [start, end] of spans) {
          if (end > text.length) continue;
          const range = new Range();
          range.setStart(textNode, start);
          range.setEnd(textNode, end);
          (kind === 'after' ? afterRanges : beforeRanges).push(range);
        }
        continue;
      }
      const frag = document.createDocumentFragment();
      let last = 0;
      for (const [start, end] of spans) {
        if (start < last || end > text.length) continue;
        frag.append(text.slice(last, start));
        const mark = document.createElement('mark');
        mark.className = `rg-v39-sr-mark-${kind}`;
        mark.textContent = text.slice(start, end);
        frag.append(mark);
        last = end;
      }
      frag.append(text.slice(last));
      textNode.replaceWith(frag);
      el.dataset.rgSrMarked = '1';
    }
    if (supportsHighlights) {
      if (beforeRanges.length) CSS.highlights.set('rg-v39-sr-before', new Highlight(...beforeRanges));
      if (afterRanges.length) CSS.highlights.set('rg-v39-sr-after', new Highlight(...afterRanges));
    }
  }

  wireV39SearchReplaceHighlights();
  document.addEventListener('rg:sdspa-navigated', () => wireV39SearchReplaceHighlights());

  window.RawGoAdminSDSPA = Object.freeze({
    version: 'admin-v8',
    navigate: (url, opts) => navigateAdminSDSPA(url, opts),
    prefetch: (url) => prefetchAdminURL(url),
    invalidateCache: (urlPrefix) => invalidatePrefetchCache(urlPrefix),
    showToast: (msg) => showAdminToast(msg),
    stats: () => ({ ...clientStats, cachedEntries: prefetchCache.size }),
  });
})();
