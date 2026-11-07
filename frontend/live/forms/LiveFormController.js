'use strict';

import { cloneBounded, deletePath, getPath, setPath } from '../shared/safe.js';
import { signal } from '../../reactive/libs/reactivity.js';
import {
  validateFieldSync,
  validateSchemaSync,
} from '../../reactive/core/SchemaValidator.js';

export class LiveFormController {
  constructor(options = {}) {
    this.engine = options.engine || null;
    this.graph = options.graph || null;
    this.lifecycle = options.lifecycle || null;
    this.diagnostics = options.diagnostics || null;
    this.forms = new Map();
    this._boundRoots = new WeakMap();
  }

  _syncSignals(record) {
    if (!record?.signals) return;
    record.signals.values.set(cloneBounded(record.values));
    record.signals.errors.set(cloneBounded(record.errors));
    record.signals.dirty.set(Array.from(record.dirty));
    record.signals.touched.set(Array.from(record.touched));
    record.signals.pending.set(record.pending.size > 0);
    const hasErr = Object.keys(record.errors || {}).some(
      (k) => Array.isArray(record.errors[k]) ? record.errors[k].length > 0 : Boolean(record.errors[k]),
    );
    record.signals.valid.set(!hasErr);
  }

  register(name, options = {}) {
    const id = formId(options.componentId, name);
    if (this.forms.has(id)) {
      const existing = this.forms.get(id);
      if (options.rules && typeof options.rules === 'object') {
        existing.rules = { ...(existing.rules || {}), ...options.rules };
      }
      if (options.submitAction) existing.submitAction = String(options.submitAction);
      if (options.statePath) existing.statePath = String(options.statePath);
      if (options.values && existing.dirty.size === 0) {
        existing.values = cloneBounded(options.values, { maxBytes: options.maxBytes || 512 * 1024 });
        this._syncSignals(existing);
      }
      return this.api(existing);
    }

    const initial = cloneBounded(options.values || options.initial || Object.create(null), {
      maxBytes: options.maxBytes || 512 * 1024,
    });
    const initialErrors = normalizeErrorsMap(options.errors);
    const record = {
      id,
      name: String(name),
      statePath: options.statePath ? String(options.statePath) : String(name),
      submitAction: options.submitAction ? String(options.submitAction) : null,
      componentId: options.componentId || null,
      rules: options.rules && typeof options.rules === 'object' ? { ...options.rules } : Object.create(null),
      labels: options.labels && typeof options.labels === 'object' ? { ...options.labels } : Object.create(null),
      messages: options.messages && typeof options.messages === 'object' ? { ...options.messages } : Object.create(null),
      groups: Array.isArray(options.groups) ? [...options.groups] : [],
      fields: options.fields && typeof options.fields === 'object' ? { ...options.fields } : Object.create(null),
      stopOnFirstError: Boolean(options.stopOnFirstError),
      values: initial,
      initial: cloneBounded(initial),
      errors: initialErrors,
      dirty: new Set(),
      touched: new Set(Object.keys(initialErrors)),
      submitted: Object.keys(initialErrors).length > 0,
      pending: new Set(),
      allowed: options.allowed ? new Set(options.allowed.map(String)) : null,
      revision: options.revision ?? null,
      operationId: null,
      renderId: null,
      controller: null,
      syncMode: options.syncMode || 'submit',
      debounceMs: Number(options.debounceMs) || 250,
      timers: new Map(),
      createdAt: Date.now(),
      updatedAt: Date.now(),
      signals: {
        values: signal(cloneBounded(initial), { global: false }),
        errors: signal(cloneBounded(initialErrors), { global: false }),
        dirty: signal([], { global: false }),
        touched: signal(Object.keys(initialErrors), { global: false }),
        pending: signal(false, { global: false }),
        valid: signal(Object.keys(initialErrors).length === 0, { global: false }),
      },
      apiInstance: null,
    };
    this.forms.set(id, record);
    this._syncAriaInvalid(record);
    return this.api(record);
  }

  api(record) {
    if (record.apiInstance) return record.apiInstance;
    const facade = Object.freeze({
      id: record.id,
      name: record.name,
      signals: record.signals,
      values: () => record.signals.values(),
      errors: () => record.signals.errors(),
      dirty: () => record.signals.dirty(),
      touched: () => record.signals.touched(),
      pending: () => record.signals.pending(),
      valid: () => record.signals.valid(),
      get: (path, fallback) => {
        record.signals.values();
        return getPath(record.values, path, fallback);
      },
      set: (path, value, options) => this.set(record.id, path, value, options),
      touch: (path) => {
        record.touched.add(String(path));
        this._syncSignals(record);
        this._syncAriaInvalid(record);
        return true;
      },
      error: (path) => {
        const currentErrors = record.signals.errors();
        if (!path) return currentErrors;
        const val = getPath(currentErrors, path, null);
        return val ?? currentErrors[String(path)] ?? null;
      },
      firstError: (path = null) => {
        const currentErrors = record.signals.errors();
        if (path) {
          const list = currentErrors[String(path)] || getPath(currentErrors, path, null);
          return Array.isArray(list) ? (list[0] || null) : (list ? String(list) : null);
        }
        for (const list of Object.values(currentErrors || {})) {
          if (Array.isArray(list) && list.length) return list[0];
          if (typeof list === 'string' && list) return list;
        }
        return null;
      },
      validateField: (path) => this.validateField(record.id, path),
      validate: () => this.validate(record.id),
      setErrors: (errors) => this.setErrors(record.id, errors),
      clearErrors: (path) => this.clearErrors(record.id, path),
      reset: (path) => this.reset(record.id, path),
      submit: (action, options) => this.submit(record.id, action || record.submitAction || 'submit', options),
      cancel: () => this.cancel(record.id),
      snapshot: () => {
        record.signals.values();
        record.signals.errors();
        record.signals.pending();
        return publicRecord(record);
      },
    });
    record.apiInstance = facade;
    return facade;
  }

  get(idOrName, componentId = null) {
    return this.forms.get(
      this.forms.has(String(idOrName)) ? String(idOrName) : formId(componentId, idOrName),
    ) || null;
  }

  getApi(idOrName, componentId = null) {
    const record = this.get(idOrName, componentId);
    return record ? this.api(record) : null;
  }

  forComponent(componentId) {
    const out = [];
    for (const record of this.forms.values()) {
      if (record.componentId === componentId) out.push(record);
    }
    return out;
  }

  hydrateFromElement(root, componentId = null) {
    if (!root || typeof root.getAttribute !== 'function') return [];
    const cid = componentId
      || root.getAttribute('data-rawgo-cid')
      || root.getAttribute('data-rawgo-component-id')
      || root.getAttribute('data-rn-cid')
      || root.getAttribute('data-rn-component-id')
      || null;
    const rawForms = root.getAttribute('data-rawgo-forms') || root.getAttribute('data-rn-forms');
    const serverState = readElementServerState(root);
    const hydrated = [];

    if (rawForms) {
      let parsed = null;
      try { parsed = JSON.parse(rawForms); } catch { parsed = null; }
      if (parsed && typeof parsed === 'object') {
        for (const [name, meta] of Object.entries(parsed)) {
          if (!meta || typeof meta !== 'object') continue;
          const statePath = meta.statePath || name;
          const stateValues = serverState && typeof serverState[statePath] === 'object' && serverState[statePath] !== null
            ? serverState[statePath]
            : (meta.initial || {});
          const existing = this.get(name, cid);
          if (!existing) {
            this.register(name, {
              componentId: cid,
              statePath,
              submitAction: meta.submitAction || null,
              rules: meta.rules || {},
              labels: meta.labels || {},
              messages: meta.messages || {},
              groups: meta.groups || [],
              fields: meta.fields || {},
              stopOnFirstError: meta.stopOnFirstError || false,
              initial: meta.initial || stateValues,
              values: stateValues,
              errors: meta.errors || {},
            });
          } else {
            if (meta.rules && typeof meta.rules === 'object') existing.rules = { ...existing.rules, ...meta.rules };
            if (meta.labels && typeof meta.labels === 'object') existing.labels = { ...existing.labels, ...meta.labels };
            if (meta.messages && typeof meta.messages === 'object') existing.messages = { ...existing.messages, ...meta.messages };
            if (Array.isArray(meta.groups)) existing.groups = [...meta.groups];
            if (meta.fields && typeof meta.fields === 'object') existing.fields = { ...existing.fields, ...meta.fields };
            if (meta.submitAction) existing.submitAction = String(meta.submitAction);
            if (existing.dirty.size === 0 && stateValues && typeof stateValues === 'object') {
              existing.values = cloneBounded(stateValues);
            }
            if (meta.errors && Object.keys(meta.errors).length > 0) {
              this.setErrors(existing.id, meta.errors);
            } else {
              this._syncSignals(existing);
              this._syncAriaInvalid(existing, root);
            }
          }
          const rec = this.get(name, cid);
          if (rec) hydrated.push(rec);
        }
      }
    } else if (cid) {
      for (const rec of this.forComponent(cid)) {
        this._syncAriaInvalid(rec, root);
        hydrated.push(rec);
      }
    }

    if (hydrated.length > 0 && typeof root.addEventListener === 'function') {
      this._bindInteractiveValidation(root, cid);
    }
    return hydrated;
  }

  _bindInteractiveValidation(root, componentId) {
    if (this._boundRoots.has(root)) return;
    const resolveFieldTarget = (target) => {
      if (!target || target.nodeType !== 1) return null;
      const tag = String(target.tagName || '').toLowerCase();
      if (tag !== 'input' && tag !== 'textarea' && tag !== 'select') return null;
      if (target.closest?.('[raw-live]') && target.closest('[raw-live]') !== root) return null;

      const explicitForm = target.getAttribute('data-rawgo-form') || target.getAttribute('data-rn-form') || target.closest?.('[data-rawgo-form],[data-rn-form]')?.getAttribute?.('data-rawgo-form') || target.closest?.('[data-rn-form]')?.getAttribute?.('data-rn-form') || null;
      const modelBinding = readControlModelBinding(target);
      const nameAttr = target.getAttribute('name') || '';
      const candidates = this.forComponent(componentId);
      if (!candidates.length) return null;

      if (explicitForm) {
        const rec = this.get(explicitForm, componentId);
        if (rec) {
          const prefix = `${rec.statePath}.`;
          const field = modelBinding.startsWith(prefix)
            ? modelBinding.slice(prefix.length)
            : (nameAttr.startsWith(prefix) ? nameAttr.slice(prefix.length) : (nameAttr || modelBinding));
          if (field) return { record: rec, field };
        }
      }

      for (const rec of candidates) {
        const prefix = `${rec.statePath}.`;
        if (modelBinding.startsWith(prefix)) {
          return { record: rec, field: modelBinding.slice(prefix.length) };
        }
        if (nameAttr.startsWith(prefix)) {
          return { record: rec, field: nameAttr.slice(prefix.length) };
        }
      }

      if (candidates.length === 1) {
        const rec = candidates[0];
        const candidateField = nameAttr || modelBinding;
        if (candidateField && (Object.prototype.hasOwnProperty.call(rec.rules, candidateField) || Object.prototype.hasOwnProperty.call(rec.values, candidateField))) {
          return { record: rec, field: candidateField };
        }
      }
      return null;
    };

    const readControlValue = (el) => {
      if (el.type === 'checkbox') return Boolean(el.checked);
      if (el.type === 'number' || el.type === 'range') {
        return el.value === '' ? '' : Number(el.value);
      }
      return el.value ?? '';
    };

    // Validate on blur (focusout bubbles) to avoid premature warnings while typing
    const onFocusOut = (event) => {
      const match = resolveFieldTarget(event.target);
      if (!match) return;
      const { record, field } = match;
      setPath(record.values, field, readControlValue(event.target));
      record.touched.add(field);
      this.validateField(record.id, field);
    };

    // Reset error states on input as soon as the user attempts a correction
    const onInput = (event) => {
      const match = resolveFieldTarget(event.target);
      if (!match) return;
      const { record, field } = match;
      const val = readControlValue(event.target);
      setPath(record.values, field, val);
      const initial = getPath(record.initial, field);
      if (deepEqual(initial, val)) record.dirty.delete(field);
      else record.dirty.add(field);
      record.updatedAt = Date.now();

      const hasExistingError = Boolean(record.errors[field]?.length);
      if (hasExistingError) {
        delete record.errors[field];
        this._syncAriaInvalid(record, root);
      }
      this._syncSignals(record);
    };

    root.addEventListener('focusout', onFocusOut);
    root.addEventListener('input', onInput);
    this._boundRoots.set(root, () => {
      root.removeEventListener('focusout', onFocusOut);
      root.removeEventListener('input', onInput);
    });
  }

  validateField(idOrName, path, componentId = null) {
    const record = this.get(idOrName, componentId);
    if (!record) return true;
    const key = String(path || '').trim();
    if (!key) return true;
    record.touched.add(key);
    const rules = record.rules?.[key];
    if (!rules) {
      this._syncSignals(record);
      this._syncAriaInvalid(record);
      return true;
    }
    const fieldErrors = validateFieldSync(key, record.values, record.rules || {}, {
      labels: record.labels,
      messages: record.messages,
      fields: record.fields,
      stopOnFirstError: record.stopOnFirstError,
    });
    if (fieldErrors.length === 0) {
      delete record.errors[key];
    } else {
      record.errors[key] = fieldErrors;
    }
    this._syncSignals(record);
    this._syncAriaInvalid(record);
    return fieldErrors.length === 0;
  }

  validate(idOrName, componentId = null) {
    const record = this.get(idOrName, componentId);
    if (!record) return true;
    record.submitted = true;
    for (const key of Object.keys(record.rules || {})) {
      record.touched.add(key);
    }
    const res = validateSchemaSync(record.values, record.rules || {}, {
      labels: record.labels,
      messages: record.messages,
      groups: record.groups,
      fields: record.fields,
      stopOnFirstError: record.stopOnFirstError,
    });
    record.errors = res.valid ? Object.create(null) : { ...res.errors };
    this._syncSignals(record);
    this._syncAriaInvalid(record);
    return res.valid;
  }

  set(idOrName, path, value, options = {}) {
    const record = this.get(idOrName, options.componentId);
    if (!record) throw Object.assign(new Error('Live form is not registered.'), { code: 'LIVE_FORM_UNKNOWN' });
    const key = String(path);
    if (record.allowed && !record.allowed.has(key)) throw Object.assign(new Error(`Form field is not synchronized: ${key}`), { code: 'LIVE_FORM_FIELD_DENIED' });
    setPath(record.values, key, cloneBounded(value, { maxBytes: options.maxBytes || 256 * 1024 }));
    const initial = getPath(record.initial, key);
    if (deepEqual(initial, value)) record.dirty.delete(key); else record.dirty.add(key);
    if (options.touch !== false) record.touched.add(key);
    if (options.clearError !== false && record.errors[key]) {
      delete record.errors[key];
      this._syncAriaInvalid(record);
    }
    record.updatedAt = Date.now();
    this._syncSignals(record);
    if (record.syncMode === 'live' || options.sync === true) void this.sync(record, key, options);
    else if (record.syncMode === 'debounce') {
      clearTimeout(record.timers.get(key));
      record.timers.set(key, setTimeout(() => { record.timers.delete(key); void this.sync(record, key, options); }, record.debounceMs));
    }
    return value;
  }

  async sync(record, path, options = {}) {
    record.pending.add(path);
    this._syncSignals(record);
    try {
      const component = record.componentId ? this.graph?.get?.(record.componentId)?.root : options.component;
      return await this.engine?.call?.(component, options.action || 'syncInput', [path, getPath(record.values, path)], { silent: true });
    } finally {
      record.pending.delete(path);
      this._syncSignals(record);
    }
  }

  setErrors(idOrName, errors, componentId = null) {
    const record = this.get(idOrName, componentId);
    if (!record) return false;
    record.errors = normalizeErrorsMap(errors);
    for (const key of Object.keys(record.errors)) {
      record.touched.add(key);
    }
    record.submitted = Object.keys(record.errors).length > 0 || record.submitted;
    this._syncSignals(record);
    this._syncAriaInvalid(record);
    return true;
  }

  clearErrors(idOrName, path = null, componentId = null) {
    const record = this.get(idOrName, componentId);
    if (!record) return false;
    if (path == null) {
      record.errors = Object.create(null);
      record.submitted = false;
    } else {
      delete record.errors[String(path)];
      deletePath(record.errors, path);
    }
    this._syncSignals(record);
    this._syncAriaInvalid(record);
    return true;
  }

  _syncAriaInvalid(record, explicitRoot = null) {
    const root = explicitRoot || (record.componentId ? this.graph?.get?.(record.componentId)?.root : null);
    if (!root || typeof root.querySelectorAll !== 'function') return;
    const activeErrorKeys = new Set();
    const activeErrorMessages = Object.create(null);
    for (const [key, val] of Object.entries(record.errors || {})) {
      const firstMsg = Array.isArray(val) ? (val[0] || '') : (val ? String(val) : '');
      if (firstMsg && (record.submitted || record.touched.has(key))) {
        activeErrorKeys.add(key);
        activeErrorKeys.add(`${record.statePath}.${key}`);
        activeErrorKeys.add(`${record.name}.${key}`);
        activeErrorMessages[key] = firstMsg;
        activeErrorMessages[`${record.statePath}.${key}`] = firstMsg;
        activeErrorMessages[`${record.name}.${key}`] = firstMsg;
      }
    }
    const knownKeys = new Set([
      ...Object.keys(record.rules || {}),
      ...Object.keys(record.values || {}),
      ...Object.keys(record.errors || {}),
    ]);
    const prefixSet = new Set([`${record.statePath}.`, `${record.name}.`]);

    root.querySelectorAll('input, textarea, select').forEach((control) => {
      if (control.closest?.('[raw-live]') && control.closest('[raw-live]') !== root) return;
      const candidates = [
        control.getAttribute('name'),
        readControlModelBinding(control),
        control.getAttribute('data-rawgo-field'),
        control.getAttribute('data-rn-field'),
      ].filter(Boolean);
      if (!candidates.length) return;

      let belongsToForm = false;
      for (const attrVal of candidates) {
        for (const pfx of prefixSet) {
          if (attrVal.startsWith(pfx)) belongsToForm = true;
        }
        if (knownKeys.has(attrVal)) belongsToForm = true;
      }
      if (!belongsToForm) return;

      const isInvalid = candidates.some((attrVal) => activeErrorKeys.has(attrVal));
      if (isInvalid) {
        control.setAttribute('aria-invalid', 'true');
        control.setAttribute('data-user-invalid', 'true');
      } else {
        control.removeAttribute('aria-invalid');
        control.removeAttribute('data-user-invalid');
      }
    });

    root.querySelectorAll('[data-rawgo-field-error],[data-rn-field-error]').forEach((errEl) => {
      if (errEl.closest?.('[raw-live]') && errEl.closest('[raw-live]') !== root) return;
      const key = errEl.getAttribute('data-rawgo-field-error') || errEl.getAttribute('data-rn-field-error') || '';
      if (!key) return;
      let belongs = knownKeys.has(key);
      for (const pfx of prefixSet) {
        if (key.startsWith(pfx)) belongs = true;
      }
      if (!belongs) return;
      const msg = activeErrorMessages[key] || '';
      if ('textContent' in errEl) errEl.textContent = msg;
      if (msg) {
        errEl.removeAttribute('hidden');
      } else {
        errEl.setAttribute('hidden', '');
      }
    });
  }

  reconcileResponse(componentId, response = {}, explicitRoot = null) {
    if (!componentId || !response || typeof response !== 'object') return false;
    const forms = this.forComponent(componentId);
    if (!forms.length) return false;
    const opId = response.operationId || response.actionId || null;
    const serverData = response.data ?? response.snapshot?.data ?? null;

    for (const record of forms) {
      if (opId && record.operationId === opId) {
        record.pending.delete('$submit');
        record.operationId = null;
        record.renderId = null;
        record.controller = null;
      }

      if (serverData && typeof serverData[record.statePath] === 'object' && serverData[record.statePath] !== null) {
        const nextValues = serverData[record.statePath];
        const scopedErrors = response.formErrors?.[record.name] || extractScopedValidationErrors(record, response.validationErrors);
        if (!scopedErrors || Object.keys(scopedErrors).length === 0) {
          this.settle(record.id, nextValues, response.revision ?? response.componentRevision ?? null);
          record.errors = Object.create(null);
          record.submitted = false;
        } else {
          record.values = cloneBounded(nextValues);
          this.setErrors(record.id, scopedErrors);
        }
      } else if (response.formErrors?.[record.name]) {
        this.setErrors(record.id, response.formErrors[record.name]);
      } else if (response.validationErrors) {
        const scoped = extractScopedValidationErrors(record, response.validationErrors);
        if (Object.keys(scoped).length > 0) this.setErrors(record.id, scoped);
      } else if (response.status === 'acknowledged') {
        record.errors = Object.create(null);
        record.submitted = false;
      }

      this._syncSignals(record);
      this._syncAriaInvalid(record, explicitRoot);
    }
    return true;
  }

  reset(idOrName, path = null, componentId = null) {
    const record = this.get(idOrName, componentId);
    if (!record) return false;
    if (path == null) {
      record.values = cloneBounded(record.initial);
      record.dirty.clear();
      record.touched.clear();
      record.errors = Object.create(null);
      record.submitted = false;
    } else {
      setPath(record.values, path, cloneBounded(getPath(record.initial, path)));
      record.dirty.delete(String(path));
      record.touched.delete(String(path));
      delete record.errors[String(path)];
      deletePath(record.errors, path);
    }
    this._syncSignals(record);
    this._syncAriaInvalid(record);
    return true;
  }

  async submit(idOrName, action = 'submit', options = {}) {
    const record = this.get(idOrName, options.componentId);
    if (!record) throw Object.assign(new Error('Live form is not registered.'), { code: 'LIVE_FORM_UNKNOWN' });
    if (options.validate !== false && Object.keys(record.rules || {}).length > 0) {
      const ok = this.validate(record.id);
      if (!ok) {
        await this.lifecycle?.emit?.('form:validation:failed', {
          formId: record.id,
          componentId: record.componentId,
          errors: cloneBounded(record.errors),
        });
        return { ok: false, valid: false, errors: cloneBounded(record.errors) };
      }
    }
    if (record.controller) record.controller.abort('superseded-submit');
    record.controller = new AbortController();
    record.operationId = options.operationId || null;
    record.pending.add('$submit');
    this._syncSignals(record);
    this.diagnostics?.inc?.('form_submit_total');
    await this.lifecycle?.emit?.('form:submit:before', { formId: record.id, componentId: record.componentId });

    let dispatchedAsyncOperation = false;
    try {
      const component = record.componentId ? this.graph?.get?.(record.componentId)?.root : options.component;
      const result = await this.engine?.call?.(
        component,
        action || record.submitAction || 'submit',
        [cloneBounded(record.values)],
        { ...options, signal: record.controller.signal },
      );
      if (result && typeof result === 'object' && result.operationId && result.admitted !== false && !result.values && !result.data && !result.errors) {
        record.operationId = result.operationId;
        record.renderId = result.renderId || null;
        dispatchedAsyncOperation = Boolean(record.componentId && this.graph?.get?.(record.componentId));
      } else {
        if (result?.errors) this.setErrors(record.id, result.errors);
        if (result?.data || result?.values) this.settle(record.id, result.data || result.values, result.revision);
      }
      await this.lifecycle?.emit?.('form:submit:after', { formId: record.id, ok: true });
      return result;
    } catch (error) {
      if (error?.errors) this.setErrors(record.id, error.errors);
      await this.lifecycle?.emit?.('form:submit:after', { formId: record.id, ok: false, error: error?.message || String(error) });
      throw error;
    } finally {
      if (!dispatchedAsyncOperation) {
        record.pending.delete('$submit');
        record.controller = null;
        this._syncSignals(record);
      }
    }
  }

  settle(idOrName, values, revision = null, componentId = null) {
    const record = this.get(idOrName, componentId);
    if (!record) return false;
    record.values = cloneBounded(values || Object.create(null));
    record.initial = cloneBounded(record.values);
    record.dirty.clear();
    record.revision = revision ?? record.revision;
    this._syncSignals(record);
    return true;
  }

  cancel(idOrName, componentId = null) {
    const record = this.get(idOrName, componentId);
    if (!record) return false;
    const hadInflight = Boolean(record.controller || record.operationId);
    if (record.operationId) {
      try { this.engine?.cancelAction?.(record.operationId); } catch {}
      record.operationId = null;
      record.renderId = null;
    }
    if (record.controller) {
      record.controller.abort('form-cancelled');
      record.controller = null;
    }
    record.pending.delete('$submit');
    this._syncSignals(record);
    return hadInflight;
  }

  remove(idOrName, componentId = null) {
    const record = this.get(idOrName, componentId);
    if (!record) return false;
    this.cancel(record.id);
    for (const timer of record.timers.values()) clearTimeout(timer);
    if (record.signals) {
      for (const sig of Object.values(record.signals)) {
        try { sig.dispose?.(); } catch {}
      }
    }
    return this.forms.delete(record.id);
  }

  removeComponent(componentId, root = null) {
    if (root && this._boundRoots.has(root)) {
      try { this._boundRoots.get(root)?.(); } catch {}
      this._boundRoots.delete(root);
    }
    if (!componentId) return 0;
    let count = 0;
    for (const record of Array.from(this.forms.values())) {
      if (record.componentId === componentId) {
        this.remove(record.id);
        count++;
      }
    }
    return count;
  }

  snapshot() {
    return Array.from(this.forms.values(), publicRecord);
  }

  close() {
    for (const id of Array.from(this.forms.keys())) this.remove(id);
  }
}

function normalizeErrorsMap(errors) {
  const out = Object.create(null);
  if (!errors || typeof errors !== 'object') return out;
  for (const [key, val] of Object.entries(errors)) {
    if (key === '__proto__' || key === 'prototype' || key === 'constructor') continue;
    if (Array.isArray(val)) {
      const msgs = val.map((v) => String(v)).filter(Boolean);
      if (msgs.length) out[key] = msgs;
    } else if (typeof val === 'string' && val) {
      out[key] = [val];
    }
  }
  return out;
}

function extractScopedValidationErrors(record, validationErrors) {
  const out = Object.create(null);
  if (!validationErrors || typeof validationErrors !== 'object') return out;
  const prefixes = [`${record.statePath}.`, `${record.name}.`];
  for (const [key, msgs] of Object.entries(validationErrors)) {
    let matched = false;
    for (const pfx of prefixes) {
      if (key.startsWith(pfx)) {
        out[key.slice(pfx.length)] = Array.isArray(msgs) ? [...msgs] : [String(msgs)];
        matched = true;
        break;
      }
    }
    if (!matched && (Object.prototype.hasOwnProperty.call(record.rules || {}, key) || Object.prototype.hasOwnProperty.call(record.values || {}, key))) {
      out[key] = Array.isArray(msgs) ? [...msgs] : [String(msgs)];
    }
  }
  return out;
}

function readControlModelBinding(control) {
  if (!control || typeof control.getAttribute !== 'function') return '';
  const direct = control.getAttribute('rn-model')
    || control.getAttribute('raw-model')
    || control.getAttribute('r-model');
  if (direct) return direct;
  const attrs = control.attributes;
  if (attrs && typeof attrs.length === 'number') {
    for (let i = 0; i < attrs.length; i++) {
      const attr = attrs[i];
      const n = String(attr?.name || '');
      if (n.startsWith('rn-model.') || n.startsWith('raw-model.') || n.startsWith('r-model.')) {
        return String(attr.value || '');
      }
    }
  } else if (attrs && typeof attrs[Symbol.iterator] === 'function') {
    for (const attr of attrs) {
      const n = String(attr?.name || '');
      if (n.startsWith('rn-model.') || n.startsWith('raw-model.') || n.startsWith('r-model.')) {
        return String(attr.value || '');
      }
    }
  }
  return '';
}

function readElementServerState(root) {
  const snap = root.getAttribute?.('raw-snapshot');
  if (snap) {
    try {
      const parsed = JSON.parse(snap);
      if (parsed?.data && typeof parsed.data === 'object') return parsed.data;
    } catch {}
  }
  const rawData = root.getAttribute?.('raw-data');
  if (rawData) {
    try {
      const parsed = JSON.parse(rawData);
      if (parsed && typeof parsed === 'object') return parsed;
    } catch {}
  }
  return null;
}

function formId(componentId, name) {
  return `${componentId || 'global'}:${String(name || 'form')}`;
}

function publicRecord(record) {
  const errors = cloneBounded(record.errors);
  return {
    id: record.id,
    name: record.name,
    componentId: record.componentId,
    values: cloneBounded(record.values),
    data: cloneBounded(record.values),
    errors,
    dirty: Array.from(record.dirty),
    touched: Array.from(record.touched),
    pending: Array.from(record.pending),
    valid: Object.keys(errors || {}).length === 0,
    revision: record.revision,
    updatedAt: record.updatedAt,
  };
}

function deepEqual(a, b) {
  try { return JSON.stringify(a) === JSON.stringify(b); } catch { return Object.is(a, b); }
}

export default LiveFormController;
