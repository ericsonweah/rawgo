package pwa

import (
	"encoding/json"
	"fmt"
	"html"
)

// ClientRuntimeConfig is serialized as canonical JSON inside the generated client.js asset.
type ClientRuntimeConfig struct {
	Namespace                   string           `json:"namespace"`
	AppName                     string           `json:"app_name"`
	AppVersion                  string           `json:"app_version"`
	BuildHash                   string           `json:"build_hash"`
	Scope                       string           `json:"scope"`
	Endpoint                    string           `json:"endpoint"`
	SWURL                       string           `json:"sw_url"`
	ManifestURL                 string           `json:"manifest_url"`
	ActivationPolicy            ActivationPolicy `json:"activation_policy"`
	AllowReplaceUnrelatedWorker bool             `json:"allow_replace_unrelated_worker"`
	InstallCooldownMS           int64            `json:"install_cooldown_ms"`
	OutboxEnabled               bool             `json:"outbox_enabled"`
	Outbox                      OutboxConfig     `json:"outbox"`
	PushEnabled                 bool             `json:"push_enabled"`
	VAPIDPublicKey              string           `json:"vapid_public_key,omitempty"`
}

// RenderClientJS returns the self-contained vanilla ES2022 browser runtime for rawgo-pwa.
func RenderClientJS(cfg ClientRuntimeConfig) ([]byte, error) {
	cfgJSON, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}

	script := fmt.Sprintf(`/* rawgo-pwa-client:true namespace:%s version:%s build:%s */
(() => {
  'use strict';

  const CONFIG = Object.freeze(%s);
  const IDB_NAME = CONFIG.namespace + '-db';
  const IDB_VERSION = 1;
  const INSTALL_DISMISS_KEY = CONFIG.namespace + ':install_dismissed_at';
  const RELOAD_GUARD_PREFIX = CONFIG.namespace + ':reloaded:';
  const TAB_ID = 'tab_' + Date.now().toString(36) + '_' + Math.random().toString(36).slice(2, 8);

  const state = {
    online: typeof navigator !== 'undefined' ? navigator.onLine !== false : true,
    installed: false,
    swStatus: 'unregistered', // unregistered | registering | active | waiting | conflict | recovered | error | unsupported
    swConflictURL: null,
    waitingWorker: null,
    updateAvailable: false,
    deferredReload: false,
    deferredInstallPrompt: null,
    canInstall: false,
    identityEpoch: 'guest',
    authenticated: false,
    csrfToken: '',
    outboxSummary: {
      pending: 0,
      sending: 0,
      confirmed: 0,
      failed: 0,
      expired: 0,
      canceled: 0,
      conflicted: 0,
      uncertain: 0
    },
    pushPermission: typeof Notification !== 'undefined' ? Notification.permission : 'unsupported',
    pushSubscribed: false
  };

  const listeners = new Set();
  let broadcastChannel = null;
  if (typeof BroadcastChannel !== 'undefined') {
    try {
      broadcastChannel = new BroadcastChannel(CONFIG.namespace + '-channel');
    } catch (_) {}
  }

  const notifyListeners = (eventType, detail = {}) => {
    const snapshot = getState();
    for (const fn of listeners) {
      try {
        fn(snapshot, eventType, detail);
      } catch (_) {}
    }
    if (typeof window !== 'undefined' && typeof CustomEvent !== 'undefined') {
      window.dispatchEvent(new CustomEvent('rawgo:pwa:state', {
        detail: { state: snapshot, eventType, ...detail }
      }));
    }
    updateStatusDOM(snapshot);
  };

  const emitDiagnostic = (category, type, message, metadata = {}) => {
    try {
      if (typeof navigator !== 'undefined' && navigator.onLine === false) {
        return;
      }
      fetch(CONFIG.endpoint + '/diagnostics', {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          category,
          type,
          message: String(message || '').slice(0, 240),
          version: CONFIG.app_version,
          metadata
        })
      }).catch(() => {});
    } catch (_) {}
  };

  // --- Centralized Accessible Live Region Announcer ---
  let politeRegion = null;
  let assertiveRegion = null;

  const ensureLiveRegions = () => {
    if (typeof document === 'undefined' || !document.body) return;
    politeRegion = document.getElementById('sdspa-announcer-polite') || document.getElementById('rawgo-pwa-announcer-polite');
    if (!politeRegion) {
      politeRegion = document.createElement('div');
      politeRegion.id = 'rawgo-pwa-announcer-polite';
      politeRegion.className = 'rawgo-pwa-sr-only';
      politeRegion.setAttribute('aria-live', 'polite');
      politeRegion.setAttribute('aria-atomic', 'true');
      document.body.appendChild(politeRegion);
    }
    assertiveRegion = document.getElementById('sdspa-announcer-assertive') || document.getElementById('rawgo-pwa-announcer-assertive');
    if (!assertiveRegion) {
      assertiveRegion = document.createElement('div');
      assertiveRegion.id = 'rawgo-pwa-announcer-assertive';
      assertiveRegion.className = 'rawgo-pwa-sr-only';
      assertiveRegion.setAttribute('aria-live', 'assertive');
      assertiveRegion.setAttribute('aria-atomic', 'true');
      document.body.appendChild(assertiveRegion);
    }
  };

  const announce = (message, priority = 'polite') => {
    ensureLiveRegions();
    const target = priority === 'assertive' ? assertiveRegion : politeRegion;
    if (!target) return;
    target.textContent = '';
    setTimeout(() => {
      target.textContent = String(message || '');
    }, 30);
  };

  // --- Persistent Manual Popover Toast & Native Dialog Modals ---
  let toastEl = null;
  let toastMsgEl = null;
  let toastActionBtn = null;
  let toastActionHandler = null;
  let installDialogEl = null;
  let conflictDialogEl = null;
  let activeConflictItem = null;

  const ensureUIElements = () => {
    if (typeof document === 'undefined' || !document.body) return;
    ensureLiveRegions();

    if (!toastEl) {
      toastEl = document.getElementById('rawgo-pwa-toast');
      if (!toastEl) {
        toastEl = document.createElement('div');
        toastEl.id = 'rawgo-pwa-toast';
        toastEl.className = 'rawgo-pwa-toast';
        toastEl.setAttribute('popover', 'manual');

        const contentWrap = document.createElement('div');
        contentWrap.className = 'rawgo-pwa-toast-body';

        toastMsgEl = document.createElement('span');
        toastMsgEl.className = 'rawgo-pwa-toast-msg';
        contentWrap.appendChild(toastMsgEl);

        const actionsWrap = document.createElement('div');
        actionsWrap.className = 'rawgo-pwa-toast-actions';

        toastActionBtn = document.createElement('button');
        toastActionBtn.type = 'button';
        toastActionBtn.className = 'rawgo-pwa-btn rawgo-pwa-btn-primary';
        toastActionBtn.hidden = true;
        toastActionBtn.addEventListener('click', () => {
          if (typeof toastActionHandler === 'function') {
            toastActionHandler();
          }
        });
        actionsWrap.appendChild(toastActionBtn);

        const closeBtn = document.createElement('button');
        closeBtn.type = 'button';
        closeBtn.className = 'rawgo-pwa-btn rawgo-pwa-btn-ghost';
        closeBtn.setAttribute('popovertarget', 'rawgo-pwa-toast');
        closeBtn.setAttribute('popovertargetaction', 'hide');
        closeBtn.setAttribute('aria-label', 'Dismiss notification');
        closeBtn.textContent = 'Dismiss';
        closeBtn.addEventListener('click', () => hideToast());
        actionsWrap.appendChild(closeBtn);

        toastEl.appendChild(contentWrap);
        toastEl.appendChild(actionsWrap);
        document.body.appendChild(toastEl);
      } else {
        toastMsgEl = toastEl.querySelector('.rawgo-pwa-toast-msg');
        toastActionBtn = toastEl.querySelector('.rawgo-pwa-btn-primary');
      }
    }

    if (!installDialogEl) {
      installDialogEl = document.getElementById('rawgo-pwa-install-dialog');
      if (!installDialogEl) {
        installDialogEl = document.createElement('dialog');
        installDialogEl.id = 'rawgo-pwa-install-dialog';
        installDialogEl.className = 'rawgo-pwa-dialog';
        installDialogEl.setAttribute('aria-labelledby', 'rawgo-pwa-install-title');

        const header = document.createElement('div');
        header.className = 'rawgo-pwa-dialog-header';
        const title = document.createElement('h2');
        title.id = 'rawgo-pwa-install-title';
        title.textContent = 'Install ' + CONFIG.app_name;
        header.appendChild(title);

        const body = document.createElement('div');
        body.className = 'rawgo-pwa-dialog-body';
        body.id = 'rawgo-pwa-install-instructions';

        const footer = document.createElement('div');
        footer.className = 'rawgo-pwa-dialog-footer';
        const closeBtn = document.createElement('button');
        closeBtn.type = 'button';
        closeBtn.className = 'rawgo-pwa-btn';
        closeBtn.textContent = 'Close';
        closeBtn.addEventListener('click', () => installDialogEl.close('dismiss'));
        footer.appendChild(closeBtn);

        installDialogEl.appendChild(header);
        installDialogEl.appendChild(body);
        installDialogEl.appendChild(footer);
        installDialogEl.addEventListener('close', () => {
          installDialogEl.returnValue = '';
        });
        document.body.appendChild(installDialogEl);
      }
    }

    if (!conflictDialogEl) {
      conflictDialogEl = document.getElementById('rawgo-pwa-conflict-dialog');
      if (!conflictDialogEl) {
        conflictDialogEl = document.createElement('dialog');
        conflictDialogEl.id = 'rawgo-pwa-conflict-dialog';
        conflictDialogEl.className = 'rawgo-pwa-dialog';
        conflictDialogEl.setAttribute('aria-labelledby', 'rawgo-pwa-conflict-title');

        const header = document.createElement('div');
        header.className = 'rawgo-pwa-dialog-header';
        const title = document.createElement('h2');
        title.id = 'rawgo-pwa-conflict-title';
        title.textContent = 'Resolve Offline Synchronization Conflict';
        header.appendChild(title);

        const body = document.createElement('div');
        body.className = 'rawgo-pwa-dialog-body';
        body.id = 'rawgo-pwa-conflict-details';

        const footer = document.createElement('div');
        footer.className = 'rawgo-pwa-dialog-footer';

        const keepServerBtn = document.createElement('button');
        keepServerBtn.type = 'button';
        keepServerBtn.className = 'rawgo-pwa-btn';
        keepServerBtn.textContent = 'Accept Server Version';
        keepServerBtn.addEventListener('click', async () => {
          if (activeConflictItem) {
            await resolveConflict(activeConflictItem.id, 'server-wins');
          }
          conflictDialogEl.close('server-wins');
        });

        const forceClientBtn = document.createElement('button');
        forceClientBtn.type = 'button';
        forceClientBtn.className = 'rawgo-pwa-btn rawgo-pwa-btn-primary';
        forceClientBtn.textContent = 'Apply My Offline Changes';
        forceClientBtn.addEventListener('click', async () => {
          if (activeConflictItem) {
            await resolveConflict(activeConflictItem.id, 'client-wins');
          }
          conflictDialogEl.close('client-wins');
        });

        const closeBtn = document.createElement('button');
        closeBtn.type = 'button';
        closeBtn.className = 'rawgo-pwa-btn rawgo-pwa-btn-ghost';
        closeBtn.textContent = 'Decide Later';
        closeBtn.addEventListener('click', () => conflictDialogEl.close('later'));

        footer.appendChild(keepServerBtn);
        footer.appendChild(forceClientBtn);
        footer.appendChild(closeBtn);

        conflictDialogEl.appendChild(header);
        conflictDialogEl.appendChild(body);
        conflictDialogEl.appendChild(footer);
        conflictDialogEl.addEventListener('close', () => {
          conflictDialogEl.returnValue = '';
          activeConflictItem = null;
        });
        document.body.appendChild(conflictDialogEl);
      }
    }
  };

  const showToast = (message, actionLabel = '', onAction = null, priority = 'polite') => {
    ensureUIElements();
    announce(message, priority);
    if (!toastEl || !toastMsgEl) return;
    toastMsgEl.textContent = String(message || '');
    if (actionLabel && typeof onAction === 'function' && toastActionBtn) {
      toastActionBtn.textContent = actionLabel;
      toastActionBtn.hidden = false;
      toastActionHandler = onAction;
    } else if (toastActionBtn) {
      toastActionBtn.hidden = true;
      toastActionHandler = null;
    }
    try {
      if (typeof toastEl.showPopover === 'function') {
        toastEl.showPopover();
      } else {
        toastEl.classList.add(':popover-open');
      }
    } catch (_) {
      toastEl.classList.add(':popover-open');
    }
  };

  const hideToast = () => {
    if (!toastEl) return;
    try {
      if (typeof toastEl.hidePopover === 'function') {
        toastEl.hidePopover();
      } else {
        toastEl.classList.remove(':popover-open');
      }
    } catch (_) {
      toastEl.classList.remove(':popover-open');
    }
  };

  // --- Dirty Form Detection for Safe Update Lifecycles ---
  const hasDirtyForms = () => {
    if (typeof document === 'undefined') return false;
    const forms = document.querySelectorAll('form:not([data-pwa-ignore-dirty])');
    for (const form of forms) {
      if (form.dataset.pwaDirty === 'true') return true;
      const elements = form.elements || [];
      for (let i = 0; i < elements.length; i++) {
        const el = elements[i];
        if (!el || el.disabled || el.type === 'hidden' || el.type === 'submit' || el.type === 'button') continue;
        if (el.type === 'checkbox' || el.type === 'radio') {
          if (el.checked !== el.defaultChecked) return true;
        } else if (el.tagName === 'SELECT') {
          for (const opt of el.options) {
            if (opt.selected !== opt.defaultSelected) return true;
          }
        } else if (typeof el.value === 'string' && typeof el.defaultValue === 'string') {
          if (el.value !== el.defaultValue) return true;
        }
      }
    }
    return false;
  };

  // --- IndexedDB Outbox Store ---
  const openDatabase = () => new Promise((resolve, reject) => {
    if (typeof indexedDB === 'undefined') {
      reject(new Error('IndexedDB unavailable'));
      return;
    }
    const req = indexedDB.open(IDB_NAME, IDB_VERSION);
    req.onupgradeneeded = (ev) => {
      const db = ev.target.result;
      if (!db.objectStoreNames.contains('outbox')) {
        const store = db.createObjectStore('outbox', { keyPath: 'id' });
        store.createIndex('by_status', 'status', { unique: false });
        store.createIndex('by_created', 'createdAt', { unique: false });
        store.createIndex('by_epoch', 'identityEpoch', { unique: false });
      }
      if (!db.objectStoreNames.contains('meta')) {
        db.createObjectStore('meta', { keyPath: 'key' });
      }
    };
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });

  const getAllOutboxItems = async () => {
    try {
      const db = await openDatabase();
      return await new Promise((resolve, reject) => {
        const tx = db.transaction('outbox', 'readonly');
        const req = tx.objectStore('outbox').getAll();
        req.onsuccess = () => resolve((req.result || []).sort((a, b) => a.createdAt - b.createdAt));
        req.onerror = () => reject(req.error);
      });
    } catch (_) {
      return [];
    }
  };

  const putOutboxItem = async (item) => {
    const db = await openDatabase();
    return new Promise((resolve, reject) => {
      const tx = db.transaction('outbox', 'readwrite');
      tx.objectStore('outbox').put(item);
      tx.oncomplete = () => resolve(item);
      tx.onerror = () => reject(tx.error);
    });
  };

  const deleteOutboxItem = async (id) => {
    const db = await openDatabase();
    return new Promise((resolve, reject) => {
      const tx = db.transaction('outbox', 'readwrite');
      tx.objectStore('outbox').delete(id);
      tx.oncomplete = () => resolve(true);
      tx.onerror = () => reject(tx.error);
    });
  };

  const refreshOutboxSummary = async () => {
    const items = await getAllOutboxItems();
    const counts = {
      pending: 0,
      sending: 0,
      confirmed: 0,
      failed: 0,
      expired: 0,
      canceled: 0,
      conflicted: 0,
      uncertain: 0
    };
    const now = Date.now();
    for (const item of items) {
      if ((item.status === 'pending' || item.status === 'uncertain') && item.expiresAt && now > item.expiresAt) {
        item.status = 'expired';
        item.updatedAt = now;
        await putOutboxItem(item).catch(() => {});
      }
      if (Object.prototype.hasOwnProperty.call(counts, item.status)) {
        counts[item.status]++;
      }
    }
    state.outboxSummary = counts;
    notifyListeners('outbox_updated', { summary: counts, items });
    return items;
  };

  // --- Admission Validation for Offline Operations ---
  const DEFAULT_FORBIDDEN_PATHS = ['/login', '/logout', '/signin', '/signout', '/auth/', '/password', '/mfa', '/totp', '/payment', '/checkout', '/charge', '/transfer', '/billing', '/admin/security'];
  const DEFAULT_FORBIDDEN_FIELDS = ['password', 'current_password', 'new_password', 'password_confirmation', 'passcode', 'totp', 'otp', 'recovery_code', 'cvv', 'cvc', 'card_number', 'pan', 'secret', 'client_secret', 'private_key', 'api_key', 'access_token', 'refresh_token'];

  const findAllowedSpec = (operationName, method, urlPath) => {
    if (!CONFIG.outbox_enabled || !CONFIG.outbox) return null;
    const forbiddenPaths = CONFIG.outbox.forbidden_paths || DEFAULT_FORBIDDEN_PATHS;
    const lowerPath = urlPath.toLowerCase();
    for (const fp of forbiddenPaths) {
      if (fp && lowerPath.includes(fp.toLowerCase())) {
        throw new Error('Path is excluded from offline queuing for security');
      }
    }
    const specs = CONFIG.outbox.operations || CONFIG.outbox.allowed_operations || [];
    for (const spec of specs) {
      const mMatch = !spec.method || spec.method.toUpperCase() === method.toUpperCase();
      const nameMatch = operationName && spec.name === operationName;
      const pathMatch = spec.path_prefix && urlPath.startsWith(spec.path_prefix);
      if (mMatch && (nameMatch || pathMatch)) {
        return spec;
      }
    }
    return null;
  };

  const assertNoCredentialFields = (payloadObj, extraForbidden = []) => {
    if (!payloadObj || typeof payloadObj !== 'object') return;
    const forbidden = new Set(
      [...DEFAULT_FORBIDDEN_FIELDS, ...(CONFIG.outbox?.forbidden_credential_fields || []), ...extraForbidden].map((f) => String(f).toLowerCase())
    );
    const walk = (node) => {
      if (!node || typeof node !== 'object') return;
      if (Array.isArray(node)) {
        for (const el of node) walk(el);
        return;
      }
      for (const [k, v] of Object.entries(node)) {
        if (forbidden.has(k.toLowerCase())) {
          throw new Error('Credential or secret field "' + k + '" cannot be stored in offline outbox');
        }
        if (v && typeof v === 'object') walk(v);
      }
    };
    walk(payloadObj);
  };

  const enqueueOperation = async (options) => {
    if (!CONFIG.outbox_enabled) {
      throw new Error('Offline outbox is not enabled');
    }
    const method = String(options.method || 'POST').toUpperCase();
    const parsedUrl = new URL(options.url, window.location.origin);
    if (parsedUrl.origin !== window.location.origin) {
      throw new Error('Offline outbox only accepts same-origin requests');
    }
    const spec = findAllowedSpec(options.operation || '', method, parsedUrl.pathname);
    if (!spec) {
      throw new Error('Operation is not on the application offline outbox allowlist');
    }
    if (spec.require_auth && !state.authenticated) {
      throw new Error('Authenticated session is required to queue this operation');
    }

    let bodyString = '';
    const contentType = options.contentType || 'application/json';
    if (typeof options.body === 'string') {
      bodyString = options.body;
      if (contentType.includes('application/json') && bodyString.trim() !== '') {
        assertNoCredentialFields(JSON.parse(bodyString), spec.forbidden_fields || []);
      }
    } else if (options.body && typeof options.body === 'object') {
      assertNoCredentialFields(options.body, spec.forbidden_fields || []);
      bodyString = JSON.stringify(options.body);
    }

    const maxBytes = spec.max_payload_bytes || CONFIG.outbox.max_payload_bytes || 65536;
    const byteLen = new TextEncoder().encode(bodyString).byteLength;
    if (byteLen > maxBytes) {
      throw new Error('Offline payload exceeds maximum allowed size (' + maxBytes + ' bytes)');
    }

    const existing = await getAllOutboxItems();
    const activeItems = existing.filter((i) => i.status === 'pending' || i.status === 'sending' || i.status === 'uncertain' || i.status === 'conflicted');
    const maxItems = CONFIG.outbox.max_pending_operations || CONFIG.outbox.max_items || 50;
    if (activeItems.length >= maxItems) {
      throw new Error('Offline outbox queue is full (' + maxItems + ' operations)');
    }
    const usedBytes = activeItems.reduce((sum, i) => sum + (i.byteLength || 0), 0);
    const maxTotalBytes = CONFIG.outbox.max_total_bytes || (4 * 1024 * 1024);
    if (usedBytes + byteLen > maxTotalBytes) {
      throw new Error('Offline outbox storage budget exceeded');
    }

    const now = Date.now();
    const ttlMs = (spec.ttl_seconds || CONFIG.outbox.default_ttl_seconds || 86400) * 1000;
    const opId = options.id || ('op_' + now.toString(36) + '_' + Math.random().toString(36).slice(2, 10));
    const idempotencyKey = options.idempotencyKey || ('idem_' + opId);

    const record = {
      id: opId,
      idempotencyKey,
      operation: spec.name,
      description: options.description || spec.name,
      url: parsedUrl.pathname + parsedUrl.search,
      method,
      contentType,
      body: bodyString,
      byteLength: byteLen,
      baseVersion: options.baseVersion ? String(options.baseVersion) : '',
      requireAuth: Boolean(spec.require_auth),
      identityEpoch: state.identityEpoch || 'guest',
      conflictPolicy: spec.conflict_policy || 'manual',
      status: 'pending',
      attempts: 0,
      maxAttempts: spec.max_attempts || CONFIG.outbox.default_max_attempts || 5,
      baseBackoffMs: spec.base_backoff_ms || CONFIG.outbox.default_base_backoff_ms || 1000,
      nextAttemptAt: now,
      createdAt: now,
      updatedAt: now,
      expiresAt: now + ttlMs,
      leaseOwner: null,
      leaseExpiresAt: 0,
      lastError: null,
      conflictDetail: null,
      serverResponse: null
    };

    await putOutboxItem(record);
    await refreshOutboxSummary();
    if (broadcastChannel) {
      broadcastChannel.postMessage({ type: 'OUTBOX_CHANGED', tabId: TAB_ID });
    }
    showToast('Saved "' + record.description + '" to offline outbox.', 'View Status', () => {
      const widget = document.querySelector('[data-pwa-outbox-list]');
      if (widget) widget.scrollIntoView({ behavior: 'smooth' });
    });

    if (navigator.serviceWorker && navigator.serviceWorker.controller) {
      try {
        const reg = await navigator.serviceWorker.ready;
        if (reg.sync && typeof reg.sync.register === 'function') {
          await reg.sync.register('rawgo-pwa-outbox-sync');
        }
      } catch (_) {}
    }

    if (state.online) {
      syncOutbox().catch(() => {});
    }
    return record;
  };

  // --- Session Context & CSRF Refresh ---
  const fetchSessionContext = async () => {
    try {
      const res = await fetch(CONFIG.endpoint + '/session-context', {
        method: 'GET',
        credentials: 'same-origin',
        cache: 'no-store',
        headers: { 'Accept': 'application/json' }
      });
      if (!res.ok) return null;
      const data = await res.json();
      const prevEpoch = state.identityEpoch;
      state.authenticated = Boolean(data.authenticated);
      state.identityEpoch = String(data.epoch || 'guest');
      if (data.csrf_token) {
        state.csrfToken = String(data.csrf_token);
      }
      if (prevEpoch && prevEpoch !== 'guest' && prevEpoch !== state.identityEpoch) {
        await handleIdentityChange(state.identityEpoch);
      }
      return data;
    } catch (_) {
      return null;
    }
  };

  // --- Outbox Synchronization & Uncertain-Outcome Reconciliation ---
  let syncInProgress = false;

  const reconcileUncertainItems = async (items) => {
    const uncertain = items.filter((i) => i.status === 'uncertain');
    if (uncertain.length === 0) return;
    const ids = uncertain.map((i) => encodeURIComponent(i.id)).join(',');
    try {
      const res = await fetch(CONFIG.endpoint + '/outbox/status?ids=' + ids, {
        method: 'GET',
        credentials: 'same-origin',
        cache: 'no-store',
        headers: { 'Accept': 'application/json' }
      });
      if (!res.ok) return;
      const body = await res.json();
      const ops = body.operations || {};
      const now = Date.now();
      for (const item of uncertain) {
        const statusInfo = ops[item.id];
        if (statusInfo && statusInfo.known && statusInfo.status === 'confirmed') {
          item.status = 'confirmed';
          item.updatedAt = now;
          item.leaseOwner = null;
          item.serverResponse = statusInfo.response || '';
          item.lastError = null;
          await putOutboxItem(item);
        } else if (statusInfo && !statusInfo.known) {
          item.status = 'pending';
          item.updatedAt = now;
          item.leaseOwner = null;
          await putOutboxItem(item);
        }
      }
    } catch (_) {}
  };

  const syncOutbox = async () => {
    if (!CONFIG.outbox_enabled || syncInProgress) return;
    if (typeof navigator !== 'undefined' && navigator.onLine === false) return;
    syncInProgress = true;
    try {
      const sessionCtx = await fetchSessionContext();
      let items = await getAllOutboxItems();
      const now = Date.now();

      // Recover expired leases from interrupted tabs/workers into 'uncertain' for status check
      for (const item of items) {
        if (item.status === 'sending' && (!item.leaseExpiresAt || item.leaseExpiresAt < now)) {
          item.status = 'uncertain';
          item.leaseOwner = null;
          item.updatedAt = now;
          await putOutboxItem(item);
        }
      }

      items = await getAllOutboxItems();
      await reconcileUncertainItems(items);
      items = await getAllOutboxItems();

      for (const item of items) {
        if (item.status !== 'pending') continue;
        if (item.expiresAt && now > item.expiresAt) {
          item.status = 'expired';
          item.updatedAt = now;
          await putOutboxItem(item);
          continue;
        }
        if (item.nextAttemptAt && now < item.nextAttemptAt) continue;

        if (item.requireAuth && sessionCtx && !sessionCtx.authenticated) {
          item.lastError = 'Authentication required; sync paused until sign-in';
          item.updatedAt = now;
          await putOutboxItem(item);
          announce('Offline synchronization paused: please sign in to resume.', 'assertive');
          break;
        }

        if (item.identityEpoch && item.identityEpoch !== 'guest' && state.identityEpoch !== 'guest' && item.identityEpoch !== state.identityEpoch) {
          item.status = 'canceled';
          item.lastError = 'Canceled because active user account changed';
          item.updatedAt = now;
          await putOutboxItem(item);
          continue;
        }

        // Acquire fenced lease
        item.status = 'sending';
        item.leaseOwner = TAB_ID;
        item.leaseExpiresAt = Date.now() + 20000;
        item.attempts = (item.attempts || 0) + 1;
        item.updatedAt = Date.now();
        await putOutboxItem(item);
        await refreshOutboxSummary();

        const headers = {
          'Content-Type': item.contentType || 'application/json',
          'X-RawGo-Outbox-ID': item.id,
          'X-RawGo-Idempotency-Key': item.idempotencyKey,
          'X-RawGo-Outbox-Operation': item.operation,
          'X-RawGo-Outbox-Timestamp': String(item.createdAt)
        };
        if (item.baseVersion) {
          headers['X-RawGo-Base-Version'] = String(item.baseVersion);
        }
        if (item.forceOverwrite) {
          headers['X-RawGo-Outbox-Force'] = 'true';
        }
        if (state.csrfToken) {
          headers['X-CSRF-Token'] = state.csrfToken;
        }

        try {
          const res = await fetch(item.url, {
            method: item.method,
            credentials: 'same-origin',
            headers,
            body: item.body
          });

          if (res.status >= 200 && res.status < 300) {
            item.status = 'confirmed';
            item.leaseOwner = null;
            item.updatedAt = Date.now();
            item.lastError = null;
            item.serverResponse = await res.text().catch(() => '');
            await putOutboxItem(item);
            announce('Synchronized offline operation: ' + item.description, 'polite');
          } else if (res.status === 409 || res.status === 412) {
            let detail = null;
            try {
              detail = await res.json();
            } catch (_) {
              detail = { message: 'Server version changed while offline' };
            }
            if (item.conflictPolicy === 'server-wins') {
              item.status = 'canceled';
              item.conflictDetail = detail;
              item.lastError = 'Server version took precedence per conflict policy';
              item.leaseOwner = null;
              item.updatedAt = Date.now();
              await putOutboxItem(item);
            } else {
              item.status = 'conflicted';
              item.conflictDetail = detail;
              item.lastError = detail?.message || 'Version conflict detected';
              item.leaseOwner = null;
              item.updatedAt = Date.now();
              await putOutboxItem(item);
              showToast('Conflict detected on "' + item.description + '".', 'Resolve', () => {
                openConflictDialog(item.id);
              }, 'assertive');
            }
          } else if (res.status === 401 || res.status === 403) {
            item.status = 'pending';
            item.leaseOwner = null;
            item.lastError = 'Authentication or CSRF refresh required (HTTP ' + res.status + ')';
            item.updatedAt = Date.now();
            await putOutboxItem(item);
            break;
          } else if (res.status === 429 || res.status >= 500) {
            const maxAtt = item.maxAttempts || 5;
            if (item.attempts >= maxAtt) {
              item.status = 'failed';
              item.lastError = 'Exhausted retry budget (HTTP ' + res.status + ')';
            } else {
              item.status = 'pending';
              const base = item.baseBackoffMs || 1000;
              const jitter = Math.floor(Math.random() * 250);
              item.nextAttemptAt = Date.now() + Math.min(base * Math.pow(2, item.attempts - 1) + jitter, 60000);
              item.lastError = 'Temporary server error (HTTP ' + res.status + ')';
            }
            item.leaseOwner = null;
            item.updatedAt = Date.now();
            await putOutboxItem(item);
          } else {
            item.status = 'failed';
            item.leaseOwner = null;
            item.lastError = 'Permanent rejection (HTTP ' + res.status + ')';
            item.updatedAt = Date.now();
            await putOutboxItem(item);
          }
        } catch (netErr) {
          item.status = 'uncertain';
          item.leaseOwner = null;
          item.lastError = 'Network interrupted during dispatch; outcome will be verified before retry';
          item.updatedAt = Date.now();
          await putOutboxItem(item);
          break;
        }
      }
    } finally {
      syncInProgress = false;
      await refreshOutboxSummary();
      if (broadcastChannel) {
        broadcastChannel.postMessage({ type: 'OUTBOX_CHANGED', tabId: TAB_ID });
      }
    }
  };

  const openConflictDialog = async (operationId) => {
    ensureUIElements();
    const items = await getAllOutboxItems();
    const item = items.find((i) => i.id === operationId);
    if (!item || !conflictDialogEl) return;
    activeConflictItem = item;
    const container = document.getElementById('rawgo-pwa-conflict-details');
    if (container) {
      container.textContent = '';
      const intro = document.createElement('p');
      intro.textContent = 'Operation "' + item.description + '" conflicted with a newer version on the server.';
      container.appendChild(intro);

      const grid = document.createElement('div');
      grid.className = 'rawgo-pwa-conflict-grid';

      const localBox = document.createElement('div');
      const localHeading = document.createElement('h3');
      localHeading.textContent = 'Your Queued Changes (Base v' + (item.baseVersion || '?') + ')';
      const localPre = document.createElement('pre');
      localPre.textContent = item.body || '{}';
      localBox.appendChild(localHeading);
      localBox.appendChild(localPre);

      const serverBox = document.createElement('div');
      const serverHeading = document.createElement('h3');
      serverHeading.textContent = 'Current Server State (v' + (item.conflictDetail?.current_version || '?') + ')';
      const serverPre = document.createElement('pre');
      serverPre.textContent = JSON.stringify(item.conflictDetail?.server_state || item.conflictDetail || {}, null, 2);
      serverBox.appendChild(serverHeading);
      serverBox.appendChild(serverPre);

      grid.appendChild(localBox);
      grid.appendChild(serverBox);
      container.appendChild(grid);
    }
    if (typeof conflictDialogEl.showModal === 'function' && !conflictDialogEl.open) {
      conflictDialogEl.showModal();
    }
  };

  const resolveConflict = async (operationId, resolution, mergedBody = null) => {
    const items = await getAllOutboxItems();
    const item = items.find((i) => i.id === operationId);
    if (!item) return null;
    const now = Date.now();
    if (resolution === 'server-wins') {
      item.status = 'canceled';
      item.lastError = 'Resolved by accepting server state';
      item.updatedAt = now;
      await putOutboxItem(item);
      await refreshOutboxSummary();
      announce('Accepted server version and discarded conflicting offline edit.', 'polite');
      return item;
    }
    if (resolution === 'client-wins') {
      if (mergedBody !== null) {
        item.body = typeof mergedBody === 'string' ? mergedBody : JSON.stringify(mergedBody);
      }
      if (item.conflictDetail && item.conflictDetail.current_version) {
        item.baseVersion = String(item.conflictDetail.current_version);
      }
      item.forceOverwrite = true;
      item.status = 'pending';
      item.attempts = 0;
      item.nextAttemptAt = now;
      item.updatedAt = now;
      await putOutboxItem(item);
      await refreshOutboxSummary();
      await syncOutbox();
      return item;
    }
    return item;
  };

  const cancelOperation = async (operationId) => {
    const items = await getAllOutboxItems();
    const item = items.find((i) => i.id === operationId);
    if (!item) return false;
    if (item.status === 'confirmed') {
      throw new Error('Cannot cancel an operation that has already been confirmed by the server');
    }
    item.status = 'canceled';
    item.updatedAt = Date.now();
    await putOutboxItem(item);
    await refreshOutboxSummary();
    return true;
  };

  const retryOperation = async (operationId) => {
    const items = await getAllOutboxItems();
    const item = items.find((i) => i.id === operationId);
    if (!item) return false;
    item.status = item.status === 'uncertain' ? 'uncertain' : 'pending';
    item.attempts = 0;
    item.nextAttemptAt = Date.now();
    item.updatedAt = Date.now();
    await putOutboxItem(item);
    await refreshOutboxSummary();
    await syncOutbox();
    return true;
  };

  const clearCompletedOperations = async () => {
    const items = await getAllOutboxItems();
    for (const item of items) {
      if (item.status === 'confirmed' || item.status === 'canceled' || item.status === 'expired') {
        await deleteOutboxItem(item.id);
      }
    }
    await refreshOutboxSummary();
  };

  const handleIdentityChange = async (newEpoch) => {
    state.identityEpoch = String(newEpoch || 'guest');
    const items = await getAllOutboxItems();
    for (const item of items) {
      if (item.identityEpoch && item.identityEpoch !== state.identityEpoch) {
        await deleteOutboxItem(item.id).catch(() => {});
      }
    }
    if (navigator.serviceWorker && navigator.serviceWorker.controller) {
      navigator.serviceWorker.controller.postMessage({
        type: 'RAWGO_PWA_SET_EPOCH',
        epoch: state.identityEpoch,
        purgePrevious: true
      });
    }
    await refreshOutboxSummary();
  };

  // --- Service Worker Registration & Update Coordination ---
  const registerServiceWorker = async () => {
    if (typeof navigator === 'undefined' || !('serviceWorker' in navigator)) {
      state.swStatus = 'unsupported';
      notifyListeners('sw_unsupported');
      return null;
    }

    try {
      state.swStatus = 'registering';
      notifyListeners('sw_registering');

      const existing = await navigator.serviceWorker.getRegistration(CONFIG.scope);
      if (existing) {
        const activeWorker = existing.active || existing.waiting || existing.installing;
        if (activeWorker && activeWorker.scriptURL) {
          const existingUrl = new URL(activeWorker.scriptURL, window.location.origin);
          const expectedUrl = new URL(CONFIG.sw_url, window.location.origin);
          if (existingUrl.pathname !== expectedUrl.pathname && !CONFIG.allow_replace_unrelated_worker) {
            state.swStatus = 'conflict';
            state.swConflictURL = existingUrl.pathname;
            emitDiagnostic('sw', 'sw_conflict_detected', 'Refusing to overwrite unrelated service worker', {
              existing_script: existingUrl.pathname,
              expected_script: expectedUrl.pathname
            });
            notifyListeners('sw_conflict', { existingScript: existingUrl.pathname });
            return null;
          }
        }
      }

      const reg = await navigator.serviceWorker.register(CONFIG.sw_url, {
        scope: CONFIG.scope,
        updateViaCache: 'none'
      });

      const handleWaiting = (worker) => {
        if (!worker) return;
        state.waitingWorker = worker;
        state.swStatus = 'waiting';
        state.updateAvailable = true;
        notifyListeners('sw_update_available', { version: CONFIG.app_version });
        if (CONFIG.activation_policy === 'immediate') {
          applyUpdate({ force: false });
        } else {
          showToast(
            'A new version of ' + CONFIG.app_name + ' is ready.',
            'Update Now',
            () => applyUpdate({ force: true }),
            'polite'
          );
        }
      };

      if (reg.waiting) {
        handleWaiting(reg.waiting);
      } else if (reg.active) {
        state.swStatus = 'active';
      }

      reg.addEventListener('updatefound', () => {
        const installing = reg.installing;
        if (!installing) return;
        installing.addEventListener('statechange', () => {
          if (installing.state === 'installed' && navigator.serviceWorker.controller) {
            handleWaiting(installing);
          } else if (installing.state === 'activated') {
            state.swStatus = 'active';
            notifyListeners('sw_activated');
          }
        });
      });

      navigator.serviceWorker.addEventListener('controllerchange', () => {
        if (hasDirtyForms() && !state.forceReloadApproved) {
          state.deferredReload = true;
          showToast(
            'Application updated in background. Reload when you finish editing your form.',
            'Reload Now',
            () => {
              state.forceReloadApproved = true;
              safeReloadForVersion(CONFIG.build_hash);
            },
            'polite'
          );
          return;
        }
        safeReloadForVersion(CONFIG.build_hash);
      });

      navigator.serviceWorker.addEventListener('message', (event) => {
        if (event.origin && event.origin !== window.location.origin) return;
        const data = event.data;
        if (!data || typeof data !== 'object') return;
        if (data.type === 'RAWGO_PWA_RECOVERED') {
          state.swStatus = 'recovered';
          notifyListeners('sw_recovered');
        } else if (data.type === 'RAWGO_PWA_OUTBOX_TRIGGER_FOREGROUND_SYNC') {
          syncOutbox().catch(() => {});
        } else if (data.type === 'RAWGO_PWA_PUSH_RECEIVED') {
          notifyListeners('push_received', { payload: data.payload });
        }
      });

      notifyListeners('sw_registered');
      return reg;
    } catch (err) {
      state.swStatus = 'error';
      emitDiagnostic('sw', 'sw_registration_failed', err?.message || 'Registration error');
      notifyListeners('sw_error', { error: err?.message || 'Registration error' });
      return null;
    }
  };

  const safeReloadForVersion = (targetBuild) => {
    try {
      const guardKey = RELOAD_GUARD_PREFIX + String(targetBuild || 'latest');
      if (sessionStorage.getItem(guardKey) === '1') {
        return;
      }
      sessionStorage.setItem(guardKey, '1');
    } catch (_) {}
    window.location.reload();
  };

  const applyUpdate = (options = {}) => {
    if (options.force) {
      state.forceReloadApproved = true;
    }
    if (hasDirtyForms() && !options.force) {
      state.deferredReload = true;
      showToast(
        'Unsaved form changes detected. Save your work or confirm reload.',
        'Reload Anyway',
        () => applyUpdate({ force: true }),
        'assertive'
      );
      return false;
    }
    if (state.waitingWorker) {
      state.waitingWorker.postMessage({ type: 'RAWGO_PWA_SKIP_WAITING' });
      if (broadcastChannel) {
        broadcastChannel.postMessage({ type: 'UPDATE_ACTIVATING', buildHash: CONFIG.build_hash });
      }
      return true;
    }
    return false;
  };

  // --- Installation Support ---
  const detectInstallState = () => {
    if (typeof window === 'undefined') return false;
    const standaloneMedia = window.matchMedia && window.matchMedia('(display-mode: standalone)').matches;
    const iosStandalone = navigator.standalone === true;
    state.installed = Boolean(standaloneMedia || iosStandalone);
    return state.installed;
  };

  const isInstallDismissedRecently = () => {
    try {
      const ts = Number(localStorage.getItem(INSTALL_DISMISS_KEY) || '0');
      if (!ts) return false;
      const cooldown = CONFIG.install_cooldown_ms || (7 * 24 * 60 * 60 * 1000);
      return (Date.now() - ts) < cooldown;
    } catch (_) {
      return false;
    }
  };

  const dismissInstallPrompt = () => {
    try {
      localStorage.setItem(INSTALL_DISMISS_KEY, String(Date.now()));
    } catch (_) {}
    state.canInstall = false;
    notifyListeners('install_dismissed');
  };

  const promptInstall = async () => {
    if (state.deferredInstallPrompt) {
      const promptEvent = state.deferredInstallPrompt;
      state.deferredInstallPrompt = null;
      state.canInstall = false;
      await promptEvent.prompt();
      const choice = await promptEvent.userChoice;
      if (choice && choice.outcome === 'dismissed') {
        dismissInstallPrompt();
      }
      notifyListeners('install_prompt_result', { outcome: choice?.outcome || 'unknown' });
      return choice?.outcome || 'unknown';
    }
    openInstallGuide();
    return 'manual-guide';
  };

  const openInstallGuide = () => {
    ensureUIElements();
    if (!installDialogEl) return;
    const container = document.getElementById('rawgo-pwa-install-instructions');
    if (container) {
      container.textContent = '';
      const ua = (navigator.userAgent || '').toLowerCase();
      const p1 = document.createElement('p');
      if (ua.includes('iphone') || ua.includes('ipad') || ua.includes('ipod')) {
        p1.textContent = 'On iOS / iPadOS Safari: tap the Share button in the browser toolbar, then select "Add to Home Screen".';
      } else if (ua.includes('android')) {
        p1.textContent = 'On Android: open the browser menu (three dots) and select "Install app" or "Add to Home screen".';
      } else {
        p1.textContent = 'In your desktop browser: click the Install icon in the address bar or choose "Install ' + CONFIG.app_name + '" from the browser menu.';
      }
      const p2 = document.createElement('p');
      p2.textContent = 'Note: Installing adds an application shortcut and offline shell. Online connectivity is still required for live server operations.';
      container.appendChild(p1);
      container.appendChild(p2);
    }
    if (typeof installDialogEl.showModal === 'function' && !installDialogEl.open) {
      installDialogEl.showModal();
    }
  };

  // --- Permission-Aware Web Push ---
  const urlBase64ToUint8Array = (base64String) => {
    const padding = '='.repeat((4 - (base64String.length %% 4)) %% 4);
    const base64 = (base64String + padding).replace(/-/g, '+').replace(/_/g, '/');
    const rawData = window.atob(base64);
    const outputArray = new Uint8Array(rawData.length);
    for (let i = 0; i < rawData.length; ++i) {
      outputArray[i] = rawData.charCodeAt(i);
    }
    return outputArray;
  };

  const subscribePush = async () => {
    if (!CONFIG.push_enabled || !CONFIG.vapid_public_key) {
      throw new Error('Web Push is not configured for this application');
    }
    if (typeof Notification === 'undefined' || !('serviceWorker' in navigator) || !('PushManager' in window)) {
      throw new Error('Web Push is not supported in this browser');
    }
    const permission = await Notification.requestPermission();
    state.pushPermission = permission;
    if (permission !== 'granted') {
      notifyListeners('push_permission_denied', { permission });
      return null;
    }

    const reg = await navigator.serviceWorker.ready;
    const sub = await reg.pushManager.subscribe({
      userVisibleOnly: true,
      applicationServerKey: urlBase64ToUint8Array(CONFIG.vapid_public_key)
    });

    await fetchSessionContext();
    const headers = { 'Content-Type': 'application/json' };
    if (state.csrfToken) {
      headers['X-CSRF-Token'] = state.csrfToken;
    }
    const res = await fetch(CONFIG.endpoint + '/push/subscribe', {
      method: 'POST',
      credentials: 'same-origin',
      headers,
      body: JSON.stringify(sub.toJSON())
    });
    if (!res.ok) {
      throw new Error('Failed to register push subscription with server (HTTP ' + res.status + ')');
    }
    state.pushSubscribed = true;
    notifyListeners('push_subscribed');
    announce('Push notifications enabled.', 'polite');
    return await res.json();
  };

  const unsubscribePush = async () => {
    if (!('serviceWorker' in navigator)) return false;
    const reg = await navigator.serviceWorker.ready;
    const sub = await reg.pushManager.getSubscription();
    if (!sub) {
      state.pushSubscribed = false;
      notifyListeners('push_unsubscribed');
      return true;
    }
    const endpoint = sub.endpoint;
    await sub.unsubscribe().catch(() => {});
    await fetchSessionContext();
    const headers = { 'Content-Type': 'application/json' };
    if (state.csrfToken) {
      headers['X-CSRF-Token'] = state.csrfToken;
    }
    await fetch(CONFIG.endpoint + '/push/unsubscribe', {
      method: 'POST',
      credentials: 'same-origin',
      headers,
      body: JSON.stringify({ endpoint })
    }).catch(() => {});
    state.pushSubscribed = false;
    notifyListeners('push_unsubscribed');
    announce('Push notifications disabled.', 'polite');
    return true;
  };

  // --- Declarative Form Interception & Status Widget Binding ---
  const bindDeclarativeForms = () => {
    if (typeof document === 'undefined') return;
    document.addEventListener('submit', async (event) => {
      const form = event.target;
      if (!form || !form.matches || !form.matches('form[data-pwa-outbox]')) return;
      if (state.online && form.dataset.pwaForceQueue !== 'true') {
        return; // Let standard online form submission or progressive fetch proceed when online
      }
      event.preventDefault();
      try {
        const formData = new FormData(form);
        const payload = {};
        for (const [k, v] of formData.entries()) {
          payload[k] = v;
        }
        const opName = form.getAttribute('data-pwa-outbox') || 'form-submit';
        const baseVer = form.getAttribute('data-pwa-base-version') || payload.base_version || '';
        const desc = form.getAttribute('data-pwa-description') || opName;
        await enqueueOperation({
          operation: opName,
          description: desc,
          url: form.getAttribute('action') || window.location.pathname,
          method: form.getAttribute('method') || 'POST',
          body: payload,
          baseVersion: baseVer
        });
        form.reset();
      } catch (err) {
        showToast(err?.message || 'Could not queue operation offline', '', null, 'assertive');
      }
    });
  };

  const updateStatusDOM = (snapshot) => {
    if (typeof document === 'undefined') return;
    const root = document.documentElement;
    if (root) {
      root.style.setProperty('--rawgo-pwa-online', snapshot.online ? '1' : '0');
    }
    const badges = document.querySelectorAll('[data-pwa-status-badge]');
    for (const el of badges) {
      if (!snapshot.online) {
        el.textContent = 'Offline';
        el.dataset.pwaState = 'offline';
      } else if (snapshot.outboxSummary.conflicted > 0) {
        el.textContent = 'Conflict (' + snapshot.outboxSummary.conflicted + ')';
        el.dataset.pwaState = 'conflict';
      } else if (snapshot.outboxSummary.pending + snapshot.outboxSummary.sending + snapshot.outboxSummary.uncertain > 0) {
        const count = snapshot.outboxSummary.pending + snapshot.outboxSummary.sending + snapshot.outboxSummary.uncertain;
        el.textContent = 'Syncing (' + count + ')';
        el.dataset.pwaState = 'syncing';
      } else {
        el.textContent = 'Online';
        el.dataset.pwaState = 'online';
      }
    }
    const installBtns = document.querySelectorAll('[data-pwa-install-btn]');
    for (const btn of installBtns) {
      btn.hidden = snapshot.installed;
    }
  };

  const getState = () => JSON.parse(JSON.stringify(state));

  // --- Initialization ---
  const init = async () => {
    ensureUIElements();
    detectInstallState();
    bindDeclarativeForms();

    window.addEventListener('online', () => {
      state.online = true;
      announce('Connection restored. Synchronizing pending offline operations.', 'polite');
      notifyListeners('connectivity_change', { online: true });
      syncOutbox().catch(() => {});
    });

    window.addEventListener('offline', () => {
      state.online = false;
      announce('You are currently offline. Approved changes can be queued in the outbox.', 'polite');
      notifyListeners('connectivity_change', { online: false });
    });

    window.addEventListener('beforeinstallprompt', (event) => {
      event.preventDefault();
      state.deferredInstallPrompt = event;
      if (!state.installed && !isInstallDismissedRecently()) {
        state.canInstall = true;
        notifyListeners('install_available');
      }
    });

    window.addEventListener('appinstalled', () => {
      state.installed = true;
      state.canInstall = false;
      state.deferredInstallPrompt = null;
      announce(CONFIG.app_name + ' has been installed.', 'polite');
      notifyListeners('app_installed');
    });

    if (broadcastChannel) {
      broadcastChannel.addEventListener('message', (ev) => {
        const msg = ev.data;
        if (!msg || msg.tabId === TAB_ID) return;
        if (msg.type === 'OUTBOX_CHANGED') {
          refreshOutboxSummary().catch(() => {});
        }
      });
    }

    document.addEventListener('click', (event) => {
      const target = event.target && event.target.closest ? event.target.closest('[data-pwa-install-btn]') : null;
      if (target) {
        event.preventDefault();
        promptInstall().catch(() => {});
      }
    });

    await fetchSessionContext();
    await refreshOutboxSummary();
    await registerServiceWorker();
    if (state.online && CONFIG.outbox_enabled) {
      syncOutbox().catch(() => {});
    }
  };

  const api = Object.freeze({
    config: CONFIG,
    getState,
    subscribe: (fn) => {
      listeners.add(fn);
      return () => listeners.delete(fn);
    },
    registerServiceWorker,
    applyUpdate,
    promptInstall,
    dismissInstallPrompt,
    openInstallGuide,
    enqueueOperation,
    syncOutbox,
    listOutbox: getAllOutboxItems,
    resolveConflict,
    openConflictDialog,
    cancelOperation,
    retryOperation,
    clearCompletedOperations,
    handleIdentityChange,
    subscribePush,
    unsubscribePush,
    announce,
    showToast,
    hideToast
  });

  if (typeof window !== 'undefined') {
    window.rawgoPWA = api;
    if (document.readyState === 'loading') {
      document.addEventListener('DOMContentLoaded', () => init().catch(() => {}));
    } else {
      init().catch(() => {});
    }
  }
})();
`, cfg.Namespace, cfg.AppVersion, cfg.BuildHash, string(cfgJSON))

	return []byte(script), nil
}

// RenderClientCSS returns the vanilla CSS stylesheet for rawgo-pwa status widgets,
// manual popover toasts, and accessible native <dialog> modals.
func RenderClientCSS() []byte {
	return []byte(`/* rawgo-pwa client stylesheet */
:root {
  --rawgo-pwa-online: 1;
  --rawgo-pwa-bg: #0f172a;
  --rawgo-pwa-surface: #1e293b;
  --rawgo-pwa-border: #334155;
  --rawgo-pwa-text: #f8fafc;
  --rawgo-pwa-muted: #94a3b8;
  --rawgo-pwa-accent: #2563eb;
  --rawgo-pwa-success: #10b981;
  --rawgo-pwa-warn: #f59e0b;
  --rawgo-pwa-danger: #ef4444;
}

.rawgo-pwa-sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  margin: -1px;
  overflow: hidden;
  clip: rect(0, 0, 0, 0);
  white-space: nowrap;
  border: 0;
}

.rawgo-pwa-status-bar {
  display: inline-flex;
  align-items: center;
  gap: 0.5rem;
  padding: 0.25rem 0.65rem;
  border-radius: 9999px;
  font-family: system-ui, -apple-system, sans-serif;
  font-size: 0.8125rem;
  font-weight: 600;
  background: var(--rawgo-pwa-surface);
  color: var(--rawgo-pwa-text);
  border: 1px solid var(--rawgo-pwa-border);
}

[data-pwa-status-badge][data-pwa-state="online"] {
  color: var(--rawgo-pwa-success);
}

[data-pwa-status-badge][data-pwa-state="offline"] {
  color: var(--rawgo-pwa-warn);
}

[data-pwa-status-badge][data-pwa-state="conflict"] {
  color: var(--rawgo-pwa-danger);
}

.rawgo-pwa-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-block-size: 24px;
  min-inline-size: 24px;
  padding: 0.375rem 0.75rem;
  border-radius: 0.375rem;
  font-size: 0.8125rem;
  font-weight: 600;
  cursor: pointer;
  border: 1px solid var(--rawgo-pwa-border);
  background: var(--rawgo-pwa-surface);
  color: var(--rawgo-pwa-text);
}

.rawgo-pwa-btn-primary {
  background: var(--rawgo-pwa-accent);
  border-color: var(--rawgo-pwa-accent);
  color: #ffffff;
}

.rawgo-pwa-btn-ghost {
  background: transparent;
  border-color: transparent;
  color: var(--rawgo-pwa-muted);
}

.rawgo-pwa-btn:focus-visible,
.rawgo-pwa-dialog button:focus-visible {
  outline: 2px solid var(--rawgo-pwa-accent);
  outline-offset: 2px;
}

/* Persistent Toast Notification using Popover API */
.rawgo-pwa-toast[popover]:is(:popover-open, .\:popover-open) {
  position: fixed;
  inset: auto 1rem 1rem auto;
  margin: 0;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 1rem;
  max-width: min(28rem, calc(100vw - 2rem));
  padding: 0.75rem 1rem;
  border-radius: 0.5rem;
  background: var(--rawgo-pwa-bg);
  color: var(--rawgo-pwa-text);
  border: 1px solid var(--rawgo-pwa-border);
  box-shadow: 0 10px 25px -5px rgba(0, 0, 0, 0.45);
  z-index: 2147483640;
}

.rawgo-pwa-toast-actions {
  display: inline-flex;
  align-items: center;
  gap: 0.5rem;
}

/* Native Modal Dialogs */
.rawgo-pwa-dialog {
  max-width: min(36rem, calc(100vw - 2rem));
  width: 100%;
  padding: 1.25rem;
  border-radius: 0.75rem;
  border: 1px solid var(--rawgo-pwa-border);
  background: var(--rawgo-pwa-bg);
  color: var(--rawgo-pwa-text);
}

dialog.rawgo-pwa-dialog:modal {
  overscroll-behavior: contain;
}

dialog.rawgo-pwa-dialog::backdrop {
  background: rgba(15, 23, 42, 0.75);
  overflow: hidden;
  overscroll-behavior: contain;
}

.rawgo-pwa-dialog-header h2 {
  margin: 0 0 0.75rem 0;
  font-size: 1.125rem;
}

.rawgo-pwa-dialog-body {
  margin-bottom: 1rem;
  font-size: 0.9375rem;
  line-height: 1.5;
}

.rawgo-pwa-dialog-footer {
  display: flex;
  justify-content: flex-end;
  gap: 0.5rem;
}

.rawgo-pwa-conflict-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(14rem, 1fr));
  gap: 0.75rem;
  margin-top: 0.75rem;
}

.rawgo-pwa-conflict-grid pre {
  padding: 0.5rem;
  border-radius: 0.375rem;
  background: var(--rawgo-pwa-surface);
  overflow-x: auto;
  font-size: 0.75rem;
}
`)
}

// RenderOfflineHTML returns a self-contained, accessible HTML document served as the navigation
// fallback when the client is offline and a requested page is not cached.
func RenderOfflineHTML(appName, scope, endpoint, version, themeColor string) []byte {
	if appName == "" {
		appName = "RawGo Application"
	}
	if scope == "" {
		scope = "/"
	}
	if themeColor == "" {
		themeColor = "#0f172a"
	}
	safeName := html.EscapeString(appName)
	safeScope := html.EscapeString(scope)
	safeEndpoint := html.EscapeString(endpoint)
	safeVer := html.EscapeString(version)
	safeColor := html.EscapeString(themeColor)

	doc := fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta name="theme-color" content="%s">
  <title>Offline — %s</title>
  <link rel="stylesheet" href="%s/client.css">
  <style>
    body {
      margin: 0;
      min-height: 100vh;
      display: grid;
      place-items: center;
      padding: 1.5rem;
      font-family: system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
      background: #0f172a;
      color: #f8fafc;
    }
    main {
      max-width: 32rem;
      width: 100%%;
      padding: 2rem;
      border-radius: 0.75rem;
      background: #1e293b;
      border: 1px solid #334155;
    }
    h1 { margin-top: 0; font-size: 1.5rem; }
    p { color: #cbd5e1; line-height: 1.6; }
    .actions { display: flex; gap: 0.75rem; margin-top: 1.5rem; flex-wrap: wrap; }
    a.rawgo-pwa-btn { text-decoration: none; }
  </style>
</head>
<body>
  <main>
    <div class="rawgo-pwa-status-bar">
      <span data-pwa-status-badge data-pwa-state="offline">Offline Mode</span>
      <span>• %s</span>
    </div>
    <h1>You are currently offline</h1>
    <p>
      <strong>%s</strong> cannot reach the server right now, and this page is not stored in your local offline cache.
    </p>
    <p>
      Any approved operations you queued in the offline outbox remain safely stored in your browser and will synchronize when connectivity returns.
    </p>
    <div class="actions">
      <a class="rawgo-pwa-btn rawgo-pwa-btn-primary" href="%s">Return to Home Shell</a>
      <button type="button" class="rawgo-pwa-btn" id="rawgo-pwa-offline-retry">Retry Connection</button>
    </div>
  </main>
  <script>
    document.getElementById('rawgo-pwa-offline-retry')?.addEventListener('click', () => {
      window.location.reload();
    });
  </script>
</body>
</html>
`, safeColor, safeName, safeEndpoint, safeVer, safeName, safeScope)
	return []byte(doc)
}
