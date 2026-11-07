'use strict';

import { boundedInteger, cloneBounded, randomId, safeUrl, withTimeout } from '../shared/safe.js';

export const LIVE_UPLOAD_STATE = Object.freeze({
  CREATED: 'created', NEGOTIATING: 'negotiating', UPLOADING: 'uploading', PAUSED: 'paused', FINALIZING: 'finalizing', COMPLETE: 'complete', FAILED: 'failed', CANCELLED: 'cancelled',
});

export class LiveUploadManager {
  constructor(options = {}) {
    this.engine = options.engine || null;
    this.lifecycle = options.lifecycle || null;
    this.diagnostics = options.diagnostics || null;
    this.negotiateEndpoint = options.negotiateEndpoint || '/__live/uploads/negotiate';
    this.finalizeEndpoint = options.finalizeEndpoint || '/__live/uploads/finalize';
    this.maxFiles = boundedInteger(options.maxFiles, 16, 1, 10_000);
    this.maxFileBytes = boundedInteger(options.maxFileBytes, 100 * 1024 * 1024, 1, Number.MAX_SAFE_INTEGER);
    this.chunkBytes = boundedInteger(options.chunkBytes, 5 * 1024 * 1024, 64 * 1024, 100 * 1024 * 1024);
    this.timeoutMs = boundedInteger(options.timeoutMs, 120_000, 1_000, 60 * 60_000);
    this.allowedTypes = options.allowedTypes ? new Set(options.allowedTypes.map(String)) : null;
    this.allowedExtensions = options.allowedExtensions ? new Set(options.allowedExtensions.map((value) => String(value).toLowerCase())) : null;
    this.tasks = new Map();
    this.closed = false;
  }

  create(files, options = {}) {
    if (this.closed) throw Object.assign(new Error('Upload manager is closed.'), { code: 'LIVE_UPLOAD_MANAGER_CLOSED' });
    const list = Array.from(files || []);
    if (!list.length) throw Object.assign(new Error('At least one file is required.'), { code: 'LIVE_UPLOAD_FILES_REQUIRED' });
    if (list.length > (options.maxFiles || this.maxFiles)) throw Object.assign(new Error('Upload file-count limit exceeded.'), { code: 'LIVE_UPLOAD_FILE_COUNT_LIMIT' });
    for (const file of list) this.validateFile(file, options);
    const task = new UploadTask(this, list, options);
    this.tasks.set(task.id, task);
    this.diagnostics?.inc?.('upload_tasks_total');
    void this.lifecycle?.emit?.('upload:created', task.snapshot());
    return task;
  }

  validateFile(file, options = {}) {
    if (!file || typeof file.size !== 'number') throw Object.assign(new Error('Upload entry is not a File or Blob.'), { code: 'LIVE_UPLOAD_FILE_INVALID' });
    const maxBytes = options.maxFileBytes || this.maxFileBytes;
    if (file.size > maxBytes) throw Object.assign(new Error(`File exceeds ${maxBytes} bytes: ${file.name || 'blob'}`), { code: 'LIVE_UPLOAD_FILE_SIZE_LIMIT' });
    const allowedTypes = options.allowedTypes ? new Set(options.allowedTypes) : this.allowedTypes;
    if (allowedTypes && file.type && !allowedTypes.has(file.type)) throw Object.assign(new Error(`File type is not allowed: ${file.type}`), { code: 'LIVE_UPLOAD_TYPE_DENIED' });
    const allowedExtensions = options.allowedExtensions ? new Set(options.allowedExtensions.map((value) => String(value).toLowerCase())) : this.allowedExtensions;
    const extension = String(file.name || '').includes('.') ? `.${String(file.name).split('.').pop().toLowerCase()}` : '';
    if (allowedExtensions && extension && !allowedExtensions.has(extension)) throw Object.assign(new Error(`File extension is not allowed: ${extension}`), { code: 'LIVE_UPLOAD_EXTENSION_DENIED' });
    return true;
  }

  get(id) { return this.tasks.get(String(id)) || null; }
  remove(id) { const task = this.tasks.get(String(id)); if (!task) return false; task.cancel('removed'); this.tasks.delete(String(id)); return true; }
  snapshot() { return Array.from(this.tasks.values(), (task) => task.snapshot()); }
  close() { this.closed = true; for (const task of this.tasks.values()) task.cancel('manager-closed'); this.tasks.clear(); }
}

class UploadTask {
  constructor(manager, files, options) {
    this.manager = manager;
    this.id = options.id || randomId('upload');
    this.files = files;
    this.options = options;
    this.state = LIVE_UPLOAD_STATE.CREATED;
    this.progress = 0;
    this.loaded = 0;
    this.total = files.reduce((sum, file) => sum + file.size, 0);
    this.results = [];
    this.error = null;
    this.controller = new AbortController();
    this.listeners = new Map();
    this.createdAt = Date.now();
    this.updatedAt = Date.now();
    this.promise = null;
  }

  on(event, listener) { let set = this.listeners.get(String(event)); if (!set) this.listeners.set(String(event), set = new Set()); set.add(listener); return () => set.delete(listener); }
  emit(event, detail) { for (const listener of this.listeners.get(String(event)) || []) { try { listener(detail, this); } catch {} } }

  start() {
    if (this.promise) return this.promise;
    this.promise = this.run();
    return this.promise;
  }

  async run() {
    try {
      this.transition(LIVE_UPLOAD_STATE.NEGOTIATING);
      const grant = await this.negotiate();
      this.transition(LIVE_UPLOAD_STATE.UPLOADING);
      for (let index = 0; index < this.files.length; index++) this.results.push(await this.uploadFile(this.files[index], grant.files?.[index] || grant, index));
      this.transition(LIVE_UPLOAD_STATE.FINALIZING);
      const result = await this.finalize(grant);
      this.transition(LIVE_UPLOAD_STATE.COMPLETE);
      this.emit('complete', result);
      await this.manager.lifecycle?.emit?.('upload:complete', this.snapshot());
      this.manager.diagnostics?.inc?.('upload_complete_total');
      return result;
    } catch (error) {
      if (this.state === LIVE_UPLOAD_STATE.CANCELLED) throw error;
      this.error = error;
      this.transition(LIVE_UPLOAD_STATE.FAILED);
      this.emit('error', error);
      this.manager.diagnostics?.inc?.('upload_failed_total');
      await this.manager.lifecycle?.emit?.('upload:failed', { ...this.snapshot(), error: error?.message || String(error) });
      throw error;
    }
  }

  async negotiate() {
    const metadata = [];
    for (const file of this.files) metadata.push({ name: file.name || 'blob', size: file.size, type: file.type || 'application/octet-stream', lastModified: file.lastModified || null, checksum: this.options.checksum === false ? null : await sha256(file, this.controller.signal) });
    const endpoint = safeUrl(this.options.negotiateEndpoint || this.manager.negotiateEndpoint, { sameOrigin: this.options.sameOrigin !== false });
    const response = await withTimeout((signal) => fetch(endpoint, {
      method: 'POST', credentials: 'same-origin', headers: { 'content-type': 'application/json', ...(this.options.headers || {}) },
      body: JSON.stringify({ taskId: this.id, componentId: this.options.componentId || null, definition: this.options.definition || 'default', files: metadata }), signal,
    }), this.options.timeoutMs || this.manager.timeoutMs, { signal: this.controller.signal, code: 'LIVE_UPLOAD_NEGOTIATE_TIMEOUT' });
    if (!response.ok) throw Object.assign(new Error(`Upload negotiation failed (${response.status}).`), { code: 'LIVE_UPLOAD_NEGOTIATE_FAILED', status: response.status });
    const grant = await response.json();
    if (!grant || typeof grant !== 'object') throw Object.assign(new Error('Upload grant is invalid.'), { code: 'LIVE_UPLOAD_GRANT_INVALID' });
    return grant;
  }

  async uploadFile(file, grant, index) {
    const chunkSize = boundedInteger(grant.chunkBytes || this.options.chunkBytes, this.manager.chunkBytes, 64 * 1024, 100 * 1024 * 1024);
    const multipart = grant.multipart === true || file.size > chunkSize;
    if (!multipart) return await this.uploadPart(file, grant.url || grant.uploadUrl, grant, index, 0, file.size);
    const parts = [];
    let partNumber = 1;
    for (let start = 0; start < file.size; start += chunkSize, partNumber++) {
      const end = Math.min(file.size, start + chunkSize);
      const partGrant = grant.parts?.[partNumber - 1] || grant;
      parts.push(await this.uploadPart(file.slice(start, end), partGrant.url || partGrant.uploadUrl || grant.url, { ...grant, ...partGrant, partNumber }, index, start, end));
    }
    return { file: file.name || 'blob', parts, uploadId: grant.uploadId || null };
  }

  async uploadPart(blob, urlValue, grant, fileIndex, start, end) {
    if (!urlValue) throw Object.assign(new Error('Upload grant does not include a destination URL.'), { code: 'LIVE_UPLOAD_URL_REQUIRED' });
    const url = safeUrl(urlValue, { sameOrigin: grant.allowCrossOrigin === true ? false : this.options.sameOrigin !== false });
    const before = this.files.slice(0, fileIndex).reduce((sum, file) => sum + file.size, 0) + start;
    const response = await uploadWithProgress(url, blob, {
      method: grant.method || 'PUT', headers: grant.headers || {}, signal: this.controller.signal,
      onProgress: (loaded) => { this.loaded = before + loaded; this.progress = this.total ? Math.min(1, this.loaded / this.total) : 1; this.updatedAt = Date.now(); this.emit('progress', this.snapshot()); },
    });
    if (!response.ok) throw Object.assign(new Error(`Upload transfer failed (${response.status}).`), { code: 'LIVE_UPLOAD_TRANSFER_FAILED', status: response.status });
    return { partNumber: grant.partNumber || 1, start, end, etag: response.headers?.get?.('etag') || null, status: response.status };
  }

  async finalize(grant) {
    const endpoint = safeUrl(grant.finalizeUrl || this.options.finalizeEndpoint || this.manager.finalizeEndpoint, { sameOrigin: this.options.sameOrigin !== false });
    const response = await fetch(endpoint, {
      method: 'POST', credentials: 'same-origin', headers: { 'content-type': 'application/json', ...(this.options.headers || {}) },
      body: JSON.stringify({ taskId: this.id, uploadId: grant.uploadId || null, definition: this.options.definition || 'default', results: this.results }), signal: this.controller.signal,
    });
    if (!response.ok) throw Object.assign(new Error(`Upload finalization failed (${response.status}).`), { code: 'LIVE_UPLOAD_FINALIZE_FAILED', status: response.status });
    return await response.json().catch(() => ({ ok: true, taskId: this.id }));
  }

  cancel(reason = 'upload-cancelled') { if ([LIVE_UPLOAD_STATE.COMPLETE, LIVE_UPLOAD_STATE.CANCELLED].includes(this.state)) return false; this.state = LIVE_UPLOAD_STATE.CANCELLED; this.controller.abort(Object.assign(new Error(reason), { code: 'LIVE_UPLOAD_CANCELLED' })); this.emit('cancel', this.snapshot()); return true; }
  retry() { if (this.state !== LIVE_UPLOAD_STATE.FAILED) return this.promise; this.controller = new AbortController(); this.promise = null; this.error = null; this.results = []; this.loaded = 0; this.progress = 0; this.state = LIVE_UPLOAD_STATE.CREATED; return this.start(); }
  transition(state) { this.state = state; this.updatedAt = Date.now(); this.emit('state', this.snapshot()); }
  snapshot() { return { id: this.id, state: this.state, progress: this.progress, loaded: this.loaded, total: this.total, files: this.files.map((file) => ({ name: file.name || 'blob', size: file.size, type: file.type || null })), results: cloneBounded(this.results, { maxBytes: 512 * 1024 }), error: this.error?.message || null, createdAt: this.createdAt, updatedAt: this.updatedAt }; }
}

async function uploadWithProgress(url, blob, options) {
  if (typeof XMLHttpRequest === 'function') {
    return await new Promise((resolve, reject) => {
      const request = new XMLHttpRequest();
      request.open(options.method || 'PUT', url.href, true);
      for (const [name, value] of Object.entries(options.headers || {})) request.setRequestHeader(name, value);
      request.upload.onprogress = (event) => { if (event.lengthComputable) options.onProgress?.(event.loaded, event.total); };
      request.onerror = () => reject(Object.assign(new Error('Upload network error.'), { code: 'LIVE_UPLOAD_NETWORK_ERROR' }));
      request.onabort = () => reject(options.signal?.reason || Object.assign(new Error('Upload aborted.'), { code: 'LIVE_UPLOAD_CANCELLED' }));
      request.onload = () => resolve({ ok: request.status >= 200 && request.status < 300, status: request.status, headers: { get(name) { return request.getResponseHeader(name); } } });
      const abort = () => request.abort();
      options.signal?.addEventListener?.('abort', abort, { once: true });
      request.send(blob);
    });
  }
  const response = await fetch(url, { method: options.method || 'PUT', headers: options.headers || {}, body: blob, signal: options.signal });
  options.onProgress?.(blob.size, blob.size);
  return response;
}

async function sha256(blob, signal) {
  if (!globalThis.crypto?.subtle || typeof blob.arrayBuffer !== 'function') return null;
  if (signal?.aborted) throw signal.reason;
  const digest = await crypto.subtle.digest('SHA-256', await blob.arrayBuffer());
  return Array.from(new Uint8Array(digest), (byte) => byte.toString(16).padStart(2, '0')).join('');
}

export default LiveUploadManager;
