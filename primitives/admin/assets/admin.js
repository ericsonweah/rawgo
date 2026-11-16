// RawGo Admin Progressive Enhancement Runtime (Zero-Dependency Vanilla ESM)
// All HTML forms, links, filters, and workflows operate natively without JS;
// this module upgrades Command Palette (Cmd/Ctrl+K + Arrow/Enter navigation),
// Rich Multi-Attribute Visual Block Studio, Clickable Outline, Live Word Stats,
// Visual Navigation Menu Builder, Bulk Table Selection, and CRDT Presence Sync.

(function initRawGoAdmin() {
  'use strict';

  if (typeof document === 'undefined') return;

  const prefix = document.body?.dataset?.adminPrefix || '/admin';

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

  // 1. Global Command Palette (Cmd/Ctrl + K + ArrowUp/ArrowDown/Enter)
  const dialog = document.getElementById('rg-cmd-palette');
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
        if (typeof li.scrollIntoView === 'function') {
          li.scrollIntoView({ block: 'nearest' });
        }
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
        if (link && link.href) {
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

  // 2. Bulk Table Selection Checkboxes
  const selectAll = document.querySelector('[data-rg-select-all]');
  if (selectAll) {
    const rowBoxes = Array.from(document.querySelectorAll('input[name="ids"]'));
    selectAll.addEventListener('change', () => {
      for (const box of rowBoxes) {
        box.checked = selectAll.checked;
      }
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

  // 3. Destructive Confirmation Guard on Forms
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

  // 4. Collaborative Presence & Live CRDT Operation Broadcaster Helper
  const collabBar = document.querySelector('[data-rg-collab-endpoint]');
  let broadcastCollabOp = () => {};
  if (collabBar) {
    const endpoint = collabBar.dataset.rgCollabEndpoint;
    const csrfToken = collabBar.dataset.rgCsrf || '';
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

  // 5. Rich Multi-Attribute Visual CMS Block Studio Enhancer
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
    const standardTypes = ['paragraph', 'heading', 'quote', 'code', 'callout', 'list', 'image', 'divider'];
    const wordStatsEl = document.querySelector('[data-rg-word-stats]');

    function countWords(str) {
      return String(str || '')
        .trim()
        .split(/\s+/)
        .filter(Boolean).length;
    }

    function updateWordStatsAndOutline() {
      if (wordStatsEl) {
        let words = 0;
        for (const blk of blocks) {
          words += countWords(blk.text) + countWords(blk.caption);
          if (Array.isArray(blk.items)) {
            for (const it of blk.items) words += countWords(it);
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
                const focusable = targetCard.querySelector('textarea, input, select');
                if (focusable) focusable.focus();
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
      updateWordStatsAndOutline();
      if (changedBlk && changedBlk.id) {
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

    function renderBlocks() {
      composerMount.replaceChildren();
      const list = document.createElement('div');
      list.className = 'rg-block-composer-list';

      blocks.forEach((blk, idx) => {
        if (!blk.id) blk.id = `blk_${idx + 1}`;
        const card = document.createElement('div');
        card.className = 'rg-block-card';
        card.dataset.rgBlockIdx = String(idx);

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
        upBtn.addEventListener('click', () => {
          const tmp = blocks[idx - 1];
          blocks[idx - 1] = blocks[idx];
          blocks[idx] = tmp;
          syncTextarea(blk);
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
          syncTextarea(blk);
          renderBlocks();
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

        controls.append(upBtn, downBtn, dupBtn, removeBtn);
        header.append(label, controls);
        card.appendChild(header);

        // Contextual metadata controls per block type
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
              }
            )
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
              }
            )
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
              }
            )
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
              mediaOptions.map((m) => ({ value: m.url, label: m.label }))
            );
            metaRow.appendChild(
              makeSelect(pickerOpts, blk.url || '', `Pick media asset ${idx + 1}`, (v) => {
                if (!v) return;
                blk.url = v;
                urlInp.value = v;
                const found = mediaOptions.find((m) => m.url === v);
                if (found && found.alt && !blk.alt) {
                  blk.alt = found.alt;
                  altInp.value = found.alt;
                }
                syncTextarea(blk);
              })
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
        } else if (customTypes.includes(blk.type)) {
          const metaRow = document.createElement('div');
          metaRow.className = 'rg-block-meta-row';
          metaRow.appendChild(
            makeInput(
              'Optional custom attr "input" (e.g. WASI arg)...',
              blk.attrs?.input || '',
              `Custom block parameter ${idx + 1}`,
              (v) => {
                if (!blk.attrs) blk.attrs = {};
                if (v) {
                  blk.attrs.input = v;
                } else {
                  delete blk.attrs.input;
                }
                syncTextarea(blk);
              }
            )
          );
          card.appendChild(metaRow);
        }

        if (blk.type !== 'divider' && blk.type !== 'image' && blk.type !== 'list') {
          const ta = document.createElement('textarea');
          ta.className = blk.type === 'code' ? 'rg-textarea rg-textarea-mono' : 'rg-textarea';
          ta.rows = blk.type === 'code' ? 4 : 2;
          ta.value = blk.text || '';
          ta.setAttribute('aria-label', `${blk.type} block content ${idx + 1}`);
          ta.addEventListener('input', () => {
            blk.text = ta.value;
            syncTextarea(blk);
          });
          card.appendChild(ta);

          if (blk.type === 'quote') {
            card.appendChild(
              makeInput('Optional quote attribution / citation...', blk.caption, `Quote citation ${idx + 1}`, (v) => {
                blk.caption = v;
                syncTextarea(blk);
              })
            );
          }
        }

        list.appendChild(card);
      });

      const addBar = document.createElement('div');
      addBar.className = 'rg-inline-form';
      const blockTypes = [...standardTypes, ...customTypes];
      for (const bType of blockTypes) {
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'rg-btn rg-btn-sm';
        btn.textContent = `+ ${bType}`;
        btn.addEventListener('click', () => {
          const nb = {
            id: `blk_${Date.now()}_${blocks.length + 1}`,
            type: bType,
          };
          if (bType === 'heading') nb.level = 2;
          if (bType === 'code') nb.language = 'go';
          if (bType === 'callout') nb.tone = 'info';
          if (bType === 'list') nb.items = ['First item'];
          if (bType !== 'divider' && bType !== 'list' && bType !== 'image') nb.text = '';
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

  // 6. Visual Navigation Menu Builder (/admin/menus)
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
          if (tgtSel.value) {
            item.target = tgtSel.value;
          } else {
            delete item.target;
          }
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

  // 7. Editorial Co-Pilot in Block Studio (/admin/api/ai/assist)
  const copilotCard = document.querySelector('[data-rg-ai-copilot]');
  if (copilotCard) {
    const endpoint = copilotCard.dataset.rgAiEndpoint;
    const csrf = copilotCard.dataset.rgCsrf || '';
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
            const tagsStr = Array.isArray(data.suggested_tags) && data.suggested_tags.length > 0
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
