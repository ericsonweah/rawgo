// @ts-check
import { Routes, Operations, ValidationSchemas } from './rawcloud-contracts.gen.js';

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
    const dlg = document.getElementById(id);
    if (dlg instanceof HTMLDialogElement) {
      if (cmd === 'show-modal') dlg.showModal();
      else if (cmd === 'close') dlg.close();
    }
  });
}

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
      if (!inside) dlg.close();
    });
  });
}

function initThemeSettings() {
  const meta = document.querySelector('meta[name="color-scheme"]');
  if (!(meta instanceof HTMLMetaElement)) return;

  /** @param {string | null} mode */
  const apply = (mode, persist = false) => {
    const normalized = mode === 'light' || mode === 'dark' ? mode : 'system';
    meta.content = normalized === 'system' ? 'light dark' : normalized;
    if (persist) {
      try {
        if (normalized === 'system') localStorage.removeItem('color-scheme');
        else localStorage.setItem('color-scheme', normalized);
      } catch {
        // Ignore storage restrictions.
      }
    }
    document.querySelectorAll('input[name="theme-preference"]').forEach((el) => {
      if (el instanceof HTMLInputElement) el.checked = el.value === normalized;
    });
  };

  let initial = 'system';
  try {
    const stored = localStorage.getItem('color-scheme');
    if (stored === 'light' || stored === 'dark') initial = stored;
  } catch {
    initial = 'system';
  }
  apply(initial, false);

  document.querySelectorAll('input[name="theme-preference"]').forEach((el) => {
    el.addEventListener('change', (ev) => {
      if (ev.target instanceof HTMLInputElement && ev.target.checked) {
        apply(ev.target.value, true);
      }
    });
  });
}

function initConsoleTabs() {
  const tablist = document.querySelector('[focusgroup~="tablist"]');
  if (!(tablist instanceof HTMLElement)) return;
  const tabs = /** @type {HTMLButtonElement[]} */ (Array.from(tablist.querySelectorAll('button[data-panel]')));
  if (tabs.length === 0) return;

  /** @param {HTMLButtonElement} activeBtn */
  const activate = (activeBtn) => {
    const targetID = activeBtn.dataset.panel;
    tabs.forEach((btn) => {
      const selected = btn === activeBtn;
      btn.setAttribute('aria-selected', selected ? 'true' : 'false');
      btn.classList.toggle('is-active', selected);
      const panelID = btn.dataset.panel;
      const panel = panelID ? document.getElementById(panelID) : null;
      if (panel) {
        if (selected) panel.removeAttribute('hidden');
        else panel.setAttribute('hidden', 'until-found');
      }
    });
  };

  tabs.forEach((btn) => {
    btn.addEventListener('click', () => activate(btn));
    const panelID = btn.dataset.panel;
    const panel = panelID ? document.getElementById(panelID) : null;
    if (panel) {
      panel.addEventListener('beforematch', () => activate(btn));
    }
  });
}

function initDemoAccountFill() {
  document.querySelectorAll('button[data-fill-email]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const email = btn.getAttribute('data-fill-email') || '';
      const pass = btn.getAttribute('data-fill-pass') || '';
      const emailIn = document.getElementById('login-email');
      const passIn = document.getElementById('login-password');
      if (emailIn instanceof HTMLInputElement) emailIn.value = email;
      if (passIn instanceof HTMLInputElement) passIn.value = pass;
    });
  });
}

/**
 * Safely renders FTS5 `<mark>...</mark>` highlight snippets into DOM nodes without innerHTML XSS.
 * @param {HTMLElement} container
 * @param {string} snippet
 */
function appendHighlightedSnippet(container, snippet) {
  const parts = String(snippet || '').split(/(<mark>|<\/mark>)/g);
  let inMark = false;
  for (const part of parts) {
    if (part === '<mark>') {
      inMark = true;
    } else if (part === '</mark>') {
      inMark = false;
    } else if (part.length > 0) {
      if (inMark) {
        const m = document.createElement('mark');
        m.textContent = part;
        container.appendChild(m);
      } else {
        container.appendChild(document.createTextNode(part));
      }
    }
  }
}

function initLiveRunbookSearch() {
  const form = document.getElementById('runbook-search-form');
  const queryInput = document.getElementById('runbook-query');
  const resultsEl = document.getElementById('live-runbook-results');
  if (!(form instanceof HTMLFormElement) || !(queryInput instanceof HTMLInputElement) || !(resultsEl instanceof HTMLElement)) {
    return;
  }

  form.addEventListener('submit', async (ev) => {
    const q = queryInput.value.trim();
    const minRule = ValidationSchemas.SearchRunbookInput.query || '';
    if (q.length < 2 && minRule.includes('min=2')) {
      return;
    }
    ev.preventDefault();
    const resp = await fetch(`${Routes['api.runbooks.search']()}?q=${encodeURIComponent(q)}`, {
      headers: { Accept: 'application/json', 'X-Requested-With': 'fetch' },
    });
    if (!resp.ok) return;
    const payload = await resp.json();
    const hits = Array.isArray(payload.hits) ? payload.hits : [];
    resultsEl.replaceChildren();
    for (const hit of hits) {
      const card = document.createElement('article');
      card.className = 'runbook-card';

      const meta = document.createElement('div');
      meta.className = 'runbook-meta';
      const code = document.createElement('code');
      code.textContent = hit.code;
      const sev = document.createElement('span');
      sev.className = 'badge';
      sev.textContent = hit.severity;
      meta.append(code, sev);

      const title = document.createElement('h3');
      title.textContent = hit.title;

      const snip = document.createElement('p');
      appendHighlightedSnippet(snip, hit.snippet || hit.summary);

      const rem = document.createElement('p');
      rem.className = 'muted';
      rem.textContent = hit.remediation;

      card.append(meta, title, snip, rem);
      resultsEl.appendChild(card);
    }
  });
}

function initLiveSSEStream() {
  const pill = document.getElementById('live-stream-pill');
  const announcer = document.getElementById('live-event-announcer');
  if (!pill || !announcer || typeof EventSource === 'undefined') return;
  void Operations;

  const es = new EventSource(Routes['events.stream']());
  es.addEventListener('connected', () => {
    pill.textContent = 'SSE Live';
  });
  es.addEventListener('cloud', async (ev) => {
    try {
      const data = JSON.parse(ev.data);
      announcer.textContent = `[${data.timestamp}] ${data.kind} -> ${data.target}: ${data.detail || ''}`;
      const statsResp = await fetch(Routes['api.cloud.stats'](), { headers: { Accept: 'application/json' } });
      if (statsResp.ok) {
        const st = await statsResp.json();
        const bindText = (id, val) => {
          const el = document.getElementById(id);
          if (el) el.textContent = String(val);
        };
        bindText('stat-secrets', st.managed_secrets);
        bindText('stat-kek-version', st.latest_kek_version);
        bindText('stat-active-rollouts', st.active_rollouts);
        bindText('stat-promoted-rollouts', st.promoted_rollouts);
        bindText('stat-runbooks', st.incident_runbooks);
        bindText('stat-compliance-events', st.compliance_events);
        bindText('stat-cold-events', st.cold_archived_events);
      }
    } catch {
      // Ignore malformed frames.
    }
  });
}

initInvokerCommandsFallback();
initDialogLightDismissFallback();
initThemeSettings();
initConsoleTabs();
initDemoAccountFill();
initLiveRunbookSearch();
initLiveSSEStream();
