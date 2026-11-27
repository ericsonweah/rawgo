// RawXForge First-Party Progressive Enhancement Module (100% Vanilla Browser APIs, Zero External Dependencies)
(() => {
  'use strict';
  if (typeof window === 'undefined' || typeof document === 'undefined') return;
  if (window.__RAWXFORGE_BOOTED__) return;
  window.__RAWXFORGE_BOOTED__ = true;

  const DESKTOP_BREAKPOINT_PX = 1200;
  const SIDEBAR_STORAGE_KEY = 'rf_sidebar_collapsed';
  const supportsUserInvalid = typeof CSS !== 'undefined' && CSS.supports && CSS.supports('selector(:user-invalid)');
  const supportsHas = typeof CSS !== 'undefined' && CSS.supports && CSS.supports('selector(:has(a))');
  const supportsClosedBy = typeof HTMLDialogElement !== 'undefined' && 'closedBy' in HTMLDialogElement.prototype;
  const supportsNativeSwitch = typeof HTMLInputElement !== 'undefined' && 'switch' in HTMLInputElement.prototype;
  const supportsSiblingIndex = typeof CSS !== 'undefined' && CSS.supports && CSS.supports('top: calc(sibling-index() * 1px)');

  const boundForms = new WeakSet();
  const boundDialogs = new WeakSet();
  const initialValues = new WeakMap();
  const copyTimers = new WeakMap();
  const observedSingleLineOverflow = new WeakSet();
  const singleLineResizeObserver = typeof ResizeObserver === 'function'
    ? new ResizeObserver((entries) => {
        for (const { target } of entries) {
          target.classList.toggle('is-truncated', target.scrollWidth > target.clientWidth);
        }
      })
    : null;
  let lastCopyAnnouncement = '';

  // =========================================================================
  // 1A. INVOKER COMMANDS COPY BUTTON (--copy) WITH ASYNC CLIPBOARD & FALLBACKS
  // =========================================================================
  const legacyCopy = (text) => {
    const field = Object.assign(document.createElement('textarea'), { value: text });
    field.setAttribute('readonly', '');
    field.style.cssText = 'position:fixed;inset-block-start:0;opacity:0';
    document.body.append(field);
    field.select();
    try {
      return document.execCommand('copy');
    } finally {
      field.remove();
    }
  };

  const reportCopyOutcome = (button, ok) => {
    if (!button) return;
    const tip = button.nextElementSibling;
    clearTimeout(copyTimers.get(button));
    button.removeAttribute('data-copied');
    button.removeAttribute('data-failed');
    let message = ok ? 'Copied' : 'Copy failed';
    if (message === lastCopyAnnouncement) {
      message += '\u00A0'; // Differ from previous message so VoiceOver announces repeats
    }
    lastCopyAnnouncement = message;
    if (tip) tip.textContent = '';
    void button.offsetWidth;
    button.setAttribute(ok ? 'data-copied' : 'data-failed', '');
    if (tip) {
      requestAnimationFrame(() => {
        tip.textContent = message;
      });
    }
    copyTimers.set(
      button,
      setTimeout(() => {
        button.removeAttribute('data-copied');
        button.removeAttribute('data-failed');
        if (tip) tip.textContent = '';
      }, 2000)
    );
  };

  // =========================================================================
  // 1B. SYNCHRONIZED :user-invalid / aria-invalid ERROR ANNOUNCEMENTS (Wave 9)
  // =========================================================================
  const a11yErrorFlagged = new WeakSet();
  const a11yErrorAnnounced = new WeakSet();
  const a11yFallbackDirty = new WeakMap();
  let a11yAnnouncer = null;
  let a11yAnnounceTimer = null;
  let a11yAnnouncedField = null;
  let a11yErrorListenersBound = false;

  const ensureErrorAnnouncer = () => {
    if (a11yAnnouncer && document.body?.contains(a11yAnnouncer)) return a11yAnnouncer;
    if (!document.body) return null;
    a11yAnnouncer = document.createElement('div');
    a11yAnnouncer.setAttribute('aria-live', 'polite');
    a11yAnnouncer.className = 'rf-visually-hidden';
    document.body.append(a11yAnnouncer);
    return a11yAnnouncer;
  };

  const linkFieldErrorDesc = (el, shown) => {
    const errorId = el?.dataset?.error;
    if (!errorId) return;
    const ids = (el.getAttribute('aria-describedby') || '').split(/\s+/).filter((id) => id && id !== errorId);
    if (shown) ids.push(errorId);
    if (ids.length) el.setAttribute('aria-describedby', ids.join(' '));
    else el.removeAttribute('aria-describedby');
  };

  const spokenText = (node) => {
    if (!node) return '';
    const copy = node.cloneNode(true);
    copy.querySelectorAll?.('[aria-hidden="true"]').forEach((n) => n.remove());
    copy.querySelectorAll?.('[role="img"][aria-label]').forEach((n) => {
      n.replaceWith(`${n.getAttribute('aria-label')}: `);
    });
    return (copy.textContent || '').replace(/\s+/g, ' ').trim();
  };

  const syncFieldAriaInvalid = (el, announce = false, forceInvalid = false) => {
    if (!el || !el.matches?.('input[data-error], select[data-error], textarea[data-error]')) return;
    let invalid = Boolean(forceInvalid && el.validity && !el.validity.valid);
    if (!invalid) {
      if (supportsUserInvalid) {
        invalid = el.matches(':user-invalid');
      } else {
        const st = a11yFallbackDirty.get(el);
        if (st?.hasInteracted && st?.hasBlurred && el.validity) {
          invalid = !el.validity.valid;
        }
      }
    }
    el.classList.toggle('user-invalid-fallback', Boolean(invalid && (!supportsUserInvalid || !el.matches(':user-invalid'))));
    if (invalid) {
      if (announce && !a11yErrorAnnounced.has(el)) {
        const errEl = document.getElementById(el.dataset.error);
        const live = ensureErrorAnnouncer();
        if (errEl && live) {
          const lbl = el.labels?.[0] ? spokenText(el.labels[0]) : '';
          const msg = spokenText(errEl);
          clearTimeout(a11yAnnounceTimer);
          live.textContent = '';
          a11yAnnouncedField = el;
          a11yAnnounceTimer = setTimeout(() => {
            live.textContent = lbl ? `${lbl}: ${msg}` : msg;
          }, 500);
          a11yErrorAnnounced.add(el);
        }
      }
      el.setAttribute('aria-invalid', 'true');
      linkFieldErrorDesc(el, true);
      a11yErrorFlagged.add(el);
    } else if (a11yErrorFlagged.has(el) || el.getAttribute('aria-invalid') !== 'true') {
      el.setAttribute('aria-invalid', 'false');
      linkFieldErrorDesc(el, false);
      a11yErrorFlagged.delete(el);
      a11yErrorAnnounced.delete(el);
      if (a11yAnnouncedField === el && a11yAnnouncer) {
        clearTimeout(a11yAnnounceTimer);
        a11yAnnouncer.textContent = '';
      }
    }
    if (!supportsHas) {
      for (const sel of ['.rf-w45-field-group', '.rf-w52-form-section']) {
        const grp = el.closest?.(sel);
        if (grp) {
          grp.classList.toggle('has-error-fallback', Boolean(grp.querySelector(':is(:user-invalid, .user-invalid-fallback)')));
        }
      }
    }
  };

  const initAccessibleErrorSync = (root = document) => {
    for (const el of root.querySelectorAll?.('input[data-error], select[data-error], textarea[data-error]') || []) {
      syncFieldAriaInvalid(el, false);
    }
    if (a11yErrorListenersBound) return;
    a11yErrorListenersBound = true;

    document.addEventListener('blur', (e) => {
      const t = e.target;
      if (!supportsUserInvalid && t?.dataset?.error) {
        const st = a11yFallbackDirty.get(t) || { hasInteracted: false, hasBlurred: false };
        st.hasBlurred = true;
        a11yFallbackDirty.set(t, st);
      }
      syncFieldAriaInvalid(t, true);
    }, true);

    document.addEventListener('input', (e) => {
      const t = e.target;
      if (!supportsUserInvalid && t?.dataset?.error) {
        const st = a11yFallbackDirty.get(t) || { hasInteracted: false, hasBlurred: false };
        st.hasInteracted = true;
        a11yFallbackDirty.set(t, st);
      }
      if (t?.dataset?.error || a11yErrorFlagged.has(t) || t?.hasAttribute?.('aria-invalid')) syncFieldAriaInvalid(t, false);
    });

    document.addEventListener('change', (e) => {
      const t = e.target;
      if (!supportsUserInvalid && t?.dataset?.error) {
        a11yFallbackDirty.set(t, { hasInteracted: true, hasBlurred: true });
      }
      syncFieldAriaInvalid(t, true);
    }, true);

    document.addEventListener('invalid', (e) => {
      const t = e.target;
      if (!t?.dataset?.error) return;
      if (!supportsUserInvalid) {
        a11yFallbackDirty.set(t, { hasInteracted: true, hasBlurred: true });
      }
      a11yErrorAnnounced.add(t);
      syncFieldAriaInvalid(t, false, true);
    }, true);

    document.addEventListener('reset', (e) => {
      const form = e.target;
      setTimeout(() => {
        for (const el of form?.elements || []) {
          a11yFallbackDirty.delete(el);
          el.classList?.remove?.('user-invalid-fallback');
          syncFieldAriaInvalid(el, false);
        }
        form?.querySelectorAll?.('.has-error-fallback')?.forEach?.((c) => c.classList.remove('has-error-fallback'));
      });
    }, true);

    document.addEventListener('click', (e) => {
      const btn = e.target?.closest?.('.rf-w52-flyout button[data-flyout-select][data-flyout-value]');
      if (!btn) return;
      const sel = document.getElementById(btn.dataset.flyoutSelect);
      if (sel && 'value' in sel) {
        sel.value = btn.dataset.flyoutValue;
        sel.dispatchEvent(new Event('change', { bubbles: true }));
      }
      const pop = btn.closest('[popover]');
      if (pop && typeof pop.hidePopover === 'function' && pop.matches?.(':popover-open')) {
        pop.hidePopover();
      }
    });
  };

  const copyFromTarget = async (button, targetEl) => {
    if (!button || !targetEl) return;
    const preferRawText =
      targetEl.classList?.contains('rf-mid-ellipsis') ||
      targetEl.classList?.contains('rf-w30-mid-ellipsis') ||
      targetEl.classList?.contains('rf-single-line-expr');
    const text = targetEl.matches('input, textarea')
      ? targetEl.value
      : ((preferRawText ? targetEl.textContent : (targetEl.innerText || targetEl.textContent)) || '').trim();
    if (!text) return;
    try {
      await navigator.clipboard.writeText(text);
      reportCopyOutcome(button, true);
    } catch {
      reportCopyOutcome(button, legacyCopy(text));
    }
  };

  const applyWasmPreset = (form, source, cfg) => {
    if (!form) return;
    const setField = (name, val) => {
      const el = form.elements?.namedItem?.(name);
      if (el && 'value' in el) el.value = String(val);
    };
    setField('preset', cfg.preset);
    setField('plugin_name', cfg.name);
    setField('max_fuel', cfg.fuel);
    setField('gate_header_name', cfg.gateHeaderName || '');
    setField('gate_header_value', cfg.gateHeaderValue || '');
    setField('response_header_name', cfg.respHeaderName || '');
    setField('response_header_value', cfg.respHeaderValue || '');
    setField('redirect_location', cfg.redirect || '');
    if (form.id) {
      for (const btn of document.querySelectorAll(`button[commandfor="${CSS.escape(form.id)}"][command^="--wasm-preset-"]`)) {
        btn.setAttribute('aria-pressed', btn === source ? 'true' : 'false');
      }
    }
  };

  const customCommandRegistry = {
    '--wasm-preset-header-stamp': (target, source) => applyWasmPreset(target, source, {
      preset: 'header_stamp',
      name: 'edge-header-stamp',
      fuel: 50000,
      respHeaderName: 'X-RawGo-Wasm-Edge',
      respHeaderValue: 'enforced-v1',
    }),
    '--wasm-preset-gate-header': (target, source) => applyWasmPreset(target, source, {
      preset: 'require_gate_header',
      name: 'edge-zero-trust-gate',
      fuel: 50000,
      gateHeaderName: 'X-Canary-Pass',
      gateHeaderValue: 'allow-2026',
    }),
    '--wasm-preset-canary-redirect': (target, source) => applyWasmPreset(target, source, {
      preset: 'canary_redirect',
      name: 'edge-canary-redirect',
      fuel: 50000,
      redirect: 'https://canary.internal.example/v2',
    }),
    '--wasm-preset-fuel-trap': (target, source) => applyWasmPreset(target, source, {
      preset: 'infinite_loop',
      name: 'edge-fuel-exhaustion-guard',
      fuel: 400,
    }),
    '--toggle-waterfalls': (target, source) => {
      const items = [...(target?.querySelectorAll?.('details') || [])];
      if (!items.length) return;
      const nextOpen = source ? source.getAttribute('aria-expanded') !== 'true' : items.some((d) => !d.open);
      for (const d of items) d.open = nextOpen;
      if (source) {
        source.setAttribute('aria-expanded', nextOpen ? 'true' : 'false');
        source.textContent = nextOpen ? 'Collapse Spans' : 'Expand Spans';
      }
    },
    '--toggle-all': (target, source) => {
      if (!target) return;
      const direct = target.querySelectorAll(':scope > details');
      const items = direct.length ? direct : target.querySelectorAll('details');
      if (!items.length) return;
      const shouldExpand = source
        ? source.getAttribute('aria-expanded') !== 'true'
        : Array.prototype.some.call(items, (d) => !d.open);
      for (const details of items) {
        details.open = shouldExpand;
      }
      if (source) {
        source.setAttribute('aria-expanded', String(shouldExpand));
      }
    },
    '--sort': (table, source) => {
      if (!(table instanceof HTMLTableElement) || table.classList.contains('rf-w70-table') || table.classList.contains('rf-w74-table') || table.classList.contains('rf-w95-sortable-table') || !source) return;
      const th = source.closest('th[scope="col"]');
      const tbody = table.tBodies?.[0];
      if (!th || !tbody) return;
      const headerRow = th.parentElement;
      const headers = [...(headerRow?.children || [])];
      const colIdx = headers.indexOf(th);
      if (colIdx < 0) return;

      const isNumeric = th.dataset.type === 'number';
      const currentSort = th.getAttribute('aria-sort');
      const nextDir = currentSort === 'ascending' ? 'descending' : 'ascending';

      for (const h of headers) {
        if (h !== th) h.removeAttribute('aria-sort');
      }
      th.setAttribute('aria-sort', nextDir);

      const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });
      const rows = [...tbody.rows];
      const mult = nextDir === 'ascending' ? 1 : -1;

      rows.sort((ra, rb) => {
        const ca = ra.cells[colIdx];
        const cb = rb.cells[colIdx];
        if (!ca || !cb) return 0;
        if (isNumeric) {
          const na = Number(ca.dataset.value ?? ca.textContent.trim());
          const nb = Number(cb.dataset.value ?? cb.textContent.trim());
          return ((Number.isFinite(na) ? na : 0) - (Number.isFinite(nb) ? nb : 0)) * mult;
        }
        const sa = (ca.dataset.value ?? ca.textContent ?? '').trim();
        const sb = (cb.dataset.value ?? cb.textContent ?? '').trim();
        return collator.compare(sa, sb) * mult;
      });

      const applyDomMove = () => {
        for (const row of rows) {
          if (typeof tbody.moveBefore === 'function') {
            tbody.moveBefore(row, null);
          } else {
            tbody.appendChild(row);
          }
        }
      };

      const reducedMotion = window.matchMedia?.('(prefers-reduced-motion: reduce)')?.matches;
      if (!reducedMotion && table.hasAttribute('data-view-transition') && typeof table.startViewTransition === 'function') {
        const vt = table.startViewTransition(applyDomMove);
        vt?.ready?.catch?.(() => {});
        vt?.finished?.catch?.(() => {});
        vt?.updateCallbackDone?.catch?.(() => {});
      } else {
        applyDomMove();
      }

      const statusId = table.dataset.sortStatus;
      const statusEl = statusId ? document.getElementById(statusId) : null;
      if (statusEl) {
        const colName = (th.dataset.sortLabel || source.textContent || 'column').replace(/[↕↑↓]/g, '').trim();
        statusEl.textContent = `Sorted by ${colName}, ${nextDir}, ${rows.length} rows`;
      }
    },
    '--sandbox-preset-ptrace': (form, source) => {
      if (!(form instanceof HTMLFormElement)) return;
      const setF = (n, v) => { const el = form.elements?.namedItem?.(n); if (el && 'value' in el) el.value = v; };
      setF('category', 'syscall');
      setF('syscall', 'ptrace');
      setF('target_path', '');
      setF('target_port', '443');
      if (form.id) {
        for (const b of document.querySelectorAll(`button[commandfor="${CSS.escape(form.id)}"][command^="--sandbox-preset-"]`)) {
          b.setAttribute('aria-pressed', b === source ? 'true' : 'false');
        }
      }
    },
    '--sandbox-preset-etc-shadow': (form, source) => {
      if (!(form instanceof HTMLFormElement)) return;
      const setF = (n, v) => { const el = form.elements?.namedItem?.(n); if (el && 'value' in el) el.value = v; };
      setF('category', 'file_write');
      setF('syscall', '');
      setF('target_path', '/etc/shadow');
      setF('target_port', '443');
      if (form.id) {
        for (const b of document.querySelectorAll(`button[commandfor="${CSS.escape(form.id)}"][command^="--sandbox-preset-"]`)) {
          b.setAttribute('aria-pressed', b === source ? 'true' : 'false');
        }
      }
    },
    '--sandbox-preset-allowed-tmp': (form, source) => {
      if (!(form instanceof HTMLFormElement)) return;
      const setF = (n, v) => { const el = form.elements?.namedItem?.(n); if (el && 'value' in el) el.value = v; };
      setF('category', 'file_write');
      setF('syscall', '');
      setF('target_path', '/tmp/worker-spool.json');
      setF('target_port', '443');
      if (form.id) {
        for (const b of document.querySelectorAll(`button[commandfor="${CSS.escape(form.id)}"][command^="--sandbox-preset-"]`)) {
          b.setAttribute('aria-pressed', b === source ? 'true' : 'false');
        }
      }
    },
    '--toggle-found-panel': (target, source) => {
      if (!target) return;
      const willOpen = Boolean(target.hidden);
      if (willOpen) {
        target.removeAttribute('hidden');
      } else {
        target.setAttribute('hidden', 'until-found');
      }
      const nextExpanded = willOpen ? 'true' : 'false';
      if (source) source.setAttribute('aria-expanded', nextExpanded);
      if (target.id) {
        for (const b of document.querySelectorAll(`button[command="--toggle-found-panel"][commandfor="${CSS.escape(target.id)}"], button[aria-controls="${CSS.escape(target.id)}"]`)) {
          b.setAttribute('aria-expanded', nextExpanded);
        }
      }
    },
    '--cic-preset-quorum': (form, source) => applyWave22FormPreset(form, source, '--cic-preset-', {
      preset: 'certified_dependent_quorum_witness',
      certificate_label: 'prod-quorum-dependent-witness',
    }),
    '--cic-preset-forgery': (form, source) => applyWave22FormPreset(form, source, '--cic-preset-', {
      preset: 'ill_typed_self_approval_forgery',
      certificate_label: 'forged-self-cosign-attempt',
    }),
    '--cic-preset-paradox': (form, source) => applyWave22FormPreset(form, source, '--cic-preset-', {
      preset: 'non_positive_impredicative_paradox',
      certificate_label: 'girard-paradox-inductive-drill',
    }),
    '--cbf-preset-clamp': (form, source) => applyWave22FormPreset(form, source, '--cbf-preset-', {
      preset: 'boundary_oom_minimally_invasive_clamp',
      filter_name: 'edge-host-oom-cbf-shield',
      class_k_alpha: '0.45',
      nominal_admit_scale: '1.00',
      nominal_compact_boost: '0.10',
    }),
    '--cbf-preset-nominal': (form, source) => applyWave22FormPreset(form, source, '--cbf-preset-', {
      preset: 'nominal_interior_pass_through',
      filter_name: 'edge-host-interior-pass',
      class_k_alpha: '0.45',
      nominal_admit_scale: '0.85',
      nominal_compact_boost: '0.10',
    }),
    '--koopman-preset-runaway': (form, source) => applyWave22FormPreset(form, source, '--koopman-preset-', {
      preset: 'supercritical_hopf_queue_runaway',
      observable_window: 'ingress-p99-hopf-window',
      forecast_steps: '12',
      saturation_queue_ms: '85',
    }),
    '--koopman-preset-flutter': (form, source) => applyWave22FormPreset(form, source, '--koopman-preset-', {
      preset: 'undamped_oscillatory_flutter_mode',
      observable_window: 'autoscaler-flutter-limit-cycle',
      forecast_steps: '12',
      saturation_queue_ms: '85',
    }),
    '--rg-preset-fenced': (form, source) => applyWave22FormPreset(form, source, '--rg-preset-', {
      preset: 'expand_contract_fenced_non_interference',
      choreography_name: 'expand-contract-canary-3worker',
    }),
    '--rg-preset-drop': (form, source) => applyWave22FormPreset(form, source, '--rg-preset-', {
      preset: 'destructive_column_drop_mid_cutover',
      choreography_name: 'uncoordinated-drop-column-drill',
    }),
    '--coalition-preset-core': (form, source) => applyWave22FormPreset(form, source, '--coalition-preset-', {
      preset: 'certified_submodular_core_nucleolus',
      pool_name: 'nvme-gpu-shared-pool-v31',
    }),
    '--coalition-preset-leastcore': (form, source) => applyWave22FormPreset(form, source, '--coalition-preset-', {
      preset: 'empty_core_positive_least_core_epsilon',
      pool_name: 'chassis-step-leastcore-drill',
    }),
    '--coalition-preset-defect': (form, source) => applyWave22FormPreset(form, source, '--coalition-preset-', {
      preset: 'blocking_subcoalition_defection_subsidy',
      pool_name: 'flat-tariff-subsidy-drill',
    }),
    '--coalition-filter-all': (target, source) => {
      if (!(target instanceof HTMLElement)) return;
      target.dataset.filterMode = 'all';
      if (target.id) {
        for (const btn of document.querySelectorAll(`button[commandfor="${CSS.escape(target.id)}"][command^="--coalition-filter-"]`)) {
          btn.setAttribute('aria-pressed', btn === source ? 'true' : 'false');
        }
      }
      const statusEl = target.querySelector('[data-coalition-filter-status]');
      if (statusEl) {
        const total = target.querySelectorAll('tbody tr').length;
        statusEl.textContent = `Showing all ${total} proper sub-coalitions`;
      }
    },
    '--coalition-filter-tight': (target, source) => {
      if (!(target instanceof HTMLElement)) return;
      target.dataset.filterMode = 'tight';
      if (target.id) {
        for (const btn of document.querySelectorAll(`button[commandfor="${CSS.escape(target.id)}"][command^="--coalition-filter-"]`)) {
          btn.setAttribute('aria-pressed', btn === source ? 'true' : 'false');
        }
      }
      const statusEl = target.querySelector('[data-coalition-filter-status]');
      if (statusEl) {
        const tightCnt = target.querySelectorAll('tbody tr[data-tight="true"]').length;
        statusEl.textContent = `Filtered to ${tightCnt} tight or blocking sub-coalition(s)`;
      }
    },
  };

  function applyWave22FormPreset(form, source, prefix, fields) {
    if (!(form instanceof HTMLFormElement)) return;
    for (const [name, value] of Object.entries(fields)) {
      const el = form.elements?.namedItem?.(name);
      if (el && 'value' in el) el.value = String(value);
    }
    if (form.id) {
      for (const btn of document.querySelectorAll(`button[commandfor="${CSS.escape(form.id)}"][command^="${prefix}"]`)) {
        btn.setAttribute('aria-pressed', btn === source ? 'true' : 'false');
      }
    }
  }

  const supportsCustomCommandInvoker = typeof HTMLButtonElement !== 'undefined' && Object.hasOwn(HTMLButtonElement.prototype, 'commandForElement');
  if (!globalThis.CommandEvent) {
    globalThis.CommandEvent = class CommandEvent extends Event {
      constructor(type, { source, command, ...options } = {}) {
        super(type, options);
        this.source = source;
        this.command = command;
      }
    };
  }
  if (!supportsCustomCommandInvoker) {
    document.addEventListener('click', (event) => {
      const button = event.composedPath().find((el) => el.matches?.('button[commandfor][command^="--"]'));
      if (!button) return;
      const target = document.getElementById(button.getAttribute('commandfor') || '');
      const command = button.getAttribute('command') || '';
      if (target && command) {
        target.dispatchEvent(new globalThis.CommandEvent('command', { command, source: button }));
      }
    });
  }

  document.addEventListener(
    'command',
    (event) => {
      const command = typeof event.command === 'string' ? event.command : '';
      if (!command.startsWith('--')) return;
      const target = event.composedPath?.()?.[0] instanceof Element ? event.composedPath()[0] : event.target;
      const source = event.source;
      if (command.startsWith('--copy')) {
        if (source instanceof Element && source.classList.contains('rf-w95-copy-btn')) return;
        void copyFromTarget(source, target);
        return;
      }
      const action = customCommandRegistry[command];
      if (action && target instanceof Element) {
        action(target, source);
      }
    },
    { capture: true }
  );

  document.addEventListener('beforematch', (event) => {
    const panel = event.target instanceof Element ? event.target.closest('.rf-searchable-panel') : null;
    if (!panel || !panel.id) return;
    for (const btn of document.querySelectorAll(`button[command="--toggle-found-panel"][commandfor="${CSS.escape(panel.id)}"], button[aria-controls="${CSS.escape(panel.id)}"]`)) {
      btn.setAttribute('aria-expanded', 'true');
    }
  });

  // =========================================================================
  // 1. SIDEBAR COLLAPSE (DESKTOP) & OFF-CANVAS DRAWER (MOBILE / ZOOM)
  // =========================================================================
  const syncCollapseButtons = () => {
    const collapsed = document.body.classList.contains('rf-sidebar-collapsed');
    for (const btn of document.querySelectorAll('[data-rf-collapse-sidebar]')) {
      btn.setAttribute('aria-expanded', collapsed ? 'false' : 'true');
    }
  };

  const restoreDesktopSidebarPreference = () => {
    try {
      if (window.localStorage?.getItem(SIDEBAR_STORAGE_KEY) === '1') {
        document.body.classList.add('rf-sidebar-collapsed');
      }
    } catch {
      // Ignore storage restrictions
    }
    syncCollapseButtons();
  };

  const syncDrawerAccessibility = () => {
    const sidebar = document.getElementById('layout-menu');
    const pageShell = document.querySelector('.rf-layout-page');
    const backdrop = document.getElementById('rf-menu-backdrop');
    if (!sidebar || !pageShell) return;

    const isNarrow = window.innerWidth < DESKTOP_BREAKPOINT_PX;
    const isExpanded = document.body.classList.contains('rf-menu-expanded');

    for (const btn of document.querySelectorAll('[data-rf-toggle-menu]')) {
      btn.setAttribute('aria-expanded', isNarrow && isExpanded ? 'true' : 'false');
    }

    if (!isNarrow) {
      if (isExpanded) {
        document.body.classList.remove('rf-menu-expanded');
      }
      sidebar.removeAttribute('inert');
      sidebar.removeAttribute('role');
      sidebar.removeAttribute('aria-modal');
      pageShell.removeAttribute('inert');
      if (backdrop) backdrop.hidden = true;
      return;
    }

    if (isExpanded) {
      sidebar.removeAttribute('inert');
      sidebar.setAttribute('role', 'dialog');
      sidebar.setAttribute('aria-modal', 'true');
      pageShell.setAttribute('inert', '');
      if (backdrop) backdrop.hidden = false;
    } else {
      sidebar.setAttribute('inert', '');
      sidebar.removeAttribute('role');
      sidebar.removeAttribute('aria-modal');
      pageShell.removeAttribute('inert');
      if (backdrop) backdrop.hidden = true;
    }
  };

  const setMobileMenuOpen = (open, restoreFocusToToggle = false) => {
    document.body.classList.toggle('rf-menu-expanded', Boolean(open));
    syncDrawerAccessibility();
    if (open) {
      const closeBtn = document.querySelector('#layout-menu [data-rf-close-menu], #layout-menu a.menu-link');
      if (closeBtn && typeof closeBtn.focus === 'function') {
        closeBtn.focus({ preventScroll: true });
      }
    } else if (restoreFocusToToggle) {
      const toggleBtn = document.querySelector('[data-rf-toggle-menu]');
      if (toggleBtn && typeof toggleBtn.focus === 'function') {
        toggleBtn.focus({ preventScroll: true });
      }
    }
  };

  restoreDesktopSidebarPreference();
  syncDrawerAccessibility();
  window.addEventListener('resize', syncDrawerAccessibility, { passive: true });

  // =========================================================================
  // 2. DELEGATED INTERACTIONS (SURVIVE SDSPA OUTLET SWAPS CLEANLY)
  // =========================================================================
  document.addEventListener('click', (ev) => {
    const target = ev.target instanceof Element ? ev.target : null;
    if (!target) return;

    // Skip link -> focus page heading (#page-heading) or #main-content
    const skipLink = target.closest('a.skip-link');
    if (skipLink) {
      const heading = document.getElementById('page-heading') || document.getElementById('main-content');
      if (heading && typeof heading.focus === 'function') {
        ev.preventDefault();
        if (!heading.hasAttribute('tabindex')) heading.setAttribute('tabindex', '-1');
        heading.focus();
      }
      return;
    }

    // Mobile drawer toggle
    const menuToggle = target.closest('[data-rf-toggle-menu]');
    if (menuToggle) {
      const nextOpen = !document.body.classList.contains('rf-menu-expanded');
      setMobileMenuOpen(nextOpen, !nextOpen);
      return;
    }

    // Mobile drawer close button or backdrop
    const menuClose = target.closest('[data-rf-close-menu]');
    if (menuClose) {
      setMobileMenuOpen(false, true);
      return;
    }

    // Close mobile drawer when selecting a sidebar link on narrow viewports
    if (window.innerWidth < DESKTOP_BREAKPOINT_PX && document.body.classList.contains('rf-menu-expanded')) {
      const navLink = target.closest('#layout-menu a[href]');
      if (navLink) {
        setMobileMenuOpen(false, false);
      }
    }

    // Desktop sidebar collapse toggle
    const collapseBtn = target.closest('[data-rf-collapse-sidebar]');
    if (collapseBtn) {
      const collapsed = document.body.classList.toggle('rf-sidebar-collapsed');
      try {
        window.localStorage?.setItem(SIDEBAR_STORAGE_KEY, collapsed ? '1' : '0');
      } catch {
        // Ignore storage restrictions
      }
      syncCollapseButtons();
      return;
    }

    // Password reveal toggle
    const pwToggle = target.closest('[data-rf-toggle-password]');
    if (pwToggle) {
      const targetId = pwToggle.getAttribute('data-rf-toggle-password');
      const input = targetId ? document.getElementById(targetId) : null;
      if (!input) return;
      const showing = input.type === 'text';
      input.type = showing ? 'password' : 'text';
      pwToggle.setAttribute('aria-pressed', showing ? 'false' : 'true');
      pwToggle.textContent = showing ? 'Show' : 'Hide';
      return;
    }

    // Native <dialog> open (plus fallback for declarative Invoker Commands when commandForElement is unavailable)
    const supportsInvokerCommands = typeof HTMLButtonElement !== 'undefined' && 'commandForElement' in HTMLButtonElement.prototype;
    const dlgOpener = target.closest('[data-rf-open-dialog]') ||
      (!supportsInvokerCommands ? target.closest('button[command="show-modal"][commandfor]') : null);
    if (dlgOpener) {
      const dlgId = dlgOpener.getAttribute('data-rf-open-dialog') || dlgOpener.getAttribute('commandfor');
      const dlg = dlgId ? document.getElementById(dlgId) : null;
      if (dlg && typeof dlg.showModal === 'function' && !dlg.open) {
        dlg.showModal();
      }
      return;
    }

    // Native <dialog> close (plus fallback for command="close" when commandForElement is unavailable)
    const dlgCloser = target.closest('[data-rf-close-dialog]') ||
      (!supportsInvokerCommands ? target.closest('button[command="close"][commandfor]') : null);
    if (dlgCloser) {
      const targetId = dlgCloser.getAttribute('commandfor');
      const dlg = (targetId ? document.getElementById(targetId) : null) || dlgCloser.closest('dialog');
      if (dlg && dlg.open) dlg.close('cancel');
    }
  });

  document.addEventListener('keydown', (ev) => {
    if (ev.key === 'Escape' && document.body.classList.contains('rf-menu-expanded')) {
      ev.preventDefault();
      setMobileMenuOpen(false, true);
    }
  });

  document.addEventListener('change', (ev) => {
    const target = ev.target instanceof Element ? ev.target : null;
    if (!target) return;

    // Auto-submit GET filter/switcher forms (using SDSPA when available)
    if (target.matches('[data-rf-autosubmit]')) {
      const form = target.closest('form');
      if (!form) return;
      const method = (form.getAttribute('method') || 'get').toUpperCase();
      if (method === 'GET' && window.RawGoSDSPA && typeof window.RawGoSDSPA.navigate === 'function') {
        const u = new URL(form.getAttribute('action') || window.location.pathname, window.location.origin);
        const fd = new FormData(form);
        for (const [k, v] of fd.entries()) {
          if (typeof v === 'string') u.searchParams.set(k, v);
        }
        void window.RawGoSDSPA.navigate(u.pathname + u.search);
      } else if (typeof form.requestSubmit === 'function') {
        form.requestSubmit();
      } else {
        form.submit();
      }
      return;
    }

    // Sync branch input, service slug suggestion, and matching deployment profile when repository changes
    if (target.matches('[data-rf-repo-select]')) {
      const branchId = target.getAttribute('data-rf-repo-select');
      const branchInput = branchId ? document.getElementById(branchId) : null;
      const opt = target.selectedOptions?.[0];
      const nextBranch = opt?.getAttribute('data-branch');
      if (branchInput && nextBranch) {
        branchInput.value = nextBranch;
      }
      const repoSlug = (opt?.getAttribute('data-repo-slug') || '').trim();
      if (repoSlug) {
        const shortName = repoSlug.includes('/') ? repoSlug.split('/').pop() : repoSlug;
        const svcNameInput = document.getElementById('svc-name');
        if (svcNameInput && !svcNameInput.value.trim() && shortName) {
          svcNameInput.value = shortName;
        }
        const fwSelect = document.getElementById('svc-fw');
        if (fwSelect) {
          const low = repoSlug.toLowerCase();
          for (const fw of ['nexosjs', 'rawpress', 'rawnode', 'rawrust', 'rawphp', 'rawcpp', 'rawpy', 'rawgo']) {
            if (low.includes(fw)) {
              const matchOpt = fwSelect.querySelector(`option[value="${fw}"]`);
              if (matchOpt) {
                fwSelect.value = fw;
                syncServiceCompositionModes(fwSelect);
              }
              break;
            }
          }
        }
      }
      return;
    }

    // Sync composition mode options when deployment profile (#svc-fw) changes
    if (target.id === 'svc-fw') {
      syncServiceCompositionModes(target);
      return;
    }

    if (target.id === 'dep-env') {
      const branchInput = document.getElementById('dep-branch');
      const opt = target.selectedOptions?.[0];
      const svcBranch = opt?.getAttribute('data-branch');
      if (branchInput && svcBranch) {
        branchInput.value = svcBranch;
      }
    }
  });

  const syncServiceCompositionModes = (fwSelect) => {
    const modeSelect = document.getElementById('svc-mode');
    if (!fwSelect || !modeSelect) return;
    const opt = fwSelect.selectedOptions?.[0];
    const rawModes = (opt?.getAttribute('data-modes') || '').split(',').map((s) => s.trim()).filter(Boolean);
    const prevVal = modeSelect.value;
    modeSelect.replaceChildren();
    const defOpt = document.createElement('option');
    defOpt.value = '';
    defOpt.textContent = rawModes.length > 0 ? `Profile default (${rawModes[0]})` : 'Profile default';
    modeSelect.appendChild(defOpt);
    for (const m of rawModes) {
      const o = document.createElement('option');
      o.value = m;
      o.textContent = m;
      if (m === prevVal) o.selected = true;
      modeSelect.appendChild(o);
    }
  };

  // =========================================================================
  // 3. FORM VALIDATION AFTER INTERACTION & DIALOG FALLBACKS
  // =========================================================================
  const syncParentSectionError = (ctrl) => {
    if (supportsHas) return;
    const section = ctrl.closest?.('.rf-form-section');
    if (!section) return;
    const hasInvalid = Boolean(section.querySelector(':is(:user-invalid, .user-invalid-fallback)'));
    section.classList.toggle('has-error-fallback', hasInvalid);
  };

  const flaggedInvalid = new WeakSet();

  const syncFieldValidity = (input) => {
    const errId = input.dataset?.error;
    const errEl = errId ? document.getElementById(errId) : null;
    if (input.disabled || input.validity.valid) {
      flaggedInvalid.delete(input);
      input.setAttribute('aria-invalid', 'false');
      if (errId) {
        const tokens = (input.getAttribute('aria-describedby') || '').split(/\s+/).filter((t) => t && t !== errId);
        if (tokens.length) input.setAttribute('aria-describedby', tokens.join(' '));
        else input.removeAttribute('aria-describedby');
      }
      if (errEl) {
        errEl.textContent = '';
        errEl.hidden = true;
      }
      syncParentSectionError(input);
      return true;
    }

    flaggedInvalid.add(input);
    input.setAttribute('aria-invalid', 'true');
    if (errId) {
      const tokens = new Set((input.getAttribute('aria-describedby') || '').split(/\s+/).filter(Boolean));
      tokens.add(errId);
      input.setAttribute('aria-describedby', [...tokens].join(' '));
    }
    if (errEl) {
      errEl.textContent = input.dataset.errorMsg || input.validationMessage || 'Please enter a valid value.';
      errEl.hidden = false;
    }
    syncParentSectionError(input);
    return false;
  };

  const supportsFocusGroup =
    typeof HTMLElement !== 'undefined' && Object.hasOwn(HTMLElement.prototype, 'focusGroup');
  const boundTabContainers = new WeakSet();

  const selectAccessibleTab = (tabsRoot, selectedTab, { focus = false, scroll = true } = {}) => {
    if (!tabsRoot || !selectedTab) return;
    const tablist = tabsRoot.querySelector('[role="tablist"]');
    if (!tablist) return;
    const tabs = [...tablist.querySelectorAll('[role="tab"]')];
    const panels = [...tabsRoot.querySelectorAll('[role="tabpanel"]')];

    for (const tab of tabs) {
      const isSelected = tab === selectedTab;
      tab.setAttribute('aria-selected', isSelected ? 'true' : 'false');
      tab.toggleAttribute('focusgroupstart', isSelected);
      if (!supportsFocusGroup) {
        tab.tabIndex = isSelected ? 0 : -1;
      }
    }

    for (const panel of panels) {
      const isMatch = Boolean(selectedTab.id) && panel.getAttribute('aria-labelledby') === selectedTab.id;
      if (isMatch) {
        panel.hidden = false;
        panel.setAttribute('tabindex', '0');
      } else {
        panel.removeAttribute('tabindex');
        panel.hidden = 'until-found';
      }
    }

    if (scroll && typeof selectedTab.scrollIntoView === 'function') {
      try {
        selectedTab.scrollIntoView({ block: 'nearest', inline: 'nearest', container: 'nearest' });
      } catch {
        selectedTab.scrollIntoView({ block: 'nearest', inline: 'nearest' });
      }
    }
    if (focus && typeof selectedTab.focus === 'function') {
      selectedTab.focus({ preventScroll: true });
    }
  };

  const initAccessibleTabs = (root = document) => {
    for (const tabsRoot of root.querySelectorAll?.('[data-rf-tabs]') || []) {
      if (boundTabContainers.has(tabsRoot)) continue;
      boundTabContainers.add(tabsRoot);

      const tablist = tabsRoot.querySelector('[role="tablist"]');
      if (!tablist) continue;

      if (!supportsFocusGroup) {
        for (const tab of tablist.querySelectorAll('[role="tab"]')) {
          tab.tabIndex = tab.getAttribute('aria-selected') === 'true' ? 0 : -1;
        }
      }

      tablist.addEventListener('click', (ev) => {
        const tab = ev.target instanceof Element ? ev.target.closest('[role="tab"]') : null;
        if (tab && tablist.contains(tab)) {
          selectAccessibleTab(tabsRoot, tab);
        }
      });

      if (!supportsFocusGroup) {
        tablist.addEventListener('keydown', (ev) => {
          const current = ev.target instanceof Element ? ev.target.closest('[role="tab"]') : null;
          if (!current || !tablist.contains(current)) return;
          const tabs = [...tablist.querySelectorAll('[role="tab"]:not([disabled])')];
          if (tabs.length < 2) return;
          const idx = tabs.indexOf(current);
          if (idx < 0) return;
          const rtl = getComputedStyle(tablist).direction === 'rtl';
          const nextKey = rtl ? 'ArrowLeft' : 'ArrowRight';
          const prevKey = rtl ? 'ArrowRight' : 'ArrowLeft';
          let nextIdx = -1;
          if (ev.key === nextKey) nextIdx = (idx + 1) % tabs.length;
          else if (ev.key === prevKey) nextIdx = (idx - 1 + tabs.length) % tabs.length;
          else if (ev.key === 'Home') nextIdx = 0;
          else if (ev.key === 'End') nextIdx = tabs.length - 1;
          if (nextIdx >= 0) {
            ev.preventDefault();
            selectAccessibleTab(tabsRoot, tabs[nextIdx], { focus: true });
          }
        });
      }

      tabsRoot.addEventListener('beforematch', (ev) => {
        const panel = ev.target instanceof Element ? ev.target.closest('[role="tabpanel"]') : null;
        if (!panel || !tabsRoot.contains(panel)) return;
        const tabId = panel.getAttribute('aria-labelledby');
        const matchedTab = tabId ? document.getElementById(tabId) : null;
        if (matchedTab && tablist.contains(matchedTab)) {
          selectAccessibleTab(tabsRoot, matchedTab);
        }
      });
    }
  };

  const hydrateFormsAndDialogs = (root = document) => {
    const liveRegion = document.getElementById('rf-form-live');
    for (const form of root.querySelectorAll('form[data-rf-validate]')) {
      if (boundForms.has(form)) continue;
      boundForms.add(form);

      const controls = form.querySelectorAll('input, select, textarea');
      for (const ctrl of controls) {
        initialValues.set(ctrl, ctrl.value);
        ctrl.addEventListener('blur', () => {
          const changed = ctrl.value !== initialValues.get(ctrl);
          if (!changed && !ctrl.classList.contains('user-invalid-fallback')) return;
          if (!supportsUserInvalid) {
            ctrl.classList.toggle('user-invalid-fallback', !ctrl.validity.valid);
            ctrl.classList.toggle('user-valid-fallback', ctrl.validity.valid);
          }
          syncFieldValidity(ctrl);
        });
        ctrl.addEventListener('input', () => {
          if (flaggedInvalid.has(ctrl) || ctrl.getAttribute('aria-invalid') === 'true') {
            if (!supportsUserInvalid) {
              ctrl.classList.toggle('user-invalid-fallback', !ctrl.validity.valid);
              ctrl.classList.toggle('user-valid-fallback', ctrl.validity.valid);
            }
            syncFieldValidity(ctrl);
          }
        });
      }

      form.addEventListener('submit', (ev) => {
        let firstInvalid = null;
        let invalidCount = 0;
        for (const ctrl of form.querySelectorAll('input, select, textarea')) {
          if (ctrl.disabled) continue;
          if (!supportsUserInvalid) {
            ctrl.classList.toggle('user-invalid-fallback', !ctrl.validity.valid);
          }
          if (!syncFieldValidity(ctrl)) {
            invalidCount++;
            if (!firstInvalid) firstInvalid = ctrl;
          }
        }
        if (firstInvalid) {
          ev.preventDefault();
          firstInvalid.focus();
          if (liveRegion) {
            liveRegion.textContent = `Please correct ${invalidCount} highlighted field${invalidCount === 1 ? '' : 's'} before submitting.`;
          }
          return;
        }
        // Prevent accidental duplicate POST submissions once valid submission starts
        if ((form.getAttribute('method') || 'get').toLowerCase() === 'post') {
          const submitter = ev.submitter instanceof HTMLButtonElement ? ev.submitter : form.querySelector('button[type="submit"]');
          if (submitter && !submitter.disabled) {
            setTimeout(() => { submitter.disabled = true; }, 0);
          }
        }
      });
    }

    for (const dlg of root.querySelectorAll('dialog.rf-modal')) {
      if (dlg.dataset.rfReturnReset !== '1') {
        dlg.dataset.rfReturnReset = '1';
        dlg.addEventListener('close', () => {
          dlg.returnValue = '';
        });
      }
    }

    if (!supportsClosedBy) {
      const outsideDialog = (ev, dlg) => {
        const r = dlg.getBoundingClientRect();
        return ev.clientX < r.left || ev.clientX > r.right || ev.clientY < r.top || ev.clientY > r.bottom;
      };
      for (const dlg of root.querySelectorAll('dialog[closedby="any"]')) {
        if (boundDialogs.has(dlg)) continue;
        boundDialogs.add(dlg);
        let pressedOutside = false;
        dlg.addEventListener('pointerdown', (ev) => {
          pressedOutside = outsideDialog(ev, dlg);
        });
        dlg.addEventListener('pointerup', (ev) => {
          if (pressedOutside && outsideDialog(ev, dlg)) dlg.close('dismiss');
          pressedOutside = false;
        });
      }
    }

    if (!supportsNativeSwitch) {
      for (const sw of root.querySelectorAll('input[type="checkbox"][switch]')) {
        sw.setAttribute('role', 'switch');
        sw.setAttribute('aria-checked', String(sw.checked));
        sw.classList.add('rf-switch-fallback');
        if (sw.dataset.rfSwitchBound !== '1') {
          sw.dataset.rfSwitchBound = '1';
          sw.addEventListener('change', () => {
            sw.setAttribute('aria-checked', String(sw.checked));
          });
        }
      }
    }

    // Fallback for critical :has() child-state-based container styling in older browsers
    if (typeof CSS === 'undefined' || !CSS.supports || !CSS.supports('selector(:has(*))')) {
      for (const card of root.querySelectorAll('.rf-fault-drill-card')) {
        const toggle = card.querySelector('.rf-fault-switch');
        if (!toggle) continue;
        card.classList.toggle('is-fault-active', Boolean(toggle.checked));
        if (toggle.dataset.rfHasFallbackBound !== '1') {
          toggle.dataset.rfHasFallbackBound = '1';
          toggle.addEventListener('change', (ev) => {
            card.classList.toggle('is-fault-active', Boolean(ev.target.checked));
          });
        }
      }
    }

    // Feature-detected fallback for Declarative Invoker Commands (commandfor / command)
    if (typeof HTMLButtonElement !== 'undefined' && !('commandForElement' in HTMLButtonElement.prototype)) {
      for (const btn of root.querySelectorAll('button[commandfor][command]')) {
        if (btn.dataset.rfCmdBound === '1') continue;
        btn.dataset.rfCmdBound = '1';
        btn.addEventListener('click', () => {
          const target = document.getElementById(btn.getAttribute('commandfor') || '');
          const cmd = btn.getAttribute('command');
          if (!target) return;
          if (cmd === 'show-modal' && typeof target.showModal === 'function') target.showModal();
          else if (cmd === 'close' && typeof target.close === 'function') target.close('');
        });
      }
    }

    // Track single-line overflow state via ResizeObserver for browsers without style() or scroll() timelines
    if (singleLineResizeObserver) {
      for (const exprEl of root.querySelectorAll('.rf-single-line-expr')) {
        exprEl.classList.toggle('is-truncated', exprEl.scrollWidth > exprEl.clientWidth);
        if (!observedSingleLineOverflow.has(exprEl)) {
          observedSingleLineOverflow.add(exprEl);
          singleLineResizeObserver.observe(exprEl);
        }
      }
    }

    // Wave 8: Sync custom range sliders (--attr-min, --attr-max, --control-value, aria-valuetext & <output>)
    const syncRangeSlider = (slider) => {
      const minV = slider.getAttribute('min') || '0';
      const maxV = slider.getAttribute('max') || '100';
      const val = slider.value || '0';
      slider.style.setProperty('--attr-min', minV);
      slider.style.setProperty('--attr-max', maxV);
      slider.style.setProperty('--control-value', val);
      const unit = slider.getAttribute('data-rf-unit') || '%';
      const formatted = `${val}${unit}`;
      slider.setAttribute('aria-valuetext', formatted);
      const outId = slider.getAttribute('data-rf-range-output');
      const outEl = outId ? document.getElementById(outId) : null;
      if (outEl) outEl.textContent = formatted;
    };
    for (const sl of root.querySelectorAll('input[type="range"].rf-range-slider')) {
      syncRangeSlider(sl);
      if (sl.dataset.rfSliderBound !== '1') {
        sl.dataset.rfSliderBound = '1';
        sl.addEventListener('input', () => syncRangeSlider(sl));
      }
    }

    // Wave 8: Sync conic <progress class="rf-progress-ring"> --value when typed attr() is unsupported
    if (typeof CSS !== 'undefined' && !CSS.supports('width: attr(value type(<number>))')) {
      for (const ring of root.querySelectorAll('progress.rf-progress-ring')) {
        ring.style.setProperty('--value', ring.getAttribute('value') || '0');
        if (ring.dataset.rfRingObserved !== '1' && typeof MutationObserver !== 'undefined') {
          ring.dataset.rfRingObserved = '1';
          const obs = new MutationObserver(() => {
            ring.style.setProperty('--value', ring.getAttribute('value') || '0');
          });
          obs.observe(ring, { attributes: true, attributeFilter: ['value'] });
        }
      }
    }

    // Wave 9: Synchronize programmatic aria-invalid + aria-describedby with visual :user-invalid
    initAccessibleErrorSync(root);

    // Wave 10: Accessible Tabbed Interfaces (focusgroup="tablist nomemory" + hidden="until-found" + beforematch)
    initAccessibleTabs(root);

    // Wave 22: Searchable hidden="until-found" proof/eigenmode/interference panels + beforematch ARIA sync
    if (typeof HTMLElement !== 'undefined' && !('onbeforematch' in HTMLElement.prototype)) {
      for (const el of root.querySelectorAll?.('.rf-searchable-panel[hidden="until-found"]') || []) {
        el.removeAttribute('hidden');
        if (el.id) {
          for (const btn of document.querySelectorAll(`button[command="--toggle-found-panel"][commandfor="${CSS.escape(el.id)}"], button[aria-controls="${CSS.escape(el.id)}"]`)) {
            btn.setAttribute('aria-expanded', 'true');
          }
        }
      }
    }

    const svcFw = root.querySelector?.('#svc-fw');
    if (svcFw) syncServiceCompositionModes(svcFw);

    // Sync #dep-branch to selected #dep-env on initial form hydration if default
    const depEnv = root.querySelector?.('#dep-env');
    const depBranch = root.querySelector?.('#dep-branch');
    if (depEnv && depBranch && depBranch.value === 'main') {
      const svcBranch = depEnv.selectedOptions?.[0]?.getAttribute('data-branch');
      if (svcBranch) depBranch.value = svcBranch;
    }
  };

  // =========================================================================
  // 4. TENANT-SCOPED LIVE SSE STREAM & AUTHORITATIVE RECONNECT RECONCILIATION
  // =========================================================================
  let activeEs = null;
  let activeOrgId = '';
  let watchOpId = '';
  let lastLogSeq = 0;
  let connectionState = 'unknown'; // 'unknown' | 'connected' | 'reconnecting' | 'disconnected'
  let hadDisconnect = false;
  let routePollAbort = new AbortController();
  const seenEventIds = new Set();

  const rememberEventId = (id) => {
    if (!id) return true;
    if (seenEventIds.has(id)) return false;
    seenEventIds.add(id);
    if (seenEventIds.size > 512) {
      const oldest = seenEventIds.values().next().value;
      if (oldest) seenEventIds.delete(oldest);
    }
    return true;
  };

  const stateToTone = (state) => {
    switch (String(state || '').toLowerCase()) {
      case 'succeeded':
        return 'success';
      case 'accepted':
      case 'queued':
      case 'running':
        return 'info';
      case 'failed':
        return 'danger';
      case 'uncertain':
        return 'warning';
      default:
        return 'neutral';
    }
  };

  const renderSSEStatusBadges = () => {
    const badges = [
      document.getElementById('rf-sse-status-badge'),
      document.getElementById('rf-op-sse-status'),
    ];
    for (const el of badges) {
      if (!el) continue;
      if (connectionState === 'unknown') {
        el.hidden = true;
        el.textContent = '';
        continue;
      }
      el.hidden = false;
      if (connectionState === 'connected') {
        el.className = 'rf-badge rf-badge-success';
        el.textContent = 'Connected';
      } else if (connectionState === 'reconnecting') {
        el.className = 'rf-badge rf-badge-warning';
        el.textContent = 'Reconnecting';
      } else {
        el.className = 'rf-badge rf-badge-danger';
        el.textContent = 'Disconnected';
      }
    }
  };

  const appendSafeLogLine = (seq, step, level, msg) => {
    const logPre = document.getElementById('rf-live-op-logs');
    if (!logPre) return;
    const numSeq = Number(seq || 0);
    if (numSeq <= lastLogSeq) return;
    lastLogSeq = numSeq;
    logPre.setAttribute('data-last-seq', String(lastLogSeq));
    const line = `[#${String(numSeq).padStart(3, '0')}] [${String(level || 'info').toUpperCase()}] (${step || '-'}) ${msg || ''}\n`;
    logPre.appendChild(document.createTextNode(line));
    logPre.scrollTop = logPre.scrollHeight;
  };

  const applyWatchedOpProgress = (payload) => {
    if (!payload) return;
    const stateBadge = document.getElementById('rf-live-op-state');
    const stepText = document.getElementById('rf-live-op-step');
    const progBar = document.getElementById('rf-live-op-progress');
    const updatedText = document.getElementById('rf-live-op-updated');
    const st = payload.state ? String(payload.state) : '';
    const stLow = st.toLowerCase();

    if (stateBadge && st) {
      stateBadge.textContent = st;
      stateBadge.className = `rf-badge rf-badge-${stateToTone(st)}`;
    }
    if (stepText && (payload.step_display || payload.current_step || payload.error_code)) {
      stepText.textContent = String(
        payload.step_display ||
        (payload.error_code && stLow === 'failed' ? payload.error_code : payload.current_step)
      );
    }
    if (updatedText && payload.updated_at) {
      updatedText.textContent = String(payload.updated_at);
    }
    if (progBar && typeof payload.progress_pct !== 'undefined') {
      const pct = Math.max(0, Math.min(100, Number(payload.progress_pct || 0)));
      progBar.style.width = `${pct}%`;
      progBar.setAttribute('aria-valuenow', String(pct));
    }

    const isTerminal = stLow === 'succeeded' || stLow === 'failed' || stLow === 'cancelled' || stLow === 'uncertain';
    if (isTerminal) {
      const cancelForm = document.querySelector('[data-rf-cancel-op-form]');
      if (cancelForm) cancelForm.hidden = true;
    }

    if (stLow === 'succeeded') {
      if (payload.release_id) {
        const servingSpan = document.getElementById('rf-op-serving-status');
        if (servingSpan) {
          servingSpan.textContent = `Healthy cutover complete — release ${payload.release_id} is now serving live`;
          servingSpan.className = 'fw-semibold text-success';
        }
      }
      const completeStrip = document.getElementById('rf-op-complete-actions');
      if (completeStrip) completeStrip.hidden = false;
    }

    if (stLow === 'failed' || stLow === 'uncertain') {
      const liveFailBox = document.getElementById('rf-op-live-failure');
      if (liveFailBox) {
        const stepEl = document.getElementById('rf-op-live-fail-step');
        const msgEl = document.getElementById('rf-op-live-fail-msg');
        const guideEl = document.getElementById('rf-op-live-fail-guidance');
        if (stepEl) stepEl.textContent = `Step failed: ${payload.step_display || payload.error_code || payload.current_step || st}`;
        if (msgEl) msgEl.textContent = String(payload.error_message || payload.uncertain_reason || 'Operation failed.');
        if (guideEl && payload.guidance) {
          guideEl.textContent = `What to do next: ${payload.guidance}`;
        }
        liveFailBox.hidden = false;
      }
    }
  };

  const appendLiveFeedItem = (label, badgeText, tone = 'info') => {
    const feedList = document.getElementById('rf-live-activity-feed');
    if (!feedList) return;
    const placeholder = feedList.querySelector('[data-rf-feed-placeholder]');
    if (placeholder) placeholder.remove();

    const li = document.createElement('li');
    li.className = 'list-group-item px-0 d-flex justify-content-between align-items-center gap-2 small';
    const left = document.createElement('span');
    left.textContent = label;
    const badge = document.createElement('span');
    badge.className = `rf-badge rf-badge-${tone}`;
    badge.textContent = badgeText;
    li.append(left, badge);
    feedList.prepend(li);
    while (feedList.children.length > 8) {
      feedList.lastElementChild.remove();
    }
  };

  // Authoritative read-only state & log reconciliation after reconnect or navigation (never replays mutations)
  const reconcileWatchedOperation = async () => {
    if (!activeOrgId || !watchOpId) return;
    const orgSnapshot = activeOrgId;
    const opSnapshot = watchOpId;
    const signal = routePollAbort.signal;

    try {
      const [opResp, logsResp] = await Promise.all([
        fetch(`/api/v1/operations/${encodeURIComponent(opSnapshot)}?org_id=${encodeURIComponent(orgSnapshot)}`, {
          headers: { Accept: 'application/json' },
          credentials: 'same-origin',
          signal,
        }),
        fetch(`/api/v1/operations/${encodeURIComponent(opSnapshot)}/logs?org_id=${encodeURIComponent(orgSnapshot)}&after_seq=${lastLogSeq}`, {
          headers: { Accept: 'application/json' },
          credentials: 'same-origin',
          signal,
        }),
      ]);
      if (signal.aborted || activeOrgId !== orgSnapshot || watchOpId !== opSnapshot) return;

      if (opResp.ok) {
        const opData = await opResp.json();
        if (!signal.aborted && activeOrgId === orgSnapshot && watchOpId === opSnapshot) {
          applyWatchedOpProgress(opData);
        }
      }
      if (logsResp.ok) {
        const body = await logsResp.json();
        if (!signal.aborted && activeOrgId === orgSnapshot && watchOpId === opSnapshot) {
          for (const entry of body.logs || []) {
            appendSafeLogLine(entry.seq, entry.step, entry.level, entry.message);
          }
        }
      }
    } catch {
      // Aborted on route/org switch or transient network error; next SSE cycle retries safely
    }
  };

  const closeActiveStream = () => {
    try { routePollAbort.abort(); } catch {}
    routePollAbort = new AbortController();
    if (activeEs) {
      try { activeEs.close(); } catch {}
      activeEs = null;
    }
    connectionState = 'unknown';
    hadDisconnect = false;
    seenEventIds.clear();
  };

  const syncContextAndSSE = () => {
    try { routePollAbort.abort(); } catch {}
    routePollAbort = new AbortController();

    const mainEl = document.getElementById('main-content');
    const nextOrg =
      mainEl?.getAttribute('data-rf-active-org') ||
      document.body.getAttribute('data-rf-sse-org') ||
      '';
    const nextWatchOp =
      mainEl?.getAttribute('data-rf-watch-op') ??
      document.body.getAttribute('data-rf-watch-op') ??
      '';
    const logPre = document.getElementById('rf-live-op-logs');
    lastLogSeq = Number(
      logPre?.getAttribute('data-last-seq') ||
      mainEl?.getAttribute('data-rf-last-seq') ||
      '0'
    );

    if (nextOrg) {
      document.body.setAttribute('data-rf-sse-org', nextOrg);
    } else {
      document.body.removeAttribute('data-rf-sse-org');
    }
    if (nextWatchOp) {
      document.body.setAttribute('data-rf-watch-op', nextWatchOp);
    } else {
      document.body.removeAttribute('data-rf-watch-op');
    }
    watchOpId = nextWatchOp;

    if (!nextOrg || typeof EventSource === 'undefined') {
      closeActiveStream();
      activeOrgId = '';
      renderSSEStatusBadges();
      return;
    }

    // Reuse existing healthy EventSource when navigating within the same organization
    if (activeEs && activeOrgId === nextOrg && activeEs.readyState !== EventSource.CLOSED) {
      renderSSEStatusBadges();
      if (watchOpId) {
        void reconcileWatchedOperation();
      }
      return;
    }

    // Organization changed or stream not yet open -> tear down previous stream cleanly and connect to nextOrg
    closeActiveStream();
    activeOrgId = nextOrg;

    const es = new EventSource(`/api/v1/events?org_id=${encodeURIComponent(nextOrg)}`);
    activeEs = es;

    es.onopen = () => {
      if (activeEs !== es) return;
      connectionState = 'connected';
      renderSSEStatusBadges();
      if (hadDisconnect || watchOpId) {
        hadDisconnect = false;
        void reconcileWatchedOperation();
      }
    };

    es.onmessage = (ev) => {
      if (activeEs !== es) return;
      if (connectionState !== 'connected') {
        connectionState = 'connected';
        renderSSEStatusBadges();
      }
      try {
        const data = JSON.parse(ev.data);
        if (data.org_id && data.org_id !== activeOrgId) return;
        const evId = ev.lastEventId || data.event_id || '';
        if (evId && !rememberEventId(evId)) return;

        if (data.type === 'operation.log' && watchOpId && data.operation_id === watchOpId && data.payload) {
          appendSafeLogLine(data.payload.seq, data.payload.step, data.payload.level, data.payload.message);
        } else if (data.type === 'operation.progress' && data.payload) {
          if (watchOpId && data.operation_id === watchOpId) {
            applyWatchedOpProgress(data.payload);
          }
          const st = String(data.payload.state || 'running');
          const step = data.payload.current_step || st;
          appendLiveFeedItem(
            `${data.payload.kind || 'deploy'} ${data.operation_id}: ${step}`,
            st === 'succeeded' || st === 'failed' ? st : `${data.payload.progress_pct || 0}%`,
            stateToTone(st)
          );
        } else if (data.type === 'server.status' && data.payload) {
          const srvState = String(data.payload.state || 'online');
          appendLiveFeedItem(
            `Host ${data.payload.name || data.payload.server_id}: ${srvState}`,
            srvState,
            srvState === 'online' ? 'success' : 'warning'
          );
        } else if (data.type === 'release.task' && data.payload) {
          const tStatus = String(data.payload.status || 'completed');
          appendLiveFeedItem(
            `Task ${data.payload.command || data.payload.task_exec_id}: ${tStatus}`,
            tStatus,
            tStatus === 'succeeded' ? 'success' : tStatus === 'running' ? 'info' : 'danger'
          );
        }
      } catch {
        // Ignore non-JSON frames
      }
    };

    es.onerror = () => {
      if (activeEs !== es) return;
      hadDisconnect = true;
      connectionState = es.readyState === EventSource.CLOSED ? 'disconnected' : 'reconnecting';
      renderSSEStatusBadges();
      if (watchOpId) {
        setTimeout(() => {
          if (activeEs === es) void reconcileWatchedOperation();
        }, 750);
      }
    };
  };

  // =========================================================================
  // 5. WEBAUTHN PASSKEYS (CONDITIONAL UI, REGISTRATION & SIGNAL API SYNC)
  // =========================================================================
  let autofillAbortController = new AbortController();

  const isValidBase64Url = (val) =>
    typeof val === 'string' &&
    val.length > 0 &&
    val.length % 4 !== 1 &&
    /^[A-Za-z0-9_-]+$/.test(val);

  const b64urlToBytes = (str) => {
    const clean = String(str || '').replace(/-/g, '+').replace(/_/g, '/');
    const pad = clean.length % 4 === 0 ? '' : '='.repeat(4 - (clean.length % 4));
    const bin = window.atob(clean + pad);
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out;
  };

  const bytesToB64url = (buf) => {
    const bytes = buf instanceof Uint8Array ? buf : new Uint8Array(buf || 0);
    let bin = '';
    for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
    return window.btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
  };

  const parseCreationOptions = (json) => {
    if (window.PublicKeyCredential && typeof PublicKeyCredential.parseCreationOptionsFromJSON === 'function') {
      return PublicKeyCredential.parseCreationOptionsFromJSON(json);
    }
    const copy = structuredClone(json);
    copy.challenge = b64urlToBytes(json.challenge);
    copy.user = { ...json.user, id: b64urlToBytes(json.user.id) };
    if (Array.isArray(json.excludeCredentials)) {
      copy.excludeCredentials = json.excludeCredentials.map((c) => ({ ...c, id: b64urlToBytes(c.id) }));
    }
    return copy;
  };

  const parseRequestOptions = (json) => {
    if (window.PublicKeyCredential && typeof PublicKeyCredential.parseRequestOptionsFromJSON === 'function') {
      return PublicKeyCredential.parseRequestOptionsFromJSON(json);
    }
    const copy = structuredClone(json);
    copy.challenge = b64urlToBytes(json.challenge);
    if (Array.isArray(json.allowCredentials)) {
      copy.allowCredentials = json.allowCredentials.map((c) => ({ ...c, id: b64urlToBytes(c.id) }));
    }
    return copy;
  };

  const serializeCredential = (cred) => {
    if (cred && typeof cred.toJSON === 'function') {
      return cred.toJSON();
    }
    const resp = cred.response;
    const encoded = {
      id: cred.id,
      rawId: bytesToB64url(cred.rawId),
      type: cred.type,
      authenticatorAttachment: cred.authenticatorAttachment || undefined,
      response: {
        clientDataJSON: bytesToB64url(resp.clientDataJSON),
      },
    };
    if (resp.attestationObject) {
      encoded.response.attestationObject = bytesToB64url(resp.attestationObject);
      if (typeof resp.getTransports === 'function') {
        encoded.response.transports = resp.getTransports();
      }
    } else {
      encoded.response.authenticatorData = bytesToB64url(resp.authenticatorData);
      encoded.response.signature = bytesToB64url(resp.signature);
      if (resp.userHandle && resp.userHandle.byteLength > 0) {
        encoded.response.userHandle = bytesToB64url(resp.userHandle);
      }
    }
    return encoded;
  };

  const getPasskeyCapabilities = async () => {
    if (typeof window.PublicKeyCredential === 'undefined') {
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
        // Fall through to legacy static checks
      }
    }
    const [cond, plat] = await Promise.all([
      typeof PublicKeyCredential.isConditionalMediationAvailable === 'function'
        ? PublicKeyCredential.isConditionalMediationAvailable().catch(() => false)
        : Promise.resolve(false),
      typeof PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable === 'function'
        ? PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable().catch(() => false)
        : Promise.resolve(false),
    ]);
    return { conditionalGet: Boolean(cond), passkeyPlatformAuthenticator: Boolean(plat) };
  };

  const currentCSRFToken = () =>
    document.querySelector('meta[name="csrf-token"]')?.getAttribute('content') ||
    document.querySelector('input[name="_csrf"]')?.value ||
    '';

  const syncAcceptedCredentials = async (rpId, userId, credentialsList) => {
    if (!window.PublicKeyCredential || typeof PublicKeyCredential.signalAllAcceptedCredentials !== 'function') return;
    const ids = Array.isArray(credentialsList) ? credentialsList.map((c) => c.id) : [];
    if (!rpId || !isValidBase64Url(userId) || !ids.every(isValidBase64Url)) {
      console.warn('SignalAllAcceptedCredentials skipped: valid server rpId and unpadded Base64URL IDs required.');
      return;
    }
    try {
      await PublicKeyCredential.signalAllAcceptedCredentials({
        rpId, // Server-provided rpId; never window.location.hostname
        userId,
        allAcceptedCredentialIds: ids,
      });
    } catch (e) {
      console.warn('SignalAllAcceptedCredentials sync warning:', e);
    }
  };

  const initializeConditionalPasskeyAutofill = async () => {
    const loginBtn = document.getElementById('rf-passkey-login-btn');
    if (!loginBtn || typeof window.PublicKeyCredential === 'undefined' || !navigator.credentials) {
      if (loginBtn && typeof window.PublicKeyCredential === 'undefined') {
        loginBtn.hidden = true;
      }
      return;
    }
    const caps = await getPasskeyCapabilities();
    if (!caps.conditionalGet) return;

    let optionsJSON;
    try {
      const resp = await fetch('/api/v1/auth/passkeys/login/options?conditional=1', {
        headers: { Accept: 'application/json' },
        credentials: 'same-origin',
      });
      if (!resp.ok) return;
      optionsJSON = await resp.json();
    } catch {
      return;
    }

    const publicKey = parseRequestOptions(optionsJSON);
    let credential;
    try {
      credential = await navigator.credentials.get({
        publicKey,
        signal: autofillAbortController.signal,
        mediation: 'conditional',
      });
    } catch (err) {
      if (err && (err.name === 'NotAllowedError' || err.name === 'AbortError')) return;
      return;
    }
    if (!credential) return;

    const encoded = serializeCredential(credential);
    try {
      const verifyResp = await fetch('/api/v1/auth/passkeys/login/verify', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
        credentials: 'same-origin',
        body: JSON.stringify(encoded),
      });
      if (verifyResp.ok) {
        const body = await verifyResp.json();
        window.location.assign(body.redirect || '/');
        return;
      }
      if (verifyResp.status === 404 && PublicKeyCredential.signalUnknownCredential && optionsJSON.rpId && isValidBase64Url(encoded.id)) {
        await PublicKeyCredential.signalUnknownCredential({
          rpId: optionsJSON.rpId,
          credentialId: encoded.id,
        }).catch((e) => console.warn('signalUnknownCredential warning:', e));
      }
    } catch (e) {
      console.warn('Passkey conditional verify failed:', e);
    }
  };

  const triggerPasskeyButtonLogin = async () => {
    const statusBox = document.getElementById('rf-passkey-login-status');
    const setLoginError = (msg) => {
      if (!statusBox) return;
      statusBox.textContent = msg || '';
      statusBox.hidden = !msg;
    };
    setLoginError('');
    if (!window.PublicKeyCredential || !navigator.credentials) {
      setLoginError('Passkeys are not supported in this browser or context.');
      return;
    }

    // Abort any pending Conditional UI request before opening explicit prompt
    try { autofillAbortController.abort(); } catch {}
    autofillAbortController = new AbortController();

    let optionsJSON;
    try {
      const resp = await fetch('/api/v1/auth/passkeys/login/options', {
        headers: { Accept: 'application/json' },
        credentials: 'same-origin',
      });
      if (!resp.ok) {
        setLoginError('Unable to start passkey sign-in.');
        return;
      }
      optionsJSON = await resp.json();
    } catch {
      setLoginError('Network error requesting passkey challenge.');
      return;
    }

    const publicKey = parseRequestOptions(optionsJSON);
    let credential;
    try {
      credential = await navigator.credentials.get({
        publicKey,
        signal: autofillAbortController.signal,
      });
    } catch (err) {
      if (err && (err.name === 'NotAllowedError' || err.name === 'AbortError')) {
        void initializeConditionalPasskeyAutofill();
        return;
      }
      setLoginError('Passkey sign-in could not be completed.');
      void initializeConditionalPasskeyAutofill();
      return;
    }
    if (!credential) return;

    const encoded = serializeCredential(credential);
    try {
      const verifyResp = await fetch('/api/v1/auth/passkeys/login/verify', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
        credentials: 'same-origin',
        body: JSON.stringify(encoded),
      });
      if (verifyResp.ok) {
        const body = await verifyResp.json();
        window.location.assign(body.redirect || '/');
        return;
      }
      if (verifyResp.status === 404) {
        setLoginError('This passkey is no longer registered to an account.');
        if (PublicKeyCredential.signalUnknownCredential && optionsJSON.rpId && isValidBase64Url(encoded.id)) {
          await PublicKeyCredential.signalUnknownCredential({
            rpId: optionsJSON.rpId,
            credentialId: encoded.id,
          }).catch((e) => console.warn('signalUnknownCredential warning:', e));
        }
        return;
      }
      setLoginError('Passkey verification failed. Please try again or sign in with password.');
    } catch {
      setLoginError('Network error verifying passkey assertion.');
    }
  };

  const triggerPasskeyRegistration = async (btn) => {
    const statusBox = document.getElementById('rf-passkey-mgmt-status');
    const setMgmtMsg = (msg, isErr = true) => {
      if (!statusBox) return;
      statusBox.textContent = msg || '';
      statusBox.className = isErr ? 'small text-danger mt-2' : 'small text-success mt-2';
      statusBox.hidden = !msg;
    };
    setMgmtMsg('');
    if (!window.PublicKeyCredential || !navigator.credentials) {
      setMgmtMsg('WebAuthn passkeys require HTTPS or localhost in a supported browser.');
      return;
    }

    const panel = btn.closest('[data-rf-passkeys-org]');
    const orgId = panel?.getAttribute('data-rf-passkeys-org') || '';
    const labelInput = document.getElementById('rf-passkey-label');
    const customLabel = (labelInput?.value || '').trim();
    const csrf = currentCSRFToken();

    let creationOptionsJSON;
    try {
      const resp = await fetch('/api/v1/auth/passkeys/register/options', {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          Accept: 'application/json',
          'X-CSRF-Token': csrf,
        },
        credentials: 'same-origin',
        body: JSON.stringify({ label: customLabel, promotion: false }),
      });
      if (!resp.ok) {
        setMgmtMsg('Unable to start passkey registration.');
        return;
      }
      creationOptionsJSON = await resp.json();
    } catch {
      setMgmtMsg('Network error starting passkey registration.');
      return;
    }

    const publicKey = parseCreationOptions(creationOptionsJSON);
    let credential;
    try {
      credential = await navigator.credentials.create({ publicKey });
    } catch (err) {
      if (err?.name === 'InvalidStateError') {
        setMgmtMsg('This authenticator already holds a passkey for your account.');
      } else if (err?.name === 'SecurityError') {
        setMgmtMsg('Passkey RP ID or Secure Context configuration mismatch.');
      }
      return;
    }
    if (!credential) return;

    const encoded = serializeCredential(credential);
    const serverRpId = creationOptionsJSON?.rp?.id || '';
    try {
      const q = new URLSearchParams();
      if (orgId) q.set('org_id', orgId);
      if (customLabel) q.set('label', customLabel);
      const verifyResp = await fetch(`/api/v1/auth/passkeys/register/verify?${q.toString()}`, {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          Accept: 'application/json',
          'X-CSRF-Token': csrf,
        },
        credentials: 'same-origin',
        body: JSON.stringify(encoded),
      });
      if (!verifyResp.ok) {
        setMgmtMsg('Server rejected passkey attestation.');
        if (PublicKeyCredential.signalUnknownCredential && serverRpId && isValidBase64Url(encoded.id)) {
          await PublicKeyCredential.signalUnknownCredential({
            rpId: serverRpId,
            credentialId: encoded.id,
          }).catch((e) => console.warn('signalUnknownCredential warning:', e));
        }
        return;
      }
      window.location.assign(`/organizations?org_id=${encodeURIComponent(orgId)}&ok=${encodeURIComponent('Passkey registered on your account.')}`);
    } catch {
      setMgmtMsg('Network failure saving passkey.');
      if (PublicKeyCredential.signalUnknownCredential && serverRpId && isValidBase64Url(encoded.id)) {
        await PublicKeyCredential.signalUnknownCredential({
          rpId: serverRpId,
          credentialId: encoded.id,
        }).catch((e) => console.warn('signalUnknownCredential warning:', e));
      }
    }
  };

  const hydratePasskeySurfaces = async () => {
    void initializeConditionalPasskeyAutofill();

    const panel = document.getElementById('rf-passkey-mgmt-panel');
    if (!panel) return;

    const createBtn = document.getElementById('rf-create-passkey-btn');
    if (createBtn) {
      const caps = await getPasskeyCapabilities();
      if (!window.PublicKeyCredential || (!caps.passkeyPlatformAuthenticator && !caps.conditionalGet)) {
        createBtn.hidden = true;
      }
    }

    try {
      const resp = await fetch('/api/v1/auth/passkeys', {
        headers: { Accept: 'application/json' },
        credentials: 'same-origin',
      });
      if (resp.ok) {
        const mgmt = await resp.json();
        await syncAcceptedCredentials(mgmt.rpId, mgmt.userId, mgmt.credentials);
      }
    } catch (e) {
      console.warn('Passkey management sync skipped:', e);
    }
  };

  document.addEventListener('click', (ev) => {
    const target = ev.target instanceof Element ? ev.target : null;
    if (!target) return;
    if (target.closest('[data-rf-passkey-login]')) {
      ev.preventDefault();
      void triggerPasskeyButtonLogin();
      return;
    }
    const regBtn = target.closest('[data-rf-passkey-register]');
    if (regBtn) {
      ev.preventDefault();
      void triggerPasskeyRegistration(regBtn);
      return;
    }
    const delBtn = target.closest('[data-rf-passkey-delete]');
    if (delBtn) {
      const credId = delBtn.getAttribute('data-rf-passkey-delete');
      const orgId = delBtn.getAttribute('data-org-id') || '';
      if (!credId) return;
      ev.preventDefault();
      void (async () => {
        const resp = await fetch(`/api/v1/auth/passkeys/${encodeURIComponent(credId)}?org_id=${encodeURIComponent(orgId)}`, {
          method: 'DELETE',
          headers: { Accept: 'application/json', 'X-CSRF-Token': currentCSRFToken() },
          credentials: 'same-origin',
        });
        if (resp.ok) {
          const mgmt = await resp.json();
          await syncAcceptedCredentials(mgmt.rpId, mgmt.userId, mgmt.credentials);
          window.location.assign(`/organizations?org_id=${encodeURIComponent(orgId)}&ok=${encodeURIComponent('Passkey deleted and synced.')}`);
        }
      })();
    }
  });

  document.addEventListener('submit', (ev) => {
    const form = ev.target instanceof HTMLFormElement ? ev.target : null;
    if (!form || form.id !== 'rf-profile-rename-form') return;
    ev.preventDefault();
    const fd = new FormData(form);
    const displayName = String(fd.get('display_name') || '').trim();
    const orgId = String(fd.get('org_id') || '').trim();
    if (!displayName) return;
    void (async () => {
      try {
        const resp = await fetch('/api/v1/auth/profile', {
          method: 'PUT',
          headers: {
            'Content-Type': 'application/json',
            Accept: 'application/json',
            'X-CSRF-Token': currentCSRFToken(),
          },
          credentials: 'same-origin',
          body: JSON.stringify({ displayName, org_id: orgId }),
        });
        if (resp.ok) {
          const updated = await resp.json();
          if (window.PublicKeyCredential && typeof PublicKeyCredential.signalCurrentUserDetails === 'function') {
            if (updated.rpId && isValidBase64Url(updated.userId)) {
              try {
                await PublicKeyCredential.signalCurrentUserDetails({
                  rpId: updated.rpId,
                  userId: updated.userId,
                  name: updated.name,
                  displayName: updated.displayName,
                });
              } catch (e) {
                console.warn('SignalCurrentUserDetails sync warning:', e);
              }
            }
          }
          window.location.assign(`/organizations?org_id=${encodeURIComponent(orgId)}&ok=${encodeURIComponent('Account display name updated.')}`);
        }
      } catch {
        form.submit();
      }
    })();
  });

  // =========================================================================
  // WAVE 11: INTEREST-TRIGGERED HINT TOOLTIPS & ACCORDION TOGGLE SYNC
  // =========================================================================
  const hintProbe = document.createElement('div');
  hintProbe.popover = 'hint';
  const supportsPopoverHint = hintProbe.popover === 'hint';
  const supportsInterestInvoker = typeof HTMLButtonElement !== 'undefined' && 'interestForElement' in HTMLButtonElement.prototype;
  const supportsExclusiveDetails = Object.hasOwn(HTMLDetailsElement.prototype, 'name');
  const initializedInterestTriggers = new WeakSet();

  const syncToggleAllButtons = (root = document) => {
    for (const btn of root.querySelectorAll('[command="--toggle-all"][commandfor]')) {
      const container = document.getElementById(btn.getAttribute('commandfor') || '');
      if (!container) continue;
      const direct = container.querySelectorAll(':scope > details');
      const items = direct.length ? direct : container.querySelectorAll('details');
      const allOpen = items.length > 0 && Array.prototype.every.call(items, (d) => d.open);
      btn.setAttribute('aria-expanded', String(allOpen));
    }
  };

  const initInterestTooltips = (root = document) => {
    for (const trigger of root.querySelectorAll('[interestfor]')) {
      const id = trigger.getAttribute('interestfor');
      const target = id ? document.getElementById(id) : null;
      if (!target) continue;
      if (target.getAttribute('popover') === 'hint' || target.classList.contains('rf-flame-hint')) {
        target.setAttribute('role', 'tooltip');
      }
      if (trigger.getAttribute('popovertarget') === id) {
        let isOpen = false;
        try { isOpen = target.matches(':popover-open'); } catch {}
        trigger.setAttribute('aria-expanded', String(isOpen));
      } else if (trigger.getAttribute('commandfor') !== id && !trigger.hasAttribute('aria-describedby') && !trigger.hasAttribute('aria-labelledby')) {
        trigger.setAttribute('aria-describedby', id);
      }
      if (!supportsInterestInvoker && !initializedInterestTriggers.has(trigger)) {
        initializedInterestTriggers.add(trigger);
        let showTimer = 0;
        let hideTimer = 0;
        const openHint = () => {
          clearTimeout(hideTimer);
          const warm = trigger.closest('.rf-flamegraph')?.querySelector('.interest-source');
          showTimer = window.setTimeout(() => {
            trigger.classList.add('interest-source');
            try { target.showPopover?.(); } catch {}
          }, warm ? 0 : 150);
        };
        const closeHint = () => {
          clearTimeout(showTimer);
          hideTimer = window.setTimeout(() => {
            trigger.classList.remove('interest-source');
            try { target.hidePopover?.(); } catch {}
          }, 100);
        };
        trigger.addEventListener('pointerenter', openHint);
        trigger.addEventListener('pointerleave', closeHint);
        trigger.addEventListener('focus', openHint);
        trigger.addEventListener('blur', closeHint);
        target.addEventListener('pointerenter', () => clearTimeout(hideTimer));
        target.addEventListener('pointerleave', closeHint);
      }
    }
  };

  document.addEventListener('beforetoggle', (e) => {
    const target = e.target;
    if (!(target instanceof HTMLElement) || !target.id) return;
    const sel = `[popovertarget="${CSS.escape(target.id)}"][interestfor="${CSS.escape(target.id)}"]`;
    const triggers = document.querySelectorAll(sel);
    if (!triggers.length) return;
    if (!supportsPopoverHint && e.newState === 'open' && target.popover !== 'auto') {
      target.popover = 'auto';
    }
    const open = e.newState === 'open';
    for (const trig of triggers) {
      trig.setAttribute('aria-expanded', String(open));
    }
  }, true);

  document.addEventListener('toggle', (e) => {
    const target = e.target;
    if (!(target instanceof HTMLElement)) return;

    if (target instanceof HTMLDetailsElement) {
      if (!supportsExclusiveDetails && target.open) {
        const group = target.getAttribute('name');
        if (group) {
          for (const peer of document.querySelectorAll(`details[name="${CSS.escape(group)}"][open]`)) {
            if (peer !== target) peer.open = false;
          }
        }
      }
      for (const btn of document.querySelectorAll('[command="--toggle-all"][commandfor]')) {
        const container = document.getElementById(btn.getAttribute('commandfor') || '');
        if (container && container.contains(target)) {
          const direct = container.querySelectorAll(':scope > details');
          const items = direct.length ? direct : container.querySelectorAll('details');
          const allOpen = items.length > 0 && Array.prototype.every.call(items, (d) => d.open);
          btn.setAttribute('aria-expanded', String(allOpen));
        }
      }
      return;
    }

    if (target.id) {
      const open = e.newState === 'open';
      for (const trigger of document.querySelectorAll(`[popovertarget="${CSS.escape(target.id)}"][interestfor]`)) {
        trigger.setAttribute('aria-expanded', String(open));
      }
    }
  }, true);

  // =========================================================================
  // WAVE 12: PROGRESS RINGS, BRAND-CONSISTENT SLIDERS & FOCUSGROUP TOOLBARS
  // =========================================================================
  const supportsTypedAttr = typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && CSS.supports('width: attr(value type(<number>))');
  const supportsNativeFocusGroup = typeof HTMLElement !== 'undefined' && 'focusGroup' in HTMLElement.prototype;
  const initializedProgressRings = new WeakSet();
  const initializedRangeSliders = new WeakSet();
  const initializedToolbars = new WeakSet();

  const initProgressRings = (root = document) => {
    for (const ring of root.querySelectorAll('progress.rf-progress-ring, progress.rf-w33-ring')) {
      const syncRing = () => {
        const val = ring.getAttribute('value') || '0';
        if (ring.classList.contains('rf-progress-ring')) {
          ring.style.setProperty('--rf-ring-value', val);
        } else if (!supportsTypedAttr) {
          ring.style.setProperty('--rf-w33-val', val);
        }
      };
      syncRing();
      if (!supportsTypedAttr && !initializedProgressRings.has(ring)) {
        initializedProgressRings.add(ring);
        const obs = new MutationObserver(syncRing);
        obs.observe(ring, { attributes: true, attributeFilter: ['value'] });
      }
    }
  };

  const initRangeSliders = (root = document) => {
    for (const slider of root.querySelectorAll('input[type="range"].rf-range-slider')) {
      const syncSlider = () => {
        slider.style.setProperty('--attr-min', slider.min || '0');
        slider.style.setProperty('--attr-max', slider.max || '100');
        slider.style.setProperty('--control-value', slider.value);
        const unit = slider.dataset.unit || '';
        slider.setAttribute('aria-valuetext', `${slider.value}${unit}`);
        if (slider.id) {
          for (const out of document.querySelectorAll(`output[data-slider-for="${CSS.escape(slider.id)}"]`)) {
            out.textContent = `${slider.value}${unit}`;
          }
        }
      };
      syncSlider();
      if (!initializedRangeSliders.has(slider)) {
        initializedRangeSliders.add(slider);
        slider.addEventListener('input', syncSlider);
      }
    }
  };

  const initCompositeToolbars = (root = document) => {
    for (const bar of root.querySelectorAll('[role="toolbar"]')) {
      if (initializedToolbars.has(bar)) continue;
      initializedToolbars.add(bar);

      bar.addEventListener('click', (e) => {
        const btn = e.target instanceof Element ? e.target.closest('button.rf-toolbar-btn') : null;
        if (!btn || !bar.contains(btn)) return;
        if (btn.getAttribute('aria-disabled') === 'true') {
          e.preventDefault();
          return;
        }
        const targetInputId = btn.dataset.targetInput || '';
        const targetVal = btn.dataset.presetValue;
        if (targetInputId && targetVal !== undefined) {
          const inp = document.getElementById(targetInputId);
          if (inp && 'value' in inp) {
            inp.value = targetVal;
          }
          const grp = btn.closest('[role="group"]') || bar;
          for (const peer of grp.querySelectorAll('button[aria-pressed]')) {
            peer.setAttribute('aria-pressed', peer === btn ? 'true' : 'false');
          }
          const statusId = bar.dataset.statusTarget || '';
          const statusEl = statusId ? document.getElementById(statusId) : null;
          if (statusEl) {
            statusEl.textContent = `Selected preset ${targetVal || 'all'}`;
          }
        }
        const resetFormId = btn.dataset.resetForm || '';
        if (resetFormId) {
          const rf = document.getElementById(resetFormId);
          if (rf instanceof HTMLFormElement) {
            rf.reset();
            const firstToggle = bar.querySelector('button[aria-pressed]');
            if (firstToggle) {
              const grp = firstToggle.closest('[role="group"]') || bar;
              for (const peer of grp.querySelectorAll('button[aria-pressed]')) {
                peer.setAttribute('aria-pressed', peer === firstToggle ? 'true' : 'false');
              }
            }
            const statusId = bar.dataset.statusTarget || '';
            const statusEl = statusId ? document.getElementById(statusId) : null;
            if (statusEl) {
              statusEl.textContent = btn.dataset.resetMessage || 'Restored default Lasry-Lions damped equilibrium preset';
            }
          }
        }
        const submitFormId = btn.dataset.submitForm || '';
        if (submitFormId) {
          const f = document.getElementById(submitFormId);
          if (f instanceof HTMLFormElement) {
            f.requestSubmit();
          }
        }
      });

      if (!supportsNativeFocusGroup) {
        const getItems = () => [...bar.querySelectorAll('button, [href], input, select')];
        const itemsInit = getItems();
        itemsInit.forEach((b, i) => { b.tabIndex = i === 0 ? 0 : -1; });

        bar.addEventListener('focusin', ({ target }) => {
          const items = getItems();
          if (items.includes(target)) {
            items.forEach((b) => { b.tabIndex = b === target ? 0 : -1; });
          }
        });

        bar.addEventListener('keydown', (e) => {
          const items = getItems();
          if (!items.length) return;
          const idx = items.indexOf(document.activeElement);
          if (idx < 0) return;

          const vertical = bar.getAttribute('aria-orientation') === 'vertical';
          const rtl = getComputedStyle(bar).direction === 'rtl';
          const steps = vertical
            ? { ArrowDown: 1, ArrowUp: -1 }
            : { ArrowRight: rtl ? -1 : 1, ArrowLeft: rtl ? 1 : -1 };

          let nextIdx = -1;
          if (e.key in steps) {
            nextIdx = (idx + steps[e.key] + items.length) % items.length;
          } else if (e.key === 'Home') {
            nextIdx = 0;
          } else if (e.key === 'End') {
            nextIdx = items.length - 1;
          }
          if (nextIdx >= 0) {
            e.preventDefault();
            items.forEach((b, i) => { b.tabIndex = i === nextIdx ? 0 : -1; });
            items[nextIdx].focus();
          }
        });
      }
    }
  };

  // Wave 14: Accessible Tabbed Interfaces ([data-rf-tabs], focusgroup="tablist nomemory", hidden="until-found" + beforematch)
  const initializedTabWidgets = new WeakSet();
  const hasFocusableChild = (panel) => Boolean(
    panel.querySelector('a[href], button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), summary, [tabindex]:not([tabindex="-1"])')
  );

  const selectTabInWidget = (widget, nextTab, scrollTab = true) => {
    const tablist = widget.querySelector(':scope > [role="tablist"], :scope > [focusgroup~="tablist"]');
    if (!tablist) return;
    const tabs = [...tablist.querySelectorAll(':scope > [role="tab"], :scope > button')];
    const panels = [...widget.querySelectorAll(':scope > [role="tabpanel"]')];
    if (!tabs.length || !tabs.includes(nextTab)) return;

    for (const tab of tabs) {
      const isSelected = tab === nextTab;
      tab.setAttribute('aria-selected', String(isSelected));
      tab.toggleAttribute('focusgroupstart', isSelected);
      if (!supportsNativeFocusGroup) {
        tab.tabIndex = isSelected ? 0 : -1;
      }
    }

    for (const panel of panels) {
      const ownerId = panel.getAttribute('aria-labelledby');
      const active = ownerId === nextTab.id;
      if (active) {
        panel.hidden = false;
        if (!hasFocusableChild(panel)) {
          panel.tabIndex = 0;
        } else {
          panel.removeAttribute('tabindex');
        }
      } else {
        panel.hidden = 'until-found';
        panel.removeAttribute('tabindex');
      }
    }

    if (scrollTab && typeof nextTab.scrollIntoView === 'function') {
      try {
        nextTab.scrollIntoView({ block: 'nearest', inline: 'nearest', container: 'nearest' });
      } catch {
        nextTab.scrollIntoView({ block: 'nearest', inline: 'nearest' });
      }
    }
  };

  const initTabInterfaces = (root = document) => {
    for (const widget of root.querySelectorAll('[data-rf-tabs]')) {
      if (initializedTabWidgets.has(widget)) continue;
      initializedTabWidgets.add(widget);

      const tablist = widget.querySelector(':scope > [role="tablist"], :scope > [focusgroup~="tablist"]');
      if (!tablist) continue;
      if (!tablist.hasAttribute('role')) tablist.setAttribute('role', 'tablist');

      const getTabs = () => [...tablist.querySelectorAll(':scope > [role="tab"], :scope > button')];
      const initTabs = getTabs();
      initTabs.forEach((t) => {
        if (!t.hasAttribute('role')) t.setAttribute('role', 'tab');
      });
      const initialSelected = initTabs.find((t) => t.getAttribute('aria-selected') === 'true') || initTabs[0];
      if (initialSelected) {
        selectTabInWidget(widget, initialSelected, false);
      }

      // Selection follows click and focus
      tablist.addEventListener('click', (ev) => {
        const tab = ev.target instanceof Element ? ev.target.closest('[role="tab"]') : null;
        if (tab && tablist.contains(tab)) {
          selectTabInWidget(widget, tab, true);
        }
      });

      tablist.addEventListener('focusin', (ev) => {
        const tab = ev.target instanceof Element ? ev.target.closest('[role="tab"]') : null;
        if (tab && tablist.contains(tab) && tab.getAttribute('aria-selected') !== 'true') {
          selectTabInWidget(widget, tab, true);
        }
      });

      // Fallback arrow-key / Home / End roving focus when native focusgroup is unavailable
      if (!supportsNativeFocusGroup) {
        tablist.addEventListener('keydown', (ev) => {
          const tabs = getTabs();
          const idx = tabs.indexOf(document.activeElement);
          if (idx < 0) return;
          const rtl = getComputedStyle(tablist).direction === 'rtl';
          const steps = { ArrowRight: rtl ? -1 : 1, ArrowLeft: rtl ? 1 : -1 };
          let nextIdx = -1;
          if (ev.key in steps) {
            nextIdx = (idx + steps[ev.key] + tabs.length) % tabs.length;
          } else if (ev.key === 'Home') {
            nextIdx = 0;
          } else if (ev.key === 'End') {
            nextIdx = tabs.length - 1;
          }
          if (nextIdx >= 0) {
            ev.preventDefault();
            selectTabInWidget(widget, tabs[nextIdx], true);
            tabs[nextIdx].focus();
          }
        });
      }

      // Sync tab selection when find-in-page reveals a hidden="until-found" tabpanel
      for (const panel of widget.querySelectorAll(':scope > [role="tabpanel"]')) {
        panel.addEventListener('beforematch', () => {
          const ownerId = panel.getAttribute('aria-labelledby');
          const matchingTab = ownerId ? document.getElementById(ownerId) : null;
          if (matchingTab) {
            selectTabInWidget(widget, matchingTab, true);
          }
        });
      }
    }
  };

  // Wave 15: Declarative Invoker Commands fallback (commandForElement), Dialog closedby="any" + returnValue reset,
  // and Constrained Passkey Reauthentication (allowCredentials + strict server rpId + signalUnknownCredential).
  const supportsInvokerCommands = typeof HTMLButtonElement !== 'undefined' && ('commandForElement' in HTMLButtonElement.prototype);
  const supportsDialogClosedBy = typeof HTMLDialogElement !== 'undefined' && ('closedBy' in HTMLDialogElement.prototype);

  if (!supportsInvokerCommands) {
    document.addEventListener('click', (ev) => {
      const btn = ev.target instanceof Element ? ev.target.closest('button[command][commandfor]') : null;
      if (!btn) return;
      const cmd = (btn.getAttribute('command') || '').trim();
      if (!cmd || cmd.startsWith('--')) return;
      const target = document.getElementById(btn.getAttribute('commandfor') || '');
      if (!target) return;

      if (cmd === 'show-modal' && target instanceof HTMLDialogElement && !target.open) {
        ev.preventDefault();
        target.showModal();
      } else if (cmd === 'close' && target instanceof HTMLDialogElement && target.open) {
        ev.preventDefault();
        target.close(btn.value || '');
      } else if (cmd === 'request-close' && target instanceof HTMLDialogElement && target.open) {
        ev.preventDefault();
        if (typeof target.requestClose === 'function') target.requestClose(btn.value || '');
        else target.close(btn.value || '');
      } else if (cmd === 'toggle-popover') {
        if (btn.getAttribute('aria-haspopup') === 'menu') return;
        ev.preventDefault();
        target.togglePopover?.();
      } else if (cmd === 'show-popover') {
        ev.preventDefault();
        target.showPopover?.();
      } else if (cmd === 'hide-popover') {
        ev.preventDefault();
        target.hidePopover?.();
      }
    });
  }

  const initializedDialogs = new WeakSet();
  const initDeclarativeDialogs = (root = document) => {
    const isPointerOutsideDialog = (e, dlg) => {
      const r = dlg.getBoundingClientRect();
      return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom;
    };

    for (const dlg of root.querySelectorAll('dialog')) {
      if (initializedDialogs.has(dlg)) continue;
      initializedDialogs.add(dlg);

      // Reset returnValue on close so Esc / subsequent opens never leak a stale value
      dlg.addEventListener('close', () => {
        const lastChoice = dlg.returnValue;
        dlg.dataset.lastReturnValue = lastChoice || '';
        dlg.returnValue = '';
      });

      // Fallback light-dismiss for dialog[closedby="any"] when native closedBy is unavailable
      if (!supportsDialogClosedBy && dlg.getAttribute('closedby') === 'any') {
        dlg.addEventListener('click', (e) => {
          if (e.target !== dlg) return;
          if (isPointerOutsideDialog(e, dlg)) {
            dlg.close();
          }
        });
      }
    }
  };

  let sudoReauthAbortController = new AbortController();

  document.addEventListener('click', (ev) => {
    const btn = ev.target instanceof Element ? ev.target.closest('[data-rf-sudo-reauth-btn]') : null;
    if (!btn) return;
    ev.preventDefault();

    void (async () => {
      const dlg = btn.closest('dialog') || btn.closest('#fido2-sudo-quorum-section') || document;
      const statusEl = dlg.querySelector('[data-rf-sudo-status]');
      const ticketInputs = document.querySelectorAll('[data-rf-sudo-ticket-input]');
      const orgId = btn.getAttribute('data-org-id') || '';
      const actionScope = btn.getAttribute('data-action-scope') || 'vault.master.rotate';
      const csrf = document.querySelector('input[name="_csrf"]')?.value || '';

      if (typeof window.PublicKeyCredential === 'undefined' || !navigator.credentials?.get) {
        if (statusEl) statusEl.textContent = 'WebAuthn unavailable in this browser; submit form directly to use server-enrolled FIDO2 token.';
        return;
      }

      // Abort any background passkey suggestion flow to prevent prompt collisions
      sudoReauthAbortController.abort();
      sudoReauthAbortController = new AbortController();

      try {
        if (statusEl) statusEl.textContent = 'Requesting constrained passkey challenge…';
        const optResp = await fetch('/api/v1/sudo-reauth/options', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
          body: JSON.stringify({ org_id: orgId, action_scope: actionScope }),
        });
        const optJSON = await optResp.json();
        if (!optResp.ok) {
          if (statusEl) statusEl.textContent = optJSON?.error || 'Enroll a FIDO2 hardware key first to run browser passkey step-up.';
          return;
        }

        const publicKey = typeof PublicKeyCredential.parseRequestOptionsFromJSON === 'function'
          ? PublicKeyCredential.parseRequestOptionsFromJSON(optJSON)
          : {
              challenge: b64urlToBytes(optJSON.challenge),
              rpId: optJSON.rpId,
              timeout: optJSON.timeout || 60000,
              userVerification: optJSON.userVerification || 'required',
              allowCredentials: (optJSON.allowCredentials || []).map((c) => ({
                type: c.type || 'public-key',
                id: b64urlToBytes(c.id),
                transports: c.transports,
              })),
            };

        const credential = await navigator.credentials.get({
          publicKey,
          signal: sudoReauthAbortController.signal,
        });
        if (!credential) return;

        const encodedCredential = typeof credential.toJSON === 'function'
          ? credential.toJSON()
          : {
              id: credential.id,
              rawId: bytesToB64url(credential.rawId),
              type: credential.type,
              response: {
                clientDataJSON: bytesToB64url(credential.response.clientDataJSON),
                authenticatorData: bytesToB64url(credential.response.authenticatorData),
                signature: bytesToB64url(credential.response.signature),
                userHandle: credential.response.userHandle ? bytesToB64url(credential.response.userHandle) : undefined,
              },
            };

        const verResp = await fetch('/api/v1/sudo-reauth/verify', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
          body: JSON.stringify({
            org_id: orgId,
            ceremony_id: optJSON.ceremonyId,
            credential: encodedCredential,
          }),
        });

        if (verResp.ok) {
          const tk = await verResp.json();
          ticketInputs.forEach((inp) => { inp.value = tk.ticket_id || ''; });
          if (statusEl) {
            statusEl.textContent = `Hardware passkey verified (${tk.acr || 'fido2-hardware'} · ticket ${tk.ticket_id}).`;
          }
        } else {
          if (verResp.status === 404 && typeof PublicKeyCredential.signalUnknownCredential === 'function') {
            // Always use server-provided rpId; never derive from window.location.hostname
            await PublicKeyCredential.signalUnknownCredential({
              rpId: optJSON.rpId,
              credentialId: encodedCredential.id,
            });
          }
          const errBody = await verResp.json().catch(() => ({}));
          if (statusEl) statusEl.textContent = errBody?.error || `Step-up verification rejected (HTTP ${verResp.status}).`;
        }
      } catch (err) {
        if (err?.name === 'NotAllowedError') {
          if (statusEl) statusEl.textContent = 'Passkey step-up cancelled by user.';
        } else if (err?.name !== 'AbortError' && statusEl) {
          statusEl.textContent = `Passkey step-up error: ${err?.message || String(err)}`;
        }
      }
    })();
  });

  // =========================================================================
  // WAVE 16: POPUP ACTION MENUS (focusgroup="menu nomemory") & TRUNCATION SYNC
  // =========================================================================
  const supportsAnchorPositionArea = typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && CSS.supports('position-area', 'block-end');
  const initializedMenuPopovers = new WeakSet();
  const initializedMenuTriggers = new WeakSet();
  const enterMenuOnOpen = new WeakSet();
  const observedScrollRevealLabels = new WeakSet();
  let lastPointerMenuTrigger = null;

  const isPopoverMenuOpen = (menu) => {
    if (!menu) return false;
    try {
      return menu.matches(':popover-open') || menu.classList.contains(':popover-open');
    } catch {
      return menu.classList.contains(':popover-open');
    }
  };

  const getOwnMenuItems = (group) => {
    if (!group) return [];
    return [...group.querySelectorAll('button, a[href]')]
      .filter((item) => item.closest('[focusgroup]') === group)
      .filter((item) => !item.disabled && item.getAttribute('aria-disabled') !== 'true');
  };

  const triggerForMenu = (menu) => {
    if (!menu || !menu.id) return null;
    return document.querySelector(`button[aria-haspopup="menu"][commandfor="${CSS.escape(menu.id)}"]`);
  };

  const closeMenuAndRestoreFocus = (menu, { fromPointer = false } = {}) => {
    if (!menu) return;
    const trig = triggerForMenu(menu);
    if (trig instanceof HTMLElement) {
      try {
        trig.focus({ focusVisible: !fromPointer, preventScroll: true });
      } catch {
        trig.focus();
      }
    }
    try { menu.hidePopover?.(); } catch {}
  };

  const positionMenuFallback = (menu, trig) => {
    if (supportsAnchorPositionArea || !menu || !trig) return;
    const tr = trig.getBoundingClientRect();
    const mr = menu.getBoundingClientRect();
    const vw = document.documentElement.clientWidth || window.innerWidth;
    const vh = document.documentElement.clientHeight || window.innerHeight;
    let left = tr.left;
    if (left + mr.width > vw - 8) {
      left = Math.max(8, tr.right - mr.width);
    }
    let top = tr.bottom + 4;
    if (top + mr.height > vh - 8 && tr.top - mr.height - 4 >= 8) {
      top = tr.top - mr.height - 4;
    }
    menu.style.left = `${Math.max(8, Math.round(left))}px`;
    menu.style.top = `${Math.max(8, Math.round(top))}px`;
  };

  const initPopupMenus = (root = document) => {
    for (const trig of root.querySelectorAll('button[aria-haspopup="menu"][commandfor]')) {
      if (initializedMenuTriggers.has(trig)) continue;
      initializedMenuTriggers.add(trig);

      const menu = document.getElementById(trig.getAttribute('commandfor') || '');
      if (!menu) continue;

      trig.addEventListener('pointerdown', (ev) => {
        ev.preventDefault();
        lastPointerMenuTrigger = trig;
      });

      trig.addEventListener('click', (ev) => {
        const fromPtr = lastPointerMenuTrigger === trig || ev.detail > 0;
        lastPointerMenuTrigger = null;
        if (!fromPtr && !isPopoverMenuOpen(menu)) {
          enterMenuOnOpen.add(menu);
        }
        if (!supportsInvokerCommands) {
          ev.preventDefault();
          if (isPopoverMenuOpen(menu)) {
            closeMenuAndRestoreFocus(menu, { fromPointer: fromPtr });
          } else {
            try {
              menu.showPopover({ source: trig });
            } catch {
              menu.showPopover?.();
            }
          }
        }
      });

      trig.addEventListener('keydown', (ev) => {
        if (ev.key === 'ArrowDown') {
          ev.preventDefault();
          if (isPopoverMenuOpen(menu)) {
            const grp = menu.querySelector(':scope > [focusgroup~="menu"]');
            getOwnMenuItems(grp)[0]?.focus({ preventScroll: true });
          } else {
            enterMenuOnOpen.add(menu);
            trig.click();
          }
        }
      });

      if (!initializedMenuPopovers.has(menu)) {
        initializedMenuPopovers.add(menu);
        const group = menu.querySelector(':scope > [focusgroup~="menu"]');

        if (group && !supportsNativeFocusGroup) {
          group.setAttribute('role', 'menu');
          group.querySelectorAll('button:not([role]), a[href]:not([role])').forEach((item) => {
            item.setAttribute('role', 'menuitem');
          });
        }

        menu.addEventListener('beforetoggle', (ev) => {
          trig.setAttribute('aria-expanded', String(ev.newState === 'open'));
        });

        menu.addEventListener('toggle', (ev) => {
          const open = ev.newState === 'open' || isPopoverMenuOpen(menu);
          trig.setAttribute('aria-expanded', String(open));
          if (open) {
            positionMenuFallback(menu, trig);
            if (enterMenuOnOpen.has(menu)) {
              enterMenuOnOpen.delete(menu);
              getOwnMenuItems(group)[0]?.focus({ preventScroll: true });
            } else {
              try { trig.focus({ focusVisible: false, preventScroll: true }); } catch {}
            }
          } else {
            enterMenuOnOpen.delete(menu);
          }
        });

        if (group) {
          group.addEventListener('pointermove', (ev) => {
            const item = ev.target instanceof Element ? ev.target.closest('button, a[href]') : null;
            if (!item || item.closest('[focusgroup]') !== group || item.disabled) return;
            if (document.activeElement !== item) {
              try { item.focus({ focusVisible: false, preventScroll: true }); } catch {}
            }
          });

          group.addEventListener('keydown', (ev) => {
            const items = getOwnMenuItems(group);
            if (!items.length) return;
            const current = items.indexOf(document.activeElement);
            if (ev.key === 'Escape') {
              ev.preventDefault();
              ev.stopPropagation();
              closeMenuAndRestoreFocus(menu, { fromPointer: false });
              return;
            }
            if (ev.key === 'Tab') {
              try { menu.hidePopover?.(); } catch {}
              return;
            }
            if (ev.key === 'Home' || ev.key === 'End') {
              ev.preventDefault();
              const idx = ev.key === 'Home' ? 0 : items.length - 1;
              items[idx]?.focus({ preventScroll: true });
              return;
            }
            if (!supportsNativeFocusGroup && (ev.key === 'ArrowDown' || ev.key === 'ArrowUp') && current >= 0) {
              ev.preventDefault();
              ev.stopImmediatePropagation();
              const next = (current + (ev.key === 'ArrowUp' ? -1 : 1) + items.length) % items.length;
              items[next]?.focus({ preventScroll: true });
            }
          }, true);

          group.addEventListener('click', (ev) => {
            const btn = ev.target instanceof Element ? ev.target.closest('button') : null;
            if (!btn || btn.closest('[focusgroup]') !== group || btn.getAttribute('aria-haspopup') === 'menu') return;
            const fromPointer = ev.detail > 0;

            // Populate preset target fields when data-menu-set-* attributes are configured
            const presetVal = btn.dataset.ltlPreset;
            if (presetVal) {
              const sel = document.getElementById('ltl-preset-select');
              if (sel instanceof HTMLSelectElement) {
                sel.value = presetVal;
              }
              const authChk = document.getElementById('ltl-auth-gate');
              const fenceChk = document.getElementById('ltl-epoch-fencing');
              const retryChk = document.getElementById('ltl-bounded-retry');
              if (authChk instanceof HTMLInputElement) authChk.checked = presetVal !== 'unauthenticated_public_route';
              if (fenceChk instanceof HTMLInputElement) fenceChk.checked = presetVal !== 'unfenced_dual_leader';
              if (retryChk instanceof HTMLInputElement) retryChk.checked = presetVal !== 'unbounded_retry_starvation';
            }

            const hawkesPreset = btn.dataset.hawkesPreset;
            if (hawkesPreset) {
              const hkSel = document.getElementById('hk-preset');
              if (hkSel instanceof HTMLSelectElement) {
                hkSel.value = hawkesPreset;
              }
              const hkName = document.getElementById('hk-name');
              if (hkName instanceof HTMLInputElement && btn.dataset.hawkesName) {
                hkName.value = btn.dataset.hawkesName;
              }
              const hkStatus = document.getElementById('hk-menu-status');
              if (hkStatus) {
                hkStatus.textContent = `Loaded scenario: ${hawkesPreset}`;
              }
            }

            const faultShards = btn.dataset.faultShards;
            const faultMode = btn.dataset.faultMode;
            const faultFormId = btn.dataset.submitForm || '';
            if (faultFormId) {
              const form = document.getElementById(faultFormId);
              if (form instanceof HTMLFormElement) {
                if (faultShards !== undefined) {
                  const shInp = form.querySelector('input[name="shard_indices_csv"]');
                  if (shInp) shInp.value = faultShards;
                }
                if (faultMode !== undefined) {
                  const mInp = form.querySelector('input[name="fault_mode"]');
                  if (mInp) mInp.value = faultMode;
                }
                closeMenuAndRestoreFocus(menu, { fromPointer });
                form.requestSubmit();
                return;
              }
            }

            closeMenuAndRestoreFocus(menu, { fromPointer });
          });
        }
      }
    }
  };

  document.addEventListener('focusin', (ev) => {
    const target = ev.target instanceof Element ? ev.target : null;
    if (!target) return;
    for (const openMenu of document.querySelectorAll('[popover]:has(> [focusgroup~="menu"])')) {
      if (!isPopoverMenuOpen(openMenu)) continue;
      const trig = triggerForMenu(openMenu);
      if (!openMenu.contains(target) && target !== trig && !(trig && trig.contains(target))) {
        try { openMenu.hidePopover?.(); } catch {}
      }
    }
  });

  const scrollRevealResizeObserver = typeof ResizeObserver !== 'undefined'
    ? new ResizeObserver((entries) => {
        for (const { target } of entries) {
          if (target instanceof HTMLElement) {
            const hiddenPx = Math.max(0, target.scrollWidth - target.clientWidth);
            target.classList.toggle('is-truncated', hiddenPx > 1);
          }
        }
      })
    : null;

  const observedAnchorPopovers = new WeakSet();
  const supportsPositionArea = typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && CSS.supports('position-area: bottom');

  const initScrollRevealLabels = (root = document) => {
    if (!scrollRevealResizeObserver) return;
    for (const lbl of root.querySelectorAll('.rf-scroll-reveal-label, .rf-w26-single-line, .rf-w49-single-line')) {
      lbl.classList.toggle('is-truncated', (lbl.scrollWidth - lbl.clientWidth) > 1);
      if (observedScrollRevealLabels.has(lbl)) continue;
      observedScrollRevealLabels.add(lbl);
      scrollRevealResizeObserver.observe(lbl);
    }
    if (!supportsPositionArea) {
      for (const pop of root.querySelectorAll('.rf-w49-spring-popover[id]')) {
        if (observedAnchorPopovers.has(pop)) continue;
        observedAnchorPopovers.add(pop);
        pop.addEventListener('beforetoggle', (ev) => {
          if (ev.newState !== 'open') return;
          const trig = document.querySelector(`[popovertarget="${CSS.escape(pop.id)}"]`);
          if (!trig) return;
          const r = trig.getBoundingClientRect();
          pop.style.top = `${Math.round(r.bottom + 6)}px`;
          pop.style.left = `${Math.max(8, Math.round(r.right - 260))}px`;
        });
      }
    }
  };

  const supportsScrollTimeline = typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && CSS.supports('animation-timeline', 'scroll()');
  const supportsBeforeMatch = typeof HTMLElement !== 'undefined' && ('onbeforematch' in HTMLElement.prototype);
  const observedTabScrollers = new WeakSet();

  const initWave27Enhancements = (root = document) => {
    // Fallback for browsers without hidden="until-found" / onbeforematch: reveal standalone searchable panels & sync aria-expanded
    if (!supportsBeforeMatch) {
      for (const panel of root.querySelectorAll('.rf-searchable-panel[hidden="until-found"]')) {
        panel.removeAttribute('hidden');
        if (panel.id) {
          for (const btn of document.querySelectorAll(`button[command="--toggle-found-panel"][commandfor="${CSS.escape(panel.id)}"], button[aria-controls="${CSS.escape(panel.id)}"]`)) {
            btn.setAttribute('aria-expanded', 'true');
          }
        }
      }
    }
    // IntersectionObserver scroll-fade fallback when scroll-driven animations are unsupported
    if (!supportsScrollTimeline && typeof IntersectionObserver !== 'undefined') {
      for (const scroller of root.querySelectorAll('.rf-w27-tablist')) {
        if (observedTabScrollers.has(scroller)) continue;
        observedTabScrollers.add(scroller);
        const first = scroller.firstElementChild;
        const last = scroller.lastElementChild;
        if (!first || !last) continue;
        const obs = new IntersectionObserver((entries) => {
          for (const { target, intersectionRatio } of entries) {
            scroller.classList.toggle(target === first ? 'more-start' : 'more-end', intersectionRatio < 1);
          }
        }, { root: scroller, threshold: 1, rootMargin: '1px' });
        obs.observe(first);
        obs.observe(last);
      }
    }
  };

  const initSiblingSpectrums = (root = document) => {
    if (supportsSiblingIndex) return;
    for (const group of root.querySelectorAll?.('.rf-w46-hull-spectrum') || []) {
      const items = group.querySelectorAll(':scope > .rf-w46-hull-chip');
      items.forEach((item, index) => {
        item.style.setProperty('--sibling-index', String(index + 1));
        item.style.setProperty('--sibling-count', String(items.length));
      });
    }
  };

  // Wave 53: animate-to-from-top-layer discrete display probe + [data-closing] exit fallback
  // and declarative-dialog-popover-control aria-expanded + hide-popover focus restoration
  let cachedSupportsDisplayTransition;
  const canTransitionDisplay = () => {
    if (cachedSupportsDisplayTransition !== undefined) return cachedSupportsDisplayTransition;
    if (!window.CSS?.supports?.('transition-behavior', 'allow-discrete') || !document.body) {
      return false;
    }
    const probe = document.createElement('div');
    probe.style.cssText = 'transition: display 1s allow-discrete !important; display: block;';
    document.body.appendChild(probe);
    void getComputedStyle(probe).display;
    probe.style.display = 'none';
    cachedSupportsDisplayTransition = getComputedStyle(probe).display === 'block';
    probe.remove();
    return cachedSupportsDisplayTransition;
  };

  const supportsTopLayerExit = () => Boolean(window.CSS?.supports?.('overlay', 'auto') && canTransitionDisplay());

  const closeTopLayer = async (element) => {
    if (!supportsTopLayerExit()) {
      element.setAttribute('data-closing', '');
      const animations = typeof element.getAnimations === 'function' ? element.getAnimations({ subtree: true }) : [];
      if (animations.length > 0) {
        await Promise.race([
          Promise.allSettled(animations.map((a) => a.finished)),
          new Promise((r) => setTimeout(r, 400)),
        ]);
      }
      if (!element.hasAttribute('data-closing')) return;
      element.removeAttribute('data-closing');
    }
    if (element instanceof HTMLDialogElement && element.open) {
      element.close();
    } else if (typeof element.hidePopover === 'function') {
      try { element.hidePopover(); } catch {}
    }
  };

  const boundW53TopLayers = new WeakSet();
  const initWave53TopLayers = (root = document) => {
    for (const dlg of root.querySelectorAll?.('dialog.rf-w53-top-layer') || []) {
      if (boundW53TopLayers.has(dlg)) continue;
      boundW53TopLayers.add(dlg);
      dlg.addEventListener('cancel', (ev) => {
        if (!supportsTopLayerExit()) {
          ev.preventDefault();
          void closeTopLayer(dlg);
        }
      });
    }
    for (const pop of root.querySelectorAll?.('[popover].rf-w53-cmd-popover[id]') || []) {
      if (boundW53TopLayers.has(pop)) continue;
      boundW53TopLayers.add(pop);
      const syncExpanded = (ev) => {
        const isOpen = ev.newState === 'open';
        for (const trig of document.querySelectorAll(`button[command="toggle-popover"][commandfor="${CSS.escape(pop.id)}"]`)) {
          trig.setAttribute('aria-expanded', String(isOpen));
        }
      };
      pop.addEventListener('beforetoggle', syncExpanded);
      pop.addEventListener('toggle', syncExpanded);
      for (const hideBtn of pop.querySelectorAll(`button[command="hide-popover"][commandfor="${CSS.escape(pop.id)}"]`)) {
        hideBtn.addEventListener('click', () => {
          const trig = document.querySelector(`button[command="toggle-popover"][commandfor="${CSS.escape(pop.id)}"], button[command="show-popover"][commandfor="${CSS.escape(pop.id)}"]`);
          setTimeout(() => {
            if (trig instanceof HTMLElement && !pop.matches(':popover-open')) {
              trig.focus({ preventScroll: true });
            }
          }, 0);
        });
      }
    }
  };

  // Wave 54: custom-button-actions (capture-phase command listener + CommandEvent polyfill fallback),
  // light-dismiss-a-dialog (closedBy rect fallback), and search-hidden-content (beforematch ARIA sync)
  let w54ListenersBound = false;
  const boundW54Searchable = new WeakSet();
  const boundW54LightDialogs = new WeakSet();

  if (typeof globalThis !== 'undefined' && !globalThis.CommandEvent) {
    globalThis.CommandEvent = class CommandEvent extends Event {
      constructor(type, { source = null, command = '', ...options } = {}) {
        super(type, options);
        this.source = source;
        this.command = command;
      }
    };
  }

  const w54PresetMap = {
    '--load-steady': 'certified_brent_floyd_steady_heartbeat_orbit',
    '--load-warmup': 'long_transient_warmup_orbit_near_cap_warn',
    '--load-livelock': 'unauthorized_flap_livelock_cycle_breach',
  };

  const handleW54CustomCommand = (event) => {
    const cmd = String(event.command || '');
    if (!cmd.startsWith('--')) return;
    const target = event.composedPath?.()?.[0] instanceof Element ? event.composedPath()[0] : event.target;
    const source = event.source instanceof Element ? event.source : null;
    if (!(target instanceof HTMLElement)) return;

    if (cmd in w54PresetMap && target.dataset.presetSelect) {
      const sel = document.getElementById(target.dataset.presetSelect);
      if (sel instanceof HTMLSelectElement) {
        sel.value = w54PresetMap[cmd];
        sel.dispatchEvent(new Event('change', { bubbles: true }));
      }
      if (target.id) {
        for (const btn of document.querySelectorAll(`button[commandfor="${CSS.escape(target.id)}"][command^="--load-"]`)) {
          btn.setAttribute('aria-pressed', String(btn === source));
        }
      }
    } else if (cmd === '--highlight-damped') {
      const next = target.classList.toggle('is-damped-highlighted');
      source?.setAttribute('aria-pressed', String(next));
    } else if (cmd === '--toggle-searchable') {
      const isHidden = target.hasAttribute('hidden');
      if (isHidden) {
        target.removeAttribute('hidden');
      } else {
        target.setAttribute('hidden', 'until-found');
      }
      source?.setAttribute('aria-expanded', String(isHidden));
    }
  };

  const initWave54Enhancements = (root = document) => {
    if (!w54ListenersBound) {
      w54ListenersBound = true;
      // Mandatory capture-phase listener because the native 'command' event does not bubble
      document.addEventListener('command', handleW54CustomCommand, { capture: true });

      if (!supportsInvokerCommands) {
        document.addEventListener('click', (ev) => {
          const btn = ev.composedPath?.().find((el) => el?.matches?.('button[commandfor][command^="--"]'));
          if (!(btn instanceof HTMLButtonElement)) return;
          const cmd = btn.getAttribute('command') || '';
          if (cmd === '--sort' || cmd.startsWith('--copy')) return;
          const target = document.getElementById(btn.getAttribute('commandfor') || '');
          if (target) {
            target.dispatchEvent(new globalThis.CommandEvent('command', { command: cmd, source: btn }));
          }
        });
      }
    }

    // light-dismiss-a-dialog fallback for browsers lacking HTMLDialogElement.prototype.closedBy
    if (!supportsDialogClosedBy) {
      for (const dlg of root.querySelectorAll?.('dialog.rf-w54-light-dialog[closedby="any"]') || []) {
        if (boundW54LightDialogs.has(dlg)) continue;
        boundW54LightDialogs.add(dlg);
        dlg.addEventListener('click', (ev) => {
          if (ev.target !== dlg) return;
          const rect = dlg.getBoundingClientRect();
          const inBox = rect.top <= ev.clientY && ev.clientY <= rect.top + rect.height &&
            rect.left <= ev.clientX && ev.clientX <= rect.left + rect.width;
          if (!inBox) dlg.close();
        });
      }
    }

    // search-hidden-content: synchronize aria-expanded on beforematch, or reveal if unsupported
    for (const host of root.querySelectorAll?.('.rf-w54-searchable-host') || []) {
      if (boundW54Searchable.has(host)) continue;
      boundW54Searchable.add(host);
      if (!supportsBeforeMatch) {
        host.removeAttribute('hidden');
        if (host.id) {
          for (const btn of document.querySelectorAll(`button[aria-controls="${CSS.escape(host.id)}"]`)) {
            btn.setAttribute('aria-expanded', 'true');
          }
        }
      } else {
        host.addEventListener('beforematch', () => {
          if (host.id) {
            for (const btn of document.querySelectorAll(`button[aria-controls="${CSS.escape(host.id)}"]`)) {
              btn.setAttribute('aria-expanded', 'true');
            }
          }
        });
      }
    }
  };

  // Wave 55: interest-triggered-action-previews (interestfor + interest/loseinterest without live-region echo),
  // defer-rendering-heavy-content (content-visibility: hidden cached toggle), and copy-button (command="--copy-w55"
  // with external role="status" bubble, opacity hiding, non-disabled repeat clicks, and VoiceOver \u00A0 dedup).
  const w55SupportsInterestInvoker = typeof HTMLButtonElement !== 'undefined' && ('interestForElement' in HTMLButtonElement.prototype);
  const w55CopyTimers = new WeakMap();
  const w55BoundInterestStages = new WeakSet();
  const w55BoundInterestButtons = new WeakSet();
  let w55GlobalBound = false;
  let lastW55CopyMessage = '';

  const w55EffectDescriptions = {
    'benign-suffix': 'Preview: canary_hb_ok triggers trie terminal + compressed dictLink[u] suffix hit "hb_ok" (score 8/40 = 20% safe).',
    'suspicious-warn': 'Preview: chmod 777 + cve advisory traverse BFS failure links in 0 backtracks (score 36/40 = 90% warn).',
    'critical-ioc': 'Preview: ld_preload + ptrace + execve (plus suffix "cve" via dictLink) breach IOC cap immediately.',
  };

  const legacyW55Copy = (text) => {
    const field = Object.assign(document.createElement('textarea'), { value: text });
    field.setAttribute('readonly', '');
    field.style.cssText = 'position:fixed;inset-block-start:0;opacity:0';
    document.body.append(field);
    field.select();
    try {
      return document.execCommand('copy');
    } finally {
      field.remove();
    }
  };

  const reportW55Copy = (button, ok) => {
    if (!(button instanceof HTMLElement)) return;
    const tip = button.nextElementSibling;
    clearTimeout(w55CopyTimers.get(button));
    button.removeAttribute('data-copied');
    button.removeAttribute('data-failed');
    let message = ok ? 'Copied' : 'Copy failed';
    if (message === lastW55CopyMessage) {
      message += '\u00A0';
    }
    lastW55CopyMessage = message;
    if (tip) tip.textContent = '';
    void button.offsetWidth;
    button.setAttribute(ok ? 'data-copied' : 'data-failed', '');
    requestAnimationFrame(() => {
      if (tip) tip.textContent = message;
    });
    w55CopyTimers.set(button, setTimeout(() => {
      button.removeAttribute('data-copied');
      button.removeAttribute('data-failed');
      if (tip) tip.textContent = '';
    }, 2000));
  };

  const copyW55 = async (button, target) => {
    if (!(button instanceof HTMLElement) || !(target instanceof HTMLElement)) return;
    const text = target.matches('input, textarea') ? target.value : (target.innerText || target.textContent || '').trim();
    if (!text) return;
    try {
      try {
        await navigator.clipboard.writeText(text);
      } catch {
        if (!legacyW55Copy(text)) throw new Error('Copy failed');
      }
      reportW55Copy(button, true);
    } catch {
      reportW55Copy(button, false);
    }
  };

  const parseDelayMS = (raw, fallbackMS) => {
    const s = String(raw || '').trim();
    if (!s) return fallbackMS;
    if (s.endsWith('ms')) return Math.max(0, parseFloat(s) || 0);
    if (s.endsWith('s')) return Math.max(0, (parseFloat(s) || 0) * 1000);
    return fallbackMS;
  };

  const initWave55Enhancements = (root = document) => {
    if (!w55GlobalBound) {
      w55GlobalBound = true;

      // Register only one copy command path so a click never copies twice
      if (supportsInvokerCommands) {
        document.addEventListener('command', (event) => {
          const cmd = String(event.command || '');
          if (cmd.startsWith('--copy-w55')) {
            void copyW55(event.source, event.target);
          } else if (cmd === '--toggle-cached-ortho') {
            const target = event.target instanceof HTMLElement ? event.target : null;
            const source = event.source instanceof HTMLElement ? event.source : null;
            if (!target) return;
            const nowHidden = target.classList.toggle('is-inactive');
            source?.setAttribute('aria-expanded', String(!nowHidden));
          }
        }, true);
      } else {
        document.addEventListener('click', (event) => {
          const copyBtn = event.target instanceof Element ? event.target.closest('button[command^="--copy-w55"]') : null;
          if (copyBtn instanceof HTMLButtonElement) {
            const target = document.getElementById(copyBtn.getAttribute('commandfor') || '');
            if (target) void copyW55(copyBtn, target);
            return;
          }
          const cacheBtn = event.target instanceof Element ? event.target.closest('button[command="--toggle-cached-ortho"]') : null;
          if (cacheBtn instanceof HTMLButtonElement) {
            const target = document.getElementById(cacheBtn.getAttribute('commandfor') || '');
            if (target) {
              const nowHidden = target.classList.toggle('is-inactive');
              cacheBtn.setAttribute('aria-expanded', String(!nowHidden));
            }
          }
        });
      }
    }

    for (const stage of root.querySelectorAll?.('[data-w55-interest-stage]') || []) {
      if (w55BoundInterestStages.has(stage)) continue;
      w55BoundInterestStages.add(stage);
      const defaultMsg = stage.dataset.defaultPreview || stage.textContent || '';

      stage.addEventListener('interest', (ev) => {
        const src = ev.source instanceof HTMLElement ? ev.source : null;
        const eff = src?.dataset?.effect || '';
        if (eff) {
          stage.dataset.preview = eff;
          const labelEl = stage.querySelector('[data-w55-preview-body]') || stage;
          labelEl.textContent = w55EffectDescriptions[eff] || eff;
        }
      });

      stage.addEventListener('loseinterest', () => {
        delete stage.dataset.preview;
        const labelEl = stage.querySelector('[data-w55-preview-body]') || stage;
        labelEl.textContent = defaultMsg;
      });
    }

    for (const btn of root.querySelectorAll?.('.rf-w55-interest-bar button[interestfor][data-effect]') || []) {
      if (w55BoundInterestButtons.has(btn)) continue;
      w55BoundInterestButtons.add(btn);

      btn.addEventListener('click', () => {
        const preset = btn.dataset.ahcPreset || '';
        const sel = document.getElementById('ahc-preset');
        if (preset && sel instanceof HTMLSelectElement) {
          sel.value = preset;
          sel.dispatchEvent(new Event('change', { bubbles: true }));
        }
        const bar = btn.closest('.rf-w55-interest-bar');
        if (bar) {
          for (const sib of bar.querySelectorAll('button[interestfor]')) {
            sib.setAttribute('aria-pressed', String(sib === btn));
          }
        }
      });

      if (!w55SupportsInterestInvoker) {
        let inTimer = 0;
        let outTimer = 0;
        const triggerInterest = () => {
          clearTimeout(outTimer);
          const cs = getComputedStyle(btn);
          const delay = parseDelayMS(cs.getPropertyValue('--interest-delay-start'), 200);
          clearTimeout(inTimer);
          inTimer = setTimeout(() => {
            const target = document.getElementById(btn.getAttribute('interestfor') || '');
            if (!target) return;
            const bar = btn.closest('.rf-w55-interest-bar') || document;
            for (const other of bar.querySelectorAll(`button.interest-source[interestfor="${CSS.escape(target.id)}"]`)) {
              if (other !== btn) other.classList.remove('interest-source');
            }
            btn.classList.add('interest-source');
            target.classList.add('interest-target');
            const ev = new Event('interest');
            ev.source = btn;
            target.dispatchEvent(ev);
          }, delay);
        };
        const clearInterest = (immediate = false) => {
          clearTimeout(inTimer);
          const cs = getComputedStyle(btn);
          const delay = immediate ? 0 : parseDelayMS(cs.getPropertyValue('--interest-delay-end'), 100);
          clearTimeout(outTimer);
          outTimer = setTimeout(() => {
            if (!btn.classList.contains('interest-source')) return;
            btn.classList.remove('interest-source');
            const target = document.getElementById(btn.getAttribute('interestfor') || '');
            if (!target) return;
            target.classList.remove('interest-target');
            const ev = new Event('loseinterest');
            ev.source = btn;
            target.dispatchEvent(ev);
          }, delay);
        };
        btn.addEventListener('pointerenter', triggerInterest);
        btn.addEventListener('focusin', triggerInterest);
        btn.addEventListener('pointerleave', () => clearInterest(false));
        btn.addEventListener('focusout', () => clearInterest(false));
        btn.addEventListener('keydown', (ev) => {
          if (ev.key === 'Escape') clearInterest(true);
        });
      }
    }
  };

  // Wave 56: viewport-aware-dropdowns (popover action button group without ARIA menu roles),
  // animate-to-intrinsic-sizes (CSSTransition-settled hidden + aria-expanded sync), and
  // brand-consistent-forms (@supports not accent-color dynamic range --progress fallback).
  const w56BoundPanels = new WeakSet();
  const w56BoundExpanders = new WeakSet();
  const w56BoundSliders = new WeakSet();
  const w56SupportsAccentColor = typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && CSS.supports('accent-color', '#4338ca');

  const initWave56Enhancements = (root = document) => {
    for (const panel of root.querySelectorAll?.('[popover].rf-w56-anchored-panel') || []) {
      if (w56BoundPanels.has(panel)) continue;
      w56BoundPanels.add(panel);

      panel.addEventListener('click', (ev) => {
        const btn = ev.target instanceof Element ? ev.target.closest('button[data-kmp-preset]') : null;
        if (!(btn instanceof HTMLButtonElement)) return;
        const preset = btn.dataset.kmpPreset || '';
        const sel = document.getElementById('kmp-preset');
        if (preset && sel instanceof HTMLSelectElement) {
          sel.value = preset;
          sel.dispatchEvent(new Event('change', { bubbles: true }));
        }
        try { panel.hidePopover?.(); } catch {}
      });
    }

    for (const trig of root.querySelectorAll?.('button[data-w56-expand-target]') || []) {
      if (w56BoundExpanders.has(trig)) continue;
      w56BoundExpanders.add(trig);

      trig.addEventListener('click', () => {
        const targetId = trig.getAttribute('data-w56-expand-target') || '';
        const box = document.getElementById(targetId);
        if (!box) return;
        const isExpanded = trig.getAttribute('aria-expanded') === 'true';
        if (!isExpanded) {
          box.hidden = false;
          void box.offsetWidth;
          box.classList.add('is-expanded');
          trig.setAttribute('aria-expanded', 'true');
        } else {
          box.classList.remove('is-expanded');
          trig.setAttribute('aria-expanded', 'false');
          const transitions = typeof box.getAnimations === 'function'
            ? box.getAnimations().filter((anim) => typeof CSSTransition !== 'undefined' && anim instanceof CSSTransition)
            : [];
          if (transitions.length === 0) {
            box.hidden = true;
          } else {
            Promise.allSettled(transitions.map((t) => t.finished)).then(() => {
              if (!box.classList.contains('is-expanded')) {
                box.hidden = true;
              }
            });
          }
        }
      });
    }

    if (!w56SupportsAccentColor) {
      for (const slider of root.querySelectorAll?.('.rf-w56-brand-form input[type="range"]') || []) {
        if (w56BoundSliders.has(slider)) continue;
        w56BoundSliders.add(slider);
        const syncPct = () => {
          const minV = Number(slider.min || 0);
          const maxV = Number(slider.max || 100);
          const curV = Number(slider.value || 0);
          const pct = maxV > minV ? ((curV - minV) * 100) / (maxV - minV) : 0;
          slider.style.setProperty('--progress', `${Math.round(pct)}%`);
        };
        syncPct();
        slider.addEventListener('input', syncPct);
      }
    }
  };

  // Wave 57: single-line-overflow (unconditional ResizeObserver fallback for
  // scroll(self inline) & style queries), slider (--control-value + --attr-min/--attr-max
  // + aria-valuetext), and accordion (--w57-toggle-all + commandForElement fallback)
  const w57ObservedLabels = new WeakSet();
  const w57BoundSliders = new WeakSet();
  const w57BoundToggleBtns = new WeakSet();
  const w57SupportsCommandFor = typeof HTMLButtonElement !== 'undefined' &&
    Object.hasOwn(HTMLButtonElement.prototype, 'commandForElement');
  let w57GlobalAccordionBound = false;

  const w57TruncationObserver = typeof ResizeObserver === 'function'
    ? new ResizeObserver((entries) => {
        for (const { target } of entries) {
          if (!(target instanceof HTMLElement)) continue;
          const hiddenPx = Math.max(0, target.scrollWidth - target.clientWidth);
          target.classList.toggle('is-w57-truncated', hiddenPx > 0);
          target.style.setProperty('--w57-scroll-width', String(Math.max(80, hiddenPx)));
        }
      })
    : null;

  const runW57ToggleAll = (accordion, sourceBtn) => {
    if (!(accordion instanceof HTMLElement) || !(sourceBtn instanceof HTMLElement)) return;
    const expand = sourceBtn.getAttribute('aria-expanded') !== 'true';
    const items = accordion.querySelectorAll(':scope > details');
    for (const d of items) {
      d.open = expand;
    }
    sourceBtn.setAttribute('aria-expanded', String(expand));
  };

  const initWave57Enhancements = (root = document) => {
    if (!w57GlobalAccordionBound) {
      w57GlobalAccordionBound = true;
      document.addEventListener('command', (ev) => {
        if (ev.command !== '--w57-toggle-all') return;
        const targetAcc = ev.target instanceof HTMLElement ? ev.target : null;
        const sourceBtn = ev.source instanceof HTMLElement ? ev.source : null;
        if (targetAcc && sourceBtn) {
          runW57ToggleAll(targetAcc, sourceBtn);
        }
      }, { capture: true });

      document.addEventListener('toggle', (ev) => {
        const det = ev.target;
        if (!(det instanceof HTMLDetailsElement) || !det.matches('.rf-w57-accordion > details')) return;
        const acc = det.parentElement;
        if (!acc) return;
        const btn = document.querySelector(`[command="--w57-toggle-all"][commandfor="${CSS.escape(acc.id)}"]`);
        if (!btn) return;
        const items = acc.querySelectorAll(':scope > details');
        const allOpen = items.length > 0 && Array.prototype.every.call(items, (d) => d.open);
        btn.setAttribute('aria-expanded', String(allOpen));
      }, { capture: true });
    }

    if (w57TruncationObserver) {
      for (const lbl of root.querySelectorAll?.('.rf-w57-fade-label') || []) {
        if (w57ObservedLabels.has(lbl)) continue;
        w57ObservedLabels.add(lbl);
        const hiddenPx = Math.max(0, lbl.scrollWidth - lbl.clientWidth);
        lbl.classList.toggle('is-w57-truncated', hiddenPx > 0);
        lbl.style.setProperty('--w57-scroll-width', String(Math.max(80, hiddenPx)));
        w57TruncationObserver.observe(lbl);
      }
    }

    for (const slider of root.querySelectorAll?.('input[type="range"].rf-w57-slider') || []) {
      if (w57BoundSliders.has(slider)) continue;
      w57BoundSliders.add(slider);
      const outId = slider.getAttribute('data-w57-output');
      const unitSuffix = slider.getAttribute('data-w57-unit') || '';
      const syncSliderValue = () => {
        slider.style.setProperty('--attr-min', slider.min || '0');
        slider.style.setProperty('--attr-max', slider.max || '100');
        slider.style.setProperty('--control-value', slider.value);
        const formatted = `${slider.value}${unitSuffix}`;
        slider.setAttribute('aria-valuetext', formatted);
        if (outId) {
          const outEl = document.getElementById(outId);
          if (outEl) outEl.textContent = formatted;
        }
      };
      syncSliderValue();
      slider.addEventListener('input', syncSliderValue);
    }

    if (!w57SupportsCommandFor) {
      for (const btn of root.querySelectorAll?.('button[command="--w57-toggle-all"][commandfor]') || []) {
        if (w57BoundToggleBtns.has(btn)) continue;
        w57BoundToggleBtns.add(btn);
        btn.addEventListener('click', () => {
          const acc = document.getElementById(btn.getAttribute('commandfor') || '');
          if (acc) runW57ToggleAll(acc, btn);
        });
      }
    }
  };

  // Wave 58: progress-ring (attr(value type(<number>)) MutationObserver fallback),
  // copy-button (Invoker Commands + Async Clipboard + legacyCopy + VoiceOver \u00A0),
  // style-parent-with-has (aria-invalid + conditional aria-describedby + :has/:user-invalid fallbacks),
  // and tabs + search-hidden-content (selection-follows-focus, beforematch sync, IntersectionObserver fade fallback)
  const w58ObservedRings = new WeakSet();
  const w58BoundTabs = new WeakSet();
  const w58ObservedScrollers = new WeakSet();
  const w58BoundForms = new WeakSet();
  const w58FlaggedFields = new WeakSet();
  const w58AnnouncedFields = new WeakSet();
  const w58DirtyFields = new WeakMap();
  const w58CopyTimers = new WeakMap();
  let w58CopyGlobalBound = false;
  let w58LastCopyMessage = '';
  let w58AnnouncerEl = null;
  let w58AnnounceTimer = null;
  let w58AnnouncedFieldRef = null;

  const w58SupportsAttrNumber = typeof CSS !== 'undefined' &&
    typeof CSS.supports === 'function' &&
    CSS.supports('width: attr(value type(<number>))');
  const w58SupportsUserInvalid = typeof CSS !== 'undefined' &&
    typeof CSS.supports === 'function' &&
    CSS.supports('selector(:user-invalid)');
  const w58SupportsHas = typeof CSS !== 'undefined' &&
    typeof CSS.supports === 'function' &&
    CSS.supports('selector(:has(a))');
  const w58SupportsScrollTimeline = typeof CSS !== 'undefined' &&
    typeof CSS.supports === 'function' &&
    CSS.supports('animation-timeline', 'scroll()');
  const w58SupportsFocusGroup = typeof HTMLElement !== 'undefined' &&
    Object.hasOwn(HTMLElement.prototype, 'focusGroup');

  const w58LegacyCopy = (text) => {
    const field = Object.assign(document.createElement('textarea'), { value: text });
    field.setAttribute('readonly', '');
    field.style.cssText = 'position:fixed;inset-block-start:0;opacity:0';
    document.body.append(field);
    field.select();
    try {
      return document.execCommand('copy');
    } finally {
      field.remove();
    }
  };

  const w58ReportCopy = (button, ok) => {
    if (!(button instanceof HTMLElement)) return;
    const tip = button.nextElementSibling;
    clearTimeout(w58CopyTimers.get(button));
    button.removeAttribute('data-copied');
    button.removeAttribute('data-failed');
    let message = ok ? 'Copied' : 'Copy failed';
    if (message === w58LastCopyMessage) {
      message += '\u00A0';
    }
    w58LastCopyMessage = message;
    if (tip) tip.textContent = '';
    void button.offsetWidth;
    button.setAttribute(ok ? 'data-copied' : 'data-failed', '');
    requestAnimationFrame(() => {
      if (tip) tip.textContent = message;
    });
    w58CopyTimers.set(button, setTimeout(() => {
      button.removeAttribute('data-copied');
      button.removeAttribute('data-failed');
      if (tip) tip.textContent = '';
    }, 2000));
  };

  const w58PerformCopy = async (button, target) => {
    if (!(button instanceof HTMLElement) || !(target instanceof HTMLElement)) return;
    const text = target.matches('input, textarea')
      ? target.value
      : (target.innerText || target.textContent || '').trim();
    if (!text) return;
    try {
      await navigator.clipboard.writeText(text);
      w58ReportCopy(button, true);
    } catch {
      if (w58LegacyCopy(text)) {
        w58ReportCopy(button, true);
      } else {
        w58ReportCopy(button, false);
      }
    }
  };

  const w58LinkFieldError = (el, shown) => {
    const errorId = el.getAttribute('data-w58-error');
    if (!errorId) return;
    const ids = (el.getAttribute('aria-describedby') || '')
      .split(/\s+/)
      .filter((id) => id && id !== errorId);
    if (shown) ids.push(errorId);
    if (ids.length) el.setAttribute('aria-describedby', ids.join(' '));
    else el.removeAttribute('aria-describedby');
  };

  const w58EnsureAnnouncer = () => {
    if (w58AnnouncerEl && document.body.contains(w58AnnouncerEl)) return w58AnnouncerEl;
    w58AnnouncerEl = document.createElement('div');
    w58AnnouncerEl.setAttribute('aria-live', 'polite');
    w58AnnouncerEl.className = 'rf-w58-visually-hidden';
    document.body.append(w58AnnouncerEl);
    return w58AnnouncerEl;
  };

  const w58SpokenText = (node) => {
    if (!node) return '';
    const clone = node.cloneNode(true);
    clone.querySelectorAll?.('[aria-hidden="true"]').forEach((n) => n.remove());
    return (clone.textContent || '').replace(/\s+/g, ' ').trim();
  };

  const w58AnnounceFieldError = (el) => {
    const errorId = el.getAttribute('data-w58-error');
    const errNode = errorId ? document.getElementById(errorId) : null;
    if (!errNode) return;
    const announcer = w58EnsureAnnouncer();
    const labelPrefix = el.labels?.[0] ? `${w58SpokenText(el.labels[0])}: ` : '';
    clearTimeout(w58AnnounceTimer);
    announcer.textContent = '';
    w58AnnouncedFieldRef = el;
    w58AnnounceTimer = setTimeout(() => {
      announcer.textContent = labelPrefix + w58SpokenText(errNode);
    }, 500);
  };

  const w58SyncFieldValidity = (el, announce = false, forceInvalidEvent = false) => {
    if (!(el instanceof HTMLElement) || !el.matches('input, select, textarea')) return;
    let isInvalid = false;
    if (forceInvalidEvent && typeof el.validity?.valid === 'boolean' && !el.validity.valid) {
      isInvalid = true;
    } else if (w58SupportsUserInvalid) {
      isInvalid = el.matches(':user-invalid');
    } else if (typeof el.validity?.valid === 'boolean') {
      const dirty = w58DirtyFields.get(el);
      const activeDirty = Boolean(dirty && dirty.hasInteracted && dirty.hasBlurred);
      isInvalid = activeDirty && !el.validity.valid;
    }
    el.classList.toggle('user-invalid-fallback', Boolean(isInvalid && (!w58SupportsUserInvalid || !el.matches(':user-invalid'))));

    if (isInvalid) {
      if (announce && !w58AnnouncedFields.has(el)) {
        w58AnnounceFieldError(el);
        w58AnnouncedFields.add(el);
      }
      el.setAttribute('aria-invalid', 'true');
      w58LinkFieldError(el, true);
      w58FlaggedFields.add(el);
    } else if (w58FlaggedFields.has(el) || el.getAttribute('aria-invalid') !== 'true') {
      el.setAttribute('aria-invalid', 'false');
      w58LinkFieldError(el, false);
      w58FlaggedFields.delete(el);
      w58AnnouncedFields.delete(el);
      if (w58AnnouncedFieldRef === el && w58AnnouncerEl) {
        clearTimeout(w58AnnounceTimer);
        w58AnnouncerEl.textContent = '';
      }
    }

    if (!w58SupportsHas) {
      const card = el.closest('.rf-w58-form-card');
      if (card) {
        const hasErr = Boolean(card.querySelector(':is(:user-invalid, .user-invalid-fallback)'));
        card.classList.toggle('has-error-fallback', hasErr);
      }
      const grp = el.closest('.rf-w58-field-group');
      if (grp) {
        const grpErr = Boolean(grp.querySelector(':is(:user-invalid, .user-invalid-fallback)'));
        grp.classList.toggle('has-field-error-fallback', grpErr);
      }
    }
  };

  const initWave58Enhancements = (root = document) => {
    // 1. copy-button: register capture-phase command listener OR click fallback (never both)
    if (!w58CopyGlobalBound) {
      w58CopyGlobalBound = true;
      if ('CommandEvent' in window) {
        document.addEventListener('command', (ev) => {
          if (typeof ev.command === 'string' && ev.command.startsWith('--copy-w58')) {
            void w58PerformCopy(ev.source, ev.target);
          }
        }, true);
      } else {
        document.addEventListener('click', (ev) => {
          const btn = ev.target instanceof Element ? ev.target.closest('button[command^="--copy-w58"]') : null;
          if (!btn) return;
          const target = document.getElementById(btn.getAttribute('commandfor') || '');
          if (target) void w58PerformCopy(btn, target);
        });
      }
    }

    // 2. progress-ring: sync --w58-ring-val via MutationObserver when CSS attr(value type(<number>)) is unsupported
    for (const ring of root.querySelectorAll?.('progress.rf-w58-ring') || []) {
      if (w58ObservedRings.has(ring)) continue;
      w58ObservedRings.add(ring);
      const syncRing = () => {
        const val = ring.getAttribute('value') || '0';
        if (!w58SupportsAttrNumber) {
          ring.style.setProperty('--w58-ring-val', val);
        }
        if (!ring.hasAttribute('aria-valuetext')) {
          ring.setAttribute('aria-valuetext', `${val}%`);
        }
      };
      syncRing();
      if (!w58SupportsAttrNumber && typeof MutationObserver === 'function') {
        const mo = new MutationObserver(syncRing);
        mo.observe(ring, { attributes: true, attributeFilter: ['value'] });
      }
    }

    // 3. style-parent-with-has: sync aria-invalid + conditional aria-describedby on Wave 58 forms
    for (const card of root.querySelectorAll?.('.rf-w58-form-card') || []) {
      if (w58BoundForms.has(card)) continue;
      w58BoundForms.add(card);
      card.querySelectorAll('input, select, textarea').forEach((el) => w58SyncFieldValidity(el, false));

      card.addEventListener('blur', (ev) => {
        const el = ev.target;
        if (!(el instanceof HTMLElement) || !el.matches('input, select, textarea')) return;
        if (!w58SupportsUserInvalid) {
          const st = w58DirtyFields.get(el) || { hasInteracted: false, hasBlurred: false };
          st.hasBlurred = true;
          w58DirtyFields.set(el, st);
        }
        queueMicrotask(() => w58SyncFieldValidity(el, true, false));
      }, true);

      card.addEventListener('input', (ev) => {
        const el = ev.target;
        if (!(el instanceof HTMLElement) || !el.matches('input, select, textarea')) return;
        if (!w58SupportsUserInvalid) {
          const st = w58DirtyFields.get(el) || { hasInteracted: false, hasBlurred: false };
          st.hasInteracted = true;
          w58DirtyFields.set(el, st);
        }
        w58SyncFieldValidity(el, false, false);
      });

      card.addEventListener('change', (ev) => {
        const el = ev.target;
        if (!(el instanceof HTMLElement) || !el.matches('input, select, textarea')) return;
        queueMicrotask(() => w58SyncFieldValidity(el, true, false));
      }, true);

      card.addEventListener('invalid', (ev) => {
        const el = ev.target;
        if (!(el instanceof HTMLElement)) return;
        w58DirtyFields.set(el, { hasInteracted: true, hasBlurred: true });
        w58AnnouncedFields.add(el);
        w58SyncFieldValidity(el, false, true);
      }, true);

      const form = card.closest('form');
      if (form && !w58BoundForms.has(form)) {
        w58BoundForms.add(form);
        form.addEventListener('reset', () => {
          setTimeout(() => {
            card.querySelectorAll('input, select, textarea').forEach((el) => {
              w58DirtyFields.delete(el);
              el.classList.remove('user-invalid-fallback', 'user-valid-fallback');
              w58SyncFieldValidity(el, false);
            });
            card.classList.remove('has-error-fallback');
          }, 0);
        }, true);
      }
    }

    // 4. tabs + search-hidden-content: selection-follows-focus + hidden="until-found" beforematch sync
    for (const tabsRoot of root.querySelectorAll?.('.rf-w58-tabs') || []) {
      if (w58BoundTabs.has(tabsRoot)) continue;
      w58BoundTabs.add(tabsRoot);
      const tablist = tabsRoot.querySelector('.rf-w58-tablist');
      const tabs = Array.from(tablist?.querySelectorAll('[role="tab"]') || []);
      const panels = Array.from(tabsRoot.querySelectorAll(':scope > [role="tabpanel"]'));
      if (!tablist || tabs.length === 0 || panels.length === 0) continue;

      const selectTab = (selectedTab, moveFocus = false) => {
        for (const tab of tabs) {
          const isSelected = tab === selectedTab;
          tab.setAttribute('aria-selected', String(isSelected));
          tab.toggleAttribute('focusgroupstart', isSelected);
          if (!w58SupportsFocusGroup) {
            tab.setAttribute('tabindex', isSelected ? '0' : '-1');
          }
        }
        for (const panel of panels) {
          const ownsSelected = panel.getAttribute('aria-labelledby') === selectedTab.id;
          if (ownsSelected) {
            panel.removeAttribute('hidden');
            const hasFocusable = Boolean(panel.querySelector('a[href], button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex]:not([tabindex="-1"])'));
            if (!hasFocusable) panel.setAttribute('tabindex', '0');
            else panel.removeAttribute('tabindex');
          } else {
            panel.setAttribute('hidden', 'until-found');
            panel.removeAttribute('tabindex');
          }
        }
        if (moveFocus) {
          selectedTab.focus({ preventScroll: true });
        }
        try {
          selectedTab.scrollIntoView({ block: 'nearest', inline: 'nearest', container: 'nearest' });
        } catch {
          selectedTab.scrollIntoView({ block: 'nearest', inline: 'nearest' });
        }
      };

      const initialSelected = tabs.find((t) => t.getAttribute('aria-selected') === 'true') || tabs[0];
      selectTab(initialSelected, false);

      for (const tab of tabs) {
        tab.addEventListener('click', () => selectTab(tab, false));
        tab.addEventListener('focus', () => {
          if (tab.getAttribute('aria-selected') !== 'true') {
            selectTab(tab, false);
          }
        });
      }

      if (!w58SupportsFocusGroup) {
        tablist.addEventListener('keydown', (ev) => {
          const curIdx = tabs.indexOf(document.activeElement);
          if (curIdx < 0) return;
          let nextIdx = -1;
          if (ev.key === 'ArrowRight') nextIdx = (curIdx + 1) % tabs.length;
          else if (ev.key === 'ArrowLeft') nextIdx = (curIdx - 1 + tabs.length) % tabs.length;
          else if (ev.key === 'Home') nextIdx = 0;
          else if (ev.key === 'End') nextIdx = tabs.length - 1;
          if (nextIdx >= 0) {
            ev.preventDefault();
            selectTab(tabs[nextIdx], true);
          }
        });
      }

      tabsRoot.addEventListener('beforematch', (ev) => {
        const matchedPanel = ev.target instanceof Element ? ev.target.closest('[role="tabpanel"]') : null;
        if (!matchedPanel || ! panels.includes(matchedPanel)) return;
        const ownerTab = tabs.find((t) => t.id === matchedPanel.getAttribute('aria-labelledby'));
        if (ownerTab) {
          selectTab(ownerTab, false);
        }
      });

      if (!w58SupportsScrollTimeline && !w58ObservedScrollers.has(tablist) && typeof IntersectionObserver === 'function') {
        w58ObservedScrollers.add(tablist);
        const first = tablist.firstElementChild;
        const last = tablist.lastElementChild;
        if (first && last) {
          const io = new IntersectionObserver((entries) => {
            for (const { target, intersectionRatio } of entries) {
              tablist.classList.toggle(target === first ? 'more-start' : 'more-end', intersectionRatio < 1);
            }
          }, { root: tablist, threshold: 1, rootMargin: '1px' });
          io.observe(first);
          io.observe(last);
        }
      }
    }
  };

  // Wave 59: validate-input-after-interaction + accessible-error-announcement + style-parent-with-has
  const w59BoundCards = new WeakSet();
  const w59DirtyFields = new WeakMap();
  const w59FlaggedFields = new WeakSet();
  const w59AnnouncedFields = new WeakSet();
  let w59AnnouncerEl = null;
  let w59AnnounceTimer = null;
  let w59AnnouncedFieldRef = null;

  const w59LinkError = (el, shown) => {
    const errorId = el.dataset?.error;
    if (!errorId) return;
    const ids = (el.getAttribute('aria-describedby') || '')
      .split(/\s+/)
      .filter((id) => id && id !== errorId);
    if (shown) ids.push(errorId);
    if (ids.length) el.setAttribute('aria-describedby', ids.join(' '));
    else el.removeAttribute('aria-describedby');
  };

  const w59EnsureAnnouncer = () => {
    if (w59AnnouncerEl && document.body.contains(w59AnnouncerEl)) return w59AnnouncerEl;
    w59AnnouncerEl = document.createElement('div');
    w59AnnouncerEl.setAttribute('aria-live', 'polite');
    w59AnnouncerEl.className = 'rf-w59-visually-hidden';
    document.body.append(w59AnnouncerEl);
    return w59AnnouncerEl;
  };

  const w59SpokenText = (node) => {
    if (!node) return '';
    const copy = node.cloneNode(true);
    copy.querySelectorAll?.('[aria-hidden="true"]').forEach((n) => n.remove());
    copy.querySelectorAll?.('[role="img"][aria-label]').forEach((n) => n.replaceWith(`${n.getAttribute('aria-label')}: `));
    return (copy.textContent || '').replace(/\s+/g, ' ').trim();
  };

  const w59AnnounceError = (el) => {
    const errorId = el.dataset?.error;
    const error = errorId ? document.getElementById(errorId) : null;
    if (!error) return;
    const announcer = w59EnsureAnnouncer();
    const label = el.labels?.[0] ? `${w59SpokenText(el.labels[0])}: ` : '';
    clearTimeout(w59AnnounceTimer);
    announcer.textContent = '';
    w59AnnouncedFieldRef = el;
    w59AnnounceTimer = setTimeout(() => {
      announcer.textContent = label + w59SpokenText(error);
    }, 500);
  };

  const w59SyncAriaAndParent = (el, announce = false, forceInvalidEvent = false) => {
    if (!(el instanceof HTMLElement) || !el.matches('input, select, textarea')) return;
    let isInvalid = false;
    if (forceInvalidEvent && typeof el.validity?.valid === 'boolean' && !el.validity.valid) {
      isInvalid = true;
    } else if (w58SupportsUserInvalid) {
      isInvalid = el.matches(':user-invalid');
    } else if (typeof el.validity?.valid === 'boolean') {
      const st = w59DirtyFields.get(el);
      const interacted = Boolean(st && st.hasInteracted && st.hasBlurred);
      isInvalid = interacted && !el.validity.valid;
      el.classList.toggle('user-valid-fallback', interacted && el.validity.valid);
    }
    el.classList.toggle('user-invalid-fallback', Boolean(isInvalid && (!w58SupportsUserInvalid || !el.matches(':user-invalid'))));

    if (isInvalid) {
      if (announce && !w59AnnouncedFields.has(el)) {
        w59AnnounceError(el);
        w59AnnouncedFields.add(el);
      }
      el.setAttribute('aria-invalid', 'true');
      w59LinkError(el, true);
      w59FlaggedFields.add(el);
    } else if (w59FlaggedFields.has(el) || el.getAttribute('aria-invalid') !== 'true') {
      el.setAttribute('aria-invalid', 'false');
      w59LinkError(el, false);
      w59FlaggedFields.delete(el);
      w59AnnouncedFields.delete(el);
      if (w59AnnouncedFieldRef === el && w59AnnouncerEl) {
        clearTimeout(w59AnnounceTimer);
        w59AnnouncerEl.textContent = '';
      }
    }

    if (!w58SupportsHas) {
      const card = el.closest('.rf-w59-form-card');
      if (card) {
        const hasErr = Boolean(card.querySelector(':is(:user-invalid, .user-invalid-fallback)'));
        card.classList.toggle('has-error-fallback', hasErr);
      }
      const grp = el.closest('.rf-w59-field-group');
      if (grp) {
        const grpErr = Boolean(grp.querySelector(':is(:user-invalid, .user-invalid-fallback)'));
        grp.classList.toggle('has-field-error-fallback', grpErr);
      }
    }
  };

  const initWave59Enhancements = (root = document) => {
    for (const card of root.querySelectorAll?.('.rf-w59-form-card') || []) {
      if (w59BoundCards.has(card)) continue;
      w59BoundCards.add(card);
      card.querySelectorAll('input, select, textarea').forEach((el) => w59SyncAriaAndParent(el, false, false));

      card.addEventListener('blur', (ev) => {
        const el = ev.target;
        if (!(el instanceof HTMLElement) || !el.matches('input, select, textarea')) return;
        if (!w58SupportsUserInvalid) {
          const st = w59DirtyFields.get(el) || { hasInteracted: false, hasBlurred: false };
          st.hasBlurred = true;
          w59DirtyFields.set(el, st);
        }
        queueMicrotask(() => w59SyncAriaAndParent(el, true, false));
      }, true);

      card.addEventListener('input', (ev) => {
        const el = ev.target;
        if (!(el instanceof HTMLElement) || !el.matches('input, select, textarea')) return;
        if (!w58SupportsUserInvalid) {
          const st = w59DirtyFields.get(el) || { hasInteracted: false, hasBlurred: false };
          st.hasInteracted = true;
          w59DirtyFields.set(el, st);
        }
        w59SyncAriaAndParent(el, false, false);
      });

      card.addEventListener('change', (ev) => {
        const el = ev.target;
        if (!(el instanceof HTMLElement) || !el.matches('input, select, textarea')) return;
        queueMicrotask(() => w59SyncAriaAndParent(el, true, false));
      }, true);

      card.addEventListener('invalid', (ev) => {
        const el = ev.target;
        if (!(el instanceof HTMLElement)) return;
        w59DirtyFields.set(el, { hasInteracted: true, hasBlurred: true });
        w59AnnouncedFields.add(el);
        w59SyncAriaAndParent(el, false, true);
      }, true);

      const form = card.closest('form');
      if (form && !w59BoundCards.has(form)) {
        w59BoundCards.add(form);
        form.addEventListener('reset', () => {
          setTimeout(() => {
            card.querySelectorAll('input, select, textarea').forEach((el) => {
              w59DirtyFields.delete(el);
              el.classList.remove('user-invalid-fallback', 'user-valid-fallback');
              w59SyncAriaAndParent(el, false, false);
            });
            card.classList.remove('has-error-fallback');
          }, 0);
        }, true);
      }
    }
  };

  // Wave 61: modern-web-guidance `accordion` (--toggle-w61-all + capture-phase toggle sync)
  // and `single-line-overflow` (ResizeObserver scrollWidth > clientWidth fallback)
  const w61SupportsCommandFor = typeof HTMLButtonElement !== 'undefined' && Object.hasOwn(HTMLButtonElement.prototype, 'commandForElement');
  const w61ObservedLabels = new WeakSet();
  const w61TruncateObserver = typeof ResizeObserver === 'function'
    ? new ResizeObserver((entries) => {
        for (const { target } of entries) {
          if (target instanceof HTMLElement) {
            target.classList.toggle('is-truncated', target.scrollWidth > target.clientWidth);
          }
        }
      })
    : null;

  const syncW61AccordionToolbar = (acc) => {
    if (!(acc instanceof HTMLElement)) return;
    const btn = acc.querySelector(':scope > .rf-w61-acc-toolbar > [command="--toggle-w61-all"]');
    if (!btn) return;
    const items = acc.querySelectorAll(':scope > details');
    const allOpen = items.length > 0 && Array.prototype.every.call(items, (d) => d.open);
    btn.setAttribute('aria-expanded', String(allOpen));
  };

  const toggleAllW61Accordion = (acc, btn) => {
    if (!(acc instanceof HTMLElement) || !(btn instanceof HTMLElement)) return;
    const expand = btn.getAttribute('aria-expanded') !== 'true';
    for (const details of acc.querySelectorAll(':scope > details')) {
      details.open = expand;
    }
    syncW61AccordionToolbar(acc);
  };

  document.addEventListener('command', (ev) => {
    if (ev.command !== '--toggle-w61-all') return;
    const acc = ev.target instanceof HTMLElement ? ev.target : null;
    const btn = ev.source instanceof HTMLElement ? ev.source : null;
    if (acc && btn) toggleAllW61Accordion(acc, btn);
  }, { capture: true });

  if (!w61SupportsCommandFor) {
    document.addEventListener('click', (ev) => {
      const btn = ev.target instanceof Element ? ev.target.closest('[command="--toggle-w61-all"]') : null;
      if (!(btn instanceof HTMLElement)) return;
      const targetId = btn.getAttribute('commandfor') || '';
      const acc = targetId ? document.getElementById(targetId) : null;
      if (acc) toggleAllW61Accordion(acc, btn);
    });
  }

  document.addEventListener('toggle', (ev) => {
    const details = ev.target;
    if (!(details instanceof HTMLDetailsElement) || !details.matches('.rf-w61-accordion > details')) return;
    if (details.parentElement) syncW61AccordionToolbar(details.parentElement);
  }, { capture: true });

  const initWave61Enhancements = (root = document) => {
    for (const acc of root.querySelectorAll?.('.rf-w61-accordion') || []) {
      syncW61AccordionToolbar(acc);
    }
    for (const label of root.querySelectorAll?.('.rf-w61-single-line') || []) {
      if (!(label instanceof HTMLElement)) continue;
      label.classList.toggle('is-truncated', label.scrollWidth > label.clientWidth);
      if (w61TruncateObserver && !w61ObservedLabels.has(label)) {
        w61ObservedLabels.add(label);
        w61TruncateObserver.observe(label);
      }
    }
  };

  const w63ObservedCarousels = new WeakSet();
  const initWave63Enhancements = (root = document) => {
    if (typeof CSS === 'undefined' || CSS.supports('container-type', 'scroll-state')) return;
    if (typeof IntersectionObserver !== 'function') return;
    for (const carousel of root.querySelectorAll?.('.rf-w63-carousel') || []) {
      if (!(carousel instanceof HTMLElement) || w63ObservedCarousels.has(carousel)) continue;
      w63ObservedCarousels.add(carousel);
      const observer = new IntersectionObserver((entries) => {
        for (const entry of entries) {
          entry.target.classList.toggle('is-snapped', entry.isIntersecting);
        }
      }, {
        root: carousel,
        rootMargin: '0px -49%',
      });
      for (const item of carousel.querySelectorAll('.rf-w63-carousel-item')) {
        observer.observe(item);
      }
    }
  };

  const w64ObservedStrips = new WeakSet();
  let w64AnimListenerBound = false;
  const initWave64Enhancements = (root = document) => {
    if (!w64AnimListenerBound && typeof AnimationEvent !== 'undefined') {
      w64AnimListenerBound = true;
      document.addEventListener('animationstart', (ev) => {
        if (!(ev.target instanceof HTMLElement) || !ev.target.classList.contains('rf-w64-fade-strip')) return;
        const anim = 'animation' in AnimationEvent.prototype
          ? ev.animation
          : ev.target.getAnimations?.().find((a) => a.animationName === ev.animationName);
        if (anim) {
          ev.target.dataset.rfScrollAnimReady = '1';
        }
      }, { passive: true });
    }
    if (typeof CSS === 'undefined' || CSS.supports('animation-timeline', 'scroll()')) return;
    if (typeof IntersectionObserver !== 'function') return;
    for (const scroller of root.querySelectorAll?.('.rf-w64-fade-strip') || []) {
      if (!(scroller instanceof HTMLElement) || w64ObservedStrips.has(scroller)) continue;
      const first = scroller.firstElementChild;
      const last = scroller.lastElementChild;
      if (!first || !last) continue;
      w64ObservedStrips.add(scroller);
      const observer = new IntersectionObserver((entries) => {
        for (const { target, intersectionRatio } of entries) {
          scroller.classList.toggle(target === first ? 'more-start' : 'more-end', intersectionRatio < 1);
        }
      }, { root: scroller, threshold: 1, rootMargin: '1px' });
      observer.observe(first);
      if (last !== first) observer.observe(last);
    }
  };

  const initWave65Enhancements = (root = document) => {
    for (const col of root.querySelectorAll?.('.rf-w65-isolated-column') || []) {
      if (col instanceof HTMLElement) {
        col.dataset.rfContainedReady = '1';
      }
    }
  };

  let w66DensityBound = false;
  const initWave66Enhancements = (root = document) => {
    if (document.body) {
      const styleQueriesOK = getComputedStyle(document.body)
        .getPropertyValue('--rf-w66-style-queries-supported')
        .trim() === 'yes';
      document.body.dataset.rfStyleQueries = styleQueriesOK ? 'yes' : 'fallback';
    }
    if (!w66DensityBound) {
      w66DensityBound = true;
      document.addEventListener('click', (ev) => {
        const btn = ev.target instanceof Element ? ev.target.closest('.rf-w66-density-toggle') : null;
        if (!(btn instanceof HTMLButtonElement)) return;
        const targetID = btn.getAttribute('data-w66-target') || '';
        const scope = targetID ? document.getElementById(targetID) : null;
        if (!(scope instanceof HTMLElement)) return;
        const next = scope.dataset.w66Density === 'compact' ? 'comfortable' : 'compact';
        scope.dataset.w66Density = next;
        scope.style.setProperty('--rf-w66-density', next);
        btn.textContent = next === 'compact' ? 'Comfortable' : 'Compact';
      });
    }
    for (const scope of root.querySelectorAll?.('.rf-w66-density-scope') || []) {
      if (scope instanceof HTMLElement && !scope.style.getPropertyValue('--rf-w66-density')) {
        scope.style.setProperty('--rf-w66-density', scope.dataset.w66Density || 'comfortable');
      }
    }
  };

  const initWave67Enhancements = (root = document) => {
    if (document.body && typeof CSS !== 'undefined') {
      document.body.dataset.rfFieldSizing = CSS.supports('field-sizing', 'content') ? 'content' : 'fixed-fallback';
      document.body.dataset.rfFluidCqi = CSS.supports('font-size', '1cqi') ? 'cqi' : 'vw-fallback';
    }
    for (const panel of root.querySelectorAll?.('.rf-w67-fluid-panel') || []) {
      if (panel instanceof HTMLElement) {
        panel.dataset.rfFluidReady = '1';
      }
    }
  };

  let wave68DelegationReady = false;
  const initWave68Enhancements = (root = document) => {
    const supportsBeforeMatch = typeof HTMLElement !== 'undefined' && ('onbeforematch' in HTMLElement.prototype);
    const supportsSizeContainer = typeof CSS !== 'undefined' && CSS.supports('container-type', 'inline-size');
    if (document.body) {
      document.body.dataset.rfUntilFound = supportsBeforeMatch ? 'until-found' : 'expanded-fallback';
      document.body.dataset.rfSizeAware = supportsSizeContainer ? 'container-query' : 'media-fallback';
    }

    for (const el of root.querySelectorAll?.('.rf-w68-until-found') || []) {
      if (!(el instanceof HTMLElement)) continue;
      if (!supportsBeforeMatch && el.getAttribute('hidden') === 'until-found') {
        el.removeAttribute('hidden');
        if (el.id) {
          for (const btn of document.querySelectorAll(`[aria-controls="${CSS.escape(el.id)}"]`)) {
            btn.setAttribute('aria-expanded', 'true');
          }
        }
      }
      if (!el.dataset.w68Bound) {
        el.dataset.w68Bound = '1';
        el.addEventListener('beforematch', () => {
          if (el.id) {
            for (const btn of document.querySelectorAll(`[aria-controls="${CSS.escape(el.id)}"]`)) {
              btn.setAttribute('aria-expanded', 'true');
            }
          }
        });
      }
    }

    if (!wave68DelegationReady) {
      wave68DelegationReady = true;
      document.addEventListener('click', (ev) => {
        const btn = ev.target instanceof Element ? ev.target.closest('.rf-w68-trace-toggle[aria-controls]') : null;
        if (!btn) return;
        const targetId = btn.getAttribute('aria-controls') || '';
        const panel = targetId ? document.getElementById(targetId) : null;
        if (!panel) return;
        const isExpanded = btn.getAttribute('aria-expanded') === 'true';
        if (isExpanded) {
          panel.setAttribute('hidden', supportsBeforeMatch ? 'until-found' : '');
          if (!supportsBeforeMatch) panel.hidden = true;
          btn.setAttribute('aria-expanded', 'false');
        } else {
          panel.removeAttribute('hidden');
          btn.setAttribute('aria-expanded', 'true');
        }
      });
    }
  };

  let wave69ResizeObserver = null;
  const initWave69Enhancements = (root = document) => {
    const supportsScrollTimeline = typeof CSS !== 'undefined' && CSS.supports('animation-timeline', 'scroll()');
    if (document.body) {
      document.body.dataset.rfResponsiveTable = 'container-sticky-stacked';
      document.body.dataset.rfSingleLineOverflow = supportsScrollTimeline ? 'scroll-timeline+ro' : 'resize-observer-fallback';
    }
    // Per single-line-overflow: @container style(...) at-rules cannot be feature-detected with CSS.supports(),
    // so always attach ResizeObserver to sync .is-w69-truncated whenever scrollWidth > clientWidth.
    if (typeof ResizeObserver !== 'undefined' && !wave69ResizeObserver) {
      wave69ResizeObserver = new ResizeObserver((entries) => {
        for (const { target } of entries) {
          if (target instanceof HTMLElement) {
            target.classList.toggle('is-w69-truncated', target.scrollWidth > target.clientWidth);
          }
        }
      });
    }
    for (const el of root.querySelectorAll?.('.rf-w69-oneline') || []) {
      if (!(el instanceof HTMLElement)) continue;
      el.classList.toggle('is-w69-truncated', el.scrollWidth > el.clientWidth);
      if (wave69ResizeObserver && !el.dataset.w69Observed) {
        el.dataset.w69Observed = '1';
        wave69ResizeObserver.observe(el);
      }
    }
  };

  // Wave 70: Sortable Data Tables (`sortable-table`) & OS Text Scale (`respect-os-text-scale`)
  const wave70Collator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });
  const initWave70Enhancements = (root = document) => {
    const supportsInvokerCommands = typeof HTMLButtonElement !== 'undefined' && 'commandForElement' in HTMLButtonElement.prototype;
    const supportsMoveBefore = typeof Element !== 'undefined' && 'moveBefore' in Element.prototype;
    const hasTextScaleMeta = Boolean(document.querySelector('meta[name="text-scale"][content="scale"]'));
    if (document.body) {
      document.body.dataset.rfSortableTable = supportsInvokerCommands ? 'invoker-command' : 'click-fallback';
      document.body.dataset.rfRowReorder = supportsMoveBefore ? 'moveBefore' : 'appendChild-fallback';
      document.body.dataset.rfTextScale = hasTextScaleMeta ? 'os-scale-opt-in' : 'browser-default';
    }

    const reorderRows = (tbody, orderedRows) => {
      for (const row of orderedRows) {
        if (typeof tbody.moveBefore === 'function') {
          tbody.moveBefore(row, null);
        } else {
          tbody.appendChild(row);
        }
      }
    };

    const sortTableByButton = (table, button) => {
      const th = button.closest('th');
      const theadRow = table.tHead?.rows?.[0];
      const tbody = table.tBodies?.[0];
      if (!th || !theadRow || !tbody) return;

      const direction = th.getAttribute('aria-sort') === 'ascending' ? 'descending' : 'ascending';
      for (const header of theadRow.cells) {
        header.removeAttribute('aria-sort');
      }
      th.setAttribute('aria-sort', direction);

      const colIndex = th.cellIndex;
      const colType = th.dataset.type || 'text';
      const factor = direction === 'ascending' ? 1 : -1;

      const keyed = [...tbody.rows].map((row) => {
        const cell = row.cells[colIndex];
        const raw = cell?.dataset?.value ?? cell?.textContent?.trim() ?? '';
        return {
          row,
          raw,
          num: colType === 'number' ? Number(raw) : 0,
        };
      });

      keyed.sort((a, b) => {
        if (colType === 'number') {
          return factor * (a.num - b.num);
        }
        return factor * wave70Collator.compare(a.raw, b.raw);
      });

      const ordered = keyed.map((k) => k.row);
      const reducedMotion = typeof window.matchMedia === 'function' && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
      if (!reducedMotion && typeof table.startViewTransition === 'function') {
        table.startViewTransition(() => reorderRows(tbody, ordered));
      } else {
        reorderRows(tbody, ordered);
      }

      const statusID = table.dataset.rfStatusId || '';
      const statusEl = statusID ? document.getElementById(statusID) : null;
      const colLabel = button.textContent.trim();
      if (statusEl) {
        statusEl.textContent = `Sorted by ${colLabel}, ${direction}, ${ordered.length} rows`;
      }
    };

    for (const table of root.querySelectorAll?.('table.rf-w70-table') || []) {
      if (!(table instanceof HTMLTableElement) || table.dataset.w70Bound === '1') continue;
      table.dataset.w70Bound = '1';

      table.addEventListener('command', (event) => {
        if (event.command === '--sort' && event.source instanceof HTMLButtonElement) {
          sortTableByButton(table, event.source);
        }
      });

      // MANDATORY fallback per sortable-table: ONLY attach click listeners when invoker commands
      // are unsupported; otherwise a click fires both `click` and `command` and undoes the sort.
      if (!supportsInvokerCommands && table.tHead) {
        for (const button of table.tHead.querySelectorAll('button[command="--sort"]')) {
          if (button instanceof HTMLButtonElement) {
            button.addEventListener('click', () => sortTableByButton(table, button));
          }
        }
      }
    }
  };

  // Wave 71: Progressive enhancement feature detection for customizable <select> (appearance: base-select)
  const initWave71Enhancements = (root = document) => {
    const supportsBaseSelect =
      typeof CSS !== 'undefined' &&
      typeof CSS.supports === 'function' &&
      CSS.supports('appearance', 'base-select');
    for (const sel of root.querySelectorAll('select.rf-w71-select')) {
      if (!(sel instanceof HTMLSelectElement)) continue;
      sel.dataset.baseSelectSupported = supportsBaseSelect ? 'true' : 'false';
    }
  };

  // Wave 72: Synchronize :user-invalid visual validation with aria-invalid, dynamic aria-describedby
  // error linking, WeakMap fallback, and a single polite page-level live announcer.
  const w72Flagged = new WeakSet();
  const w72Announced = new WeakSet();
  const w72DirtyFallback = new WeakMap();
  let w72Announcer = null;
  let w72AnnounceTimer = 0;
  let w72AnnouncedField = null;
  let w72GlobalListenersBound = false;

  const ensureWave72Announcer = () => {
    if (w72Announcer && document.body?.contains(w72Announcer)) return w72Announcer;
    if (!document.body) return null;
    let el = document.getElementById('rf-w72-error-announcer');
    if (!el) {
      el = document.createElement('div');
      el.id = 'rf-w72-error-announcer';
      el.setAttribute('aria-live', 'polite');
      el.className = 'visually-hidden';
      document.body.append(el);
    }
    w72Announcer = el;
    return el;
  };

  const w72SpokenText = (node) => {
    const copy = node.cloneNode(true);
    if (copy instanceof Element) {
      copy.querySelectorAll('[aria-hidden="true"]').forEach((n) => n.remove());
      copy.querySelectorAll('[role="img"][aria-label]').forEach((n) => {
        n.replaceWith(`${n.getAttribute('aria-label')}: `);
      });
    }
    return (copy.textContent || '').replace(/\s+/g, ' ').trim();
  };

  const w72LinkError = (el, shown) => {
    const errorId = el.dataset?.error;
    if (!errorId) return;
    const ids = (el.getAttribute('aria-describedby') || '')
      .split(/\s+/)
      .filter((id) => id && id !== errorId);
    if (shown) ids.push(errorId);
    if (ids.length) el.setAttribute('aria-describedby', ids.join(' '));
    else el.removeAttribute('aria-describedby');
  };

  const w72AnnounceError = (el) => {
    const announcer = ensureWave72Announcer();
    if (!announcer || !el.dataset?.error) return;
    const errNode = document.getElementById(el.dataset.error);
    if (!errNode) return;
    const labelPrefix = el.labels?.[0] ? `${w72SpokenText(el.labels[0])}: ` : '';
    clearTimeout(w72AnnounceTimer);
    announcer.textContent = '';
    w72AnnouncedField = el;
    w72AnnounceTimer = window.setTimeout(() => {
      announcer.textContent = labelPrefix + w72SpokenText(errNode);
    }, 500);
  };

  const supportsUserInvalidSelector =
    typeof CSS !== 'undefined' &&
    typeof CSS.supports === 'function' &&
    CSS.supports('selector(:user-invalid)');

  const w72SyncField = (el, announce = false) => {
    if (!(el instanceof HTMLElement) || !el.classList.contains('rf-w72-input')) return;
    let invalid = false;
    if (supportsUserInvalidSelector) {
      invalid = el.matches(':user-invalid');
    } else if ('validity' in el && el.validity) {
      const st = w72DirtyFallback.get(el);
      const interacted = Boolean(st?.hasInteracted && st?.hasBlurred);
      invalid = interacted && !el.validity.valid;
      el.classList.toggle('user-invalid-fallback', invalid);
      el.classList.toggle('user-valid-fallback', interacted && el.validity.valid);
    }

    if (invalid) {
      if (announce && !w72Announced.has(el)) {
        w72AnnounceError(el);
        w72Announced.add(el);
      }
      el.setAttribute('aria-invalid', 'true');
      w72LinkError(el, true);
      w72Flagged.add(el);
    } else if (w72Flagged.has(el) || el.getAttribute('aria-invalid') !== 'true') {
      el.setAttribute('aria-invalid', 'false');
      w72LinkError(el, false);
      w72Flagged.delete(el);
      w72Announced.delete(el);
      if (w72AnnouncedField === el && w72Announcer) {
        clearTimeout(w72AnnounceTimer);
        w72Announcer.textContent = '';
      }
    }
  };

  const initWave72Enhancements = (root = document) => {
    ensureWave72Announcer();
    for (const el of root.querySelectorAll('.rf-w72-input')) {
      w72SyncField(el, false);
    }
    if (w72GlobalListenersBound) return;
    w72GlobalListenersBound = true;

    document.addEventListener('blur', (ev) => {
      const t = ev.target;
      if (!(t instanceof HTMLElement) || !t.classList.contains('rf-w72-input')) return;
      if (!supportsUserInvalidSelector) {
        const st = w72DirtyFallback.get(t) || { hasInteracted: false, hasBlurred: false };
        st.hasBlurred = true;
        w72DirtyFallback.set(t, st);
      }
      w72SyncField(t, true);
    }, true);

    document.addEventListener('input', (ev) => {
      const t = ev.target;
      if (!(t instanceof HTMLElement) || !t.classList.contains('rf-w72-input')) return;
      if (!supportsUserInvalidSelector) {
        const st = w72DirtyFallback.get(t) || { hasInteracted: false, hasBlurred: false };
        st.hasInteracted = true;
        w72DirtyFallback.set(t, st);
      }
      if (t.hasAttribute('aria-invalid')) w72SyncField(t, false);
    });

    document.addEventListener('change', (ev) => {
      const t = ev.target;
      if (!(t instanceof HTMLElement) || !t.classList.contains('rf-w72-input')) return;
      if (!supportsUserInvalidSelector) {
        const st = w72DirtyFallback.get(t) || { hasInteracted: true, hasBlurred: true };
        st.hasInteracted = true;
        w72DirtyFallback.set(t, st);
      }
      w72SyncField(t, true);
    }, true);

    document.addEventListener('invalid', (ev) => {
      const t = ev.target;
      if (!(t instanceof HTMLElement) || !t.classList.contains('rf-w72-input')) return;
      w72DirtyFallback.set(t, { hasInteracted: true, hasBlurred: true });
      w72Announced.add(t);
      w72SyncField(t, false);
    }, true);

    document.addEventListener('reset', (ev) => {
      const form = ev.target;
      if (!(form instanceof HTMLFormElement)) return;
      window.setTimeout(() => {
        for (const el of form.querySelectorAll('.rf-w72-input')) {
          w72DirtyFallback.delete(el);
          el.classList.remove('user-invalid-fallback', 'user-valid-fallback');
          w72SyncField(el, false);
        }
      });
    }, true);
  };

  // =========================================================================
  // WAVE 73: INVOKER COPY BUTTONS WITH VOICEOVER DEDUPE & ACCORDION SYNC
  // =========================================================================
  let w73CopyBound = false;
  let w73LastCopyMessage = '';
  const w73CopyTimers = new WeakMap();

  const w73LegacyCopy = (text) => {
    const previousFocus = document.activeElement;
    const field = Object.assign(document.createElement('textarea'), { value: text });
    field.setAttribute('readonly', '');
    field.style.cssText = 'position:fixed;inset-block-start:0;opacity:0';
    document.body.append(field);
    field.select();
    try {
      return document.execCommand('copy');
    } finally {
      field.remove();
      if (previousFocus && typeof previousFocus.focus === 'function') {
        previousFocus.focus({ preventScroll: true });
      }
    }
  };

  const w73ReportCopy = (button, ok) => {
    const tip = button.nextElementSibling;
    clearTimeout(w73CopyTimers.get(button));
    button.removeAttribute('data-copied');
    button.removeAttribute('data-failed');
    let message = ok ? 'Copied' : 'Copy failed';
    if (message === w73LastCopyMessage) {
      message += '\u00A0';
    }
    w73LastCopyMessage = message;
    if (tip) tip.textContent = '';
    void button.offsetWidth;
    button.setAttribute(ok ? 'data-copied' : 'data-failed', '');
    window.setTimeout(() => {
      if (tip) tip.textContent = message;
    }, 0);
    w73CopyTimers.set(button, window.setTimeout(() => {
      button.removeAttribute('data-copied');
      button.removeAttribute('data-failed');
      if (tip) tip.textContent = '';
    }, 2000));
  };

  const w73PerformCopy = async (button, target) => {
    if (!(button instanceof HTMLElement) || !(target instanceof HTMLElement)) return;
    const text = target.matches('input, textarea')
      ? target.value
      : (target.innerText || target.textContent || '').trim();
    if (!text) return;
    try {
      if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
        await navigator.clipboard.writeText(text);
      } else if (!w73LegacyCopy(text)) {
        throw new Error('Copy failed');
      }
      w73ReportCopy(button, true);
    } catch {
      try {
        if (w73LegacyCopy(text)) {
          w73ReportCopy(button, true);
          return;
        }
      } catch {}
      w73ReportCopy(button, false);
    }
  };

  const initWave73Enhancements = (root = document) => {
    syncToggleAllButtons(root);
    if (w73CopyBound) return;
    w73CopyBound = true;

    // Register ONLY ONE path (`CommandEvent` capture vs `click` fallback) so a click never copies twice.
    if ('CommandEvent' in window) {
      document.addEventListener('command', (ev) => {
        if (typeof ev.command === 'string' && ev.command === '--copy-w73') {
          void w73PerformCopy(ev.source, ev.target);
        }
      }, true);
    } else {
      document.addEventListener('click', (ev) => {
        if (ev.defaultPrevented) return;
        const btn = ev.target instanceof Element ? ev.target.closest('button[command="--copy-w73"]') : null;
        if (!btn) return;
        const target = document.getElementById(btn.getAttribute('commandfor') || '');
        if (target) void w73PerformCopy(btn, target);
      });
    }
  };

  // =========================================================================
  // Wave 74 Enhancements: sortable-table + single-line-overflow ResizeObserver
  // =========================================================================
  const w74Collator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });
  const w74BoundTables = new WeakSet();
  const w74ObservedLabels = new WeakSet();
  let w74ResizeObserver = null;

  const w74ReadCellValue = (row, colIdx, type) => {
    const cell = row.cells[colIdx];
    if (!cell) return type === 'number' ? 0 : '';
    const raw = cell.dataset.value ?? (cell.textContent || '').trim();
    return type === 'number' ? Number(raw) || 0 : String(raw);
  };

  const w74ReorderRows = (tbody, orderedRows) => {
    const hasMoveBefore = typeof Element !== 'undefined' && 'moveBefore' in Element.prototype && typeof tbody.moveBefore === 'function';
    for (const row of orderedRows) {
      if (hasMoveBefore) {
        tbody.moveBefore(row, null);
      } else {
        tbody.appendChild(row);
      }
    }
  };

  const w74SortTableByButton = (table, button) => {
    if (!(table instanceof HTMLTableElement) || !(button instanceof HTMLElement)) return;
    const th = button.closest('th');
    const tHeadRow = table.tHead && table.tHead.rows[0];
    const tbody = table.tBodies && table.tBodies[0];
    if (!th || !tHeadRow || !tbody) return;

    const direction = th.getAttribute('aria-sort') === 'ascending' ? 'descending' : 'ascending';
    for (const header of tHeadRow.cells) {
      header.removeAttribute('aria-sort');
    }
    th.setAttribute('aria-sort', direction);

    const colIdx = th.cellIndex;
    const colType = th.dataset.type === 'number' ? 'number' : 'text';
    const factor = direction === 'ascending' ? 1 : -1;

    const keyed = [...tbody.rows].map((row) => ({
      row,
      val: w74ReadCellValue(row, colIdx, colType),
    }));
    keyed.sort((a, b) => {
      if (colType === 'number') {
        return factor * (a.val - b.val);
      }
      return factor * w74Collator.compare(a.val, b.val);
    });
    const ordered = keyed.map((k) => k.row);

    w74ReorderRows(tbody, ordered);

    const statusId = table.getAttribute('data-status-id') || '';
    const statusEl = statusId ? document.getElementById(statusId) : null;
    if (statusEl) {
      statusEl.textContent = `Sorted by ${(button.textContent || '').trim()}, ${direction}, ${ordered.length} rows`;
    }
  };

  const initWave74Enhancements = (root = document) => {
    const scope = root instanceof Document || root instanceof Element ? root : document;
    const supportsInvokerTarget = typeof HTMLButtonElement !== 'undefined' && ('commandForElement' in HTMLButtonElement.prototype);

    for (const table of scope.querySelectorAll('table.rf-w74-table')) {
      if (!(table instanceof HTMLTableElement) || w74BoundTables.has(table)) continue;
      w74BoundTables.add(table);

      if (supportsInvokerTarget) {
        table.addEventListener('command', (ev) => {
          if (ev.command === '--sort') {
            w74SortTableByButton(table, ev.source);
          }
        });
      } else if (table.tHead) {
        // Fallback only when invoker commands are unsupported so a click never sorts twice.
        for (const btn of table.tHead.querySelectorAll('button[command="--sort"]')) {
          btn.addEventListener('click', () => w74SortTableByButton(table, btn));
        }
      }
    }

    if (typeof ResizeObserver !== 'undefined') {
      if (!w74ResizeObserver) {
        w74ResizeObserver = new ResizeObserver((entries) => {
          for (const { target } of entries) {
            if (target instanceof HTMLElement) {
              target.classList.toggle('rf-w74-is-truncated', target.scrollWidth > target.clientWidth);
            }
          }
        });
      }
      for (const label of scope.querySelectorAll('.rf-w74-oneline')) {
        if (!(label instanceof HTMLElement) || w74ObservedLabels.has(label)) continue;
        w74ObservedLabels.add(label);
        label.classList.toggle('rf-w74-is-truncated', label.scrollWidth > label.clientWidth);
        w74ResizeObserver.observe(label);
      }
    }
  };

  // Wave 75: Scroll-driven tablist edge-fade IntersectionObserver fallback (`tabs` guide)
  const w75ObservedTablists = new WeakSet();
  const initWave75Enhancements = (root = document) => {
    const scope = root instanceof Document || root instanceof Element ? root : document;
    if (typeof CSS === 'undefined' || !CSS.supports('animation-timeline', 'scroll()')) {
      if (typeof IntersectionObserver !== 'undefined') {
        for (const scroller of scope.querySelectorAll('.rf-w75-tablist')) {
          if (!(scroller instanceof HTMLElement) || w75ObservedTablists.has(scroller)) continue;
          const first = scroller.firstElementChild;
          const last = scroller.lastElementChild;
          if (!first || !last) continue;
          w75ObservedTablists.add(scroller);
          const obs = new IntersectionObserver((entries) => {
            for (const { target, intersectionRatio } of entries) {
              scroller.classList.toggle(target === first ? 'more-start' : 'more-end', intersectionRatio < 1);
            }
          }, { root: scroller, threshold: 1, rootMargin: '1px' });
          obs.observe(first);
          obs.observe(last);
        }
      }
    }
  };

  // Wave 76: progress-ring attr() MutationObserver fallback, toolbar filter/copy actions,
  // and dynamic-sibling-styling CSS.supports('top: calc(sibling-index() * 1px)') fallback
  const w76ObservedRings = new WeakSet();
  const w76BoundToolbars = new WeakSet();
  const initWave76Enhancements = (root = document) => {
    const scope = root instanceof Document || root instanceof Element ? root : document;

    // 1. progress-ring fallback when CSS typed attr(value type(<number>)) is unsupported
    if (typeof CSS === 'undefined' || !CSS.supports('width: attr(value type(<number>))')) {
      for (const ring of scope.querySelectorAll('progress.rf-w76-ring')) {
        if (!(ring instanceof HTMLElement)) continue;
        ring.style.setProperty('--rf-w76-val', ring.getAttribute('value') || '0');
        if (!w76ObservedRings.has(ring) && typeof MutationObserver !== 'undefined') {
          w76ObservedRings.add(ring);
          const obs = new MutationObserver(() => {
            ring.style.setProperty('--rf-w76-val', ring.getAttribute('value') || '0');
          });
          obs.observe(ring, { attributes: true, attributeFilter: ['value'] });
        }
      }
    }

    // 2. dynamic-sibling-styling 1-based fallback when sibling-index() is unsupported
    if (typeof CSS === 'undefined' || !CSS.supports('top: calc(sibling-index() * 1px)')) {
      for (const group of scope.querySelectorAll('.rf-w76-spectrum')) {
        const items = group.querySelectorAll(':scope > .rf-w76-chip');
        items.forEach((item, index) => {
          if (item instanceof HTMLElement) {
            item.style.setProperty('--sibling-index', String(index + 1));
            item.style.setProperty('--sibling-count', String(items.length));
          }
        });
      }
    }

    // 3. toolbar: mutually exclusive verdict toggles + stateless Copy Digest action writing to external role="status"
    for (const bar of scope.querySelectorAll('.rf-w76-toolbar[role="toolbar"]')) {
      if (!(bar instanceof HTMLElement) || w76BoundToolbars.has(bar)) continue;
      w76BoundToolbars.add(bar);

      bar.addEventListener('click', (ev) => {
        const btn = ev.target instanceof Element ? ev.target.closest('button.rf-w76-tb-btn') : null;
        if (!btn || !bar.contains(btn)) return;
        if (btn.getAttribute('aria-disabled') === 'true') {
          ev.preventDefault();
          return;
        }

        const statusId = bar.getAttribute('data-w76-status-id') || '';
        const statusEl = statusId ? document.getElementById(statusId) : null;

        const filterMode = btn.getAttribute('data-w76-verdict');
        if (filterMode) {
          const grp = btn.closest('[role="group"]') || bar;
          for (const peer of grp.querySelectorAll('button[aria-pressed]')) {
            peer.setAttribute('aria-pressed', String(peer === btn));
          }
          const listId = bar.getAttribute('data-w76-list-id') || '';
          const listEl = listId ? document.getElementById(listId) : null;
          if (listEl) {
            for (const row of listEl.querySelectorAll(':scope > [data-w76-tone]')) {
              const tone = row.getAttribute('data-w76-tone') || 'pass';
              row.hidden = filterMode !== 'all' && tone !== filterMode;
            }
          }
          return;
        }

        const copyDigest = btn.getAttribute('data-w76-copy');
        if (copyDigest) {
          void (async () => {
            try {
              if (!navigator.clipboard?.writeText) throw new Error('unavailable');
              await navigator.clipboard.writeText(copyDigest);
              if (statusEl) statusEl.textContent = 'Digest copied';
            } catch {
              if (statusEl) statusEl.textContent = 'Copy failed';
            }
          })();
        }
      });
    }
  };

  // Wave 77: card footer digest copy actions + capturing toggle sync for interestfor toggletips
  const w77BoundCards = new WeakSet();
  let w77ToggleCaptureInstalled = false;
  const initWave77Enhancements = (root = document) => {
    const scope = root instanceof Document || root instanceof Element ? root : document;

    if (!w77ToggleCaptureInstalled) {
      w77ToggleCaptureInstalled = true;
      document.addEventListener(
        'toggle',
        (ev) => {
          const target = ev.target;
          if (!(target instanceof HTMLElement) || !target.id) return;
          if (!target.classList.contains('rf-w77-hint')) return;
          let isOpen = ev.newState === 'open';
          if (typeof ev.newState !== 'string') {
            try {
              isOpen = target.matches(':popover-open');
            } catch {}
          }
          const sel = `[interestfor="${CSS.escape(target.id)}"][popovertarget="${CSS.escape(target.id)}"]`;
          for (const trig of document.querySelectorAll(sel)) {
            trig.setAttribute('aria-expanded', String(isOpen));
          }
        },
        true,
      );
    }

    for (const btn of scope.querySelectorAll('button.rf-w77-action-btn[data-w77-copy]')) {
      if (!(btn instanceof HTMLElement) || w77BoundCards.has(btn)) continue;
      w77BoundCards.add(btn);
      btn.addEventListener('click', () => {
        const digest = btn.getAttribute('data-w77-copy') || '';
        const statusId = btn.getAttribute('data-w77-status-id') || '';
        const statusEl = statusId ? document.getElementById(statusId) : null;
        void (async () => {
          try {
            if (!navigator.clipboard?.writeText) throw new Error('unavailable');
            await navigator.clipboard.writeText(digest);
            if (statusEl) statusEl.textContent = 'Proof digest copied';
          } catch {
            if (statusEl) statusEl.textContent = 'Copy failed';
          }
        })();
      });
    }
  };

  // Wave 78: Invoker Commands (`--compact-proof`, `--reset-proof`) with zero-dependency CommandEvent
  // delegation fallback + manual Popover fallback when native HTMLElement.prototype.popover is absent.
  const w78BoundDecks = new WeakSet();
  const w78BoundFallbackPopBtns = new WeakSet();
  let w78CommandFallbackInstalled = false;

  const w78CommandRegistry = {
    '--compact-proof': (target) => {
      const isCompact = target.classList.toggle('is-compact');
      for (const btn of document.querySelectorAll(`button[commandfor="${CSS.escape(target.id)}"][command="--compact-proof"]`)) {
        btn.setAttribute('aria-pressed', String(isCompact));
      }
    },
    '--reset-proof': (target) => {
      target.classList.remove('is-compact');
      for (const btn of document.querySelectorAll(`button[commandfor="${CSS.escape(target.id)}"][command="--compact-proof"]`)) {
        btn.setAttribute('aria-pressed', 'false');
      }
    },
  };

  const initWave78Enhancements = (root = document) => {
    const scope = root instanceof Document || root instanceof Element ? root : document;

    if (!w78CommandFallbackInstalled) {
      w78CommandFallbackInstalled = true;
      if (!globalThis.CommandEvent) {
        globalThis.CommandEvent = class CommandEvent extends Event {
          constructor(type, { source, command, ...options } = {}) {
            super(type, options);
            this.source = source;
            this.command = command;
          }
        };
        document.addEventListener('click', (event) => {
          if (event.defaultPrevented) return;
          const button = event.composedPath().find((el) => el.matches?.('button[commandfor][command^="--"]'));
          if (!button) return;
          const targetId = button.getAttribute('commandfor');
          const command = button.getAttribute('command');
          const rootNode = button.getRootNode();
          const target = typeof rootNode.getElementById === 'function' ? rootNode.getElementById(targetId) : document.getElementById(targetId);
          if (target && command) {
            target.dispatchEvent(new globalThis.CommandEvent('command', { command, source: button }));
          }
        });
      }
    }

    // Attach directly on each target deck (native `command` events do not bubble).
    for (const deck of scope.querySelectorAll('.rf-w78-deck[id]')) {
      if (!(deck instanceof HTMLElement) || w78BoundDecks.has(deck)) continue;
      w78BoundDecks.add(deck);
      deck.addEventListener('command', (event) => {
        const action = w78CommandRegistry[event.command];
        if (action) {
          action(event.target, event.source);
          const pop = event.source?.closest?.('[popover].rf-w78-action-popover');
          if (pop instanceof HTMLElement) {
            if (typeof pop.hidePopover === 'function') {
              try { pop.hidePopover(); } catch {}
            } else {
              pop.classList.remove(':popover-open');
            }
          }
        }
      });
    }

    // Lightweight manual fallback only when native Popover API is unavailable.
    if (!Object.hasOwn(HTMLElement.prototype, 'popover')) {
      for (const btn of scope.querySelectorAll('button.rf-w78-popover-btn[popovertarget]')) {
        if (!(btn instanceof HTMLElement) || w78BoundFallbackPopBtns.has(btn)) continue;
        w78BoundFallbackPopBtns.add(btn);
        btn.addEventListener('click', () => {
          const id = btn.getAttribute('popovertarget') || '';
          const panel = id ? document.getElementById(id) : null;
          if (panel) panel.classList.toggle(':popover-open');
        });
      }
    }
  };

  // Wave 79: Reactive design-token density switcher (`--w79-density` + `data-density` fallback)
  // using computed `--w79-style-queries-supported` probe rather than CSSContainerRule.
  const w79BoundBtns = new WeakSet();
  const initWave79Enhancements = (root = document) => {
    const scope = root instanceof Document || root instanceof Element ? root : document;
    const styleQueriesSupported =
      typeof getComputedStyle === 'function' &&
      document.body &&
      getComputedStyle(document.body).getPropertyValue('--w79-style-queries-supported').trim() === 'yes';

    for (const btn of scope.querySelectorAll('button.rf-w79-density-btn[data-w79-target]')) {
      if (!(btn instanceof HTMLElement) || w79BoundBtns.has(btn)) continue;
      w79BoundBtns.add(btn);
      btn.setAttribute('data-style-queries', styleQueriesSupported ? 'yes' : 'fallback');
      btn.addEventListener('click', () => {
        const id = btn.getAttribute('data-w79-target') || '';
        const deck = id ? document.getElementById(id) : null;
        if (!deck) return;
        const nextMode = deck.getAttribute('data-density') === 'compact' ? 'spacious' : 'compact';
        deck.setAttribute('data-density', nextMode);
        deck.style.setProperty('--w79-density', nextMode);
        btn.setAttribute('aria-pressed', String(nextMode === 'compact'));
      });
    }
  };

  // Wave 80: Searchable `hidden="until-found"` disclosure (`beforematch` + Safari fallback),
  // `:has()` content-based fallback, and `scroll-state(stuck: top)` IntersectionObserver fallback.
  const w80BoundBtns = new WeakSet();
  const w80BoundDecks = new WeakSet();
  const w80BoundSticky = new WeakSet();
  const findW80ScrollParent = (node) => {
    if (!node || node === document.body || node === document.documentElement) return null;
    if (node instanceof HTMLElement && (node.scrollHeight > node.clientHeight || node.scrollWidth > node.clientWidth)) {
      const ov = getComputedStyle(node).overflow;
      if (ov !== 'visible' && ov !== 'clip') return node;
    }
    return findW80ScrollParent(node.parentNode);
  };
  const initWave80Enhancements = (root = document) => {
    const scope = root instanceof Document || root instanceof Element ? root : document;

    // 1. `search-hidden-content` fallback when `onbeforematch` is unsupported (e.g., Safari)
    if (!('onbeforematch' in HTMLElement.prototype)) {
      for (const el of scope.querySelectorAll('.rf-w80-until-found[hidden="until-found"]')) {
        if (!(el instanceof HTMLElement)) continue;
        el.removeAttribute('hidden');
        if (el.id) {
          const ctrl = document.querySelector(`button.rf-w80-reveal-btn[aria-controls="${CSS.escape(el.id)}"]`);
          if (ctrl) ctrl.setAttribute('aria-expanded', 'true');
        }
      }
    }

    // 2. Delegated `beforematch` listener to sync `aria-expanded="true"` upon Find-in-Page match
    for (const deck of scope.querySelectorAll('.rf-w80-deck')) {
      if (!(deck instanceof HTMLElement) || w80BoundDecks.has(deck)) continue;
      w80BoundDecks.add(deck);
      deck.addEventListener('beforematch', (ev) => {
        const panel = ev.target instanceof HTMLElement ? ev.target.closest('.rf-w80-until-found') : null;
        if (panel && panel.id) {
          const btn = deck.querySelector(`button.rf-w80-reveal-btn[aria-controls="${CSS.escape(panel.id)}"]`);
          if (btn) btn.setAttribute('aria-expanded', 'true');
        }
      });
    }

    // 3. Interactive `Proof Details` toggle button (`hidden="until-found"` <-> visible + `aria-expanded` sync)
    for (const btn of scope.querySelectorAll('button.rf-w80-reveal-btn[aria-controls]')) {
      if (!(btn instanceof HTMLElement) || w80BoundBtns.has(btn)) continue;
      w80BoundBtns.add(btn);
      btn.addEventListener('click', () => {
        const id = btn.getAttribute('aria-controls') || '';
        const panel = id ? document.getElementById(id) : null;
        if (!panel) return;
        const expanded = btn.getAttribute('aria-expanded') === 'true';
        if (expanded) {
          panel.setAttribute('hidden', 'until-found');
          btn.setAttribute('aria-expanded', 'false');
        } else {
          panel.removeAttribute('hidden');
          btn.setAttribute('aria-expanded', 'true');
        }
      });
    }

    // 4. `content-based-styling` fallback when `:has()` is unsupported
    if (typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && !CSS.supports('selector(:has(*))')) {
      for (const card of scope.querySelectorAll('article.rf-w80-card')) {
        if (card.querySelector('.rf-w80-host-chip')) {
          card.classList.add('has-host-chip');
        }
      }
    }

    // 5. `state-aware-sticky-headers` IntersectionObserver fallback when `container-type: scroll-state` is unsupported
    if (typeof IntersectionObserver === 'function' && (typeof CSS === 'undefined' || !CSS.supports('container-type: scroll-state'))) {
      for (const container of scope.querySelectorAll('.rf-w80-sticky-container')) {
        if (!(container instanceof HTMLElement) || w80BoundSticky.has(container)) continue;
        w80BoundSticky.add(container);
        const scrollRoot = findW80ScrollParent(container);
        const topOffset = parseFloat(getComputedStyle(container).top) || 0;
        const obs = new IntersectionObserver(
          ([entry]) => {
            if (entry && entry.target instanceof HTMLElement) {
              entry.target.classList.toggle('is-stuck', entry.intersectionRatio < 1);
            }
          },
          { root: scrollRoot, threshold: [1], rootMargin: `-${topOffset + 1}px 0px 0px 0px` }
        );
        obs.observe(container);
      }
    }
  };

  // Wave 81: `scrollability-affordance-hints` IntersectionObserver 1px-sentinel fallback when
  // neither `container-type: scroll-state` nor `animation-timeline: scroll()` is supported.
  const w81BoundScrollers = new WeakSet();
  const initWave81Enhancements = (root = document) => {
    const scope = root instanceof Document || root instanceof Element ? root : document;
    const supportsNativeHints =
      typeof CSS !== 'undefined' &&
      typeof CSS.supports === 'function' &&
      (CSS.supports('container-type: scroll-state') || CSS.supports('animation-timeline: scroll()'));
    if (supportsNativeHints || typeof IntersectionObserver !== 'function') {
      return;
    }
    for (const scroller of scope.querySelectorAll('.rf-w81-scroller')) {
      if (!(scroller instanceof HTMLElement) || w81BoundScrollers.has(scroller)) continue;
      w81BoundScrollers.add(scroller);
      const startSentinel = document.createElement('div');
      const endSentinel = document.createElement('div');
      for (const s of [startSentinel, endSentinel]) {
        s.setAttribute('aria-hidden', 'true');
        s.style.cssText = 'min-inline-size: 1px; min-block-size: 1px; pointer-events: none;';
      }
      scroller.prepend(startSentinel);
      scroller.append(endSentinel);
      const observer = new IntersectionObserver(
        (entries) => {
          for (const { target, isIntersecting } of entries) {
            scroller.classList.toggle(target === startSentinel ? 'more-start' : 'more-end', !isIntersecting);
          }
        },
        { root: scroller, rootMargin: '1px' }
      );
      observer.observe(startSentinel);
      observer.observe(endSentinel);
    }
  };

  // Wave 86: `child-state-based-styling` (:has() fallback) + `single-line-overflow` (unconditional
  // ResizeObserver `.truncated` sync because `@container style(...)` at-rules cannot be feature-detected) +
  // `prevent-page-scroll-under-modal-dialog` (`showModal()` top-layer Proof Audit dialog).
  const w86ObservedOnelines = new WeakSet();
  const w86BoundControls = new WeakSet();
  const w86ResizeObserver =
    typeof ResizeObserver === 'function'
      ? new ResizeObserver((entries) => {
          for (const { target } of entries) {
            if (target instanceof HTMLElement) {
              target.classList.toggle('truncated', target.scrollWidth > target.clientWidth + 1);
            }
          }
        })
      : null;

  const initWave86Enhancements = (root = document) => {
    const scope = root instanceof Document || root instanceof Element ? root : document;
    const supportsHas =
      typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && CSS.supports('selector(:has(*))');

    for (const el of scope.querySelectorAll('.rf-w86-oneline')) {
      if (!(el instanceof HTMLElement) || w86ObservedOnelines.has(el)) continue;
      w86ObservedOnelines.add(el);
      el.classList.toggle('truncated', el.scrollWidth > el.clientWidth + 1);
      if (w86ResizeObserver) {
        w86ResizeObserver.observe(el);
      }
    }

    if (!supportsHas) {
      for (const box of scope.querySelectorAll('.rf-w86-state-box')) {
        if (!(box instanceof HTMLElement)) continue;
        const cb = box.querySelector('.rf-w86-brand-checkbox');
        if (cb instanceof HTMLInputElement) {
          box.classList.toggle('is-active', cb.checked);
          if (!w86BoundControls.has(cb)) {
            w86BoundControls.add(cb);
            cb.addEventListener('change', () => {
              box.classList.toggle('is-active', cb.checked);
            });
          }
        }
      }
    }

    for (const btn of scope.querySelectorAll('[data-w86-open-dialog]')) {
      if (!(btn instanceof HTMLElement) || w86BoundControls.has(btn)) continue;
      w86BoundControls.add(btn);
      btn.addEventListener('click', () => {
        const id = btn.getAttribute('data-w86-open-dialog') || '';
        const dlg = id ? document.getElementById(id) : null;
        if (dlg instanceof HTMLDialogElement && !dlg.open) {
          dlg.showModal();
        }
      });
    }

    for (const btn of scope.querySelectorAll('[data-w86-close-dialog]')) {
      if (!(btn instanceof HTMLElement) || w86BoundControls.has(btn)) continue;
      w86BoundControls.add(btn);
      btn.addEventListener('click', () => {
        const dlg = btn.closest('dialog');
        if (dlg instanceof HTMLDialogElement && dlg.open) {
          dlg.close();
        }
      });
    }
  };

  // Wave 87: `animate-to-from-top-layer` + `animate-element-entry-exit` (`canTransitionDisplay` Firefox bug
  // 1882408 probe + `[data-closing]` + `getAnimations()` exit settlement) + `content-first-noise-reduction`
  // (`Object.hasOwn(HTMLElement.prototype, "popover")` feature-detected fallback without external polyfills).
  let w87SupportsDisplayTransition;
  const canW87TransitionDisplay = () => {
    if (w87SupportsDisplayTransition !== undefined) return w87SupportsDisplayTransition;
    if (!window.CSS?.supports?.('transition-behavior', 'allow-discrete') || !document.body) {
      return false;
    }
    const probe = document.createElement('div');
    probe.style.cssText = 'transition: display 1s allow-discrete !important; display: block;';
    document.body.appendChild(probe);
    void getComputedStyle(probe).display;
    probe.style.display = 'none';
    w87SupportsDisplayTransition = getComputedStyle(probe).display === 'block';
    probe.remove();
    return w87SupportsDisplayTransition;
  };

  const supportsW87TopLayerExit = () =>
    Boolean(window.CSS?.supports?.('overlay', 'auto') && canW87TransitionDisplay());

  const closeW87TopLayer = async (element) => {
    if (!(element instanceof HTMLElement)) return;
    if (!supportsW87TopLayerExit()) {
      element.setAttribute('data-closing', '');
      const animations = typeof element.getAnimations === 'function' ? element.getAnimations({ subtree: true }) : [];
      if (animations.length > 0) {
        await Promise.race([
          Promise.allSettled(animations.map((a) => a.finished)),
          new Promise((r) => setTimeout(r, 2000)),
        ]);
      }
      if (!element.hasAttribute('data-closing')) return;
      element.removeAttribute('data-closing');
    }
    if (element instanceof HTMLDialogElement && element.open) {
      element.close();
    } else if (typeof element.hidePopover === 'function') {
      try {
        element.hidePopover();
      } catch {}
    } else {
      element.classList.remove(':popover-open');
    }
  };

  const hideW87Element = async (el) => {
    if (!(el instanceof HTMLElement)) return;
    if (canW87TransitionDisplay()) {
      el.hidden = true;
    } else {
      el.setAttribute('data-closing', '');
    }
    const animations = typeof el.getAnimations === 'function' ? el.getAnimations() : [];
    if (animations.length > 0) {
      await Promise.race([
        Promise.allSettled(animations.map((a) => a.finished)),
        new Promise((r) => setTimeout(r, 2000)),
      ]);
    }
    if (el.hasAttribute('data-closing')) {
      el.removeAttribute('data-closing');
      el.hidden = true;
    }
  };

  const showW87Element = (el) => {
    if (!(el instanceof HTMLElement)) return;
    el.removeAttribute('data-closing');
    el.hidden = false;
  };

  const w87BoundNodes = new WeakSet();
  const initWave87Enhancements = (root = document) => {
    const scope = root instanceof Document || root instanceof Element ? root : document;
    const hasNativePopover = Object.hasOwn(HTMLElement.prototype, 'popover');

    for (const btn of scope.querySelectorAll('[data-w87-open-dialog]')) {
      if (!(btn instanceof HTMLElement) || w87BoundNodes.has(btn)) continue;
      w87BoundNodes.add(btn);
      btn.addEventListener('click', () => {
        const id = btn.getAttribute('data-w87-open-dialog') || '';
        const dlg = id ? document.getElementById(id) : null;
        if (dlg instanceof HTMLDialogElement && !dlg.open) {
          dlg.removeAttribute('data-closing');
          dlg.showModal();
        }
      });
    }

    for (const dlg of scope.querySelectorAll('dialog.rf-w87-dialog')) {
      if (!(dlg instanceof HTMLDialogElement) || w87BoundNodes.has(dlg)) continue;
      w87BoundNodes.add(dlg);
      dlg.addEventListener('cancel', (ev) => {
        ev.preventDefault();
        void closeW87TopLayer(dlg);
      });
    }

    for (const btn of scope.querySelectorAll('[data-w87-close-top]')) {
      if (!(btn instanceof HTMLElement) || w87BoundNodes.has(btn)) continue;
      w87BoundNodes.add(btn);
      btn.addEventListener('click', () => {
        const target = btn.closest('dialog.rf-w87-dialog, [popover].rf-w87-popover');
        if (target instanceof HTMLElement) {
          void closeW87TopLayer(target);
        }
      });
    }

    for (const btn of scope.querySelectorAll('[data-w87-toggle-note]')) {
      if (!(btn instanceof HTMLElement) || w87BoundNodes.has(btn)) continue;
      w87BoundNodes.add(btn);
      btn.addEventListener('click', () => {
        const id = btn.getAttribute('data-w87-toggle-note') || '';
        const note = id ? document.getElementById(id) : null;
        if (!(note instanceof HTMLElement)) return;
        if (note.hidden || note.hasAttribute('data-closing')) {
          showW87Element(note);
          btn.setAttribute('aria-expanded', 'true');
        } else {
          btn.setAttribute('aria-expanded', 'false');
          void hideW87Element(note);
        }
      });
    }

    if (!hasNativePopover) {
      for (const trig of scope.querySelectorAll('[popovertarget]')) {
        if (!(trig instanceof HTMLElement) || w87BoundNodes.has(trig)) continue;
        w87BoundNodes.add(trig);
        trig.addEventListener('click', () => {
          const id = trig.getAttribute('popovertarget') || '';
          const pop = id ? document.getElementById(id) : null;
          if (pop instanceof HTMLElement && pop.classList.contains('rf-w87-popover')) {
            pop.classList.toggle(':popover-open');
          }
        });
      }
    }
  };

  // =========================================================================
  // WAVE 88: `switch` + `required-field-feedback` + `browser-ui-theming` + `teaser`
  // =========================================================================
  const w88BoundSwitches = new WeakSet();
  const w88FlaggedFields = new WeakSet();
  const w88AnnouncedFields = new WeakSet();
  const w88DirtyFallback = new WeakMap();
  let w88Announcer = null;
  let w88AnnounceTimer = 0;
  let w88AnnouncedField = null;
  let w88ListenersBound = false;

  const ensureW88Announcer = () => {
    if (w88Announcer && document.body?.contains(w88Announcer)) return w88Announcer;
    if (!document.body) return null;
    let el = document.getElementById('rf-w88-error-announcer');
    if (!el) {
      el = document.createElement('div');
      el.id = 'rf-w88-error-announcer';
      el.setAttribute('aria-live', 'polite');
      el.className = 'visually-hidden';
      document.body.append(el);
    }
    w88Announcer = el;
    return el;
  };

  const w88LinkError = (el, shown) => {
    const errorId = el.dataset?.error;
    if (!errorId) return;
    const ids = (el.getAttribute('aria-describedby') || '')
      .split(/\s+/)
      .filter((id) => id && id !== errorId);
    if (shown) ids.push(errorId);
    if (ids.length) el.setAttribute('aria-describedby', ids.join(' '));
    else el.removeAttribute('aria-describedby');
  };

  const w88SpokenText = (node) => {
    const copy = node.cloneNode(true);
    if (copy instanceof Element) {
      copy.querySelectorAll('[aria-hidden="true"]').forEach((n) => n.remove());
      copy.querySelectorAll('[role="img"][aria-label]').forEach((n) => {
        n.replaceWith(`${n.getAttribute('aria-label')}: `);
      });
    }
    return (copy.textContent || '').replace(/\s+/g, ' ').trim();
  };

  const w88AnnounceError = (el) => {
    const announcer = ensureW88Announcer();
    if (!announcer || !el.dataset?.error) return;
    const errNode = document.getElementById(el.dataset.error);
    if (!errNode) return;
    const labelPrefix = el.labels?.[0] ? `${w88SpokenText(el.labels[0])}: ` : '';
    clearTimeout(w88AnnounceTimer);
    announcer.textContent = '';
    w88AnnouncedField = el;
    w88AnnounceTimer = window.setTimeout(() => {
      announcer.textContent = labelPrefix + w88SpokenText(errNode);
    }, 500);
  };

  const w88SupportsUserInvalid =
    typeof CSS !== 'undefined' &&
    typeof CSS.supports === 'function' &&
    CSS.supports('selector(:user-invalid)');

  const w88SyncReqField = (el, announce = false, forceInvalid = false) => {
    if (!(el instanceof HTMLInputElement) || !el.classList.contains('rf-w88-req-input')) return;
    let invalid = false;
    if (forceInvalid && !el.validity.valid) {
      invalid = true;
    } else if (w88SupportsUserInvalid) {
      invalid = el.matches(':user-invalid');
    } else {
      const st = w88DirtyFallback.get(el);
      const interacted = Boolean(st?.hasInteracted && st?.hasBlurred);
      invalid = interacted && !el.validity.valid;
      el.classList.toggle('user-invalid-fallback', invalid);
      el.classList.toggle('user-valid-fallback', interacted && el.validity.valid);
    }

    if (invalid) {
      if (announce && !w88AnnouncedFields.has(el)) {
        w88AnnounceError(el);
        w88AnnouncedFields.add(el);
      }
      el.setAttribute('aria-invalid', 'true');
      w88LinkError(el, true);
      w88FlaggedFields.add(el);
    } else if (w88FlaggedFields.has(el) || el.getAttribute('aria-invalid') !== 'true') {
      el.setAttribute('aria-invalid', 'false');
      w88LinkError(el, false);
      w88FlaggedFields.delete(el);
      w88AnnouncedFields.delete(el);
      if (w88AnnouncedField === el && w88Announcer) {
        clearTimeout(w88AnnounceTimer);
        w88Announcer.textContent = '';
      }
    }
  };

  const initWave88Enhancements = (root = document) => {
    const scope = root instanceof Document || root instanceof Element ? root : document;
    const supportsNativeSwitch = typeof HTMLInputElement !== 'undefined' && ('switch' in HTMLInputElement.prototype);
    ensureW88Announcer();
    if (document.body) {
      document.body.dataset.rfW88Switch = supportsNativeSwitch ? 'native' : 'role-switch-fallback';
      document.body.dataset.rfW88ReqFeedback = w88SupportsUserInvalid ? 'user-invalid' : 'weakmap-fallback';
    }

    // 1. `switch`: only apply role="switch" + pill fallback when native `switch` attribute is unsupported
    for (const sw of scope.querySelectorAll('input[type="checkbox"][switch].rf-w88-switch')) {
      if (!(sw instanceof HTMLInputElement)) continue;
      if (!supportsNativeSwitch) {
        sw.classList.add('rf-w88-switch-fallback');
        sw.setAttribute('role', 'switch');
        sw.setAttribute('aria-checked', String(sw.checked));
      }
      if (!w88BoundSwitches.has(sw)) {
        w88BoundSwitches.add(sw);
        sw.addEventListener('change', () => {
          // Read `.checked` rather than `.value` per `switch` guidance
          if (!supportsNativeSwitch) {
            sw.setAttribute('aria-checked', String(sw.checked));
          }
          sw.dataset.w88SwitchState = sw.checked ? 'on' : 'off';
        });
      }
      sw.dataset.w88SwitchState = sw.checked ? 'on' : 'off';
    }

    // 2. `required-field-feedback`: start every required field at aria-invalid="false" without linking hidden error
    for (const inp of scope.querySelectorAll('input.rf-w88-req-input')) {
      w88SyncReqField(inp, false, false);
    }

    if (!w88ListenersBound) {
      w88ListenersBound = true;
      document.addEventListener('blur', (ev) => {
        const t = ev.target;
        if (!(t instanceof HTMLInputElement) || !t.classList.contains('rf-w88-req-input')) return;
        if (!w88SupportsUserInvalid) {
          const st = w88DirtyFallback.get(t) || { hasInteracted: false, hasBlurred: false };
          st.hasBlurred = true;
          w88DirtyFallback.set(t, st);
        }
        w88SyncReqField(t, true, false);
      }, true);

      document.addEventListener('input', (ev) => {
        const t = ev.target;
        if (!(t instanceof HTMLInputElement) || !t.classList.contains('rf-w88-req-input')) return;
        if (!w88SupportsUserInvalid) {
          const st = w88DirtyFallback.get(t) || { hasInteracted: false, hasBlurred: false };
          st.hasInteracted = true;
          w88DirtyFallback.set(t, st);
        }
        if (t.hasAttribute('aria-invalid')) w88SyncReqField(t, false, false);
      });

      document.addEventListener('change', (ev) => {
        const t = ev.target;
        if (!(t instanceof HTMLInputElement) || !t.classList.contains('rf-w88-req-input')) return;
        w88SyncReqField(t, true, false);
      }, true);

      document.addEventListener('invalid', (ev) => {
        const t = ev.target;
        if (!(t instanceof HTMLInputElement) || !t.classList.contains('rf-w88-req-input')) return;
        w88DirtyFallback.set(t, { hasInteracted: true, hasBlurred: true });
        w88AnnouncedFields.add(t);
        w88SyncReqField(t, false, true);
      }, true);

      document.addEventListener('reset', (ev) => {
        const form = ev.target;
        if (!(form instanceof HTMLFormElement)) return;
        window.setTimeout(() => {
          for (const inp of form.querySelectorAll('input.rf-w88-req-input')) {
            w88DirtyFallback.delete(inp);
            inp.classList.remove('user-invalid-fallback', 'user-valid-fallback');
            w88SyncReqField(inp, false, false);
          }
        });
      }, true);
    }
  };

  // =========================================================================
  // Wave 89 (576 -> 580 Primitives — 580th Milestone!):
  //   1. `sortable-table` — command="--sort" invoker + Intl.Collator + moveBefore() + single role="status"
  //   2. `brand-consistent-forms` — !CSS.supports('accent-color', 'auto') range --progress fallback
  //   3. `responsive-table` — CSS variable --label-2..4 hydration from thead th
  //   4. `form-factor-adaptation` — adaptive container & coarse-pointer target telemetry
  // =========================================================================
  const w89BoundSortTables = new WeakSet();
  const w89BoundRangeSliders = new WeakSet();
  const w89Collator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });
  let w89SortStatusNode = null;

  const ensureW89SortStatus = () => {
    if (w89SortStatusNode && document.body?.contains(w89SortStatusNode)) return w89SortStatusNode;
    w89SortStatusNode = document.getElementById('rf-w89-sort-status');
    if (!w89SortStatusNode && document.body) {
      w89SortStatusNode = document.createElement('div');
      w89SortStatusNode.id = 'rf-w89-sort-status';
      w89SortStatusNode.setAttribute('role', 'status');
      w89SortStatusNode.className = 'rf-w89-sr-status';
      document.body.append(w89SortStatusNode);
    }
    return w89SortStatusNode;
  };

  const w89ReorderRows = (tbody, orderedRows) => {
    const canMoveBefore = typeof Element !== 'undefined' && ('moveBefore' in Element.prototype);
    for (const row of orderedRows) {
      if (canMoveBefore) {
        tbody.moveBefore(row, null);
      } else {
        tbody.appendChild(row);
      }
    }
  };

  const w89SortTableByButton = (table, button) => {
    if (!(table instanceof HTMLTableElement) || !(button instanceof HTMLButtonElement)) return;
    const th = button.closest('th');
    const tHead = table.tHead;
    const tbody = table.tBodies[0];
    if (!th || !tHead || !tHead.rows[0] || !tbody) return;

    const direction = th.getAttribute('aria-sort') === 'ascending' ? 'descending' : 'ascending';
    for (const header of tHead.rows[0].cells) {
      header.removeAttribute('aria-sort');
    }
    th.setAttribute('aria-sort', direction);

    const colIdx = th.cellIndex;
    const colType = th.dataset.type || 'text';
    const factor = direction === 'ascending' ? 1 : -1;

    // Pre-read each row's raw value once before sorting (data-value for formatted numbers)
    const keyed = [...tbody.rows].map((row) => {
      const cell = row.cells[colIdx];
      const raw = cell ? (cell.dataset.value ?? cell.textContent.trim()) : '';
      return { row, raw, num: colType === 'number' ? Number(raw) : 0 };
    });

    keyed.sort((a, b) => {
      if (colType === 'number') {
        return factor * (a.num - b.num);
      }
      return factor * w89Collator.compare(a.raw, b.raw);
    });

    const ordered = keyed.map((k) => k.row);
    const applyOrder = () => w89ReorderRows(tbody, ordered);
    const prefersReduced = typeof window.matchMedia === 'function' && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    if (!prefersReduced && typeof table.startViewTransition === 'function') {
      table.startViewTransition(applyOrder);
    } else {
      applyOrder();
    }

    const statusEl = ensureW89SortStatus();
    const colLabel = (button.dataset.colLabel || button.textContent || '').trim();
    if (statusEl) {
      statusEl.textContent = `Sorted by ${colLabel}, ${direction}, ${ordered.length} rows`;
    }
  };

  const initWave89Enhancements = (root = document) => {
    const scope = root instanceof Document || root instanceof Element ? root : document;
    const supportsInvokerCmd = typeof HTMLButtonElement !== 'undefined' && ('commandForElement' in HTMLButtonElement.prototype);
    const supportsAccentColor = typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && CSS.supports('accent-color', 'auto');
    ensureW89SortStatus();
    if (document.body) {
      document.body.dataset.rfW89Sortable = supportsInvokerCmd ? 'invoker-command' : 'click-fallback';
      document.body.dataset.rfW89BrandForms = supportsAccentColor ? 'accent-color' : 'supports-not-fallback';
    }

    // 1. `sortable-table`
    for (const table of scope.querySelectorAll('table.rf-w89-sortable-table')) {
      if (!(table instanceof HTMLTableElement) || w89BoundSortTables.has(table)) continue;
      w89BoundSortTables.add(table);
      table.addEventListener('command', (ev) => {
        if (ev.command === '--sort' && ev.source instanceof HTMLButtonElement) {
          w89SortTableByButton(table, ev.source);
        }
      });
      // Only attach click listener when invoker commands are unsupported so a click never sorts twice!
      if (!supportsInvokerCmd && table.tHead) {
        for (const btn of table.tHead.querySelectorAll('button[command="--sort"]')) {
          if (btn instanceof HTMLButtonElement) {
            btn.addEventListener('click', () => w89SortTableByButton(table, btn));
          }
        }
      }
    }

    // 2. `brand-consistent-forms` dynamic range progress fallback when accent-color is unsupported
    if (!supportsAccentColor) {
      for (const slider of scope.querySelectorAll('input[type="range"].rf-w89-brand-range')) {
        if (!(slider instanceof HTMLInputElement) || w89BoundRangeSliders.has(slider)) continue;
        w89BoundRangeSliders.add(slider);
        const syncPct = () => {
          const min = Number(slider.min || 0);
          const max = Number(slider.max || 100);
          const val = Number(slider.value || 0);
          const pct = max > min ? ((val - min) / (max - min)) * 100 : 0;
          slider.style.setProperty('--progress', `${pct}%`);
        };
        syncPct();
        slider.addEventListener('input', syncPct);
      }
    }

    // 3. `responsive-table`: sync --label-N CSS variables from thead th text
    for (const rTable of scope.querySelectorAll('table.rf-w89-resp-table')) {
      if (!(rTable instanceof HTMLTableElement) || !rTable.tHead?.rows[0]) continue;
      const cells = rTable.tHead.rows[0].cells;
      for (let idx = 1; idx < cells.length; idx++) {
        const lbl = cells[idx].textContent.trim().replace(/"/g, '');
        rTable.style.setProperty(`--label-${idx + 1}`, `"${lbl}"`);
      }
    }
  };

  // Wave 90: scrollability-affordance-hints, overflow-clipping-control, child-state-based-styling, style-parent-with-has
  const w90ObservedScrollers = new WeakSet();
  const w90BoundToggles = new WeakSet();
  const w90DirtyFallback = new WeakMap();
  const w90FlaggedFields = new WeakSet();
  const w90AnnouncedFields = new WeakSet();
  let w90Announcer = null;
  let w90AnnounceTimer = 0;
  let w90AnnouncedEl = null;
  let w90GlobalListenersBound = false;

  const ensureW90Announcer = () => {
    if (w90Announcer && document.body?.contains(w90Announcer)) return w90Announcer;
    if (!document.body) return null;
    let el = document.getElementById('rf-w90-live-announcer');
    if (!el) {
      el = document.createElement('div');
      el.id = 'rf-w90-live-announcer';
      el.setAttribute('aria-live', 'polite');
      el.className = 'visually-hidden';
      document.body.append(el);
    }
    w90Announcer = el;
    return el;
  };

  const w90SpokenText = (node) => {
    const copy = node.cloneNode(true);
    if (copy instanceof Element) {
      copy.querySelectorAll('[aria-hidden="true"]').forEach((n) => n.remove());
      copy.querySelectorAll('[role="img"][aria-label]').forEach((n) => {
        n.replaceWith(`${n.getAttribute('aria-label')}: `);
      });
    }
    return (copy.textContent || '').replace(/\s+/g, ' ').trim();
  };

  const w90LinkError = (el, shown) => {
    const errorId = el.dataset?.error;
    if (!errorId) return;
    const ids = (el.getAttribute('aria-describedby') || '')
      .split(/\s+/)
      .filter((id) => id && id !== errorId);
    if (shown) ids.push(errorId);
    if (ids.length) el.setAttribute('aria-describedby', ids.join(' '));
    else el.removeAttribute('aria-describedby');
  };

  const w90AnnounceError = (el) => {
    const announcer = ensureW90Announcer();
    if (!announcer || !el.dataset?.error) return;
    const errEl = document.getElementById(el.dataset.error);
    if (!errEl) return;
    const labelPrefix = el.labels?.[0] ? `${w90SpokenText(el.labels[0])}: ` : '';
    clearTimeout(w90AnnounceTimer);
    announcer.textContent = '';
    w90AnnouncedEl = el;
    w90AnnounceTimer = window.setTimeout(() => {
      announcer.textContent = labelPrefix + w90SpokenText(errEl);
    }, 500);
  };

  const initWave90Enhancements = (root = document) => {
    const scope = root instanceof Document || root instanceof Element ? root : document;
    const supportsScrollTimeline = typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && CSS.supports('animation-timeline', 'scroll()');
    const supportsScrollState = typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && CSS.supports('container-type', 'scroll-state');
    const supportsClipMargin = typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && CSS.supports('overflow-clip-margin', 'content-box');
    const supportsHas = typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && CSS.supports('selector(:has(*))');
    const supportsUserInvalid = typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && CSS.supports('selector(:user-invalid)');

    ensureW90Announcer();
    if (document.body) {
      document.body.dataset.rfW90ScrollHints = supportsScrollState
        ? 'scroll-state-plus-scroll-timeline'
        : (supportsScrollTimeline ? 'scroll-timeline' : 'intersection-observer-fallback');
      document.body.dataset.rfW90OverflowClip = supportsClipMargin ? 'clip-margin-scalpel' : 'progressive-fallback';
      document.body.dataset.rfW90ChildState = supportsHas ? 'native-has' : 'class-fallback';
      document.body.dataset.rfW90ParentInvalid = supportsHas && supportsUserInvalid ? 'has-user-invalid' : 'weakmap-fallback';
    }

    // 1. `scrollability-affordance-hints`: IntersectionObserver fallback when scroll() timeline is unavailable
    if (!supportsScrollTimeline && typeof IntersectionObserver === 'function') {
      for (const scroller of scope.querySelectorAll('.rf-w90-fade-strip, .rf-w90-shadow-scroller')) {
        if (!(scroller instanceof HTMLElement) || w90ObservedScrollers.has(scroller)) continue;
        w90ObservedScrollers.add(scroller);
        const first = scroller.firstElementChild;
        const last = scroller.lastElementChild;
        if (!first || !last) continue;
        const obs = new IntersectionObserver((entries) => {
          for (const { target, intersectionRatio } of entries) {
            scroller.classList.toggle(target === first ? 'more-start' : 'more-end', intersectionRatio < 1);
          }
        }, { root: scroller, threshold: 1, rootMargin: '1px' });
        obs.observe(first);
        obs.observe(last);
      }
    }

    // 2. `child-state-based-styling`: @supports not selector(:has(*)) fallback
    if (!supportsHas) {
      for (const toggle of scope.querySelectorAll('input.rf-w90-strict-toggle')) {
        if (!(toggle instanceof HTMLInputElement) || w90BoundToggles.has(toggle)) continue;
        w90BoundToggles.add(toggle);
        const card = toggle.closest('.rf-w90-state-card');
        if (card) {
          card.classList.toggle('is-strict-active', toggle.checked);
          toggle.addEventListener('change', () => {
            card.classList.toggle('is-strict-active', toggle.checked);
          });
        }
      }
    }

    // 3. `style-parent-with-has`: sync aria-invalid="false"/"true", dynamic aria-describedby, and WeakMap fallback
    const syncW90Field = (el, announce = false) => {
      if (!(el instanceof HTMLElement) || !el.classList.contains('rf-w90-req-input')) return;
      let invalid = false;
      if (supportsUserInvalid) {
        invalid = el.matches(':user-invalid');
      } else if ('validity' in el && el.validity) {
        const st = w90DirtyFallback.get(el);
        const interacted = Boolean(st?.hasInteracted && st?.hasBlurred);
        invalid = interacted && !el.validity.valid;
        el.classList.toggle('user-invalid-fallback', invalid);
        el.classList.toggle('user-valid-fallback', interacted && el.validity.valid);
      }

      if (invalid) {
        if (announce && !w90AnnouncedFields.has(el)) {
          w90AnnounceError(el);
          w90AnnouncedFields.add(el);
        }
        el.setAttribute('aria-invalid', 'true');
        w90LinkError(el, true);
        w90FlaggedFields.add(el);
      } else if (w90FlaggedFields.has(el) || el.getAttribute('aria-invalid') !== 'true') {
        el.setAttribute('aria-invalid', 'false');
        w90LinkError(el, false);
        w90FlaggedFields.delete(el);
        w90AnnouncedFields.delete(el);
        if (w90AnnouncedEl === el && w90Announcer) {
          clearTimeout(w90AnnounceTimer);
          w90Announcer.textContent = '';
        }
      }

      if (!supportsHas) {
        const group = el.closest('.rf-w90-field-group');
        if (group) {
          const hasErr = Boolean(group.querySelector(':is(:user-invalid, .user-invalid-fallback)'));
          group.classList.toggle('has-error-fallback', hasErr);
        }
      }
    };

    for (const el of scope.querySelectorAll('.rf-w90-req-input')) {
      syncW90Field(el, false);
    }

    if (!w90GlobalListenersBound) {
      w90GlobalListenersBound = true;
      document.addEventListener('blur', (ev) => {
        const t = ev.target;
        if (!(t instanceof HTMLElement) || !t.classList.contains('rf-w90-req-input')) return;
        if (!supportsUserInvalid) {
          const st = w90DirtyFallback.get(t) || { hasInteracted: false, hasBlurred: false };
          st.hasBlurred = true;
          w90DirtyFallback.set(t, st);
        }
        syncW90Field(t, true);
      }, true);

      document.addEventListener('input', (ev) => {
        const t = ev.target;
        if (!(t instanceof HTMLElement) || !t.classList.contains('rf-w90-req-input')) return;
        if (!supportsUserInvalid) {
          const st = w90DirtyFallback.get(t) || { hasInteracted: false, hasBlurred: false };
          st.hasInteracted = true;
          w90DirtyFallback.set(t, st);
        }
        if (t.hasAttribute('aria-invalid')) syncW90Field(t, false);
      });

      document.addEventListener('change', (ev) => {
        const t = ev.target;
        if (!(t instanceof HTMLElement) || !t.classList.contains('rf-w90-req-input')) return;
        syncW90Field(t, true);
      }, true);

      document.addEventListener('invalid', (ev) => {
        const t = ev.target;
        if (!(t instanceof HTMLElement) || !t.classList.contains('rf-w90-req-input')) return;
        if (!supportsUserInvalid) {
          w90DirtyFallback.set(t, { hasInteracted: true, hasBlurred: true });
        }
        w90AnnouncedFields.add(t);
        syncW90Field(t, false);
      }, true);

      document.addEventListener('reset', (ev) => {
        const form = ev.target;
        if (!(form instanceof HTMLFormElement)) return;
        window.setTimeout(() => {
          for (const ctrl of form.elements) {
            if (ctrl instanceof HTMLElement && ctrl.classList.contains('rf-w90-req-input')) {
              w90DirtyFallback.delete(ctrl);
              ctrl.classList.remove('user-invalid-fallback', 'user-valid-fallback');
              syncW90Field(ctrl, false);
            }
          }
        }, 0);
      }, true);
    }
  };

  // =========================================================================
  // Wave 91 (584 -> 588): progress-ring + toolbar + search-hidden-content +
  // accessible-generated-content
  // =========================================================================
  const initWave91Enhancements = (root = document) => {
    const scope = root instanceof Document || root instanceof HTMLElement ? root : document;

    // External polite status element outside toolbars for one-shot action feedback
    let statusEl = document.getElementById('rf-w91-toolbar-status');
    if (!statusEl && document.body) {
      statusEl = document.createElement('p');
      statusEl.id = 'rf-w91-toolbar-status';
      statusEl.setAttribute('role', 'status');
      statusEl.className = 'visually-hidden';
      document.body.appendChild(statusEl);
    }

    // 1. progress-ring: sync --rf-w91-ring-val via MutationObserver when typed attr() is unsupported
    const supportsTypedAttr = typeof CSS !== 'undefined' && CSS.supports && CSS.supports('width: attr(value type(<number>))');
    for (const prog of scope.querySelectorAll('progress.rf-w91-progress-ring')) {
      if (!(prog instanceof HTMLElement) || prog.dataset.w91RingBound === '1') continue;
      prog.dataset.w91RingBound = '1';
      const syncRing = () => {
        const raw = prog.getAttribute('value') || '0';
        prog.setAttribute('aria-valuetext', `${raw}%`);
        if (!supportsTypedAttr) {
          prog.style.setProperty('--rf-w91-ring-val', raw);
        }
      };
      syncRing();
      const obs = new MutationObserver(syncRing);
      obs.observe(prog, { attributes: true, attributeFilter: ['value'] });
    }

    // 2. toolbar: roving tabIndex fallback ONLY when native focusGroup is absent + filter/copy actions
    const hasNativeFocusGroup = 'focusGroup' in HTMLElement.prototype;
    for (const bar of scope.querySelectorAll('[role="toolbar"].rf-w91-toolbar')) {
      if (!(bar instanceof HTMLElement) || bar.dataset.w91ToolbarBound === '1') continue;
      bar.dataset.w91ToolbarBound = '1';
      const items = Array.from(bar.querySelectorAll('button.rf-w91-tb-btn'));
      if (!hasNativeFocusGroup && items.length > 0) {
        items.forEach((b, i) => { b.tabIndex = i === 0 ? 0 : -1; });
        bar.addEventListener('focusin', (ev) => {
          const t = ev.target;
          if (t instanceof HTMLElement && items.includes(t)) {
            items.forEach((b) => { b.tabIndex = b === t ? 0 : -1; });
          }
        });
        bar.addEventListener('keydown', (ev) => {
          const curIdx = items.indexOf(document.activeElement);
          if (curIdx < 0) return;
          const vertical = bar.getAttribute('aria-orientation') === 'vertical';
          const rtl = getComputedStyle(bar).direction === 'rtl';
          const steps = vertical
            ? { ArrowDown: 1, ArrowUp: -1 }
            : { ArrowRight: rtl ? -1 : 1, ArrowLeft: rtl ? 1 : -1 };
          let nextIdx = -1;
          if (Object.prototype.hasOwnProperty.call(steps, ev.key)) {
            nextIdx = (curIdx + steps[ev.key] + items.length) % items.length;
          } else if (ev.key === 'Home') {
            nextIdx = 0;
          } else if (ev.key === 'End') {
            nextIdx = items.length - 1;
          }
          if (nextIdx >= 0) {
            ev.preventDefault();
            items.forEach((b, idx) => { b.tabIndex = idx === nextIdx ? 0 : -1; });
            items[nextIdx].focus();
          }
        });
      }

      bar.addEventListener('click', async (ev) => {
        const btn = ev.target instanceof HTMLElement ? ev.target.closest('button.rf-w91-tb-btn') : null;
        if (!(btn instanceof HTMLButtonElement)) return;
        if (btn.getAttribute('aria-disabled') === 'true') return;

        if (btn.hasAttribute('data-w91-filter')) {
          const mode = btn.getAttribute('data-w91-filter') || 'all';
          const grp = btn.closest('[role="group"]') || bar;
          for (const peer of grp.querySelectorAll('button[data-w91-filter]')) {
            peer.setAttribute('aria-pressed', peer === btn ? 'true' : 'false');
          }
          const targetId = bar.getAttribute('aria-controls') || '';
          const tblWrap = targetId ? document.getElementById(targetId) : null;
          if (tblWrap) {
            for (const row of tblWrap.querySelectorAll('tbody tr[data-w91-safe]')) {
              if (!(row instanceof HTMLElement)) continue;
              row.hidden = mode === 'safe' && row.dataset.w91Safe !== 'true';
            }
          }
          return;
        }

        if (btn.classList.contains('rf-w91-copy-proof')) {
          const digest = btn.getAttribute('data-w91-proof') || 'wave91-baseline-ready';
          try {
            if (navigator.clipboard && navigator.clipboard.writeText) {
              await navigator.clipboard.writeText(digest);
              if (statusEl) statusEl.textContent = 'Proof digest copied';
            } else if (statusEl) {
              statusEl.textContent = 'Copy failed';
            }
          } catch {
            if (statusEl) statusEl.textContent = 'Copy failed';
          }
        }
      });
    }

    // 3. search-hidden-content: synchronize aria-expanded on beforematch & toggle button + fallback
    const supportsBeforeMatch = 'onbeforematch' in HTMLElement.prototype;
    for (const panel of scope.querySelectorAll('.rf-w91-until-found')) {
      if (!(panel instanceof HTMLElement) || panel.dataset.w91SearchBound === '1') continue;
      panel.dataset.w91SearchBound = '1';
      const panelId = panel.id;
      const ctrlBtn = panelId ? scope.querySelector(`button.rf-w91-disclose-btn[aria-controls="${panelId}"]`) : null;

      if (!supportsBeforeMatch) {
        panel.removeAttribute('hidden');
        if (ctrlBtn) ctrlBtn.setAttribute('aria-expanded', 'true');
        continue;
      }

      panel.addEventListener('beforematch', () => {
        if (ctrlBtn) ctrlBtn.setAttribute('aria-expanded', 'true');
      });

      if (ctrlBtn instanceof HTMLButtonElement) {
        ctrlBtn.addEventListener('click', () => {
          const isExpanded = ctrlBtn.getAttribute('aria-expanded') === 'true';
          if (isExpanded) {
            panel.setAttribute('hidden', 'until-found');
            ctrlBtn.setAttribute('aria-expanded', 'false');
          } else {
            panel.removeAttribute('hidden');
            ctrlBtn.setAttribute('aria-expanded', 'true');
          }
        });
      }
    }
  };

  // =========================================================================
  // WAVE 92 (589..592 — Crossing 590!): `spinner` + `dynamic-sibling-animations`
  // + `anchor-positioning-tab-underline` + `copy-button`
  // =========================================================================
  const w92CopyTimers = new WeakMap();
  let w92LastCopyMessage = '';
  let w92CommandCopyBound = false;

  const w92LegacyCopy = (text) => {
    const previousFocus = document.activeElement;
    const field = Object.assign(document.createElement('textarea'), { value: text });
    field.setAttribute('readonly', '');
    field.style.cssText = 'position:fixed;inset-block-start:0;opacity:0';
    document.body.append(field);
    field.select();
    try {
      return document.execCommand('copy');
    } finally {
      field.remove();
      if (previousFocus instanceof HTMLElement) {
        previousFocus.focus({ preventScroll: true });
      }
    }
  };

  const w92ReportCopy = (button, ok) => {
    const tip = button.nextElementSibling;
    clearTimeout(w92CopyTimers.get(button));
    button.removeAttribute('data-copied');
    button.removeAttribute('data-failed');
    let message = ok ? 'Copied' : 'Copy failed';
    if (message === w92LastCopyMessage) {
      message += '\u00A0';
    }
    w92LastCopyMessage = message;
    if (tip instanceof HTMLElement) {
      tip.textContent = '';
    }
    void button.offsetWidth;
    button.setAttribute(ok ? 'data-copied' : 'data-failed', '');
    if (tip instanceof HTMLElement) {
      requestAnimationFrame(() => {
        tip.textContent = message;
      });
    }
    w92CopyTimers.set(
      button,
      window.setTimeout(() => {
        button.removeAttribute('data-copied');
        button.removeAttribute('data-failed');
        if (tip instanceof HTMLElement) {
          tip.textContent = '';
        }
      }, 2000)
    );
  };

  const w92ExecuteCopy = async (button, target) => {
    if (!(button instanceof HTMLButtonElement) || !(target instanceof HTMLElement)) return;
    const text = target.matches('input, textarea')
      ? target.value.trim()
      : (target.innerText || target.textContent || '').trim();
    if (!text) return;
    try {
      if (!navigator.clipboard?.writeText) throw new Error('clipboard unavailable');
      await navigator.clipboard.writeText(text);
      w92ReportCopy(button, true);
    } catch {
      if (w92LegacyCopy(text)) {
        w92ReportCopy(button, true);
      } else {
        w92ReportCopy(button, false);
      }
    }
  };

  const initWave92Enhancements = (root = document) => {
    const scope = root instanceof Document || root instanceof Element ? root : document;

    // 1. `dynamic-sibling-animations`: literal time unit in CSS.supports (never var()!)
    if (typeof CSS === 'undefined' || !CSS.supports('animation-delay: calc(sibling-index() * 0.1s)')) {
      for (const staggerList of scope.querySelectorAll('.rf-w92-stagger-list')) {
        [...staggerList.children].forEach((el, index) => {
          if (el instanceof HTMLElement) {
            el.style.setProperty('--sibling-index', String(index + 1));
          }
        });
      }
    }

    // 2. `anchor-positioning-tab-underline`: switch li.active + aria-selected + roving tabindex + tabpanel hidden
    for (const tablist of scope.querySelectorAll('ul.rf-w92-anchor-tabs')) {
      if (!(tablist instanceof HTMLElement) || tablist.dataset.w92TabsBound === '1') continue;
      tablist.dataset.w92TabsBound = '1';

      const activateTab = (nextBtn, moveFocus = false) => {
        if (!(nextBtn instanceof HTMLButtonElement)) return;
        const buttons = [...tablist.querySelectorAll('button[role="tab"]')];
        for (const btn of buttons) {
          const active = btn === nextBtn;
          btn.setAttribute('aria-selected', active ? 'true' : 'false');
          btn.tabIndex = active ? 0 : -1;
          const li = btn.closest('li');
          if (li) li.classList.toggle('active', active);
          const panelId = btn.getAttribute('aria-controls') || '';
          const panel = panelId ? document.getElementById(panelId) : null;
          if (panel instanceof HTMLElement) {
            panel.hidden = !active;
          }
        }
        if (moveFocus) nextBtn.focus();
      };

      tablist.addEventListener('click', (ev) => {
        const btn = ev.target instanceof Element ? ev.target.closest('button[role="tab"]') : null;
        if (btn instanceof HTMLButtonElement && tablist.contains(btn)) {
          activateTab(btn, false);
        }
      });

      tablist.addEventListener('keydown', (ev) => {
        const cur = ev.target instanceof Element ? ev.target.closest('button[role="tab"]') : null;
        if (!(cur instanceof HTMLButtonElement)) return;
        const buttons = [...tablist.querySelectorAll('button[role="tab"]')];
        const idx = buttons.indexOf(cur);
        if (idx === -1) return;
        if (ev.key === 'ArrowRight' || ev.key === 'ArrowLeft') {
          ev.preventDefault();
          const delta = ev.key === 'ArrowRight' ? 1 : -1;
          const next = buttons[(idx + delta + buttons.length) % buttons.length];
          if (next instanceof HTMLButtonElement) activateTab(next, true);
        }
      });
    }

    // 3. `copy-button`: single CommandEvent capture listener (native Chrome 135+ & Wave 78 CommandEvent shim)
    if (!w92CommandCopyBound) {
      w92CommandCopyBound = true;
      if ('CommandEvent' in window) {
        document.addEventListener(
          'command',
          (event) => {
            if (typeof event.command === 'string' && event.command === '--copy') {
              const src = event.source;
              if (src instanceof HTMLButtonElement && src.classList.contains('rf-w92-copy-btn')) {
                void w92ExecuteCopy(src, event.target);
              }
            }
          },
          true
        );
      } else {
        document.addEventListener('click', (event) => {
          if (event.defaultPrevented) return;
          const button = event.target instanceof Element ? event.target.closest('button.rf-w92-copy-btn[command="--copy"]') : null;
          if (!(button instanceof HTMLButtonElement)) return;
          const targetId = button.getAttribute('commandfor') || '';
          const target = targetId ? document.getElementById(targetId) : null;
          if (target) {
            void w92ExecuteCopy(button, target);
          }
        });
      }
    }
  };

  // =========================================================================
  // Wave 93 (592 -> 596 Primitives):
  //   1. `accordion`: <details> + summary::before inline-start mask + ::details-content + --toggle-all sync
  //   2. `interest-triggered-tooltips`: toggletip [interestfor][popovertarget][popovertargetaction="show"] + @supports position-area
  //   3. `responsive-table`: role="region" tabindex="0", container-type: inline-size, --label-2..4 hydration
  //   4. `switch`: <input type="checkbox" switch> + !('switch' in HTMLInputElement.prototype) progressive fallback
  // =========================================================================
  const w93SupportsNativeSwitch = typeof HTMLInputElement !== 'undefined' && 'switch' in HTMLInputElement.prototype;
  const w93BoundSwitches = new WeakSet();

  const initWave93Enhancements = (root = document) => {
    const scope = root && typeof root.querySelectorAll === 'function' ? root : document;

    // 1. `switch` progressive fallback when `<input type="checkbox" switch>` is unsupported
    for (const sw of scope.querySelectorAll('input.rf-w93-switch[type="checkbox"][switch]')) {
      if (!(sw instanceof HTMLInputElement)) continue;
      if (!w93SupportsNativeSwitch) {
        sw.setAttribute('role', 'switch');
        sw.setAttribute('data-rf-switch-fallback', '');
        sw.setAttribute('aria-checked', String(sw.checked));
      }
      if (!w93BoundSwitches.has(sw)) {
        w93BoundSwitches.add(sw);
        sw.addEventListener('change', () => {
          if (!w93SupportsNativeSwitch) {
            sw.setAttribute('aria-checked', String(sw.checked));
          }
        });
      }
    }

    // 2. `responsive-table`: ensure --label-N CSS variables match thead column headers
    for (const tbl of scope.querySelectorAll('table.rf-w93-resp-table')) {
      const headers = tbl.querySelectorAll('thead th');
      headers.forEach((th, idx) => {
        if (idx >= 1) {
          const label = (th.textContent || '').trim();
          if (label) {
            tbl.style.setProperty(`--label-${idx + 1}`, JSON.stringify(label));
          }
        }
      });
    }

    // 3. Ensure `accordion` --toggle-all initial state and `interest-triggered-tooltips` ARIA are synced
    syncToggleAllButtons(scope);
    initInterestTooltips(scope);
  };

  // =========================================================================
  // Wave 94 (596 -> 600 Primitives — Historic 600-Primitive Milestone!!):
  //   1. `light-dismiss-a-dialog`: <dialog closedby="any"> + !('closedBy' in HTMLDialogElement.prototype) fallback
  //   2. `progress-ring`: <progress class="rf-w94-progress-ring"> + !CSS.supports('width: attr(value type(<number>))') MutationObserver
  //   3. `custom-button-actions`: target-bound `command` listener + !globalThis.CommandEvent shim + ARIA sync
  //   4. `search-hidden-content`: hidden="until-found" + beforematch ARIA sync + !('onbeforematch' in HTMLElement.prototype) fallback
  // =========================================================================
  const w94SupportsAttrNumber =
    typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && CSS.supports('width: attr(value type(<number>))');
  const w94SupportsClosedBy = typeof HTMLDialogElement !== 'undefined' && 'closedBy' in HTMLDialogElement.prototype;
  const w94SupportsBeforeMatch = typeof HTMLElement !== 'undefined' && 'onbeforematch' in HTMLElement.prototype;
  const w94BoundRings = new WeakSet();
  const w94BoundCards = new WeakSet();
  const w94BoundNotes = new WeakSet();
  const w94BoundDialogs = new WeakSet();

  if (typeof globalThis !== 'undefined' && !globalThis.CommandEvent && typeof Event !== 'undefined') {
    globalThis.CommandEvent = class CommandEvent extends Event {
      constructor(type, { source = null, command = '', ...options } = {}) {
        super(type, options);
        this.source = source;
        this.command = command;
      }
    };
    document.addEventListener('click', (event) => {
      if (event.defaultPrevented) return;
      const button = event.composedPath().find((el) => el instanceof Element && el.matches('button[commandfor][command^="--"]'));
      if (!(button instanceof HTMLButtonElement)) return;
      const rootNode = typeof button.getRootNode === 'function' ? button.getRootNode() : document;
      const targetId = button.getAttribute('commandfor') || '';
      const target = targetId && typeof rootNode.getElementById === 'function' ? rootNode.getElementById(targetId) : document.getElementById(targetId);
      const command = button.getAttribute('command') || '';
      if (target && command) {
        target.dispatchEvent(new globalThis.CommandEvent('command', { command, source: button }));
      }
    });
  }

  const initWave94Enhancements = (root = document) => {
    const scope = root && typeof root.querySelectorAll === 'function' ? root : document;

    // 1. `progress-ring`: sync --rf-w94-ring-val via MutationObserver when typed attr() is unsupported
    for (const prog of scope.querySelectorAll('progress.rf-w94-progress-ring')) {
      if (w94BoundRings.has(prog)) continue;
      w94BoundRings.add(prog);
      if (!w94SupportsAttrNumber) {
        const syncVal = () => {
          prog.style.setProperty('--rf-w94-ring-val', prog.getAttribute('value') || '0');
        };
        syncVal();
        if (typeof MutationObserver !== 'undefined') {
          const obs = new MutationObserver(syncVal);
          obs.observe(prog, { attributes: true, attributeFilter: ['value'] });
        }
      }
    }

    // 2. `custom-button-actions`: listen directly on each `.rf-w94-card` target (command does not bubble)
    for (const card of scope.querySelectorAll('.rf-w94-card[id]')) {
      if (w94BoundCards.has(card)) continue;
      w94BoundCards.add(card);
      card.addEventListener('command', (event) => {
        const cmd = event.command || '';
        const source = event.source instanceof HTMLElement ? event.source : null;
        if (cmd === '--highlight-verdict') {
          const active = card.classList.toggle('is-spotlight-safe');
          source?.setAttribute('aria-pressed', String(active));
        } else if (cmd === '--toggle-proof-note') {
          const noteId = source?.getAttribute('aria-controls') || '';
          const note = noteId ? document.getElementById(noteId) : card.querySelector('.rf-w94-searchable-note');
          if (note instanceof HTMLElement) {
            const isHidden = note.hasAttribute('hidden');
            if (isHidden) {
              note.removeAttribute('hidden');
              source?.setAttribute('aria-expanded', 'true');
            } else {
              note.setAttribute('hidden', w94SupportsBeforeMatch ? 'until-found' : '');
              source?.setAttribute('aria-expanded', 'false');
            }
          }
        }
      });
    }

    // 3. `search-hidden-content`: sync aria-expanded on `beforematch` & reveal if `onbeforematch` is unsupported
    for (const note of scope.querySelectorAll('.rf-w94-searchable-note')) {
      if (w94BoundNotes.has(note)) continue;
      w94BoundNotes.add(note);
      if (!w94SupportsBeforeMatch) {
        note.removeAttribute('hidden');
        if (note.id) {
          for (const btn of document.querySelectorAll(`button[aria-controls="${CSS.escape(note.id)}"]`)) {
            btn.setAttribute('aria-expanded', 'true');
          }
        }
      } else {
        note.addEventListener('beforematch', () => {
          if (note.id) {
            for (const btn of document.querySelectorAll(`button[aria-controls="${CSS.escape(note.id)}"]`)) {
              btn.setAttribute('aria-expanded', 'true');
            }
          }
        });
      }
    }

    // 4. `light-dismiss-a-dialog`: fallback backdrop click check when native closedBy is unsupported
    for (const dlg of scope.querySelectorAll('dialog.rf-w94-dialog[closedby="any"]')) {
      if (!(dlg instanceof HTMLDialogElement) || w94BoundDialogs.has(dlg)) continue;
      w94BoundDialogs.add(dlg);
      if (!w94SupportsClosedBy) {
        dlg.addEventListener('click', (event) => {
          if (event.target !== dlg) return;
          const rect = dlg.getBoundingClientRect();
          const isDialogContent =
            rect.top <= event.clientY &&
            event.clientY <= rect.top + rect.height &&
            rect.left <= event.clientX &&
            event.clientX <= rect.left + rect.width;
          if (!isDialogContent) {
            dlg.close();
          }
        });
      }
    }
  };

  // =========================================================================
  // Wave 95 (600 -> 604 Primitives — Starting the Seventh Hundred!!):
  //   1. `toolbar`: role="toolbar" focusgroup="toolbar wrap" + !('focusGroup' in HTMLElement.prototype) roving tabindex
  //   2. `tabs`: focusgroup="tablist nomemory" + selection-follows-focus + hidden="until-found" + beforematch
  //   3. `sortable-table`: command="--sort" + Intl.Collator + moveBefore() + single role="status"
  //   4. `copy-button`: capture-phase command="--copy" + opacity role="status" tip + VoiceOver \u00A0 dedup
  // =========================================================================
  const w95SupportsFocusGroup = typeof HTMLElement !== 'undefined' && 'focusGroup' in HTMLElement.prototype;
  const w95SupportsScrollTimeline =
    typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && CSS.supports('animation-timeline', 'scroll()');
  const w95SupportsMoveBefore = typeof Element !== 'undefined' && 'moveBefore' in Element.prototype;
  const w95Collator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });
  const w95BoundToolbars = new WeakSet();
  const w95BoundTabsets = new WeakSet();
  const w95BoundTables = new WeakSet();
  const w95InitialRowOrders = new WeakMap();
  const w95CopyTimers = new WeakMap();
  let w95LastCopyMsg = '';
  let w95CopyDelegationBound = false;

  const w95LegacyCopy = (text) => {
    const prevFocus = document.activeElement;
    const field = Object.assign(document.createElement('textarea'), { value: text });
    field.setAttribute('readonly', '');
    field.style.cssText = 'position:fixed;inset-block-start:0;opacity:0';
    document.body.append(field);
    field.select();
    try {
      return document.execCommand('copy');
    } finally {
      field.remove();
      if (prevFocus instanceof HTMLElement) {
        prevFocus.focus({ preventScroll: true });
      }
    }
  };

  const w95ReportCopy = (button, ok) => {
    if (!(button instanceof HTMLElement)) return;
    const tip = button.nextElementSibling;
    clearTimeout(w95CopyTimers.get(button));
    button.removeAttribute('data-copied');
    button.removeAttribute('data-failed');
    let message = ok ? 'Copied' : 'Copy failed';
    if (message === w95LastCopyMsg) message += '\u00A0';
    w95LastCopyMsg = message;
    if (tip instanceof HTMLElement) tip.textContent = '';
    void button.offsetWidth;
    button.setAttribute(ok ? 'data-copied' : 'data-failed', '');
    if (tip instanceof HTMLElement) {
      requestAnimationFrame(() => {
        tip.textContent = message;
      });
    }
    w95CopyTimers.set(
      button,
      setTimeout(() => {
        button.removeAttribute('data-copied');
        button.removeAttribute('data-failed');
        if (tip instanceof HTMLElement) tip.textContent = '';
      }, 2000)
    );
  };

  const w95PerformCopy = async (button, target) => {
    if (!(button instanceof HTMLElement) || !(target instanceof HTMLElement)) return;
    const text = target.matches('input, textarea') ? target.value : (target.innerText || target.textContent || '').trim();
    if (!text) return;
    try {
      if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
        await navigator.clipboard.writeText(text);
      } else if (!w95LegacyCopy(text)) {
        throw new Error('Copy failed');
      }
      w95ReportCopy(button, true);
    } catch {
      if (w95LegacyCopy(text)) {
        w95ReportCopy(button, true);
      } else {
        w95ReportCopy(button, false);
      }
    }
  };

  const w95ReorderRows = (tbody, orderedRows) => {
    for (const row of orderedRows) {
      if (w95SupportsMoveBefore) {
        tbody.moveBefore(row, null);
      } else {
        tbody.append(row);
      }
    }
  };

  const w95SortTableByButton = (table, button) => {
    if (!(table instanceof HTMLTableElement) || !(button instanceof HTMLElement)) return;
    const th = button.closest('th');
    const tbody = table.tBodies[0];
    if (!th || !tbody || !table.tHead || !table.tHead.rows[0]) return;
    const direction = th.getAttribute('aria-sort') === 'ascending' ? 'descending' : 'ascending';
    for (const header of table.tHead.rows[0].cells) {
      header.removeAttribute('aria-sort');
    }
    th.setAttribute('aria-sort', direction);
    const colIdx = th.cellIndex;
    const colType = th.dataset.type || 'text';
    const factor = direction === 'ascending' ? 1 : -1;
    const readVal = (row) => {
      const cell = row.cells[colIdx];
      if (!cell) return '';
      return cell.dataset.value ?? (cell.textContent || '').trim();
    };
    const rows = [...tbody.rows].sort((a, b) => {
      const va = readVal(a);
      const vb = readVal(b);
      return factor * (colType === 'number' ? Number(va) - Number(vb) : w95Collator.compare(va, vb));
    });
    w95ReorderRows(tbody, rows);
    const statusId = table.dataset.statusId || '';
    const statusEl = statusId ? document.getElementById(statusId) : null;
    if (statusEl) {
      statusEl.textContent = `Sorted by ${(button.textContent || '').replace(/[↕↑↓]/g, '').trim()}, ${direction}, ${rows.length} rows`;
    }
  };

  const initWave95Enhancements = (root = document) => {
    const scope = root && typeof root.querySelectorAll === 'function' ? root : document;

    if (!w95CopyDelegationBound) {
      w95CopyDelegationBound = true;
      document.addEventListener(
        'command',
        (event) => {
          if (event.command === '--copy' && event.source instanceof HTMLElement && event.target instanceof HTMLElement) {
            if (event.source.classList.contains('rf-w95-copy-btn')) {
              void w95PerformCopy(event.source, event.target);
            }
          }
        },
        true
      );
    }

    // 1. `toolbar`: roving tabindex fallback when focusGroup is unsupported + action handlers
    for (const bar of scope.querySelectorAll('.rf-w95-toolbar[role="toolbar"]')) {
      if (!(bar instanceof HTMLElement) || w95BoundToolbars.has(bar)) continue;
      w95BoundToolbars.add(bar);
      const items = [...bar.querySelectorAll('button.rf-w95-tb-btn')];
      if (!w95SupportsFocusGroup && items.length > 0) {
        items.forEach((b, i) => {
          b.tabIndex = i === 0 ? 0 : -1;
        });
        bar.addEventListener('focusin', ({ target }) => {
          if (target instanceof HTMLButtonElement && items.includes(target)) {
            items.forEach((b) => {
              b.tabIndex = b === target ? 0 : -1;
            });
          }
        });
        bar.addEventListener('keydown', (ev) => {
          const idx = items.indexOf(document.activeElement);
          if (idx < 0) return;
          const vertical = bar.getAttribute('aria-orientation') === 'vertical';
          const rtl = getComputedStyle(bar).direction === 'rtl';
          const steps = vertical ? { ArrowDown: 1, ArrowUp: -1 } : { ArrowRight: rtl ? -1 : 1, ArrowLeft: rtl ? 1 : -1 };
          let nextIdx = -1;
          if (ev.key in steps) {
            nextIdx = (idx + steps[ev.key] + items.length) % items.length;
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

      bar.addEventListener('click', (ev) => {
        const btn = ev.target instanceof Element ? ev.target.closest('button.rf-w95-tb-btn') : null;
        if (!(btn instanceof HTMLButtonElement)) return;
        if (btn.getAttribute('aria-disabled') === 'true') return;
        const cardId = bar.getAttribute('aria-controls') || '';
        const card = cardId ? document.getElementById(cardId) : bar.closest('.rf-w95-card');
        const act = btn.dataset.w95Action || '';
        if (act === 'spotlight' && card instanceof HTMLElement) {
          const on = card.classList.toggle('is-w95-spotlight');
          btn.setAttribute('aria-pressed', String(on));
        } else if (act === 'reset-sort' && card instanceof HTMLElement) {
          const tbl = card.querySelector('table.rf-w95-sortable-table');
          if (tbl instanceof HTMLTableElement && tbl.tBodies[0] && tbl.tHead?.rows[0]) {
            const orig = w95InitialRowOrders.get(tbl);
            if (orig) w95ReorderRows(tbl.tBodies[0], orig);
            const headers = [...tbl.tHead.rows[0].cells];
            headers.forEach((h, idx) => {
              if (idx === 0) h.setAttribute('aria-sort', 'ascending');
              else h.removeAttribute('aria-sort');
            });
            const stId = tbl.dataset.statusId || '';
            const stEl = stId ? document.getElementById(stId) : null;
            if (stEl) stEl.textContent = 'Table order reset';
          }
        }
      });
    }

    // 2. `tabs`: focusgroup="tablist nomemory" + selection-follows-focus + hidden="until-found" + beforematch
    for (const tabset of scope.querySelectorAll('.rf-w95-tabs')) {
      if (!(tabset instanceof HTMLElement) || w95BoundTabsets.has(tabset)) continue;
      w95BoundTabsets.add(tabset);
      const tablist = tabset.querySelector('.rf-w95-tablist');
      const tabs = tablist ? [...tablist.querySelectorAll(':scope > button')] : [];
      const panels = [...tabset.querySelectorAll(':scope > .rf-w95-panel-stack > [role="tabpanel"]')];
      if (!tablist || tabs.length === 0 || panels.length !== tabs.length) continue;

      if (!w95SupportsFocusGroup) {
        tablist.setAttribute('role', 'tablist');
        tabs.forEach((tab) => {
          tab.setAttribute('role', 'tab');
          tab.tabIndex = tab.getAttribute('aria-selected') === 'true' ? 0 : -1;
        });
      }

      const selectTab = (selectedTab, moveFocus = false) => {
        tabs.forEach((tab, idx) => {
          const isSel = tab === selectedTab;
          tab.setAttribute('aria-selected', String(isSel));
          tab.toggleAttribute('focusgroupstart', isSel);
          if (!w95SupportsFocusGroup) {
            tab.tabIndex = isSel ? 0 : -1;
          }
          const panel = panels[idx];
          if (panel) {
            if (isSel) {
              panel.removeAttribute('hidden');
              if (!panel.querySelector('button, a[href], input, select, textarea, [tabindex="0"]')) {
                panel.setAttribute('tabindex', '0');
              } else {
                panel.removeAttribute('tabindex');
              }
            } else {
              panel.removeAttribute('tabindex');
              panel.setAttribute('hidden', 'until-found');
            }
          }
        });
        try {
          selectedTab.scrollIntoView({ block: 'nearest', inline: 'nearest', container: 'nearest' });
        } catch {
          selectedTab.scrollIntoView({ block: 'nearest', inline: 'nearest' });
        }
        if (moveFocus) selectedTab.focus();
      };

      tabs.forEach((tab, idx) => {
        tab.addEventListener('click', () => selectTab(tab, false));
        tab.addEventListener('focus', () => {
          if (tab.getAttribute('aria-selected') !== 'true') {
            selectTab(tab, false);
          }
        });
        const panel = panels[idx];
        if (panel) {
          panel.addEventListener('beforematch', () => selectTab(tab, false));
        }
      });

      if (!w95SupportsFocusGroup) {
        tablist.addEventListener('keydown', (ev) => {
          const curIdx = tabs.indexOf(document.activeElement);
          if (curIdx < 0) return;
          const rtl = getComputedStyle(tablist).direction === 'rtl';
          let nextIdx = -1;
          if (ev.key === 'ArrowRight') nextIdx = (curIdx + (rtl ? -1 : 1) + tabs.length) % tabs.length;
          else if (ev.key === 'ArrowLeft') nextIdx = (curIdx + (rtl ? 1 : -1) + tabs.length) % tabs.length;
          else if (ev.key === 'Home') nextIdx = 0;
          else if (ev.key === 'End') nextIdx = tabs.length - 1;
          if (nextIdx >= 0) {
            ev.preventDefault();
            selectTab(tabs[nextIdx], true);
          }
        });
      }

      if (!w95SupportsScrollTimeline && typeof IntersectionObserver === 'function' && tabs.length >= 2) {
        const first = tabs[0];
        const last = tabs[tabs.length - 1];
        const obs = new IntersectionObserver(
          (entries) => {
            for (const { target, intersectionRatio } of entries) {
              tablist.classList.toggle(target === first ? 'more-start' : 'more-end', intersectionRatio < 1);
            }
          },
          { root: tablist, threshold: 1, rootMargin: '1px' }
        );
        obs.observe(first);
        obs.observe(last);
      }
    }

    // 3. `sortable-table`: table-scoped command="--sort" listener
    for (const tbl of scope.querySelectorAll('table.rf-w95-sortable-table')) {
      if (!(tbl instanceof HTMLTableElement) || w95BoundTables.has(tbl)) continue;
      w95BoundTables.add(tbl);
      if (tbl.tBodies[0]) {
        w95InitialRowOrders.set(tbl, [...tbl.tBodies[0].rows]);
      }
      tbl.addEventListener('command', (event) => {
        if (event.command === '--sort' && event.source instanceof HTMLElement) {
          w95SortTableByButton(tbl, event.source);
        }
      });
    }
  };

  // ==========================================================================
  // Wave 96 (605..608 & SQLite Schema v100 Milestone!):
  //   1. `accordion`: --w96-toggle-all command + capture toggle sync for aria-expanded
  //   2. `menu`: command="toggle-popover" + nested focusgroup="menu nomemory" + toggle sync
  //   3. `switch`: <input type="checkbox" switch> .checked change listener + role="switch" fallback
  //   4. `defer-rendering-heavy-content`: offscreen content-visibility: auto keyboard reachability
  // ==========================================================================
  const w96BoundMenus = new WeakSet();
  const w96BoundSwitches = new WeakSet();
  const w96EnterOnOpen = new WeakSet();
  const w96SupportsFocusGroup = typeof HTMLElement !== 'undefined' && 'focusGroup' in HTMLElement.prototype;
  const w96SupportsNativeSwitch = typeof HTMLInputElement !== 'undefined' && 'switch' in HTMLInputElement.prototype;
  const w96SupportsCommandFor = typeof HTMLButtonElement !== 'undefined' && 'commandForElement' in HTMLButtonElement.prototype;
  const w96SupportsPositionArea = typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && CSS.supports('position-area', 'block-end');
  let w96GlobalListenersBound = false;

  const w96SyncAccordionButton = (acc) => {
    if (!(acc instanceof HTMLElement)) return;
    const btn = acc.querySelector(':scope > button[command="--w96-toggle-all"]');
    if (!btn) return;
    const items = [...acc.querySelectorAll(':scope > details.rf-w96-details')];
    const allOpen = items.length > 0 && items.every((d) => d.open);
    btn.setAttribute('aria-expanded', String(allOpen));
  };

  const initWave96Enhancements = (root = document) => {
    const scope = root && typeof root.querySelectorAll === 'function' ? root : document;

    if (!w96GlobalListenersBound) {
      w96GlobalListenersBound = true;
      document.addEventListener(
        'command',
        (event) => {
          if (event.command !== '--w96-toggle-all' || !(event.target instanceof HTMLElement)) return;
          const expand = event.source instanceof HTMLElement ? event.source.getAttribute('aria-expanded') !== 'true' : true;
          for (const d of event.target.querySelectorAll(':scope > details.rf-w96-details')) {
            if (d instanceof HTMLDetailsElement) d.open = expand;
          }
          w96SyncAccordionButton(event.target);
        },
        { capture: true }
      );
      document.addEventListener(
        'toggle',
        (event) => {
          const target = event.target;
          if (target instanceof HTMLDetailsElement && target.classList.contains('rf-w96-details')) {
            const acc = target.parentElement;
            if (acc && acc.classList.contains('rf-w96-accordion')) {
              w96SyncAccordionButton(acc);
            }
          }
        },
        { capture: true }
      );
      document.addEventListener('focusin', (event) => {
        const t = event.target instanceof Node ? event.target : null;
        for (const openPop of document.querySelectorAll('.rf-w96-menu-popover:popover-open')) {
          if (!(openPop instanceof HTMLElement)) continue;
          const trig = openPop.previousElementSibling;
          if (t && (openPop.contains(t) || (trig && trig.contains(t)))) continue;
          try {
            openPop.hidePopover();
          } catch {}
        }
      });
    }

    for (const acc of scope.querySelectorAll('.rf-w96-accordion')) {
      w96SyncAccordionButton(acc);
    }

    // `switch`: read .checked on change + progressive fallback when native switch attribute is absent
    for (const sw of scope.querySelectorAll('input.rf-w96-switch[type="checkbox"][switch]')) {
      if (!(sw instanceof HTMLInputElement) || w96BoundSwitches.has(sw)) continue;
      w96BoundSwitches.add(sw);
      if (!w96SupportsNativeSwitch) {
        sw.setAttribute('role', 'switch');
        sw.classList.add('rf-w96-switch-poly');
      }
      sw.addEventListener('change', () => {
        const card = sw.closest('.rf-w96-card');
        if (card instanceof HTMLElement) {
          card.classList.toggle('is-w96-spotlight', Boolean(sw.checked));
        }
      });
    }

    // `menu`: trigger + immediately adjacent popover="auto" + nested focusgroup="menu nomemory"
    for (const menuPop of scope.querySelectorAll('.rf-w96-menu-popover')) {
      if (!(menuPop instanceof HTMLElement) || w96BoundMenus.has(menuPop)) continue;
      w96BoundMenus.add(menuPop);
      const trigger = menuPop.previousElementSibling;
      const group = menuPop.querySelector(':scope > .rf-w96-menu-group[focusgroup~="menu"]');
      if (!(trigger instanceof HTMLButtonElement) || !(group instanceof HTMLElement)) continue;

      const getItems = () =>
        [...group.querySelectorAll(':scope > button')].filter(
          (b) => !b.disabled && b.getAttribute('aria-disabled') !== 'true'
        );

      if (!w96SupportsFocusGroup) {
        group.setAttribute('role', 'menu');
        for (const item of group.querySelectorAll(':scope > button:not([role])')) {
          item.setAttribute('role', 'menuitem');
        }
        group.addEventListener(
          'keydown',
          (ev) => {
            if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(ev.key)) return;
            const items = getItems();
            const cur = items.indexOf(document.activeElement);
            if (cur < 0 || items.length === 0) return;
            const next =
              ev.key === 'Home'
                ? 0
                : ev.key === 'End'
                  ? items.length - 1
                  : (cur + (ev.key === 'ArrowUp' ? -1 : 1) + items.length) % items.length;
            ev.preventDefault();
            ev.stopImmediatePropagation();
            items[next].focus({ preventScroll: true });
          },
          true
        );
      }

      if (!w96SupportsCommandFor) {
        trigger.addEventListener('click', () => {
          try {
            menuPop.togglePopover();
          } catch {}
        });
      }

      trigger.addEventListener('keydown', (ev) => {
        if (ev.key === 'Enter' || ev.key === ' ') {
          w96EnterOnOpen.add(menuPop);
        } else if (ev.key === 'ArrowDown') {
          ev.preventDefault();
          if (menuPop.matches(':popover-open')) {
            getItems()[0]?.focus({ preventScroll: true });
          } else {
            w96EnterOnOpen.add(menuPop);
            trigger.click();
          }
        }
      });

      menuPop.addEventListener('toggle', (ev) => {
        const isOpen = ev.newState === 'open';
        trigger.setAttribute('aria-expanded', String(isOpen));
        if (isOpen) {
          if (!w96SupportsPositionArea) {
            const tr = trigger.getBoundingClientRect();
            const mr = menuPop.getBoundingClientRect();
            const below = tr.bottom + mr.height + 6 <= window.innerHeight;
            menuPop.style.top = `${Math.max(4, below ? tr.bottom + 4 : tr.top - mr.height - 4)}px`;
            menuPop.style.left = `${Math.max(4, Math.min(tr.right - mr.width, window.innerWidth - mr.width - 4))}px`;
          }
          if (w96EnterOnOpen.has(menuPop)) {
            w96EnterOnOpen.delete(menuPop);
            getItems()[0]?.focus({ preventScroll: true });
          }
        } else {
          w96EnterOnOpen.delete(menuPop);
        }
      });

      group.addEventListener('keydown', (ev) => {
        if (ev.key === 'Escape') {
          ev.preventDefault();
          ev.stopPropagation();
          trigger.focus({ preventScroll: true });
          try {
            menuPop.hidePopover();
          } catch {}
        } else if (ev.key === 'Tab') {
          try {
            menuPop.hidePopover();
          } catch {}
        } else if (ev.key === ' ') {
          const btn = ev.target instanceof HTMLButtonElement ? ev.target : null;
          if (btn && btn.getAttribute('role') === 'menuitemcheckbox') {
            ev.preventDefault();
            const nextChecked = btn.getAttribute('aria-checked') !== 'true';
            btn.setAttribute('aria-checked', String(nextChecked));
            const card = menuPop.closest('.rf-w96-card');
            if (card instanceof HTMLElement && btn.dataset.w96MenuCmd === 'compact') {
              card.classList.toggle('is-w96-compact', nextChecked);
            }
          }
        }
      });

      group.addEventListener('pointermove', (ev) => {
        const item = ev.target instanceof Element ? ev.target.closest('button') : null;
        if (item instanceof HTMLButtonElement && group.contains(item) && document.activeElement !== item) {
          item.focus({ preventScroll: true });
        }
      });

      group.addEventListener('click', (ev) => {
        const btn = ev.target instanceof Element ? ev.target.closest('button') : null;
        if (!(btn instanceof HTMLButtonElement) || !group.contains(btn)) return;
        const card = menuPop.closest('.rf-w96-card');
        const cmd = btn.dataset.w96MenuCmd || '';
        if (btn.getAttribute('role') === 'menuitemcheckbox') {
          const nextChecked = btn.getAttribute('aria-checked') !== 'true';
          btn.setAttribute('aria-checked', String(nextChecked));
          if (card instanceof HTMLElement && cmd === 'compact') {
            card.classList.toggle('is-w96-compact', nextChecked);
          }
        } else if (cmd === 'expand-proofs' && card instanceof HTMLElement) {
          for (const d of card.querySelectorAll('details.rf-w96-details')) {
            if (d instanceof HTMLDetailsElement) d.open = true;
          }
          const acc = card.querySelector('.rf-w96-accordion');
          if (acc instanceof HTMLElement) w96SyncAccordionButton(acc);
        }
        try {
          menuPop.hidePopover();
        } catch {}
        trigger.focus({ preventScroll: true });
      });
    }
  };

  // ==========================================================================
  // Wave 97 (609..612 & SQLite Schema v101):
  //   1. `accordion`: --w97-toggle-all command + capture toggle sync for aria-expanded
  //   2. `menu`: command="toggle-popover" + nested focusgroup="menu nomemory" + toggle sync
  //   3. `switch`: <input type="checkbox" switch> .checked change listener + role="switch" fallback
  //   4. `defer-rendering-heavy-content`: offscreen content-visibility: auto keyboard reachability
  // ==========================================================================
  const w97BoundMenus = new WeakSet();
  const w97BoundSwitches = new WeakSet();
  const w97BoundToggleBtns = new WeakSet();
  const w97EnterOnOpen = new WeakSet();
  let w97GlobalListenersBound = false;

  const w97SyncAccordionButton = (acc) => {
    if (!(acc instanceof HTMLElement)) return;
    const btn = acc.querySelector(':scope > button[command="--w97-toggle-all"]');
    if (!btn) return;
    const items = [...acc.querySelectorAll(':scope > details.rf-w97-details')];
    const allOpen = items.length > 0 && items.every((d) => d.open);
    btn.setAttribute('aria-expanded', String(allOpen));
  };

  const initWave97Enhancements = (root = document) => {
    const scope = root && typeof root.querySelectorAll === 'function' ? root : document;

    if (!w97GlobalListenersBound) {
      w97GlobalListenersBound = true;
      document.addEventListener(
        'command',
        (event) => {
          if (event.command !== '--w97-toggle-all' || !(event.target instanceof HTMLElement)) return;
          const expand = event.source instanceof HTMLElement ? event.source.getAttribute('aria-expanded') !== 'true' : true;
          for (const d of event.target.querySelectorAll(':scope > details.rf-w97-details')) {
            if (d instanceof HTMLDetailsElement) d.open = expand;
          }
          w97SyncAccordionButton(event.target);
        },
        { capture: true }
      );
      document.addEventListener(
        'toggle',
        (event) => {
          const target = event.target;
          if (target instanceof HTMLDetailsElement && target.classList.contains('rf-w97-details')) {
            const acc = target.parentElement;
            if (acc && acc.classList.contains('rf-w97-accordion')) {
              w97SyncAccordionButton(acc);
            }
          }
        },
        { capture: true }
      );
      document.addEventListener('focusin', (event) => {
        const t = event.target instanceof Node ? event.target : null;
        for (const openPop of document.querySelectorAll('.rf-w97-menu-popover:popover-open')) {
          if (!(openPop instanceof HTMLElement)) continue;
          const trig = openPop.previousElementSibling;
          if (t && (openPop.contains(t) || (trig && trig.contains(t)))) continue;
          try {
            openPop.hidePopover();
          } catch {}
        }
      });
    }

    for (const acc of scope.querySelectorAll('.rf-w97-accordion')) {
      w97SyncAccordionButton(acc);
      if (!w96SupportsCommandFor) {
        const btn = acc.querySelector(':scope > button[command="--w97-toggle-all"]');
        if (btn instanceof HTMLButtonElement && !w97BoundToggleBtns.has(btn)) {
          w97BoundToggleBtns.add(btn);
          btn.addEventListener('click', () => {
            const expand = btn.getAttribute('aria-expanded') !== 'true';
            for (const d of acc.querySelectorAll(':scope > details.rf-w97-details')) {
              if (d instanceof HTMLDetailsElement) d.open = expand;
            }
            w97SyncAccordionButton(acc);
          });
        }
      }
    }

    for (const sw of scope.querySelectorAll('input.rf-w97-switch[type="checkbox"][switch]')) {
      if (!(sw instanceof HTMLInputElement) || w97BoundSwitches.has(sw)) continue;
      w97BoundSwitches.add(sw);
      if (!w96SupportsNativeSwitch) {
        sw.setAttribute('role', 'switch');
        sw.classList.add('rf-w97-switch-poly');
      }
      sw.addEventListener('change', () => {
        const card = sw.closest('.rf-w97-card');
        if (card instanceof HTMLElement) {
          card.classList.toggle('is-w97-spotlight', Boolean(sw.checked));
        }
      });
    }

    for (const menuPop of scope.querySelectorAll('.rf-w97-menu-popover')) {
      if (!(menuPop instanceof HTMLElement) || w97BoundMenus.has(menuPop)) continue;
      w97BoundMenus.add(menuPop);
      const trigger = menuPop.previousElementSibling;
      const group = menuPop.querySelector(':scope > .rf-w97-menu-group[focusgroup~="menu"]');
      if (!(trigger instanceof HTMLButtonElement) || !(group instanceof HTMLElement)) continue;

      const getItems = () =>
        [...group.querySelectorAll(':scope > button')].filter(
          (b) => !b.disabled && b.getAttribute('aria-disabled') !== 'true'
        );

      if (!w96SupportsFocusGroup) {
        group.setAttribute('role', 'menu');
        for (const item of group.querySelectorAll(':scope > button:not([role])')) {
          item.setAttribute('role', 'menuitem');
        }
        group.addEventListener(
          'keydown',
          (ev) => {
            if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(ev.key)) return;
            const items = getItems();
            const cur = items.indexOf(document.activeElement);
            if (cur < 0 || items.length === 0) return;
            const next =
              ev.key === 'Home'
                ? 0
                : ev.key === 'End'
                  ? items.length - 1
                  : (cur + (ev.key === 'ArrowUp' ? -1 : 1) + items.length) % items.length;
            ev.preventDefault();
            ev.stopImmediatePropagation();
            items[next].focus({ preventScroll: true });
          },
          true
        );
      }

      if (!w96SupportsCommandFor) {
        trigger.addEventListener('click', () => {
          try {
            menuPop.togglePopover();
          } catch {}
        });
      }

      trigger.addEventListener('keydown', (ev) => {
        if (ev.key === 'Enter' || ev.key === ' ') {
          w97EnterOnOpen.add(menuPop);
        } else if (ev.key === 'ArrowDown') {
          ev.preventDefault();
          if (menuPop.matches(':popover-open')) {
            getItems()[0]?.focus({ preventScroll: true });
          } else {
            w97EnterOnOpen.add(menuPop);
            trigger.click();
          }
        }
      });

      menuPop.addEventListener('toggle', (ev) => {
        const isOpen = ev.newState === 'open';
        trigger.setAttribute('aria-expanded', String(isOpen));
        if (isOpen) {
          if (!w96SupportsPositionArea) {
            const tr = trigger.getBoundingClientRect();
            const mr = menuPop.getBoundingClientRect();
            const below = tr.bottom + mr.height + 6 <= window.innerHeight;
            menuPop.style.top = `${Math.max(4, below ? tr.bottom + 4 : tr.top - mr.height - 4)}px`;
            menuPop.style.left = `${Math.max(4, Math.min(tr.right - mr.width, window.innerWidth - mr.width - 4))}px`;
          }
          if (w97EnterOnOpen.has(menuPop)) {
            w97EnterOnOpen.delete(menuPop);
            getItems()[0]?.focus({ preventScroll: true });
          }
        } else {
          w97EnterOnOpen.delete(menuPop);
        }
      });

      group.addEventListener('keydown', (ev) => {
        if (ev.key === 'Escape') {
          ev.preventDefault();
          ev.stopPropagation();
          trigger.focus({ preventScroll: true });
          try {
            menuPop.hidePopover();
          } catch {}
        } else if (ev.key === 'Tab') {
          try {
            menuPop.hidePopover();
          } catch {}
        } else if (ev.key === ' ') {
          const btn = ev.target instanceof HTMLButtonElement ? ev.target : null;
          if (btn && btn.getAttribute('role') === 'menuitemcheckbox') {
            ev.preventDefault();
            const nextChecked = btn.getAttribute('aria-checked') !== 'true';
            btn.setAttribute('aria-checked', String(nextChecked));
            const card = menuPop.closest('.rf-w97-card');
            if (card instanceof HTMLElement && btn.dataset.w97MenuCmd === 'compact') {
              card.classList.toggle('is-w97-compact', nextChecked);
            }
          }
        }
      });

      group.addEventListener('pointermove', (ev) => {
        const item = ev.target instanceof Element ? ev.target.closest('button') : null;
        if (item instanceof HTMLButtonElement && group.contains(item) && document.activeElement !== item) {
          item.focus({ preventScroll: true });
        }
      });

      group.addEventListener('click', (ev) => {
        const btn = ev.target instanceof Element ? ev.target.closest('button') : null;
        if (!(btn instanceof HTMLButtonElement) || !group.contains(btn)) return;
        const card = menuPop.closest('.rf-w97-card');
        const cmd = btn.dataset.w97MenuCmd || '';
        if (btn.getAttribute('role') === 'menuitemcheckbox') {
          const nextChecked = btn.getAttribute('aria-checked') !== 'true';
          btn.setAttribute('aria-checked', String(nextChecked));
          if (card instanceof HTMLElement && cmd === 'compact') {
            card.classList.toggle('is-w97-compact', nextChecked);
          }
        } else if (cmd === 'expand-proofs' && card instanceof HTMLElement) {
          for (const d of card.querySelectorAll('details.rf-w97-details')) {
            if (d instanceof HTMLDetailsElement) d.open = true;
          }
          const acc = card.querySelector('.rf-w97-accordion');
          if (acc instanceof HTMLElement) w97SyncAccordionButton(acc);
        }
        try {
          menuPop.hidePopover();
        } catch {}
        trigger.focus({ preventScroll: true });
      });
    }
  };

  // =========================================================================
  // WAVE 98: `copy-button` + `light-dismiss-a-dialog` + `sortable-table` +
  //   `interest-triggered-tooltips`
  // =========================================================================
  const w98CopyTimers = new WeakMap();
  let w98LastCopyMessage = '';
  let w98GlobalListenersBound = false;
  const w98BoundTables = new WeakSet();
  const w98BoundDialogs = new WeakSet();
  const w98BoundOpenBtns = new WeakSet();
  const w98OwnedToggletips = new WeakSet();
  const w98Collator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });

  const w98ReportCopy = (button, ok) => {
    if (!(button instanceof HTMLButtonElement)) return;
    const tip = button.nextElementSibling;
    clearTimeout(w98CopyTimers.get(button));
    button.removeAttribute('data-copied');
    button.removeAttribute('data-failed');
    let message = ok ? 'Copied' : 'Copy failed';
    if (message === w98LastCopyMessage) {
      message += '\u00A0';
    }
    w98LastCopyMessage = message;
    if (tip instanceof HTMLElement) tip.textContent = '';
    void button.offsetWidth;
    button.setAttribute(ok ? 'data-copied' : 'data-failed', '');
    requestAnimationFrame(() => {
      if (tip instanceof HTMLElement) tip.textContent = message;
    });
    w98CopyTimers.set(
      button,
      setTimeout(() => {
        button.removeAttribute('data-copied');
        button.removeAttribute('data-failed');
        if (tip instanceof HTMLElement) tip.textContent = '';
      }, 2000)
    );
  };

  const w98LegacyCopy = (text) => {
    const previousFocus = document.activeElement;
    const field = Object.assign(document.createElement('textarea'), { value: text });
    field.setAttribute('readonly', '');
    field.style.cssText = 'position:fixed;inset-block-start:0;opacity:0';
    document.body.append(field);
    field.select();
    try {
      return document.execCommand('copy');
    } finally {
      field.remove();
      if (previousFocus instanceof HTMLElement) {
        previousFocus.focus({ preventScroll: true });
      }
    }
  };

  const w98CopyFromTarget = async (button, target) => {
    if (!(button instanceof HTMLButtonElement) || !(target instanceof HTMLElement)) return;
    const text = target.matches('input, textarea') ? target.value : (target.innerText || target.textContent || '').trim();
    if (!text) return;
    try {
      if (!navigator.clipboard?.writeText) throw new Error('clipboard unavailable');
      await navigator.clipboard.writeText(text);
      w98ReportCopy(button, true);
    } catch {
      const ok = w98LegacyCopy(text);
      w98ReportCopy(button, Boolean(ok));
    }
  };

  const w98SortTableByButton = (table, button) => {
    if (!(table instanceof HTMLTableElement) || !(button instanceof HTMLElement)) return;
    const th = button.closest('th');
    const headRow = table.tHead && table.tHead.rows[0];
    const tbody = table.tBodies && table.tBodies[0];
    if (!th || !headRow || !tbody) return;

    const direction = th.getAttribute('aria-sort') === 'ascending' ? 'descending' : 'ascending';
    for (const header of headRow.cells) {
      header.removeAttribute('aria-sort');
    }
    th.setAttribute('aria-sort', direction);

    const colIdx = th.cellIndex;
    const colType = th.dataset.type === 'number' ? 'number' : 'text';
    const factor = direction === 'ascending' ? 1 : -1;

    const keyed = [...tbody.rows].map((row) => {
      const cell = row.cells[colIdx];
      const raw = cell ? (cell.dataset.value ?? (cell.textContent || '').trim()) : '';
      return {
        row,
        val: colType === 'number' ? Number(raw) || 0 : raw,
      };
    });
    keyed.sort((a, b) =>
      factor * (colType === 'number' ? a.val - b.val : w98Collator.compare(String(a.val), String(b.val)))
    );

    const hasMoveBefore = typeof Element !== 'undefined' && 'moveBefore' in Element.prototype && typeof tbody.moveBefore === 'function';
    for (const item of keyed) {
      if (hasMoveBefore) {
        tbody.moveBefore(item.row, null);
      } else {
        tbody.appendChild(item.row);
      }
    }

    const statusId = table.getAttribute('data-status-id') || '';
    const statusEl = statusId ? document.getElementById(statusId) : null;
    if (statusEl) {
      statusEl.textContent = `Sorted by ${(button.textContent || '').trim()}, ${direction}, ${keyed.length} rows`;
    }
  };

  const initWave98Enhancements = (root = document) => {
    const scope = root instanceof Document || root instanceof Element ? root : document;

    if (!w98GlobalListenersBound) {
      w98GlobalListenersBound = true;

      // 1. copy-button: single path (capture `command` when supported, else `click` fallback)
      if ('CommandEvent' in window) {
        document.addEventListener(
          'command',
          (ev) => {
            if (ev.command === '--w98-copy' && ev.source instanceof HTMLButtonElement && ev.target instanceof HTMLElement) {
              void w98CopyFromTarget(ev.source, ev.target);
            }
          },
          true
        );
      } else {
        document.addEventListener('click', (ev) => {
          if (ev.defaultPrevented) return;
          const btn = ev.target instanceof Element ? ev.target.closest('button[command="--w98-copy"]') : null;
          if (!(btn instanceof HTMLButtonElement)) return;
          const targetId = btn.getAttribute('commandfor') || '';
          const target = targetId ? document.getElementById(targetId) : null;
          if (target) void w98CopyFromTarget(btn, target);
        });
      }

      // 2. interest-triggered-tooltips: where `popover="hint"` is unsupported (defaults to "manual"),
      // switch toggletips to `popover="auto"` in capturing `beforetoggle` before the browser reads type.
      const hintProbe = document.createElement('div');
      hintProbe.popover = 'hint';
      if (hintProbe.popover !== 'hint') {
        document.addEventListener(
          'beforetoggle',
          (ev) => {
            const target = ev.target;
            if (!(target instanceof HTMLElement) || !target.id) return;
            const isToggletip =
              target.getAttribute('popover') === 'hint' &&
              document.querySelector(`[popovertarget="${CSS.escape(target.id)}"]`);
            if (ev.newState === 'open' && isToggletip) {
              target.popover = 'auto';
            }
          },
          true
        );
      }

      // Sync `aria-expanded` on owned toggletip triggers from capturing `toggle` listener
      document.addEventListener(
        'toggle',
        (ev) => {
          const target = ev.target;
          if (!(target instanceof HTMLElement) || !target.id || !target.classList.contains('rf-w98-hint')) return;
          let open = ev.newState === 'open';
          if (typeof ev.newState !== 'string') {
            try {
              open = target.matches(':popover-open');
            } catch {}
          }
          for (const trig of document.querySelectorAll(`[interestfor="${CSS.escape(target.id)}"]`)) {
            if (w98OwnedToggletips.has(trig)) {
              trig.setAttribute('aria-expanded', String(open));
            }
          }
        },
        true
      );
    }

    // Upfront ARIA wiring for Wave 98 `[interestfor]` toggletips (before any user interaction)
    for (const trig of scope.querySelectorAll('button.rf-w98-toggletip-btn[interestfor]')) {
      if (!(trig instanceof HTMLButtonElement)) continue;
      const hintId = trig.getAttribute('interestfor') || '';
      const hint = hintId ? document.getElementById(hintId) : null;
      if (!(hint instanceof HTMLElement)) continue;
      if (!hint.hasAttribute('role')) {
        hint.setAttribute('role', 'tooltip');
      }
      const opensOnActivate = trig.getAttribute('popovertarget') === hintId || trig.getAttribute('commandfor') === hintId;
      if (opensOnActivate && !trig.hasAttribute('aria-expanded')) {
        let isOpen = false;
        try {
          isOpen = hint.matches(':popover-open');
        } catch {}
        trig.setAttribute('aria-expanded', String(isOpen));
        w98OwnedToggletips.add(trig);
      } else if (!opensOnActivate && !trig.hasAttribute('aria-describedby')) {
        trig.setAttribute('aria-describedby', hintId);
      }
    }

    // 3. light-dismiss-a-dialog: open via showModal() + mandatory `!('closedBy' in HTMLDialogElement.prototype)` fallback
    for (const btn of scope.querySelectorAll('button.rf-w98-dialog-btn[data-w98-open-dialog]')) {
      if (!(btn instanceof HTMLButtonElement) || w98BoundOpenBtns.has(btn)) continue;
      w98BoundOpenBtns.add(btn);
      btn.addEventListener('click', () => {
        const id = btn.getAttribute('data-w98-open-dialog') || '';
        const dlg = id ? document.getElementById(id) : null;
        if (dlg instanceof HTMLDialogElement && !dlg.open) {
          dlg.showModal();
        }
      });
    }

    if (typeof HTMLDialogElement !== 'undefined' && !('closedBy' in HTMLDialogElement.prototype)) {
      for (const dlg of scope.querySelectorAll('dialog.rf-w98-dialog')) {
        if (!(dlg instanceof HTMLDialogElement) || w98BoundDialogs.has(dlg)) continue;
        w98BoundDialogs.add(dlg);
        dlg.addEventListener('click', (ev) => {
          if (ev.target !== dlg) return;
          const rect = dlg.getBoundingClientRect();
          const isDialogContent =
            rect.top <= ev.clientY &&
            ev.clientY <= rect.top + rect.height &&
            rect.left <= ev.clientX &&
            ev.clientX <= rect.left + rect.width;
          if (!isDialogContent) {
            dlg.close();
          }
        });
      }
    }

    // 4. sortable-table: single `command` listener on table, with `!('commandForElement' in HTMLButtonElement.prototype)` fallback
    const supportsInvokerTarget = typeof HTMLButtonElement !== 'undefined' && 'commandForElement' in HTMLButtonElement.prototype;
    for (const table of scope.querySelectorAll('table.rf-w98-sortable-table')) {
      if (!(table instanceof HTMLTableElement) || w98BoundTables.has(table)) continue;
      w98BoundTables.add(table);
      if (supportsInvokerTarget) {
        table.addEventListener('command', (ev) => {
          if (ev.command === '--w98-sort') {
            w98SortTableByButton(table, ev.source);
          }
        });
      } else if (table.tHead) {
        for (const btn of table.tHead.querySelectorAll('button[command="--w98-sort"]')) {
          btn.addEventListener('click', () => w98SortTableByButton(table, btn));
        }
      }
    }
  };

  // Initial hydration + SDSPA progressive navigation lifecycle hooks
  hydrateFormsAndDialogs(document);
  initInterestTooltips(document);
  syncToggleAllButtons(document);
  initProgressRings(document);
  initRangeSliders(document);
  initCompositeToolbars(document);
  initTabInterfaces(document);
  initDeclarativeDialogs(document);
  initPopupMenus(document);
  initScrollRevealLabels(document);
  initWave27Enhancements(document);
  initSiblingSpectrums(document);
  initWave53TopLayers(document);
  initWave54Enhancements(document);
  initWave55Enhancements(document);
  initWave56Enhancements(document);
  initWave57Enhancements(document);
  initWave58Enhancements(document);
  initWave59Enhancements(document);
  initWave61Enhancements(document);
  initWave63Enhancements(document);
  initWave64Enhancements(document);
  initWave65Enhancements(document);
  initWave66Enhancements(document);
  initWave67Enhancements(document);
  initWave68Enhancements(document);
  initWave69Enhancements(document);
  initWave70Enhancements(document);
  initWave71Enhancements(document);
  initWave72Enhancements(document);
  initWave73Enhancements(document);
  initWave74Enhancements(document);
  initWave75Enhancements(document);
  initWave76Enhancements(document);
  initWave77Enhancements(document);
  initWave78Enhancements(document);
  initWave79Enhancements(document);
  initWave80Enhancements(document);
  initWave81Enhancements(document);
  initWave86Enhancements(document);
  initWave87Enhancements(document);
  initWave88Enhancements(document);
  initWave89Enhancements(document);
  initWave90Enhancements(document);
  initWave91Enhancements(document);
  initWave92Enhancements(document);
  initWave93Enhancements(document);
  initWave94Enhancements(document);
  initWave95Enhancements(document);
  initWave96Enhancements(document);
  initWave97Enhancements(document);
  initWave98Enhancements(document);
  syncDrawerAccessibility();
  syncCollapseButtons();
  syncContextAndSSE();
  void hydratePasskeySurfaces();

  let lastSDSPAMethod = 'GET';
  let lastSDSPAUrl = '';

  document.addEventListener('sdspa:navigate', (ev) => {
    lastSDSPAMethod = String(ev.detail?.method || 'GET').toUpperCase();
    lastSDSPAUrl = String(ev.detail?.url || '');
  });

  // Guard SDSPA fragment swaps: if a GET response is HTTP >= 500 or missing the main outlet,
  // fall back cleanly to ordinary browser navigation without ever replaying a non-GET mutation.
  document.addEventListener('sdspa:before-swap', (ev) => {
    const status = Number(ev.detail?.status || 200);
    const incDoc = ev.detail?.incomingDoc;
    const hasMainOutlet = Boolean(incDoc?.querySelector?.('[data-sdspa-outlet="main"]'));
    if (status >= 500 || !hasMainOutlet) {
      ev.preventDefault();
      if (lastSDSPAMethod === 'GET') {
        const targetHref = lastSDSPAUrl || ev.detail?.url || '';
        if (targetHref) {
          try {
            const guardKey = 'rf_sdspa_fb_' + targetHref;
            if (window.sessionStorage?.getItem(guardKey) !== '1') {
              window.sessionStorage?.setItem(guardKey, '1');
              setTimeout(() => { try { window.sessionStorage?.removeItem(guardKey); } catch {} }, 4000);
              window.location.assign(targetHref);
            }
          } catch {
            window.location.assign(targetHref);
          }
        }
      }
    }
  });

  document.addEventListener('sdspa:navigated', () => {
    hydrateFormsAndDialogs(document);
    initInterestTooltips(document);
    syncToggleAllButtons(document);
    initProgressRings(document);
    initRangeSliders(document);
    initCompositeToolbars(document);
    initTabInterfaces(document);
    initDeclarativeDialogs(document);
    initPopupMenus(document);
    initScrollRevealLabels(document);
    initWave27Enhancements(document);
    initSiblingSpectrums(document);
    initWave53TopLayers(document);
    initWave54Enhancements(document);
    initWave55Enhancements(document);
    initWave56Enhancements(document);
    initWave57Enhancements(document);
    initWave58Enhancements(document);
    initWave59Enhancements(document);
    initWave61Enhancements(document);
    initWave63Enhancements(document);
    initWave64Enhancements(document);
    initWave65Enhancements(document);
    initWave66Enhancements(document);
    initWave67Enhancements(document);
    initWave68Enhancements(document);
    initWave69Enhancements(document);
    initWave70Enhancements(document);
    initWave71Enhancements(document);
    initWave72Enhancements(document);
    initWave73Enhancements(document);
    initWave74Enhancements(document);
    initWave75Enhancements(document);
    initWave76Enhancements(document);
    initWave77Enhancements(document);
    initWave78Enhancements(document);
    initWave79Enhancements(document);
    initWave80Enhancements(document);
    initWave81Enhancements(document);
    initWave86Enhancements(document);
    initWave87Enhancements(document);
    initWave88Enhancements(document);
    initWave89Enhancements(document);
    initWave90Enhancements(document);
    initWave91Enhancements(document);
    initWave92Enhancements(document);
    initWave93Enhancements(document);
    initWave94Enhancements(document);
    initWave95Enhancements(document);
    initWave96Enhancements(document);
    initWave97Enhancements(document);
    initWave98Enhancements(document);
    syncDrawerAccessibility();
    syncCollapseButtons();
    syncContextAndSSE();
    void hydratePasskeySurfaces();
  });

  window.addEventListener('pageshow', (ev) => {
    if (ev.persisted) {
      syncContextAndSSE();
    }
  });

  window.addEventListener('beforeunload', () => {
    closeActiveStream();
  });

  window.addEventListener('pagehide', () => {
    closeActiveStream();
  });

  document.addEventListener('submit', (ev) => {
    if (ev.defaultPrevented) return;
    const form = ev.target instanceof HTMLFormElement ? ev.target : null;
    if (form && (form.getAttribute('method') || 'get').toLowerCase() === 'post') {
      closeActiveStream();
    }
  });
})();
