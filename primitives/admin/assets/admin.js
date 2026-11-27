// RawGo Admin Progressive Enhancement Runtime (Zero-Dependency Vanilla ESM)
// Server-rendered HTML forms, filters, workflows, and drawers operate natively without JS.
// This module upgrades Command Palette, Mobile Drawer, Sidebar Fold, Quick/Bulk Edit,
// Accessible Dialog Light-Dismiss & Confirmations, Blur Form Validation Announcements,
// WordPress-Familiar Block Studio (12 block types + / slash inserter + Media Modal),
// Debounced Server Autosave + Offline Recovery, Resumable Chunked Uploads, and CRDT Presence.

(function initRawGoAdmin() {
  'use strict';

  if (typeof document === 'undefined') return;

  const prefix = document.body?.dataset?.adminPrefix || '/admin';
  const pageCSRF = document.body?.dataset?.rgCsrf || '';

  // 0. Interactive Workspace Color Theme Toggle (Auto / Light / Dark / Warm)
  const themeBtn = document.querySelector('[data-rg-cycle-theme]');
  const themes = ['', 'light', 'dark', 'warm'];
  let initialTheme = '';
  try {
    initialTheme = globalThis.localStorage?.getItem('rg_admin_theme') || '';
    if (initialTheme) document.documentElement.dataset.rgTheme = initialTheme;
  } catch {
    // Storage optional
  }
  if (themeBtn) {
    themeBtn.textContent = `Theme: ${initialTheme || 'auto'}`;
    themeBtn.addEventListener('click', () => {
      const cur = document.documentElement.dataset.rgTheme || '';
      const next = themes[(themes.indexOf(cur) + 1) % themes.length];
      if (next) {
        document.documentElement.dataset.rgTheme = next;
      } else {
        delete document.documentElement.dataset.rgTheme;
      }
      themeBtn.textContent = `Theme: ${next || 'auto'}`;
      try {
        globalThis.localStorage?.setItem('rg_admin_theme', next);
      } catch {
        // Ignore storage restrictions
      }
    });
  }

  // 1. Native <dialog> Lifecycle: returnValue reset + closedby="any" light-dismiss fallback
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
        downOutside = ev.target === dlg && isOutside(ev);
      });
      dlg.addEventListener('pointerup', (ev) => {
        if (downOutside && ev.target === dlg && isOutside(ev)) {
          dlg.close('dismiss');
        }
        downOutside = false;
      });
    }
  }

  // Mobile Navigation Drawer & generic [data-rg-close-dialog] triggers
  for (const btn of document.querySelectorAll('[data-rg-open-drawer]')) {
    btn.addEventListener('click', () => {
      const target = document.getElementById(btn.dataset.rgOpenDrawer || '');
      if (target && typeof target.showModal === 'function' && !target.open) {
        target.showModal();
      }
    });
  }
  for (const btn of document.querySelectorAll('[data-rg-close-dialog]')) {
    btn.addEventListener('click', () => {
      const target = document.getElementById(btn.dataset.rgCloseDialog || '');
      if (target && target.open) target.close('cancel');
    });
  }

  // Collapsible WordPress Sidebar persisted per user
  const foldBtn = document.querySelector('[data-rg-toggle-sidebar]');
  if (foldBtn) {
    foldBtn.addEventListener('click', async () => {
      const folded = document.body.dataset.rgSidebarFolded === 'true';
      const next = !folded;
      if (next) {
        document.body.dataset.rgSidebarFolded = 'true';
      } else {
        delete document.body.dataset.rgSidebarFolded;
      }
      try {
        const headers = { 'Content-Type': 'application/json', Accept: 'application/json' };
        if (pageCSRF) headers['X-CSRF-Token'] = pageCSRF;
        await fetch(`${prefix}/api/preferences`, {
          method: 'POST',
          headers,
          credentials: 'same-origin',
          body: JSON.stringify({ sidebar_folded: next }),
        });
      } catch {
        // Non-blocking preference save
      }
    });
  }

  // 2. Live Online / Offline Connection Status Indicator
  const connBadge = document.querySelector('[data-rg-conn-indicator]');
  function updateConnBadge() {
    if (!connBadge) return;
    const online = globalThis.navigator ? globalThis.navigator.onLine !== false : true;
    connBadge.textContent = online ? 'Online' : 'Offline — local backup active';
    connBadge.className = online ? 'rg-badge rg-badge-success' : 'rg-badge rg-badge-warning';
  }
  globalThis.addEventListener?.('online', updateConnBadge);
  globalThis.addEventListener?.('offline', updateConnBadge);
  updateConnBadge();

  // 3. Global Command Palette (Cmd/Ctrl + K + ArrowUp/ArrowDown/Enter)
  const paletteDialog = document.getElementById('rg-cmd-palette');
  const openBtn = document.querySelector('[data-rg-open-palette]');
  const closeBtn = document.querySelector('[data-rg-close-palette]');
  const cmdInput = document.getElementById('rg-cmd-input');
  const cmdResults = document.getElementById('rg-cmd-results');
  let activeHitIdx = -1;

  function syncPaletteHighlight() {
    if (!cmdResults) return;
    const items = Array.from(cmdResults.querySelectorAll('.rg-cmd-item'));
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
        empty.className = 'rg-help';
        empty.textContent = 'No matching resources, content, or navigation items.';
        cmdResults.appendChild(empty);
        return;
      }
      hits.forEach((hit, idx) => {
        const li = document.createElement('li');
        li.className = 'rg-cmd-item';
        if (idx === 0) li.setAttribute('aria-selected', 'true');
        const a = document.createElement('a');
        a.href = hit.url || prefix;
        const left = document.createElement('span');
        left.textContent = hit.title || hit.id;
        if (hit.subtitle) {
          const sub = document.createElement('small');
          sub.className = 'rg-help';
          sub.textContent = ` · ${hit.subtitle}`;
          left.appendChild(sub);
        }
        const kindBadge = document.createElement('span');
        kindBadge.className = 'rg-badge';
        kindBadge.textContent = hit.kind || 'item';
        a.append(left, kindBadge);
        li.appendChild(a);
        cmdResults.appendChild(li);
      });
    } catch {
      // Server search form remains available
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

  openBtn?.addEventListener('click', openPalette);
  closeBtn?.addEventListener('click', () => paletteDialog?.close());
  if (cmdInput) {
    let timer = null;
    cmdInput.addEventListener('input', () => {
      clearTimeout(timer);
      timer = setTimeout(() => runPaletteSearch(cmdInput.value), 100);
    });
    cmdInput.addEventListener('keydown', (ev) => {
      if (!cmdResults) return;
      const items = Array.from(cmdResults.querySelectorAll('.rg-cmd-item'));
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

  // 4. Bulk Table Selection Checkboxes, Inline Quick Edit & Bulk Edit Panels
  for (const selectAll of document.querySelectorAll('[data-rg-select-all]')) {
    const formTarget = selectAll.dataset.rgSelectAll;
    const selector =
      formTarget && formTarget !== 'true'
        ? `input[name="ids"][form="${formTarget}"], form#${formTarget} input[name="ids"]`
        : 'input[name="ids"]';
    const rowBoxes = Array.from(document.querySelectorAll(selector));
    selectAll.addEventListener('change', () => {
      for (const box of rowBoxes) box.checked = selectAll.checked;
      selectAll.indeterminate = false;
    });
    for (const box of rowBoxes) {
      box.addEventListener('change', () => {
        const checkedCount = rowBoxes.filter((b) => b.checked).length;
        selectAll.checked = checkedCount > 0 && checkedCount === rowBoxes.length;
        selectAll.indeterminate = checkedCount > 0 && checkedCount < rowBoxes.length;
      });
    }
  }

  for (const toggleBtn of document.querySelectorAll('[data-rg-quick-edit-toggle]')) {
    toggleBtn.addEventListener('click', () => {
      const rowID = toggleBtn.dataset.rgQuickEditToggle || '';
      const row = document.getElementById(rowID);
      if (!row) return;
      const willOpen = row.hidden;
      row.hidden = !willOpen;
      toggleBtn.setAttribute('aria-expanded', String(willOpen));
      if (willOpen) {
        row.querySelector('input[name="title"]')?.focus();
      }
    });
  }
  for (const cancelBtn of document.querySelectorAll('[data-rg-quick-edit-cancel]')) {
    cancelBtn.addEventListener('click', () => {
      const rowID = cancelBtn.dataset.rgQuickEditCancel || '';
      const row = document.getElementById(rowID);
      if (row) row.hidden = true;
    });
  }

  const bulkActionSelect = document.querySelector('[data-rg-bulk-action-select]');
  const bulkEditPanel = document.querySelector('[data-rg-bulk-edit-panel]');
  if (bulkActionSelect && bulkEditPanel) {
    bulkActionSelect.addEventListener('change', () => {
      bulkEditPanel.hidden = bulkActionSelect.value !== 'bulk_edit';
    });
    document.querySelector('[data-rg-close-bulk-edit]')?.addEventListener('click', () => {
      bulkEditPanel.hidden = true;
      bulkActionSelect.value = '';
    });
  }

  // Copy-to-Clipboard helper & Visibility Password field reveal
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

  // 5. Accessible Destructive Confirmation <dialog> (autofocus on Cancel)
  const confirmDialog = document.getElementById('rg-confirm-dialog');
  const confirmMsgEl = document.getElementById('rg-confirm-message');
  document.addEventListener('submit', (ev) => {
    const form = ev.target;
    if (!(form instanceof HTMLFormElement)) return;
    if (form.dataset.rgConfirmed === 'true') {
      delete form.dataset.rgConfirmed;
      return;
    }
    const msg = form.dataset.rgConfirm;
    if (!msg) return;
    if (confirmDialog && typeof confirmDialog.showModal === 'function') {
      ev.preventDefault();
      if (confirmMsgEl) confirmMsgEl.textContent = msg;
      confirmDialog.showModal();
      confirmDialog.addEventListener(
        'close',
        () => {
          if (confirmDialog.returnValue === 'confirm') {
            form.dataset.rgConfirmed = 'true';
            form.requestSubmit();
          }
        },
        { once: true },
      );
      return;
    }
    if (typeof window.confirm === 'function' && !window.confirm(msg)) {
      ev.preventDefault();
    }
  });

  // 6. Blur Form Validation & Live Polite Error Announcements
  const liveAnnouncer = document.getElementById('rg-form-announcer');
  let supportsUserInvalid = false;
  try {
    document.querySelector(':user-invalid');
    supportsUserInvalid = true;
  } catch {
    supportsUserInvalid = false;
  }

  function syncFieldValidity(field, announceOnBlur) {
    if (
      !(
        field instanceof HTMLInputElement ||
        field instanceof HTMLTextAreaElement ||
        field instanceof HTMLSelectElement
      )
    ) {
      return;
    }
    const errID = field.dataset.error;
    if (!errID || typeof field.checkValidity !== 'function') return;
    const errEl = document.getElementById(errID);
    const valid = field.checkValidity();
    const tokens = new Set((field.getAttribute('aria-describedby') || '').split(/\s+/).filter(Boolean));

    if (!valid) {
      field.setAttribute('aria-invalid', 'true');
      if (!supportsUserInvalid) field.classList.add('user-invalid-fallback');
      tokens.add(errID);
      field.setAttribute('aria-describedby', Array.from(tokens).join(' '));
      const msg = field.validationMessage || 'Please check this field.';
      if (errEl) {
        errEl.textContent = msg;
        errEl.hidden = false;
      }
      if (announceOnBlur && liveAnnouncer) {
        const labelTxt = field.labels?.[0]?.textContent?.replace('*', '').trim() || field.name;
        liveAnnouncer.textContent = `${labelTxt}: ${msg}`;
      }
    } else {
      field.setAttribute('aria-invalid', 'false');
      field.classList.remove('user-invalid-fallback');
      tokens.delete(errID);
      if (tokens.size > 0) {
        field.setAttribute('aria-describedby', Array.from(tokens).join(' '));
      } else {
        field.removeAttribute('aria-describedby');
      }
      if (errEl) {
        errEl.textContent = '';
        errEl.hidden = true;
      }
    }
  }

  document.addEventListener(
    'blur',
    (ev) => {
      const t = ev.target;
      if (t?.dataset?.error && t.value !== '') syncFieldValidity(t, true);
    },
    true,
  );
  document.addEventListener('input', (ev) => {
    const t = ev.target;
    if (t?.getAttribute?.('aria-invalid') === 'true') syncFieldValidity(t, false);
  });

  // 7. Collaborative Presence & Live CRDT Operation Broadcaster
  const collabBar = document.querySelector('[data-rg-collab-endpoint]');
  let broadcastCollabOp = () => {};
  if (collabBar) {
    const endpoint = collabBar.dataset.rgCollabEndpoint;
    const csrfToken = collabBar.dataset.rgCsrf || pageCSRF;
    const statusEl = collabBar.querySelector('[data-rg-collab-peers]');

    function renderPeers(peers) {
      if (!statusEl) return;
      const list = Array.isArray(peers) ? peers : [];
      if (list.length > 0) {
        const summary = list
          .map((p) => {
            const name = p.name || p.actor_id;
            return p.block_id ? `${name} (${p.block_id})` : name;
          })
          .join(', ');
        statusEl.textContent = `Live Collaborators (${list.length}): ${summary}`;
      } else {
        statusEl.textContent = 'Collaborative CRDT Session Ready (1 active editor)';
      }
    }

    async function pollCollab() {
      if (!endpoint || document.hidden) return;
      try {
        const resp = await fetch(endpoint, { headers: { Accept: 'application/json' }, credentials: 'same-origin' });
        if (!resp.ok) return;
        const data = await resp.json();
        renderPeers(data.peers);
      } catch {
        // Offline / server-rendered fallback
      }
    }

    let opTimer = null;
    broadcastCollabOp = (op) => {
      if (!endpoint) return;
      clearTimeout(opTimer);
      opTimer = setTimeout(async () => {
        try {
          const headers = { 'Content-Type': 'application/json', Accept: 'application/json' };
          if (csrfToken) headers['X-CSRF-Token'] = csrfToken;
          const resp = await fetch(endpoint, {
            method: 'POST',
            headers,
            credentials: 'same-origin',
            body: JSON.stringify(op),
          });
          if (resp.ok) {
            const snap = await resp.json();
            renderPeers(snap.peers);
          }
        } catch {
          // Ignore transient offline state
        }
      }, 250);
    };

    pollCollab();
    setInterval(pollCollab, 15000);
  }

  // 8. WordPress-Familiar Structured Block Studio + Media Picker Modal + Autosave
  const blocksTextarea = document.querySelector('textarea[name="blocks_json"]');
  const composerMount = document.querySelector('[data-rg-block-composer]');
  let insertMediaBlockHook = null;

  if (blocksTextarea && composerMount) {
    let blocks = [];
    try {
      blocks = JSON.parse(blocksTextarea.value || '[]');
      if (!Array.isArray(blocks)) blocks = [];
    } catch {
      blocks = [];
    }

    let mediaOptions = [];
    try {
      const parsedMedia = JSON.parse(composerMount.dataset.rgMediaOptions || '[]');
      if (Array.isArray(parsedMedia)) mediaOptions = parsedMedia;
    } catch {
      mediaOptions = [];
    }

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
      'markdown',
      'divider',
    ];
    const wordStatsEl = document.querySelector('[data-rg-word-stats]');

    function countWords(str) {
      return String(str || '')
        .trim()
        .split(/\s+/)
        .filter(Boolean).length;
    }

    function makeDefaultBlock(bType) {
      const nb = {
        id: `blk_${Date.now()}_${blocks.length + 1}`,
        type: bType,
      };
      if (bType === 'heading') nb.level = 2;
      if (bType === 'code') nb.language = 'go';
      if (bType === 'callout') nb.tone = 'info';
      if (bType === 'list') nb.items = ['First item'];
      if (bType === 'table') {
        nb.caption = 'Comparison table';
        nb.headers = ['Column 1', 'Column 2'];
        nb.rows = [['Value A', 'Value B']];
      }
      if (bType === 'button') {
        nb.text = 'Read Documentation';
        nb.url = '/';
        nb.tone = 'primary';
      }
      if (bType === 'columns') {
        nb.text = 'Left column content...';
        nb.caption = 'Right column content...';
      }
      if (!['divider', 'list', 'image', 'table', 'button', 'columns'].includes(bType)) {
        nb.text = '';
      }
      return nb;
    }

    function updateWordStatsAndOutline() {
      if (wordStatsEl) {
        let words = 0;
        for (const blk of blocks) {
          words += countWords(blk.text) + countWords(blk.caption);
          if (Array.isArray(blk.items)) {
            for (const it of blk.items) words += countWords(it);
          }
          if (Array.isArray(blk.headers)) {
            for (const h of blk.headers) words += countWords(h);
          }
          if (Array.isArray(blk.rows)) {
            for (const r of blk.rows) {
              if (Array.isArray(r)) {
                for (const c of r) words += countWords(c);
              }
            }
          }
        }
        const mins = words > 0 ? Math.max(1, Math.ceil(words / 200)) : 0;
        wordStatsEl.textContent = `${words} words · ~${mins} min read`;
      }

      const outlineList = document.querySelector('[data-rg-block-outline]');
      if (outlineList) {
        outlineList.replaceChildren();
        const headings = blocks
          .map((blk, idx) => ({ blk, idx }))
          .filter(({ blk }) => blk.type === 'heading' && blk.text);
        if (headings.length === 0) {
          const li = document.createElement('li');
          li.className = 'rg-help';
          li.textContent = 'Add Heading blocks to generate a clickable outline.';
          outlineList.appendChild(li);
        } else {
          for (const { blk, idx } of headings) {
            const li = document.createElement('li');
            const jumpBtn = document.createElement('button');
            jumpBtn.type = 'button';
            jumpBtn.className = 'rg-outline-btn';
            jumpBtn.textContent = `H${blk.level || 2} · ${blk.text}`;
            jumpBtn.addEventListener('click', () => {
              const targetCard = composerMount.querySelector(`[data-rg-block-idx="${idx}"]`);
              if (targetCard) {
                targetCard.scrollIntoView({ behavior: 'smooth', block: 'center' });
                targetCard.querySelector('textarea, input, select')?.focus();
              }
            });
            li.appendChild(jumpBtn);
            outlineList.appendChild(li);
          }
        }
      }
    }

    function syncTextarea(changedBlk) {
      blocksTextarea.value = JSON.stringify(blocks, null, 2);
      blocksTextarea.dispatchEvent(new Event('input', { bubbles: true }));
      updateWordStatsAndOutline();
      if (changedBlk?.id) {
        broadcastCollabOp({
          kind: 'update_block',
          block_id: changedBlk.id,
          text: changedBlk.text || '',
        });
      }
    }

    function makeSelect(options, currentVal, ariaLabel, onChange) {
      const sel = document.createElement('select');
      sel.className = 'rg-select';
      sel.setAttribute('aria-label', ariaLabel);
      for (const opt of options) {
        const o = document.createElement('option');
        o.value = opt.value;
        o.textContent = opt.label;
        if (String(opt.value) === String(currentVal)) o.selected = true;
        sel.appendChild(o);
      }
      sel.addEventListener('change', () => onChange(sel.value));
      return sel;
    }

    function makeInput(placeholder, currentVal, ariaLabel, onInput) {
      const inp = document.createElement('input');
      inp.type = 'text';
      inp.className = 'rg-input';
      inp.placeholder = placeholder;
      inp.value = currentVal || '';
      inp.setAttribute('aria-label', ariaLabel);
      inp.addEventListener('input', () => onInput(inp.value));
      return inp;
    }

    function moveBlockAndFocus(fromIdx, toIdx) {
      if (fromIdx < 0 || fromIdx >= blocks.length || toIdx < 0 || toIdx >= blocks.length) return;
      const [moved] = blocks.splice(fromIdx, 1);
      blocks.splice(toIdx, 0, moved);
      syncTextarea(moved);
      renderBlocks();
      const targetCard = composerMount.querySelector(`[data-rg-block-idx="${toIdx}"]`);
      targetCard?.querySelector('textarea, input, select')?.focus();
    }

    insertMediaBlockHook = (media) => {
      const nb = {
        id: `blk_${Date.now()}_${blocks.length + 1}`,
        type: 'image',
        url: media.url,
        alt: media.alt || '',
        caption: media.caption || '',
        attrs: media.id ? { media_id: media.id } : undefined,
      };
      blocks.push(nb);
      syncTextarea(nb);
      renderBlocks();
    };

    function renderBlocks() {
      composerMount.replaceChildren();
      const list = document.createElement('div');
      list.className = 'rg-block-composer-list';
      const allBlockTypes = [...standardTypes, ...customTypes];

      blocks.forEach((blk, idx) => {
        if (!blk.id) blk.id = `blk_${idx + 1}`;
        const card = document.createElement('div');
        card.className = 'rg-block-card';
        card.dataset.rgBlockIdx = String(idx);
        card.addEventListener('keydown', (ev) => {
          if (ev.altKey && ev.key === 'ArrowUp') {
            ev.preventDefault();
            moveBlockAndFocus(idx, idx - 1);
          } else if (ev.altKey && ev.key === 'ArrowDown') {
            ev.preventDefault();
            moveBlockAndFocus(idx, idx + 1);
          }
        });

        const header = document.createElement('div');
        header.className = 'rg-block-card-header';
        const label = document.createElement('span');
        label.textContent = `#${idx + 1} · ${blk.type || 'paragraph'}`;

        const controls = document.createElement('div');
        controls.className = 'rg-inline-form';

        const upBtn = document.createElement('button');
        upBtn.type = 'button';
        upBtn.className = 'rg-btn rg-btn-sm';
        upBtn.textContent = 'Up';
        upBtn.disabled = idx === 0;
        upBtn.addEventListener('click', () => moveBlockAndFocus(idx, idx - 1));

        const downBtn = document.createElement('button');
        downBtn.type = 'button';
        downBtn.className = 'rg-btn rg-btn-sm';
        downBtn.textContent = 'Down';
        downBtn.disabled = idx === blocks.length - 1;
        downBtn.addEventListener('click', () => moveBlockAndFocus(idx, idx + 1));

        const plusBtn = document.createElement('button');
        plusBtn.type = 'button';
        plusBtn.className = 'rg-btn rg-btn-sm';
        plusBtn.textContent = '+ Below';
        plusBtn.addEventListener('click', () => {
          const nb = makeDefaultBlock('paragraph');
          blocks.splice(idx + 1, 0, nb);
          syncTextarea(nb);
          renderBlocks();
          composerMount.querySelector(`[data-rg-block-idx="${idx + 1}"] textarea`)?.focus();
        });

        const dupBtn = document.createElement('button');
        dupBtn.type = 'button';
        dupBtn.className = 'rg-btn rg-btn-sm';
        dupBtn.textContent = 'Duplicate';
        dupBtn.addEventListener('click', () => {
          const clone = JSON.parse(JSON.stringify(blk));
          clone.id = `blk_${Date.now()}_${blocks.length + 1}`;
          blocks.splice(idx + 1, 0, clone);
          syncTextarea(clone);
          renderBlocks();
        });

        const removeBtn = document.createElement('button');
        removeBtn.type = 'button';
        removeBtn.className = 'rg-btn rg-btn-sm rg-btn-danger';
        removeBtn.textContent = 'Remove';
        removeBtn.addEventListener('click', () => {
          blocks.splice(idx, 1);
          syncTextarea();
          renderBlocks();
        });

        controls.append(upBtn, downBtn, plusBtn, dupBtn, removeBtn);
        header.append(label, controls);
        card.appendChild(header);

        if (blk.type === 'heading') {
          const metaRow = document.createElement('div');
          metaRow.className = 'rg-block-meta-row';
          metaRow.appendChild(
            makeSelect(
              [
                { value: '2', label: 'Heading H2' },
                { value: '3', label: 'Heading H3' },
                { value: '4', label: 'Heading H4' },
              ],
              blk.level || 2,
              `Heading level for block ${idx + 1}`,
              (v) => {
                blk.level = Number(v) || 2;
                syncTextarea(blk);
              },
            ),
          );
          card.appendChild(metaRow);
        } else if (blk.type === 'code') {
          const metaRow = document.createElement('div');
          metaRow.className = 'rg-block-meta-row';
          metaRow.appendChild(
            makeSelect(
              [
                { value: 'go', label: 'Language: Go' },
                { value: 'sql', label: 'Language: SQL' },
                { value: 'js', label: 'Language: JavaScript' },
                { value: 'html', label: 'Language: HTML' },
                { value: 'css', label: 'Language: CSS' },
                { value: 'sh', label: 'Language: Shell' },
                { value: 'json', label: 'Language: JSON' },
                { value: 'text', label: 'Language: Plain Text' },
              ],
              blk.language || 'go',
              `Code language for block ${idx + 1}`,
              (v) => {
                blk.language = v;
                syncTextarea(blk);
              },
            ),
          );
          card.appendChild(metaRow);
        } else if (blk.type === 'callout') {
          const metaRow = document.createElement('div');
          metaRow.className = 'rg-block-meta-row';
          metaRow.appendChild(
            makeSelect(
              [
                { value: 'info', label: 'Tone: Info' },
                { value: 'success', label: 'Tone: Success' },
                { value: 'warning', label: 'Tone: Warning' },
                { value: 'danger', label: 'Tone: Danger' },
              ],
              blk.tone || 'info',
              `Callout tone for block ${idx + 1}`,
              (v) => {
                blk.tone = v;
                syncTextarea(blk);
              },
            ),
          );
          card.appendChild(metaRow);
        } else if (blk.type === 'image') {
          const metaRow = document.createElement('div');
          metaRow.className = 'rg-block-meta-row';
          const urlInp = makeInput('/admin/api/media/... or https://...', blk.url, `Image URL ${idx + 1}`, (v) => {
            blk.url = v;
            syncTextarea(blk);
          });
          const altInp = makeInput('Accessible alt text...', blk.alt, `Image alt text ${idx + 1}`, (v) => {
            blk.alt = v;
            syncTextarea(blk);
          });
          const capInp = makeInput('Optional caption...', blk.caption, `Image caption ${idx + 1}`, (v) => {
            blk.caption = v;
            syncTextarea(blk);
          });
          if (mediaOptions.length > 0) {
            const pickerOpts = [{ value: '', label: '— Pick from Media Library —' }].concat(
              mediaOptions.map((m) => ({ value: m.url, label: m.label })),
            );
            metaRow.appendChild(
              makeSelect(pickerOpts, blk.url || '', `Pick media asset ${idx + 1}`, (v) => {
                if (!v) return;
                blk.url = v;
                urlInp.value = v;
                const found = mediaOptions.find((m) => m.url === v);
                if (found?.alt && !blk.alt) {
                  blk.alt = found.alt;
                  altInp.value = found.alt;
                }
                syncTextarea(blk);
              }),
            );
          }
          metaRow.append(urlInp, altInp, capInp);
          card.appendChild(metaRow);
        } else if (blk.type === 'list') {
          const metaRow = document.createElement('div');
          metaRow.className = 'rg-inline-form';
          const ordLabel = document.createElement('label');
          ordLabel.className = 'rg-inline-form';
          const ordChk = document.createElement('input');
          ordChk.type = 'checkbox';
          ordChk.checked = Boolean(blk.ordered);
          ordChk.addEventListener('change', () => {
            blk.ordered = ordChk.checked;
            syncTextarea(blk);
          });
          const ordSpan = document.createElement('span');
          ordSpan.textContent = 'Ordered numbered list (<ol>)';
          ordLabel.append(ordChk, ordSpan);
          metaRow.appendChild(ordLabel);
          card.appendChild(metaRow);

          const itemsTa = document.createElement('textarea');
          itemsTa.className = 'rg-textarea';
          itemsTa.rows = 3;
          itemsTa.placeholder = 'One list item per line...';
          itemsTa.value = Array.isArray(blk.items) ? blk.items.join('\n') : '';
          itemsTa.setAttribute('aria-label', `List items for block ${idx + 1}`);
          itemsTa.addEventListener('input', () => {
            blk.items = itemsTa.value
              .split('\n')
              .map((s) => s.trim())
              .filter(Boolean);
            syncTextarea(blk);
          });
          card.appendChild(itemsTa);
        } else if (blk.type === 'table') {
          const capInp = makeInput('Table caption (required for accessibility)...', blk.caption, `Table caption ${idx + 1}`, (v) => {
            blk.caption = v;
            syncTextarea(blk);
          });
          const hdrInp = makeInput('Comma-separated headers (e.g. Feature, RawGo, WordPress)...', (blk.headers || []).join(', '), `Table headers ${idx + 1}`, (v) => {
            blk.headers = v.split(',').map((s) => s.trim()).filter(Boolean);
            syncTextarea(blk);
          });
          const rowsTa = document.createElement('textarea');
          rowsTa.className = 'rg-textarea rg-textarea-mono';
          rowsTa.rows = 3;
          rowsTa.placeholder = 'One row per line, cells separated by | (pipe)...';
          rowsTa.value = Array.isArray(blk.rows) ? blk.rows.map((r) => (r || []).join(' | ')).join('\n') : '';
          rowsTa.setAttribute('aria-label', `Table rows ${idx + 1}`);
          rowsTa.addEventListener('input', () => {
            blk.rows = rowsTa.value
              .split('\n')
              .filter((ln) => ln.trim() !== '')
              .map((ln) => ln.split('|').map((c) => c.trim()));
            syncTextarea(blk);
          });
          card.append(capInp, hdrInp, rowsTa);
        } else if (blk.type === 'button') {
          const metaRow = document.createElement('div');
          metaRow.className = 'rg-block-meta-row';
          metaRow.append(
            makeInput('Button label...', blk.text, `Button label ${idx + 1}`, (v) => {
              blk.text = v;
              syncTextarea(blk);
            }),
            makeInput('https://... or /path', blk.url, `Button URL ${idx + 1}`, (v) => {
              blk.url = v;
              syncTextarea(blk);
            }),
            makeSelect(
              [
                { value: 'primary', label: 'Primary CTA' },
                { value: 'secondary', label: 'Secondary Outline' },
              ],
              blk.tone || 'primary',
              `Button style ${idx + 1}`,
              (v) => {
                blk.tone = v;
                syncTextarea(blk);
              },
            ),
          );
          card.appendChild(metaRow);
        } else if (blk.type === 'columns') {
          const metaRow = document.createElement('div');
          metaRow.className = 'rg-block-meta-row';
          const leftTa = document.createElement('textarea');
          leftTa.className = 'rg-textarea';
          leftTa.rows = 3;
          leftTa.placeholder = 'Left column text...';
          leftTa.value = blk.text || '';
          leftTa.setAttribute('aria-label', `Left column ${idx + 1}`);
          leftTa.addEventListener('input', () => {
            blk.text = leftTa.value;
            syncTextarea(blk);
          });
          const rightTa = document.createElement('textarea');
          rightTa.className = 'rg-textarea';
          rightTa.rows = 3;
          rightTa.placeholder = 'Right column text...';
          rightTa.value = blk.caption || '';
          rightTa.setAttribute('aria-label', `Right column ${idx + 1}`);
          rightTa.addEventListener('input', () => {
            blk.caption = rightTa.value;
            syncTextarea(blk);
          });
          metaRow.append(leftTa, rightTa);
          card.appendChild(metaRow);
        } else if (customTypes.includes(blk.type)) {
          const metaRow = document.createElement('div');
          metaRow.className = 'rg-block-meta-row';
          metaRow.appendChild(
            makeInput('Optional custom attr "input" (e.g. WASI arg)...', blk.attrs?.input || '', `Custom block parameter ${idx + 1}`, (v) => {
              if (!blk.attrs) blk.attrs = {};
              if (v) blk.attrs.input = v;
              else delete blk.attrs.input;
              syncTextarea(blk);
            }),
          );
          card.appendChild(metaRow);
        }

        if (!['divider', 'image', 'list', 'table', 'button', 'columns'].includes(blk.type)) {
          const ta = document.createElement('textarea');
          ta.className =
            blk.type === 'code' || blk.type === 'markdown' ? 'rg-textarea rg-textarea-mono' : 'rg-textarea';
          ta.rows = blk.type === 'code' || blk.type === 'markdown' ? 4 : 2;
          if (blk.type === 'paragraph') {
            ta.placeholder = 'Write paragraph or type /blockname (e.g. /heading, /code, /table) + Enter...';
          }
          ta.value = blk.text || '';
          ta.setAttribute('aria-label', `${blk.type} block content ${idx + 1}`);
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
                syncTextarea(converted);
                renderBlocks();
                composerMount
                  .querySelector(`[data-rg-block-idx="${idx}"]`)
                  ?.querySelector('textarea, input, select')
                  ?.focus();
              }
            }
          });
          card.appendChild(ta);

          if (blk.type === 'quote') {
            card.appendChild(
              makeInput('Optional quote attribution / citation...', blk.caption, `Quote citation ${idx + 1}`, (v) => {
                blk.caption = v;
                syncTextarea(blk);
              }),
            );
          }
        }

        list.appendChild(card);
      });

      const addBar = document.createElement('div');
      addBar.className = 'rg-inline-form';
      for (const bType of allBlockTypes) {
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'rg-btn rg-btn-sm';
        btn.textContent = `+ ${bType}`;
        btn.addEventListener('click', () => {
          const nb = makeDefaultBlock(bType);
          blocks.push(nb);
          syncTextarea(nb);
          renderBlocks();
        });
        addBar.appendChild(btn);
      }

      composerMount.append(list, addBar);
      updateWordStatsAndOutline();
    }

    blocksTextarea.addEventListener('change', () => {
      try {
        const parsed = JSON.parse(blocksTextarea.value || '[]');
        if (Array.isArray(parsed)) {
          blocks = parsed;
          renderBlocks();
        }
      } catch {
        // Keep current visual state until valid JSON is entered
      }
    });

    renderBlocks();
  }

  // 9. Media Library Picker Modal (<dialog id="rg-media-modal">)
  const mediaModal = document.getElementById('rg-media-modal');
  if (mediaModal) {
    let pickerTargetMode = 'block'; // 'block' | 'featured'
    const featuredSelect = document.getElementById('field-featured-media-id');
    const featuredPreview = document.querySelector('[data-rg-featured-preview]');
    const modalSearch = mediaModal.querySelector('[data-rg-media-modal-search]');
    const modalList = mediaModal.querySelector('[data-rg-media-modal-list]');

    function applyPickedMedia(media) {
      if (pickerTargetMode === 'featured' && featuredSelect) {
        let opt = Array.from(featuredSelect.options).find((o) => o.value === media.id);
        if (!opt && media.id) {
          opt = document.createElement('option');
          opt.value = media.id;
          opt.textContent = media.name || media.id;
          featuredSelect.appendChild(opt);
        }
        featuredSelect.value = media.id || '';
        if (featuredPreview) {
          featuredPreview.replaceChildren();
          if (media.url) {
            const img = document.createElement('img');
            img.className = 'rg-media-thumb';
            img.src = media.url;
            img.alt = media.alt || '';
            featuredPreview.appendChild(img);
          }
        }
      } else if (typeof insertMediaBlockHook === 'function') {
        insertMediaBlockHook(media);
      }
      mediaModal.close('picked');
    }

    for (const openPickerBtn of document.querySelectorAll('[data-rg-open-media-picker]')) {
      openPickerBtn.addEventListener('click', () => {
        pickerTargetMode = openPickerBtn.dataset.rgOpenMediaPicker || 'block';
        if (typeof mediaModal.showModal === 'function' && !mediaModal.open) {
          mediaModal.showModal();
        }
      });
    }

    document.querySelector('[data-rg-clear-featured]')?.addEventListener('click', () => {
      if (featuredSelect) featuredSelect.value = '';
      featuredPreview?.replaceChildren();
    });

    modalList?.addEventListener('click', (ev) => {
      const btn = ev.target.closest?.('[data-rg-pick-media-id]');
      if (!btn) return;
      applyPickedMedia({
        id: btn.dataset.rgPickMediaId || '',
        url: btn.dataset.rgPickMediaUrl || '',
        alt: btn.dataset.rgPickMediaAlt || '',
        caption: btn.dataset.rgPickMediaCaption || '',
        name: btn.dataset.rgPickMediaName || '',
      });
    });

    modalSearch?.addEventListener('input', () => {
      const q = modalSearch.value.trim().toLowerCase();
      for (const card of modalList?.querySelectorAll('[data-rg-pick-media-id]') || []) {
        const hay = `${card.dataset.rgPickMediaName || ''} ${card.dataset.rgPickMediaAlt || ''}`.toLowerCase();
        card.hidden = q !== '' && !hay.includes(q);
      }
    });

    const modalUploadForm = mediaModal.querySelector('[data-rg-modal-upload-form]');
    const modalUploadStatus = mediaModal.querySelector('[data-rg-modal-upload-status]');
    modalUploadForm?.addEventListener('submit', async (ev) => {
      ev.preventDefault();
      const endpoint = modalUploadForm.dataset.rgUploadEndpoint || `${prefix}/api/media`;
      const csrf = modalUploadForm.dataset.rgCsrf || pageCSRF;
      const fd = new FormData(modalUploadForm);
      if (modalUploadStatus) modalUploadStatus.textContent = 'Uploading...';
      try {
        const headers = { Accept: 'application/json' };
        if (csrf) headers['X-CSRF-Token'] = csrf;
        const resp = await fetch(endpoint, {
          method: 'POST',
          headers,
          credentials: 'same-origin',
          body: fd,
        });
        const data = await resp.json();
        if (!resp.ok || !data.item) {
          if (modalUploadStatus) modalUploadStatus.textContent = data.detail || `Upload failed (${resp.status})`;
          return;
        }
        if (modalUploadStatus) modalUploadStatus.textContent = '';
        modalUploadForm.reset();
        applyPickedMedia({
          id: data.item.id,
          url: data.item.url,
          alt: data.item.alt_text || '',
          caption: data.item.caption || '',
          name: data.item.filename,
        });
      } catch {
        if (modalUploadStatus) modalUploadStatus.textContent = 'Network error while uploading.';
      }
    });
  }

  // 10. Debounced Server Autosave + Offline Local Backup + Cmd/Ctrl+S Shortcut
  const editorForm = document.querySelector('form[data-rg-autosave-form]');
  if (editorForm) {
    const autosaveEndpoint = editorForm.dataset.rgAutosaveEndpoint || '';
    const autosaveIntervalMs = Math.max(5, Number(editorForm.dataset.rgAutosaveInterval) || 30) * 1000;
    const statusBadge = document.querySelector('[data-rg-autosave-status]');
    const localBackupKey = `rg_autosave_${window.location.pathname}`;
    let isDirty = false;
    let isSubmitting = false;
    let debounceTimer = null;

    function collectAutosavePayload() {
      let parsedBlocks = [];
      try {
        parsedBlocks = JSON.parse(blocksTextarea?.value || '[]');
      } catch {
        parsedBlocks = [];
      }
      const baseRev = Number(editorForm.querySelector('input[name="base_revision"]')?.value || 0);
      return {
        base_revision: baseRev,
        title: editorForm.querySelector('input[name="title"]')?.value || '',
        slug: editorForm.querySelector('input[name="slug"]')?.value || '',
        excerpt: editorForm.querySelector('textarea[name="excerpt"]')?.value || '',
        blocks: parsedBlocks,
        featured_media_id: document.getElementById('field-featured-media-id')?.value || '',
      };
    }

    async function runAutosave() {
      if (!isDirty || isSubmitting || !autosaveEndpoint) return;
      const payload = collectAutosavePayload();
      try {
        globalThis.localStorage?.setItem(localBackupKey, JSON.stringify({ ts: Date.now(), payload }));
      } catch {
        // Ignore storage quota limits
      }
      if (globalThis.navigator && globalThis.navigator.onLine === false) {
        if (statusBadge) statusBadge.textContent = 'Saved locally (offline)';
        return;
      }
      if (statusBadge) statusBadge.textContent = 'Autosaving...';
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
          const data = await resp.json();
          const conflict = data.autosave?.is_conflict_copy;
          const nowStr = new Date().toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' });
          if (statusBadge) {
            statusBadge.textContent = conflict
              ? `Conflict copy saved (${nowStr})`
              : `Autosaved ${nowStr}`;
          }
        }
      } catch {
        if (statusBadge) statusBadge.textContent = 'Saved locally (retrying)';
      }
    }

    editorForm.addEventListener('input', () => {
      isDirty = true;
      if (statusBadge) statusBadge.textContent = 'Unsaved changes';
      clearTimeout(debounceTimer);
      debounceTimer = setTimeout(runAutosave, 3500);
    });
    setInterval(runAutosave, autosaveIntervalMs);

    editorForm.addEventListener('submit', () => {
      isSubmitting = true;
      isDirty = false;
      try {
        globalThis.localStorage?.removeItem(localBackupKey);
      } catch {
        // Ignore
      }
    });

    globalThis.addEventListener?.('beforeunload', (ev) => {
      if (isDirty && !isSubmitting) {
        ev.preventDefault();
        ev.returnValue = '';
      }
    });

    document.addEventListener('keydown', (ev) => {
      if ((ev.metaKey || ev.ctrlKey) && ev.key.toLowerCase() === 's') {
        ev.preventDefault();
        editorForm.requestSubmit();
      }
    });
  }

  // 11. Resumable Chunked Media Uploader (Progress + AbortController Cancel + Offset Resume)
  const uploaderSec = document.querySelector('[data-rg-resumable-uploader]');
  if (uploaderSec) {
    const sessionEndpoint = uploaderSec.dataset.rgSessionEndpoint || `${prefix}/api/media/uploads`;
    const csrf = uploaderSec.dataset.rgCsrf || pageCSRF;
    const form = uploaderSec.querySelector('[data-rg-upload-form]');
    const fileInp = form?.querySelector('input[type="file"]');
    const cancelBtn = uploaderSec.querySelector('[data-rg-upload-cancel]');
    const resumeBtn = uploaderSec.querySelector('[data-rg-upload-resume]');
    const progressEl = uploaderSec.querySelector('[data-rg-upload-progress]');
    const statusEl = uploaderSec.querySelector('[data-rg-upload-status]');
    const CHUNK_BYTES = 256 * 1024;

    let activeAbort = null;
    let interruptedState = null; // { sessionId, file }

    async function driveChunkedUpload(file, existingSessionId = '') {
      activeAbort = new AbortController();
      if (cancelBtn) cancelBtn.hidden = false;
      if (resumeBtn) resumeBtn.hidden = true;
      if (progressEl) {
        progressEl.hidden = false;
        progressEl.value = 0;
      }

      const headersBase = { Accept: 'application/json' };
      if (csrf) headersBase['X-CSRF-Token'] = csrf;

      try {
        let sessionId = existingSessionId;
        let offset = 0;
        if (!sessionId) {
          const initResp = await fetch(sessionEndpoint, {
            method: 'POST',
            headers: { ...headersBase, 'Content-Type': 'application/json' },
            credentials: 'same-origin',
            signal: activeAbort.signal,
            body: JSON.stringify({
              filename: file.name,
              title: form.querySelector('input[name="title"]')?.value || '',
              alt_text: form.querySelector('input[name="alt_text"]')?.value || '',
              caption: form.querySelector('input[name="caption"]')?.value || '',
              total_bytes: file.size,
            }),
          });
          const initData = await initResp.json();
          if (!initResp.ok || !initData.session?.id) {
            if (statusEl) statusEl.textContent = initData.detail || 'Upload initialization failed.';
            return;
          }
          sessionId = initData.session.id;
        } else {
          const stResp = await fetch(`${sessionEndpoint}/${encodeURIComponent(sessionId)}`, {
            headers: headersBase,
            credentials: 'same-origin',
            signal: activeAbort.signal,
          });
          if (stResp.ok) {
            const stData = await stResp.json();
            offset = Number(stData.session?.received_bytes || 0);
          }
        }

        interruptedState = { sessionId, file };

        while (offset < file.size) {
          const nextEnd = Math.min(file.size, offset + CHUNK_BYTES);
          const slice = file.slice(offset, nextEnd);
          const chunkResp = await fetch(
            `${sessionEndpoint}/${encodeURIComponent(sessionId)}/chunk?offset=${offset}`,
            {
              method: 'PATCH',
              headers: { ...headersBase, 'Content-Type': 'application/octet-stream' },
              credentials: 'same-origin',
              signal: activeAbort.signal,
              body: slice,
            },
          );
          const chunkData = await chunkResp.json();
          if (!chunkResp.ok) {
            if (chunkResp.status === 409 && chunkData.session) {
              offset = Number(chunkData.session.received_bytes || 0);
              continue;
            }
            throw new Error(chunkData.detail || `Chunk HTTP ${chunkResp.status}`);
          }
          offset = Number(chunkData.session?.received_bytes || nextEnd);
          const pct = file.size > 0 ? Math.round((offset / file.size) * 100) : 100;
          if (progressEl) progressEl.value = pct;
          if (statusEl) statusEl.textContent = `Uploading ${pct}% (${offset} / ${file.size} bytes)...`;
        }

        const doneResp = await fetch(`${sessionEndpoint}/${encodeURIComponent(sessionId)}/complete`, {
          method: 'POST',
          headers: headersBase,
          credentials: 'same-origin',
          signal: activeAbort.signal,
        });
        const doneData = await doneResp.json();
        if (!doneResp.ok || !doneData.item) {
          throw new Error(doneData.detail || `Finalize HTTP ${doneResp.status}`);
        }
        interruptedState = null;
        window.location.assign(
          `${prefix}/media?item=${encodeURIComponent(doneData.item.id)}&flash=${encodeURIComponent(`Uploaded ${doneData.item.filename}`)}`,
        );
      } catch (err) {
        if (err?.name === 'AbortError') {
          if (interruptedState?.sessionId) {
            fetch(`${sessionEndpoint}/${encodeURIComponent(interruptedState.sessionId)}`, {
              method: 'DELETE',
              headers: headersBase,
              credentials: 'same-origin',
            }).catch(() => {});
          }
          interruptedState = null;
          if (statusEl) statusEl.textContent = 'Upload cancelled cleanly.';
          if (progressEl) progressEl.hidden = true;
        } else {
          if (statusEl) statusEl.textContent = `Upload interrupted (${err?.message || 'network drop'}). You can resume.`;
          if (interruptedState && resumeBtn) resumeBtn.hidden = false;
        }
      } finally {
        if (cancelBtn) cancelBtn.hidden = true;
        activeAbort = null;
      }
    }

    // Intercept large uploads (>= 256 KiB) with resumable chunking; small files can also use it seamlessly
    form?.addEventListener('submit', (ev) => {
      const file = fileInp?.files?.[0];
      if (!file || typeof window.fetch !== 'function') return;
      ev.preventDefault();
      driveChunkedUpload(file, '');
    });

    cancelBtn?.addEventListener('click', () => {
      activeAbort?.abort();
    });

    resumeBtn?.addEventListener('click', () => {
      if (interruptedState?.file) {
        driveChunkedUpload(interruptedState.file, interruptedState.sessionId);
      }
    });
  }

  // 12. Visual Navigation Menu Builder (/admin/menus)
  const menuBuilderMount = document.querySelector('[data-rg-menu-builder]');
  const menuTextarea = document.getElementById('menu-items');
  if (menuBuilderMount && menuTextarea) {
    let menuItems = [];
    try {
      menuItems = JSON.parse(menuTextarea.value || '[]');
      if (!Array.isArray(menuItems)) menuItems = [];
    } catch {
      menuItems = [];
    }

    function syncMenuTextarea() {
      menuTextarea.value = JSON.stringify(menuItems, null, 2);
    }

    function renderMenuBuilder() {
      menuBuilderMount.replaceChildren();
      const list = document.createElement('div');
      list.className = 'rg-menu-builder-list';

      menuItems.forEach((item, idx) => {
        const row = document.createElement('div');
        row.className = 'rg-menu-item-row';

        const lblInp = document.createElement('input');
        lblInp.type = 'text';
        lblInp.className = 'rg-input';
        lblInp.placeholder = 'Link label...';
        lblInp.value = item.label || '';
        lblInp.setAttribute('aria-label', `Menu item ${idx + 1} label`);
        lblInp.addEventListener('input', () => {
          item.label = lblInp.value;
          syncMenuTextarea();
        });

        const urlInp = document.createElement('input');
        urlInp.type = 'text';
        urlInp.className = 'rg-input';
        urlInp.placeholder = '/path or https://...';
        urlInp.value = item.url || '/';
        urlInp.setAttribute('aria-label', `Menu item ${idx + 1} URL`);
        urlInp.addEventListener('input', () => {
          item.url = urlInp.value;
          syncMenuTextarea();
        });

        const tgtSel = document.createElement('select');
        tgtSel.className = 'rg-select';
        tgtSel.setAttribute('aria-label', `Menu item ${idx + 1} target`);
        for (const opt of [
          { value: '', label: 'Same Tab' },
          { value: '_blank', label: 'New Tab' },
        ]) {
          const o = document.createElement('option');
          o.value = opt.value;
          o.textContent = opt.label;
          if ((item.target || '') === opt.value) o.selected = true;
          tgtSel.appendChild(o);
        }
        tgtSel.addEventListener('change', () => {
          if (tgtSel.value) item.target = tgtSel.value;
          else delete item.target;
          syncMenuTextarea();
        });

        const actions = document.createElement('div');
        actions.className = 'rg-inline-form';

        const upBtn = document.createElement('button');
        upBtn.type = 'button';
        upBtn.className = 'rg-btn rg-btn-sm';
        upBtn.textContent = 'Up';
        upBtn.disabled = idx === 0;
        upBtn.addEventListener('click', () => {
          const tmp = menuItems[idx - 1];
          menuItems[idx - 1] = menuItems[idx];
          menuItems[idx] = tmp;
          syncMenuTextarea();
          renderMenuBuilder();
        });

        const downBtn = document.createElement('button');
        downBtn.type = 'button';
        downBtn.className = 'rg-btn rg-btn-sm';
        downBtn.textContent = 'Down';
        downBtn.disabled = idx === menuItems.length - 1;
        downBtn.addEventListener('click', () => {
          const tmp = menuItems[idx + 1];
          menuItems[idx + 1] = menuItems[idx];
          menuItems[idx] = tmp;
          syncMenuTextarea();
          renderMenuBuilder();
        });

        const delBtn = document.createElement('button');
        delBtn.type = 'button';
        delBtn.className = 'rg-btn rg-btn-sm rg-btn-danger';
        delBtn.textContent = 'Remove';
        delBtn.addEventListener('click', () => {
          menuItems.splice(idx, 1);
          syncMenuTextarea();
          renderMenuBuilder();
        });

        actions.append(upBtn, downBtn, delBtn);
        row.append(lblInp, urlInp, tgtSel, actions);
        list.appendChild(row);
      });

      const addBtn = document.createElement('button');
      addBtn.type = 'button';
      addBtn.className = 'rg-btn rg-btn-sm';
      addBtn.textContent = '+ Add Menu Link';
      addBtn.addEventListener('click', () => {
        menuItems.push({ label: 'New Link', url: '/' });
        syncMenuTextarea();
        renderMenuBuilder();
      });

      menuBuilderMount.append(list, addBtn);
    }

    for (const loadBtn of document.querySelectorAll('[data-rg-load-menu]')) {
      loadBtn.addEventListener('click', () => {
        try {
          const parsed = JSON.parse(loadBtn.dataset.rgLoadMenu || '[]');
          if (Array.isArray(parsed)) {
            menuItems = parsed;
            const locInp = document.getElementById('menu-loc');
            const titleInp = document.getElementById('menu-title');
            if (locInp && loadBtn.dataset.rgMenuLocation) locInp.value = loadBtn.dataset.rgMenuLocation;
            if (titleInp && loadBtn.dataset.rgMenuTitle) titleInp.value = loadBtn.dataset.rgMenuTitle;
            syncMenuTextarea();
            renderMenuBuilder();
            locInp?.focus();
          }
        } catch {
          // Ignore malformed dataset
        }
      });
    }

    renderMenuBuilder();
  }

  // 13. Editorial Co-Pilot in Block Studio (/admin/api/ai/assist)
  const copilotCard = document.querySelector('[data-rg-ai-copilot]');
  if (copilotCard) {
    const endpoint = copilotCard.dataset.rgAiEndpoint;
    const csrf = copilotCard.dataset.rgCsrf || pageCSRF;
    const outEl = copilotCard.querySelector('[data-rg-ai-output]');
    for (const btn of copilotCard.querySelectorAll('[data-rg-ai-task]')) {
      btn.addEventListener('click', async () => {
        const task = btn.dataset.rgAiTask || 'seo_meta';
        const titleInp = document.querySelector('input[name="title"]');
        const excerptInp = document.querySelector('textarea[name="excerpt"]');
        const seoTitleInp = document.querySelector('input[name="seo_title"]');
        const seoDescInp = document.querySelector('textarea[name="seo_description"]');
        let curBlocks = [];
        try {
          curBlocks = JSON.parse(blocksTextarea?.value || '[]');
        } catch {
          curBlocks = [];
        }
        if (outEl) outEl.textContent = 'Running Editorial Co-Pilot...';
        try {
          const headers = { 'Content-Type': 'application/json', Accept: 'application/json' };
          if (csrf) headers['X-CSRF-Token'] = csrf;
          const resp = await fetch(endpoint, {
            method: 'POST',
            headers,
            credentials: 'same-origin',
            body: JSON.stringify({
              task,
              title: titleInp?.value || '',
              excerpt: excerptInp?.value || '',
              blocks: curBlocks,
            }),
          });
          if (!resp.ok) {
            if (outEl) outEl.textContent = `Co-Pilot returned HTTP ${resp.status}.`;
            return;
          }
          const data = await resp.json();
          if (task === 'seo_meta') {
            if (excerptInp && !excerptInp.value && data.summary) excerptInp.value = data.summary;
            if (seoTitleInp && !seoTitleInp.value && data.seo_title) seoTitleInp.value = data.seo_title;
            if (seoDescInp && !seoDescInp.value && data.seo_description) seoDescInp.value = data.seo_description;
          } else if (task === 'outline' && Array.isArray(data.draft_blocks) && blocksTextarea) {
            const merged = curBlocks.concat(data.draft_blocks);
            blocksTextarea.value = JSON.stringify(merged, null, 2);
            blocksTextarea.dispatchEvent(new Event('change'));
          }
          if (outEl) {
            const tagsStr =
              Array.isArray(data.suggested_tags) && data.suggested_tags.length > 0
                ? `Keywords: ${data.suggested_tags.join(', ')}. `
                : '';
            const notesStr = Array.isArray(data.notes) ? data.notes.join(' ') : '';
            outEl.textContent = `[${data.provider}] ${tagsStr}${notesStr}`;
          }
        } catch {
          if (outEl) outEl.textContent = 'Co-Pilot unavailable offline.';
        }
      });
    }
  }
})();
