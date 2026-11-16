// RawGo Admin Progressive Enhancement Runtime (Zero-Dependency Vanilla ESM)
// All HTML forms, links, filters, and workflows operate natively without JS;
// this module upgrades Command Palette (Cmd/Ctrl+K), Visual Block Studio,
// Bulk Table Selection, and Destructive Action Confirmations.

(function initRawGoAdmin() {
  'use strict';

  if (typeof document === 'undefined') return;

  const prefix = document.body?.dataset?.adminPrefix || '/admin';

  // 0. Interactive Workspace Color Theme Toggle (System / Light / Dark / Warm)
  const themeBtn = document.querySelector('[data-rg-cycle-theme]');
  const themes = ['', 'light', 'dark', 'warm'];
  try {
    const savedTheme = globalThis.localStorage?.getItem('rg_admin_theme') || '';
    if (savedTheme) document.documentElement.dataset.rgTheme = savedTheme;
  } catch {
    // Storage optional
  }
  if (themeBtn) {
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

  // 1. Global Command Palette (Cmd/Ctrl + K)
  const dialog = document.getElementById('rg-cmd-palette');
  const openBtn = document.querySelector('[data-rg-open-palette]');
  const closeBtn = document.querySelector('[data-rg-close-palette]');
  const cmdInput = document.getElementById('rg-cmd-input');
  const cmdResults = document.getElementById('rg-cmd-results');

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
      if (hits.length === 0) {
        const empty = document.createElement('li');
        empty.className = 'rg-help';
        empty.textContent = 'No matching resources, content, or navigation items.';
        cmdResults.appendChild(empty);
        return;
      }
      for (const hit of hits) {
        const li = document.createElement('li');
        li.className = 'rg-cmd-item';
        const a = document.createElement('a');
        a.href = hit.url || prefix;
        const titleSpan = document.createElement('span');
        titleSpan.textContent = hit.title || hit.id;
        const kindBadge = document.createElement('span');
        kindBadge.className = 'rg-badge';
        kindBadge.textContent = hit.kind || 'item';
        a.append(titleSpan, kindBadge);
        li.appendChild(a);
        cmdResults.appendChild(li);
      }
    } catch {
      // Graceful fallback: server search form remains available.
    }
  }

  function openPalette() {
    if (!dialog || typeof dialog.showModal !== 'function') return;
    if (!dialog.open) dialog.showModal();
    if (cmdInput) {
      cmdInput.focus();
      runPaletteSearch(cmdInput.value);
    }
  }

  if (openBtn) openBtn.addEventListener('click', openPalette);
  if (closeBtn && dialog) closeBtn.addEventListener('click', () => dialog.close());
  if (cmdInput) {
    let timer = null;
    cmdInput.addEventListener('input', () => {
      clearTimeout(timer);
      timer = setTimeout(() => runPaletteSearch(cmdInput.value), 120);
    });
  }

  document.addEventListener('keydown', (ev) => {
    if ((ev.metaKey || ev.ctrlKey) && ev.key.toLowerCase() === 'k') {
      ev.preventDefault();
      openPalette();
    }
  });

  // 2. Bulk Table Selection Checkboxes
  const selectAll = document.querySelector('[data-rg-select-all]');
  if (selectAll) {
    selectAll.addEventListener('change', () => {
      const boxes = document.querySelectorAll('input[name="ids"]');
      for (const box of boxes) {
        box.checked = selectAll.checked;
      }
    });
  }

  // 3. Destructive Confirmation Guard on Forms/Buttons
  document.addEventListener('submit', (ev) => {
    const form = ev.target;
    if (!(form instanceof HTMLFormElement)) return;
    const msg = form.dataset.rgConfirm;
    if (msg && typeof window.confirm === 'function') {
      if (!window.confirm(msg)) {
        ev.preventDefault();
      }
    }
  });

  // 4. Visual CMS Block Studio Enhancer (syncs directly with <textarea name="blocks_json">)
  const blocksTextarea = document.querySelector('textarea[name="blocks_json"]');
  const composerMount = document.querySelector('[data-rg-block-composer]');
  if (blocksTextarea && composerMount) {
    let blocks = [];
    try {
      blocks = JSON.parse(blocksTextarea.value || '[]');
      if (!Array.isArray(blocks)) blocks = [];
    } catch {
      blocks = [];
    }

    function syncTextarea() {
      blocksTextarea.value = JSON.stringify(blocks, null, 2);
    }

    function renderBlocks() {
      composerMount.replaceChildren();
      const list = document.createElement('div');
      list.className = 'rg-block-composer-list';

      blocks.forEach((blk, idx) => {
        const card = document.createElement('div');
        card.className = 'rg-block-card';

        const header = document.createElement('div');
        header.className = 'rg-block-card-header';
        const label = document.createElement('span');
        label.textContent = `#${idx + 1} ${blk.type || 'paragraph'}`;

        const controls = document.createElement('div');
        controls.className = 'rg-inline-form';

        const upBtn = document.createElement('button');
        upBtn.type = 'button';
        upBtn.className = 'rg-btn rg-btn-sm';
        upBtn.textContent = 'Up';
        upBtn.disabled = idx === 0;
        upBtn.addEventListener('click', () => {
          const tmp = blocks[idx - 1];
          blocks[idx - 1] = blocks[idx];
          blocks[idx] = tmp;
          syncTextarea();
          renderBlocks();
        });

        const downBtn = document.createElement('button');
        downBtn.type = 'button';
        downBtn.className = 'rg-btn rg-btn-sm';
        downBtn.textContent = 'Down';
        downBtn.disabled = idx === blocks.length - 1;
        downBtn.addEventListener('click', () => {
          const tmp = blocks[idx + 1];
          blocks[idx + 1] = blocks[idx];
          blocks[idx] = tmp;
          syncTextarea();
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

        controls.append(upBtn, downBtn, removeBtn);
        header.append(label, controls);
        card.appendChild(header);

        if (blk.type !== 'divider') {
          const ta = document.createElement('textarea');
          ta.className = 'rg-textarea';
          ta.rows = blk.type === 'code' ? 4 : 2;
          ta.value = blk.text || '';
          ta.setAttribute('aria-label', `${blk.type} block content ${idx + 1}`);
          ta.addEventListener('input', () => {
            blk.text = ta.value;
            syncTextarea();
          });
          card.appendChild(ta);
        }

        list.appendChild(card);
      });

      const addBar = document.createElement('div');
      addBar.className = 'rg-inline-form';
      const customTypes = (composerMount.dataset.rgCustomBlocks || '')
        .split(',')
        .map((s) => s.trim())
        .filter(Boolean);
      const blockTypes = ['paragraph', 'heading', 'quote', 'code', 'callout', 'divider', ...customTypes];
      for (const bType of blockTypes) {
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'rg-btn rg-btn-sm';
        btn.textContent = `+ ${bType}`;
        btn.addEventListener('click', () => {
          blocks.push({
            id: `blk_${Date.now()}_${blocks.length + 1}`,
            type: bType,
            level: bType === 'heading' ? 2 : undefined,
            text: '',
          });
          syncTextarea();
          renderBlocks();
        });
        addBar.appendChild(btn);
      }

      composerMount.append(list, addBar);

      // Update Outline Jump list if present
      const outlineList = document.querySelector('[data-rg-block-outline]');
      if (outlineList) {
        outlineList.replaceChildren();
        const headings = blocks.filter((b) => b.type === 'heading' && b.text);
        if (headings.length === 0) {
          const li = document.createElement('li');
          li.className = 'rg-help';
          li.textContent = 'Add Heading blocks to generate an outline.';
          outlineList.appendChild(li);
        } else {
          for (const h of headings) {
            const li = document.createElement('li');
            li.textContent = `H${h.level || 2} · ${h.text}`;
            outlineList.appendChild(li);
          }
        }
      }
    }

    renderBlocks();
  }

  // 5. Real-Time Collaborative Presence Heartbeat in Block Studio
  const collabBar = document.querySelector('[data-rg-collab-endpoint]');
  if (collabBar) {
    const endpoint = collabBar.dataset.rgCollabEndpoint;
    const statusEl = collabBar.querySelector('[data-rg-collab-peers]');
    async function pollCollab() {
      if (!endpoint || !statusEl) return;
      try {
        const resp = await fetch(endpoint, { headers: { Accept: 'application/json' }, credentials: 'same-origin' });
        if (!resp.ok) return;
        const data = await resp.json();
        const peers = Array.isArray(data.peers) ? data.peers : [];
        statusEl.textContent =
          peers.length > 0
            ? `Live Collaborators (${peers.length}): ${peers.map((p) => p.name || p.actor_id).join(', ')}`
            : 'Collaborative CRDT Session Ready (1 active editor)';
      } catch {
        // Offline / server-rendered fallback
      }
    }
    pollCollab();
  }
})();
