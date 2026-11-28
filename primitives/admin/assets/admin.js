// RawGo Admin Progressive Enhancement Runtime (Zero-Dependency Vanilla ESM)
// Drives 1:1 WordPress Core (wp-admin + Block Editor) interactive affordances under strict CSP:
// zero inline styles, zero inline event handlers, 100% class / data-* / aria-* state transitions.

(function initRawGoAdmin() {
  'use strict';

  if (typeof document === 'undefined') return;

  const prefix = document.body?.dataset?.adminPrefix || '/admin';
  const pageCSRF = document.body?.dataset?.rgCsrf || '';
  const liveAnnouncer = document.getElementById('rg-a11y-announcer');

  function announcePolite(msg) {
    if (!liveAnnouncer || !msg) return;
    liveAnnouncer.textContent = '';
    setTimeout(() => {
      liveAnnouncer.textContent = msg;
    }, 60);
  }

  // 1. Native <dialog> Lifecycle: returnValue reset, closedby="any" fallback, and auto-open modals
  const supportsClosedBy =
    typeof HTMLDialogElement !== 'undefined' && 'closedBy' in HTMLDialogElement.prototype;

  for (const dlg of document.querySelectorAll('dialog')) {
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
    if (dlg.dataset.rgAutoOpen === 'true' && typeof dlg.showModal === 'function' && !dlg.open) {
      dlg.showModal();
    }
  }

  for (const btn of document.querySelectorAll('[data-rg-open-drawer]')) {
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
    btn.addEventListener('click', () => {
      const target = document.getElementById(btn.dataset.rgCloseDialog || '');
      if (target && target.open) target.close('cancel');
    });
  }

  // 2. Sign-In Password Visibility Toggle (wp-login.php eye button)
  for (const pwBtn of document.querySelectorAll('[data-rg-toggle-pw]')) {
    pwBtn.addEventListener('click', () => {
      const inp = document.getElementById(pwBtn.dataset.rgTogglePw || '');
      if (!inp) return;
      const show = inp.type === 'password';
      inp.type = show ? 'text' : 'password';
      pwBtn.setAttribute('aria-label', show ? 'Hide password' : 'Show password');
    });
  }

  // 3. Left Sidebar Collapse Menu Toggle (#collapse-button)
  const foldBtn = document.querySelector('[data-rg-toggle-sidebar]');
  if (foldBtn) {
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

  // 4. Screen Options & Contextual Help Hanging Tabs (#screen-meta-links)
  const screenMeta = document.getElementById('screen-meta');
  const screenTabBtns = Array.from(document.querySelectorAll('[data-rg-screen-tab]'));
  if (screenMeta && screenTabBtns.length > 0) {
    for (const btn of screenTabBtns) {
      btn.addEventListener('click', () => {
        const panelId = btn.dataset.rgScreenTab || '';
        const panel = document.getElementById(panelId);
        if (!panel) return;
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
    }
  }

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

  // 6. Media Uploader Toggle (?upload=1 or Add New Media File button)
  const mediaUploader = document.getElementById('rg-media-uploader');
  if (mediaUploader && new URLSearchParams(window.location.search).get('upload') === '1') {
    mediaUploader.hidden = false;
  }
  for (const upBtn of document.querySelectorAll('[data-rg-toggle-uploader]')) {
    upBtn.addEventListener('click', () => {
      const target = document.getElementById(upBtn.dataset.rgToggleUploader || '');
      if (target) target.hidden = !target.hidden;
    });
  }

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
          window.location.assign(link.href);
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

  // 8. List Tables: Select-All Checkboxes, Inline Quick Edit (tr.inline-edit-row), & Bulk Edit
  for (const selectAll of document.querySelectorAll('[data-rg-select-all]')) {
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
    for (const openRow of document.querySelectorAll('tr.inline-edit-row:not([hidden])')) {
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
        row.querySelector('input[name="title"], textarea')?.focus();
      }
    });
  }

  for (const cancelBtn of document.querySelectorAll('[data-rg-quick-edit-cancel]')) {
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

  const bulkActionSelect = document.querySelector('[data-rg-bulk-action-select]');
  if (bulkActionSelect) {
    const panelId = bulkActionSelect.dataset.rgBulkActionSelect || 'rg-bulk-edit-panel';
    const bulkEditPanel = document.getElementById(panelId) || document.querySelector('[data-rg-bulk-edit-panel]');
    if (bulkEditPanel) {
      bulkActionSelect.addEventListener('change', () => {
        bulkEditPanel.hidden = !(bulkActionSelect.value === 'edit' || bulkActionSelect.value === 'bulk_edit');
      });
      document.querySelector('[data-rg-close-bulk-edit]')?.addEventListener('click', () => {
        bulkEditPanel.hidden = true;
        bulkActionSelect.value = '';
      });
    }
  }

  // 9. Copy-to-Clipboard, Visibility Password Reveal & Destructive Confirmations
  for (const copyBtn of document.querySelectorAll('[data-rg-copy-target]')) {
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
  let pendingConfirmTarget = null;

  if (confirmAcceptBtn && confirmDialog) {
    confirmAcceptBtn.addEventListener('click', () => {
      const target = pendingConfirmTarget;
      pendingConfirmTarget = null;
      confirmDialog.close('confirm');
      if (!target) return;
      if (target.tagName === 'A' && target.href) {
        window.location.assign(target.href);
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
      }
    });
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
  });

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
  }, true);
  document.addEventListener('input', (ev) => {
    if (ev.target?.getAttribute?.('aria-invalid') === 'true') syncFieldAria(ev.target, false);
  });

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
    document.addEventListener('click', () => closeAllGbMenus());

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
      if (!['divider', 'list', 'image', 'table', 'button', 'columns'].includes(bType)) {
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

    // Wire Left Inserter tiles & Undo/Redo buttons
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
    setInterval(runAutosave, autosaveIntervalMs);
    editorForm.addEventListener('submit', () => {
      isSubmitting = true;
      isDirty = false;
    });
    document.addEventListener('keydown', (ev) => {
      if ((ev.metaKey || ev.ctrlKey) && ev.key.toLowerCase() === 's') {
        ev.preventDefault();
        editorForm.requestSubmit();
      }
    });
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
          window.location.assign(`${prefix}/media?item=${encodeURIComponent(doneData.item.id)}&flash=${encodeURIComponent(`Uploaded ${doneData.item.filename}`)}`);
        }
      } catch {
        if (progressEl) progressEl.textContent = 'Upload interrupted.';
      }
    });
  }
})();
