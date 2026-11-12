// @ts-check
import { Routes, Operations } from './rawdesk-contracts.gen.js';

/**
 * Progressive-enhancement fallback for Invoker Commands (`commandfor` / `command`)
 * in browsers where `HTMLButtonElement.prototype.commandForElement` is unavailable.
 */
function initInvokerCommandsFallback() {
  if ('commandForElement' in HTMLButtonElement.prototype) {
    return;
  }
  document.addEventListener('click', (event) => {
    const target = event.target instanceof Element ? event.target.closest('button[commandfor][command]') : null;
    if (!(target instanceof HTMLButtonElement)) return;
    const id = target.getAttribute('commandfor');
    const cmd = target.getAttribute('command');
    if (!id || !cmd) return;
    const controlled = document.getElementById(id);
    if (!controlled) return;

    if (controlled instanceof HTMLDialogElement) {
      if (cmd === 'show-modal') {
        controlled.showModal();
      } else if (cmd === 'close') {
        controlled.close();
      }
    } else if (controlled instanceof HTMLElement && controlled.hasAttribute('popover')) {
      if (cmd === 'toggle-popover') {
        controlled.togglePopover();
      } else if (cmd === 'show-popover') {
        controlled.showPopover();
      } else if (cmd === 'hide-popover') {
        controlled.hidePopover();
      }
    }
  });
}

/**
 * Mandatory coordinate-box fallback for `<dialog closedby="any">` in browsers
 * where `HTMLDialogElement.prototype.closedBy` is not yet supported.
 */
function initDialogLightDismissFallback() {
  if ('closedBy' in HTMLDialogElement.prototype) {
    return;
  }
  document.querySelectorAll('dialog[closedby="any"]').forEach((dlg) => {
    if (!(dlg instanceof HTMLDialogElement)) return;
    dlg.addEventListener('click', (event) => {
      if (event.target !== dlg) return;
      const rect = dlg.getBoundingClientRect();
      const inside =
        rect.top <= event.clientY &&
        event.clientY <= rect.top + rect.height &&
        rect.left <= event.clientX &&
        event.clientX <= rect.left + rect.width;
      if (!inside) {
        dlg.close();
      }
    });
  });
}

/**
 * Synchronizes `<meta name="color-scheme">` and `localStorage` from the Workspace Settings modal
 * without ever clearing pinned themes on OS `matchMedia` transitions.
 */
function initColorSchemeSettings() {
  const meta = document.querySelector('meta[name="color-scheme"]');
  if (!(meta instanceof HTMLMetaElement)) return;

  /** @param {string | null} mode */
  const applyScheme = (mode, persist = false) => {
    const normalized = mode === 'light' || mode === 'dark' ? mode : 'system';
    meta.content = normalized === 'system' ? 'light dark' : normalized;
    if (persist) {
      try {
        if (normalized === 'system') {
          localStorage.removeItem('color-scheme');
        } else {
          localStorage.setItem('color-scheme', normalized);
        }
      } catch {
        // Storage blocked; meta override still applies to current document.
      }
    }
    document.querySelectorAll('input[name="theme-preference"]').forEach((radio) => {
      if (radio instanceof HTMLInputElement) {
        radio.checked = radio.value === normalized;
      }
    });
  };

  let initial = 'system';
  try {
    const stored = localStorage.getItem('color-scheme');
    if (stored === 'light' || stored === 'dark') {
      initial = stored;
    }
  } catch {
    initial = 'system';
  }
  applyScheme(initial, false);

  document.querySelectorAll('input[name="theme-preference"]').forEach((radio) => {
    radio.addEventListener('change', (e) => {
      if (e.target instanceof HTMLInputElement && e.target.checked) {
        applyScheme(e.target.value, true);
      }
    });
  });

  window.addEventListener('storage', (e) => {
    if (e.key === 'color-scheme') {
      applyScheme(e.newValue, false);
    }
  });
}

/**
 * Initializes accessible `focusgroup="tablist nomemory"` tabs paired with `hidden="until-found"`
 * panels, `beforematch` find-in-page reveal sync, and scroll-fade / keyboard fallbacks.
 */
function initWorkspaceTabs() {
  const tablist = document.querySelector('[focusgroup~="tablist"]');
  if (!(tablist instanceof HTMLElement)) return;

  const tabs = /** @type {HTMLButtonElement[]} */ (Array.from(tablist.querySelectorAll('button[data-panel]')));
  if (tabs.length === 0) return;

  const supportsBeforeMatch = 'onbeforematch' in HTMLElement.prototype;

  /** @param {HTMLButtonElement} nextTab */
  const selectTab = (nextTab) => {
    const targetId = nextTab.dataset.panel;
    for (const tab of tabs) {
      const isSelected = tab === nextTab;
      tab.setAttribute('aria-selected', isSelected ? 'true' : 'false');
      tab.toggleAttribute('focusgroupstart', isSelected);
      if (!Object.hasOwn(HTMLElement.prototype, 'focusGroup')) {
        tab.tabIndex = isSelected ? 0 : -1;
      }
      const panelId = tab.dataset.panel;
      const panel = panelId ? document.getElementById(panelId) : null;
      if (panel) {
        if (isSelected) {
          panel.removeAttribute('hidden');
          const hasInteractive = panel.querySelector('a[href], button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex="0"]');
          if (!hasInteractive) {
            panel.tabIndex = 0;
          }
        } else if (supportsBeforeMatch) {
          panel.setAttribute('hidden', 'until-found');
          panel.removeAttribute('tabindex');
        } else {
          panel.hidden = true;
          panel.removeAttribute('tabindex');
        }
      }
    }
    nextTab.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    if (targetId) {
      const url = new URL(window.location.href);
      const shortName = targetId.replace(/^panel-/, '');
      url.searchParams.set('tab', shortName);
      window.history.replaceState(null, '', url);
    }
  };

  for (const tab of tabs) {
    // Selection follows focus + click activation
    tab.addEventListener('focus', () => selectTab(tab));
    tab.addEventListener('click', () => selectTab(tab));

    const panelId = tab.dataset.panel;
    const panel = panelId ? document.getElementById(panelId) : null;
    if (panel) {
      panel.addEventListener('beforematch', () => selectTab(tab));
    }
  }

  // Roving tabindex + Arrow/Home/End fallback when native HTML `focusgroup` is absent
  if (!Object.hasOwn(HTMLElement.prototype, 'focusGroup')) {
    tablist.setAttribute('role', 'tablist');
    for (const tab of tabs) {
      tab.setAttribute('role', 'tab');
      tab.tabIndex = tab.getAttribute('aria-selected') === 'true' ? 0 : -1;
    }
    tablist.addEventListener('keydown', (e) => {
      if (!(e instanceof KeyboardEvent)) return;
      const idx = tabs.indexOf(/** @type {HTMLButtonElement} */ (document.activeElement));
      if (idx < 0) return;
      let nextIdx = -1;
      if (e.key === 'ArrowRight') nextIdx = (idx + 1) % tabs.length;
      else if (e.key === 'ArrowLeft') nextIdx = (idx - 1 + tabs.length) % tabs.length;
      else if (e.key === 'Home') nextIdx = 0;
      else if (e.key === 'End') nextIdx = tabs.length - 1;
      if (nextIdx >= 0) {
        e.preventDefault();
        tabs[nextIdx].focus();
      }
    });
  }

  // Edge fade fallback when CSS scroll-driven animations are unsupported
  if (!CSS.supports('animation-timeline: scroll()') && 'IntersectionObserver' in window) {
    const first = tabs[0];
    const last = tabs[tabs.length - 1];
    const io = new IntersectionObserver(
      (entries) => {
        for (const entry of entries) {
          if (entry.target === first) {
            tablist.classList.toggle('can-scroll-start', !entry.isIntersecting);
          }
          if (entry.target === last) {
            tablist.classList.toggle('can-scroll-end', !entry.isIntersecting);
          }
        }
      },
      { root: tablist, threshold: 0.98 }
    );
    io.observe(first);
    io.observe(last);
  }
}

/**
 * Synchronizes `:user-invalid` visual feedback with `aria-invalid`, dynamic `aria-describedby`
 * error linking, and a single debounced polite live region (`#form-error-announcer`).
 */
function initAccessibleFormValidation() {
  const supportsUserInvalid = CSS.supports('selector(:user-invalid)');
  const interactedState = new WeakMap();
  const announcer = document.getElementById('form-error-announcer');
  /** @type {number | undefined} */
  let announceTimer;

  /**
   * @param {HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement} el
   * @param {boolean} shown
   */
  const linkError = (el, shown) => {
    const errId = el.dataset.error;
    if (!errId) return;
    const tokens = new Set((el.getAttribute('aria-describedby') || '').split(/\s+/).filter(Boolean));
    if (shown) {
      tokens.add(errId);
    } else {
      tokens.delete(errId);
    }
    if (tokens.size > 0) {
      el.setAttribute('aria-describedby', Array.from(tokens).join(' '));
    } else {
      el.removeAttribute('aria-describedby');
    }
  };

  /**
   * @param {HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement} el
   * @param {boolean} mayAnnounce
   */
  const syncFieldValidity = (el, mayAnnounce) => {
    const wasInvalid = el.getAttribute('aria-invalid') === 'true';
    let isUserInvalid = false;

    if (supportsUserInvalid) {
      isUserInvalid = el.matches(':user-invalid');
    } else {
      const state = interactedState.get(el);
      const committed = Boolean(state && (state.blurredAfterEdit || state.submitted));
      isUserInvalid = committed && !el.validity.valid;
      el.classList.toggle('user-invalid-fallback', isUserInvalid);
    }

    el.setAttribute('aria-invalid', isUserInvalid ? 'true' : 'false');
    linkError(el, isUserInvalid);

    if (mayAnnounce && isUserInvalid && !wasInvalid && announcer) {
      const errId = el.dataset.error;
      const errNode = errId ? document.getElementById(errId) : null;
      const msg = errNode ? (errNode.textContent || '').trim() : el.validationMessage;
      window.clearTimeout(announceTimer);
      announceTimer = window.setTimeout(() => {
        announcer.textContent = msg;
      }, 500);
    } else if (!isUserInvalid && wasInvalid && announcer) {
      announcer.textContent = '';
    }
  };

  document.querySelectorAll('form').forEach((form) => {
    const fields = form.querySelectorAll('input:not([type="hidden"]), textarea, select');
    fields.forEach((node) => {
      if (!(node instanceof HTMLInputElement || node instanceof HTMLTextAreaElement || node instanceof HTMLSelectElement)) {
        return;
      }
      // Prevent premature Firefox/Safari "invalid entry" on untouched required fields
      if (!node.hasAttribute('aria-invalid')) {
        node.setAttribute('aria-invalid', 'false');
      }
      interactedState.set(node, { dirty: false, blurredAfterEdit: false, submitted: false });

      node.addEventListener('input', () => {
        const st = interactedState.get(node);
        if (st) st.dirty = true;
        syncFieldValidity(node, false);
      });
      node.addEventListener('blur', () => {
        const st = interactedState.get(node);
        if (st && st.dirty) st.blurredAfterEdit = true;
        syncFieldValidity(node, true);
      });
      node.addEventListener('change', () => {
        const st = interactedState.get(node);
        if (st) st.blurredAfterEdit = true;
        syncFieldValidity(node, true);
      });
      node.addEventListener('invalid', () => {
        const st = interactedState.get(node);
        if (st) st.submitted = true;
        syncFieldValidity(node, false);
      });
    });

    form.addEventListener('submit', (e) => {
      if (!form.checkValidity()) {
        e.preventDefault();
        const firstInvalid = form.querySelector(':invalid');
        if (firstInvalid instanceof HTMLElement) {
          firstInvalid.focus();
        }
      }
    });
  });
}

/**
 * Connects to `/events/stream` SSE to reflect background `core.Queue` AI triage results in real time.
 */
function initLiveEventStream() {
  const liveBanner = document.getElementById('live-stream-banner');
  if (!liveBanner || typeof EventSource === 'undefined') return;

  const streamURL = Routes['events.stream']();
  const es = new EventSource(streamURL);

  es.addEventListener('desk', (ev) => {
    if (!(ev instanceof MessageEvent)) return;
    try {
      const payload = JSON.parse(ev.data);
      liveBanner.hidden = false;
      liveBanner.textContent = `Live update (${Operations.TicketAiTriage}): ${payload.code} -> ${payload.status || payload.kind} — ${payload.summary || ''}`;

      if (payload.code) {
        const statusEl = document.querySelector(`[data-ticket-status="${payload.code}"]`);
        if (statusEl && payload.status) {
          statusEl.textContent = payload.status;
          statusEl.className = `pill pill-${payload.status}`;
        }
        const summaryEl = document.querySelector(`[data-ticket-summary="${payload.code}"]`);
        if (summaryEl && payload.summary) {
          summaryEl.textContent = payload.summary;
        }
      }
    } catch {
      // Ignore malformed frames
    }
  });
}

/**
 * Wires one-click demo credential autofill buttons on `/login`.
 */
function initDemoAccountButtons() {
  document.querySelectorAll('button[data-fill-email]').forEach((btn) => {
    btn.addEventListener('click', () => {
      if (!(btn instanceof HTMLButtonElement)) return;
      const emailInput = document.getElementById('login-email');
      const passInput = document.getElementById('login-password');
      if (emailInput instanceof HTMLInputElement && btn.dataset.fillEmail) {
        emailInput.value = btn.dataset.fillEmail;
      }
      if (passInput instanceof HTMLInputElement && btn.dataset.fillPass) {
        passInput.value = btn.dataset.fillPass;
      }
    });
  });
}

initInvokerCommandsFallback();
initDialogLightDismissFallback();
initColorSchemeSettings();
initWorkspaceTabs();
initAccessibleFormValidation();
initLiveEventStream();
initDemoAccountButtons();
