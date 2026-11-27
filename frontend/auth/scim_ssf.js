'use strict';

/**
 * Zero-dependency RFC 7643 / RFC 7644 SCIM 2.0 Directory Client, Filter & PatchOp Builders,
 * and RFC 8417 / RFC 8935 / RFC 8936 OpenID Shared Signals Framework (SSF) + CAEP/RISC
 * Receiver Client (`@rawgo/frontend/auth` v1.11.0).
 *
 * Pure vanilla ES2022 + native WebCrypto (`globalThis.crypto.subtle`) — 0 npm dependencies,
 * 0 `node:*` runtime imports, inert on module import.
 */

import {
  bytesToBase64URL,
} from './passkeys.js';

import {
  SECURITY_EVENT_TOKEN_TYP,
  CAEP_EVENT_SESSION_REVOKED,
  CAEP_EVENT_TOKEN_CLAIMS_CHANGE,
  CAEP_EVENT_CREDENTIAL_CHANGE,
  CAEP_EVENT_ASSURANCE_LEVEL_CHANGE,
  CAEP_EVENT_DEVICE_COMPLIANCE_CHANGE,
  verifySecurityEventToken,
} from './openid4vci_tokenexchange_caep.js';

// SCIM 2.0 Media Type & Core Schema URIs (RFC 7643 / RFC 7644)
export const SCIM_MEDIA_TYPE = 'application/scim+json';
export const SCIM_SCHEMA_USER = 'urn:ietf:params:scim:schemas:core:2.0:User';
export const SCIM_SCHEMA_ENTERPRISE_USER = 'urn:ietf:params:scim:schemas:extension:enterprise:2.0:User';
export const SCIM_SCHEMA_GROUP = 'urn:ietf:params:scim:schemas:core:2.0:Group';
export const SCIM_SCHEMA_LIST_RESPONSE = 'urn:ietf:params:scim:api:messages:2.0:ListResponse';
export const SCIM_SCHEMA_PATCH_OP = 'urn:ietf:params:scim:api:messages:2.0:PatchOp';
export const SCIM_SCHEMA_BULK_REQUEST = 'urn:ietf:params:scim:api:messages:2.0:BulkRequest';
export const SCIM_SCHEMA_BULK_RESPONSE = 'urn:ietf:params:scim:api:messages:2.0:BulkResponse';
export const SCIM_SCHEMA_ERROR = 'urn:ietf:params:scim:api:messages:2.0:Error';

// OpenID RISC 1.0 Event Type URIs
export const RISC_EVENT_ACCOUNT_DISABLED = 'https://schemas.openid.net/secevent/risc/event-type/account-disabled';
export const RISC_EVENT_ACCOUNT_ENABLED = 'https://schemas.openid.net/secevent/risc/event-type/account-enabled';
export const RISC_EVENT_ACCOUNT_PURGED = 'https://schemas.openid.net/secevent/risc/event-type/account-purged';
export const RISC_EVENT_CREDENTIAL_COMPROMISE = 'https://schemas.openid.net/secevent/risc/event-type/credential-compromise';
export const RISC_EVENT_SESSIONS_REVOKED = 'https://schemas.openid.net/secevent/risc/event-type/sessions-revoked';

export {
  SECURITY_EVENT_TOKEN_TYP,
  CAEP_EVENT_SESSION_REVOKED,
  CAEP_EVENT_TOKEN_CLAIMS_CHANGE,
  CAEP_EVENT_CREDENTIAL_CHANGE,
  CAEP_EVENT_ASSURANCE_LEVEL_CHANGE,
  CAEP_EVENT_DEVICE_COMPLIANCE_CHANGE,
  verifySecurityEventToken,
};

const EVENT_SHORT_NAME_TO_URI = Object.freeze({
  'session-revoked': CAEP_EVENT_SESSION_REVOKED,
  'sessions-revoked': RISC_EVENT_SESSIONS_REVOKED,
  'token-claims-change': CAEP_EVENT_TOKEN_CLAIMS_CHANGE,
  'credential-change': CAEP_EVENT_CREDENTIAL_CHANGE,
  'assurance-level-change': CAEP_EVENT_ASSURANCE_LEVEL_CHANGE,
  'device-compliance-change': CAEP_EVENT_DEVICE_COMPLIANCE_CHANGE,
  'account-disabled': RISC_EVENT_ACCOUNT_DISABLED,
  'account-enabled': RISC_EVENT_ACCOUNT_ENABLED,
  'account-purged': RISC_EVENT_ACCOUNT_PURGED,
  'credential-compromise': RISC_EVENT_CREDENTIAL_COMPROMISE,
});

const EVENT_URI_TO_SHORT_NAME = Object.freeze(
  Object.fromEntries(Object.entries(EVENT_SHORT_NAME_TO_URI).map(([short, uri]) => [uri, short])),
);

const SCIM_ATTR_PATH_RE = /^[A-Za-z][A-Za-z0-9_.:/-]*(?:\.[A-Za-z][A-Za-z0-9_-]*)*$/;
const SCIM_COMPARE_OPS = new Set(['eq', 'ne', 'co', 'sw', 'ew', 'gt', 'ge', 'lt', 'le']);

const utf8Encoder = new TextEncoder();

function isPlainObject(v) {
  return Boolean(v) && typeof v === 'object' && !Array.isArray(v);
}

function resolveFetch(fetchOverride) {
  const fn = fetchOverride || globalThis.fetch;
  if (typeof fn !== 'function') {
    throw new Error('Fetch API (globalThis.fetch) is required');
  }
  return fn;
}

function resolveCrypto(cryptoOverride) {
  const c = cryptoOverride || globalThis.crypto;
  if (!c || !c.subtle) {
    throw new Error('WebCrypto API (globalThis.crypto.subtle) is required');
  }
  return c;
}

function validateAttrPath(attrPath) {
  const trimmed = typeof attrPath === 'string' ? attrPath.trim() : '';
  if (!trimmed || !SCIM_ATTR_PATH_RE.test(trimmed)) {
    throw new Error(`Invalid SCIM attribute path "${attrPath}"`);
  }
  return trimmed;
}

function serializeSCIMFilterLiteral(value) {
  if (value === null) return 'null';
  if (typeof value === 'boolean') return value ? 'true' : 'false';
  if (typeof value === 'number') {
    if (!Number.isFinite(value)) {
      throw new Error('SCIM numeric filter literal must be finite');
    }
    return String(value);
  }
  if (value instanceof Date) {
    if (Number.isNaN(value.getTime())) {
      throw new Error('Invalid Date in SCIM filter literal');
    }
    return JSON.stringify(value.toISOString());
  }
  if (typeof value === 'string') {
    return JSON.stringify(value);
  }
  throw new Error(`Unsupported SCIM filter literal type "${typeof value}"`);
}

// ============================================================================
// 1. SCIM 2.0 Errors, Filter Builder & PatchOp Builder (RFC 7644)
// ============================================================================

export class SCIMRequestError extends Error {
  constructor(message, { status = 400, scimType = '', detail = '', responseBody = null } = {}) {
    super(message);
    this.name = 'SCIMRequestError';
    this.status = status;
    this.scimType = scimType;
    this.detail = detail || message;
    this.responseBody = responseBody;
  }
}

export class SCIMPreconditionError extends SCIMRequestError {
  constructor(message = 'SCIM resource ETag precondition failed (HTTP 412)', options = {}) {
    super(message, { ...options, status: 412, scimType: options.scimType || 'versionMismatch' });
    this.name = 'SCIMPreconditionError';
  }
}

/**
 * Fluent, injection-safe RFC 7644 §3.4.2.2 SCIM Filter AST & Query Builder.
 */
export class SCIMFilterBuilder {
  constructor() {
    this._tokens = [];
  }

  static create() {
    return new SCIMFilterBuilder();
  }

  static sub(callbackOrBuilder) {
    if (callbackOrBuilder instanceof SCIMFilterBuilder) {
      return callbackOrBuilder.build();
    }
    if (typeof callbackOrBuilder === 'function') {
      const child = new SCIMFilterBuilder();
      const maybeResult = callbackOrBuilder(child);
      return (maybeResult instanceof SCIMFilterBuilder ? maybeResult : child).build();
    }
    if (typeof callbackOrBuilder === 'string' && callbackOrBuilder.trim()) {
      return callbackOrBuilder.trim();
    }
    throw new Error('Expected SCIMFilterBuilder callback or instance');
  }

  _pushExpr(expr, defaultCombinator = 'and') {
    if (this._tokens.length > 0) {
      const last = this._tokens[this._tokens.length - 1];
      if (last !== 'and' && last !== 'or' && last !== 'not') {
        this._tokens.push(defaultCombinator);
      }
    }
    this._tokens.push(expr);
    return this;
  }

  compare(attrPath, op, value) {
    const normalizedOp = String(op || '').trim().toLowerCase();
    if (!SCIM_COMPARE_OPS.has(normalizedOp)) {
      throw new Error(`Unsupported SCIM filter comparison operator "${op}"`);
    }
    const attr = validateAttrPath(attrPath);
    const literal = serializeSCIMFilterLiteral(value);
    return this._pushExpr(`${attr} ${normalizedOp} ${literal}`);
  }

  eq(attrPath, value) {
    return this.compare(attrPath, 'eq', value);
  }

  ne(attrPath, value) {
    return this.compare(attrPath, 'ne', value);
  }

  co(attrPath, value) {
    return this.compare(attrPath, 'co', value);
  }

  sw(attrPath, value) {
    return this.compare(attrPath, 'sw', value);
  }

  ew(attrPath, value) {
    return this.compare(attrPath, 'ew', value);
  }

  gt(attrPath, value) {
    return this.compare(attrPath, 'gt', value);
  }

  ge(attrPath, value) {
    return this.compare(attrPath, 'ge', value);
  }

  lt(attrPath, value) {
    return this.compare(attrPath, 'lt', value);
  }

  le(attrPath, value) {
    return this.compare(attrPath, 'le', value);
  }

  pr(attrPath) {
    const attr = validateAttrPath(attrPath);
    return this._pushExpr(`${attr} pr`);
  }

  and(subFilter) {
    if (this._tokens.length === 0) {
      throw new Error('Cannot place "and" at the start of a SCIM filter');
    }
    const last = this._tokens[this._tokens.length - 1];
    if (last === 'and' || last === 'or' || last === 'not') {
      throw new Error(`Cannot place "and" immediately after "${last}"`);
    }
    this._tokens.push('and');
    if (subFilter !== undefined) {
      this._tokens.push(`(${SCIMFilterBuilder.sub(subFilter)})`);
    }
    return this;
  }

  or(subFilter) {
    if (this._tokens.length === 0) {
      throw new Error('Cannot place "or" at the start of a SCIM filter');
    }
    const last = this._tokens[this._tokens.length - 1];
    if (last === 'and' || last === 'or' || last === 'not') {
      throw new Error(`Cannot place "or" immediately after "${last}"`);
    }
    this._tokens.push('or');
    if (subFilter !== undefined) {
      this._tokens.push(`(${SCIMFilterBuilder.sub(subFilter)})`);
    }
    return this;
  }

  not(subFilter) {
    if (this._tokens.length > 0) {
      const last = this._tokens[this._tokens.length - 1];
      if (last !== 'and' && last !== 'or') {
        this._tokens.push('and');
      }
    }
    if (subFilter === undefined) {
      this._tokens.push('not');
      return this;
    }
    this._tokens.push(`not (${SCIMFilterBuilder.sub(subFilter)})`);
    return this;
  }

  group(subFilter) {
    return this._pushExpr(`(${SCIMFilterBuilder.sub(subFilter)})`);
  }

  valuePath(attrPath, subFilter) {
    const attr = validateAttrPath(attrPath);
    const inner = SCIMFilterBuilder.sub(subFilter);
    return this._pushExpr(`${attr}[${inner}]`);
  }

  build() {
    if (this._tokens.length === 0) return '';
    const last = this._tokens[this._tokens.length - 1];
    if (last === 'and' || last === 'or' || last === 'not') {
      throw new Error(`Incomplete SCIM filter ending with "${last}"`);
    }
    return this._tokens.join(' ');
  }

  toString() {
    return this.build();
  }
}

/**
 * Fluent RFC 7644 §3.5.2 SCIM `PatchOp` builder.
 */
export class SCIMPatchBuilder {
  constructor() {
    this._operations = [];
  }

  static create() {
    return new SCIMPatchBuilder();
  }

  add(pathOrValue, maybeValue) {
    if (arguments.length === 1 && isPlainObject(pathOrValue)) {
      this._operations.push({ op: 'add', value: structuredClone(pathOrValue) });
      return this;
    }
    const path = typeof pathOrValue === 'string' ? pathOrValue.trim() : '';
    if (!path) {
      throw new Error('SCIMPatchBuilder.add requires a path string or a plain object value');
    }
    if (maybeValue === undefined) {
      throw new Error(`SCIMPatchBuilder.add("${path}") requires a value`);
    }
    this._operations.push({ op: 'add', path, value: structuredClone(maybeValue) });
    return this;
  }

  replace(pathOrValue, maybeValue) {
    if (arguments.length === 1 && isPlainObject(pathOrValue)) {
      this._operations.push({ op: 'replace', value: structuredClone(pathOrValue) });
      return this;
    }
    const path = typeof pathOrValue === 'string' ? pathOrValue.trim() : '';
    if (!path) {
      throw new Error('SCIMPatchBuilder.replace requires a path string or a plain object value');
    }
    if (maybeValue === undefined) {
      throw new Error(`SCIMPatchBuilder.replace("${path}") requires a value`);
    }
    this._operations.push({ op: 'replace', path, value: structuredClone(maybeValue) });
    return this;
  }

  remove(path) {
    const normalized = typeof path === 'string' ? path.trim() : '';
    if (!normalized) {
      throw new Error('SCIMPatchBuilder.remove requires a non-empty target path');
    }
    this._operations.push({ op: 'remove', path: normalized });
    return this;
  }

  activate() {
    return this.replace('active', true);
  }

  deactivate() {
    return this.replace('active', false);
  }

  addGroupMember(userId, display) {
    if (typeof userId !== 'string' || !userId.trim()) {
      throw new Error('addGroupMember requires a non-empty userId');
    }
    const member = { value: userId.trim() };
    if (typeof display === 'string' && display.trim()) {
      member.display = display.trim();
    }
    return this.add('members', [member]);
  }

  removeGroupMember(userId) {
    if (typeof userId !== 'string' || !userId.trim()) {
      throw new Error('removeGroupMember requires a non-empty userId');
    }
    return this.remove(`members[value eq ${JSON.stringify(userId.trim())}]`);
  }

  build() {
    if (this._operations.length === 0) {
      throw new Error('SCIM PatchOp requires at least one operation');
    }
    return {
      schemas: [SCIM_SCHEMA_PATCH_OP],
      Operations: this._operations.map((op) => structuredClone(op)),
    };
  }

  toJSON() {
    return this.build();
  }
}

// ============================================================================
// 2. SCIM 2.0 Enterprise Directory Client (`SCIMDirectoryClient`)
// ============================================================================

export class SCIMDirectoryClient {
  constructor(options = {}) {
    const baseUrl = typeof options.baseUrl === 'string' ? options.baseUrl.trim().replace(/\/+$/, '') : '';
    if (!baseUrl) {
      throw new Error('SCIMDirectoryClient requires baseUrl (e.g. "https://idp.example.com/scim/v2")');
    }
    this.baseUrl = baseUrl;
    this.accessToken = options.accessToken || null;
    this.getAccessToken = typeof options.getAccessToken === 'function' ? options.getAccessToken : null;
    this.defaultHeaders = isPlainObject(options.headers) ? { ...options.headers } : {};
    this._fetch = resolveFetch(options.fetch);
    this._etags = new Map();
  }

  _etagKey(resourceType, id) {
    return `${resourceType}:${id}`;
  }

  getCachedETag(resourceType, id) {
    return this._etags.get(this._etagKey(resourceType, id)) || null;
  }

  setCachedETag(resourceType, id, etag) {
    if (id && typeof etag === 'string' && etag.trim()) {
      this._etags.set(this._etagKey(resourceType, id), etag.trim());
    }
  }

  _recordResourceETag(resourceType, resource, responseHeaders) {
    if (!isPlainObject(resource) || typeof resource.id !== 'string' || !resource.id) {
      return;
    }
    const headerETag = responseHeaders?.get?.('etag') || responseHeaders?.get?.('ETag') || '';
    const metaVersion = isPlainObject(resource.meta) && typeof resource.meta.version === 'string'
      ? resource.meta.version
      : '';
    const effective = headerETag || metaVersion;
    if (effective) {
      this.setCachedETag(resourceType, resource.id, effective);
    }
  }

  async _buildHeaders({ hasBody = false, ifMatch = undefined, extraHeaders = null } = {}) {
    const headers = {
      Accept: SCIM_MEDIA_TYPE,
      ...this.defaultHeaders,
      ...(extraHeaders || {}),
    };
    if (hasBody) {
      headers['Content-Type'] = SCIM_MEDIA_TYPE;
    }
    const token = this.getAccessToken ? await this.getAccessToken() : this.accessToken;
    if (token) {
      headers.Authorization = `Bearer ${token}`;
    }
    if (typeof ifMatch === 'string' && ifMatch.trim()) {
      headers['If-Match'] = ifMatch.trim();
    }
    return headers;
  }

  async _request(method, relativePath, { query = null, body = undefined, ifMatch = undefined, headers: extraHeaders = null } = {}) {
    let url = `${this.baseUrl}${relativePath.startsWith('/') ? relativePath : `/${relativePath}`}`;
    if (isPlainObject(query)) {
      const search = new URLSearchParams();
      for (const [k, v] of Object.entries(query)) {
        if (v !== undefined && v !== null && v !== '') {
          search.set(k, String(v));
        }
      }
      const qs = search.toString();
      if (qs) {
        url += (url.includes('?') ? '&' : '?') + qs;
      }
    }

    const hasBody = body !== undefined;
    const headers = await this._buildHeaders({ hasBody, ifMatch, extraHeaders });
    const resp = await this._fetch(url, {
      method,
      headers,
      body: hasBody ? JSON.stringify(body) : undefined,
    });

    if (resp.status === 204) {
      return { status: 204, headers: resp.headers, data: null };
    }

    const rawText = await resp.text();
    let parsed = null;
    if (rawText && rawText.trim()) {
      try {
        parsed = JSON.parse(rawText);
      } catch {
        parsed = null;
      }
    }

    if (!resp.ok) {
      const detail = isPlainObject(parsed) && typeof parsed.detail === 'string'
        ? parsed.detail
        : `SCIM ${method} ${relativePath} failed with HTTP ${resp.status}`;
      const scimType = isPlainObject(parsed) && typeof parsed.scimType === 'string' ? parsed.scimType : '';
      if (resp.status === 412) {
        throw new SCIMPreconditionError(detail, { scimType, detail, responseBody: parsed });
      }
      throw new SCIMRequestError(detail, {
        status: resp.status,
        scimType,
        detail,
        responseBody: parsed,
      });
    }

    return { status: resp.status, headers: resp.headers, data: parsed };
  }

  async getServiceProviderConfig() {
    const { data } = await this._request('GET', '/ServiceProviderConfig');
    return data;
  }

  async getSchemas() {
    const { data } = await this._request('GET', '/Schemas');
    return data;
  }

  async getResourceTypes() {
    const { data } = await this._request('GET', '/ResourceTypes');
    return data;
  }

  async listUsers(options = {}) {
    const filterStr = options.filter instanceof SCIMFilterBuilder
      ? options.filter.build()
      : (typeof options.filter === 'string' ? options.filter.trim() : '');
    const query = {
      filter: filterStr || undefined,
      startIndex: options.startIndex,
      count: options.count,
      sortBy: options.sortBy,
      sortOrder: options.sortOrder,
      attributes: Array.isArray(options.attributes) ? options.attributes.join(',') : options.attributes,
      excludedAttributes: Array.isArray(options.excludedAttributes)
        ? options.excludedAttributes.join(',')
        : options.excludedAttributes,
    };
    const { data } = await this._request('GET', '/Users', { query, headers: options.headers });
    if (isPlainObject(data) && Array.isArray(data.Resources)) {
      for (const user of data.Resources) {
        this._recordResourceETag('Users', user, null);
      }
    }
    return data;
  }

  async getUser(id, options = {}) {
    if (!id) throw new Error('getUser requires a user id');
    const { data, headers } = await this._request('GET', `/Users/${encodeURIComponent(id)}`, {
      headers: options.headers,
    });
    this._recordResourceETag('Users', data, headers);
    return data;
  }

  async createUser(userResource, options = {}) {
    if (!isPlainObject(userResource)) {
      throw new Error('createUser requires a user object');
    }
    const payload = {
      schemas: Array.isArray(userResource.schemas) && userResource.schemas.length > 0
        ? userResource.schemas
        : [SCIM_SCHEMA_USER],
      ...userResource,
    };
    const { data, headers } = await this._request('POST', '/Users', {
      body: payload,
      headers: options.headers,
    });
    this._recordResourceETag('Users', data, headers);
    return data;
  }

  async replaceUser(id, userResource, options = {}) {
    if (!id) throw new Error('replaceUser requires a user id');
    if (!isPlainObject(userResource)) throw new Error('replaceUser requires a user object');
    const ifMatch = options.ifMatch === false
      ? undefined
      : (options.ifMatch || options.etag || this.getCachedETag('Users', id) || undefined);
    const payload = {
      schemas: Array.isArray(userResource.schemas) && userResource.schemas.length > 0
        ? userResource.schemas
        : [SCIM_SCHEMA_USER],
      ...userResource,
    };
    const { data, headers } = await this._request('PUT', `/Users/${encodeURIComponent(id)}`, {
      body: payload,
      ifMatch,
      headers: options.headers,
    });
    this._recordResourceETag('Users', data, headers);
    return data;
  }

  async patchUser(id, patchBuilderOrBody, options = {}) {
    if (!id) throw new Error('patchUser requires a user id');
    const body = patchBuilderOrBody instanceof SCIMPatchBuilder
      ? patchBuilderOrBody.build()
      : isPlainObject(patchBuilderOrBody) && Array.isArray(patchBuilderOrBody.Operations)
        ? {
          schemas: Array.isArray(patchBuilderOrBody.schemas) && patchBuilderOrBody.schemas.length > 0
            ? patchBuilderOrBody.schemas
            : [SCIM_SCHEMA_PATCH_OP],
          Operations: patchBuilderOrBody.Operations,
        }
        : null;
    if (!body) {
      throw new Error('patchUser requires a SCIMPatchBuilder or { Operations: [...] } payload');
    }
    const ifMatch = options.ifMatch === false
      ? undefined
      : (options.ifMatch || options.etag || this.getCachedETag('Users', id) || undefined);
    const { data, headers } = await this._request('PATCH', `/Users/${encodeURIComponent(id)}`, {
      body,
      ifMatch,
      headers: options.headers,
    });
    this._recordResourceETag('Users', data, headers);
    return data;
  }

  async deleteUser(id, options = {}) {
    if (!id) throw new Error('deleteUser requires a user id');
    const ifMatch = options.ifMatch === false
      ? undefined
      : (options.ifMatch || options.etag || undefined);
    await this._request('DELETE', `/Users/${encodeURIComponent(id)}`, {
      ifMatch,
      headers: options.headers,
    });
    this._etags.delete(this._etagKey('Users', id));
    return true;
  }

  async listGroups(options = {}) {
    const filterStr = options.filter instanceof SCIMFilterBuilder
      ? options.filter.build()
      : (typeof options.filter === 'string' ? options.filter.trim() : '');
    const { data } = await this._request('GET', '/Groups', {
      query: {
        filter: filterStr || undefined,
        startIndex: options.startIndex,
        count: options.count,
      },
      headers: options.headers,
    });
    if (isPlainObject(data) && Array.isArray(data.Resources)) {
      for (const grp of data.Resources) {
        this._recordResourceETag('Groups', grp, null);
      }
    }
    return data;
  }

  async createGroup(groupResource, options = {}) {
    if (!isPlainObject(groupResource)) {
      throw new Error('createGroup requires a group object');
    }
    const payload = {
      schemas: Array.isArray(groupResource.schemas) && groupResource.schemas.length > 0
        ? groupResource.schemas
        : [SCIM_SCHEMA_GROUP],
      ...groupResource,
    };
    const { data, headers } = await this._request('POST', '/Groups', {
      body: payload,
      headers: options.headers,
    });
    this._recordResourceETag('Groups', data, headers);
    return data;
  }

  async patchGroup(id, patchBuilderOrBody, options = {}) {
    if (!id) throw new Error('patchGroup requires a group id');
    const body = patchBuilderOrBody instanceof SCIMPatchBuilder
      ? patchBuilderOrBody.build()
      : patchBuilderOrBody;
    const ifMatch = options.ifMatch === false
      ? undefined
      : (options.ifMatch || options.etag || this.getCachedETag('Groups', id) || undefined);
    const { data, headers } = await this._request('PATCH', `/Groups/${encodeURIComponent(id)}`, {
      body,
      ifMatch,
      headers: options.headers,
    });
    this._recordResourceETag('Groups', data, headers);
    return data;
  }

  async bulk(operations, options = {}) {
    const opsArray = Array.isArray(operations)
      ? operations
      : isPlainObject(operations) && Array.isArray(operations.Operations)
        ? operations.Operations
        : null;
    if (!opsArray || opsArray.length === 0) {
      throw new Error('bulk requires a non-empty Operations array');
    }
    const payload = {
      schemas: [SCIM_SCHEMA_BULK_REQUEST],
      Operations: opsArray,
    };
    if (typeof options.failOnErrors === 'number' && options.failOnErrors >= 0) {
      payload.failOnErrors = Math.floor(options.failOnErrors);
    }
    const { data } = await this._request('POST', '/Bulk', {
      body: payload,
      headers: options.headers,
    });
    if (isPlainObject(data) && Array.isArray(data.Operations)) {
      for (const opRes of data.Operations) {
        if (typeof opRes.location === 'string' && typeof opRes.version === 'string') {
          const match = /\/(Users|Groups)\/([^/?#]+)$/.exec(opRes.location);
          if (match) {
            this.setCachedETag(match[1], decodeURIComponent(match[2]), opRes.version);
          }
        }
      }
    }
    return data;
  }
}

// ============================================================================
// 3. RFC 8417 / RFC 8935 / RFC 8936 SSF Receiver Client (`SSFReceiverClient`)
// ============================================================================

/**
 * Signs an RFC 8417 Security Event Token (`typ: "secevent+jwt"`) using native WebCrypto
 * (`Ed25519` -> `EdDSA` or `ECDSA P-256` -> `ES256`), explicitly forbidding `exp` claims.
 */
export async function signSecurityEventToken(claims, signingKey, options = {}) {
  const cryptoImpl = resolveCrypto(options.crypto);
  if (!isPlainObject(claims)) {
    throw new Error('signSecurityEventToken requires a claims object');
  }
  if ('exp' in claims && claims.exp !== undefined && claims.exp !== null) {
    throw new Error('RFC 8417 §2.2: exp claim is disallowed in Security Event Token');
  }
  if (typeof claims.jti !== 'string' || !claims.jti.trim()) {
    throw new Error('SET requires non-empty jti');
  }
  if (typeof claims.iss !== 'string' || !claims.iss.trim()) {
    throw new Error('SET requires non-empty iss');
  }
  if (!claims.aud || (Array.isArray(claims.aud) && claims.aud.length === 0)) {
    throw new Error('SET requires aud');
  }
  if (!isPlainObject(claims.events) || Object.keys(claims.events).length === 0) {
    throw new Error('SET requires non-empty events map');
  }

  let privateKey = signingKey;
  let alg = options.alg || '';

  if (privateKey && typeof privateKey === 'object' && privateKey.privateKey) {
    privateKey = privateKey.privateKey;
  }

  if (privateKey && typeof privateKey === 'object' && privateKey.type === 'private' && privateKey.algorithm) {
    const keyAlgName = privateKey.algorithm.name;
    if (keyAlgName === 'Ed25519') {
      alg = 'EdDSA';
    } else if (keyAlgName === 'ECDSA') {
      alg = 'ES256';
    } else {
      throw new Error(`Unsupported WebCrypto signing key algorithm "${keyAlgName}"`);
    }
  } else if (isPlainObject(privateKey) && typeof privateKey.kty === 'string') {
    if (privateKey.kty === 'OKP' && privateKey.crv === 'Ed25519') {
      alg = 'EdDSA';
      privateKey = await cryptoImpl.subtle.importKey('jwk', privateKey, { name: 'Ed25519' }, false, ['sign']);
    } else if (privateKey.kty === 'EC' && privateKey.crv === 'P-256') {
      alg = 'ES256';
      privateKey = await cryptoImpl.subtle.importKey(
        'jwk',
        privateKey,
        { name: 'ECDSA', namedCurve: 'P-256' },
        false,
        ['sign'],
      );
    } else {
      throw new Error('Unsupported JWK private key for SET signing');
    }
  } else {
    throw new Error('signSecurityEventToken requires a WebCrypto CryptoKey or private JWK');
  }

  const header = {
    alg,
    typ: SECURITY_EVENT_TOKEN_TYP,
  };
  if (typeof options.kid === 'string' && options.kid.trim()) {
    header.kid = options.kid.trim();
  }

  const payload = {
    iat: typeof claims.iat === 'number' ? claims.iat : Math.floor(Date.now() / 1000),
    ...claims,
  };

  const encodedHeader = bytesToBase64URL(utf8Encoder.encode(JSON.stringify(header)));
  const encodedPayload = bytesToBase64URL(utf8Encoder.encode(JSON.stringify(payload)));
  const signingInput = utf8Encoder.encode(`${encodedHeader}.${encodedPayload}`);

  const signParams = alg === 'EdDSA' ? { name: 'Ed25519' } : { name: 'ECDSA', hash: 'SHA-256' };
  const sigBuf = await cryptoImpl.subtle.sign(signParams, privateKey, signingInput);
  const encodedSig = bytesToBase64URL(new Uint8Array(sigBuf));
  return `${encodedHeader}.${encodedPayload}.${encodedSig}`;
}

function normalizeEventSelector(eventName) {
  const trimmed = typeof eventName === 'string' ? eventName.trim() : '';
  if (!trimmed) {
    throw new Error('Event type or short name must be a non-empty string');
  }
  if (trimmed === '*') return '*';
  return EVENT_SHORT_NAME_TO_URI[trimmed] || trimmed;
}

/**
 * OpenID Shared Signals Framework (SSF) & RISC Receiver Client supporting:
 * - Native `crypto.subtle` Ed25519 (`EdDSA`) & ECDSA P-256 (`ES256`) SET verification
 * - RFC 8936 Poll-Based Delivery (`pollEvents`) with deterministic automatic `ack` & `setErrs` queue
 * - RFC 8935 Push Delivery ingestion (`receivePushEvent`)
 * - Reactive event listener dispatch for CAEP & RISC events (`session-revoked`, `account-disabled`, etc.)
 */
export class SSFReceiverClient {
  constructor(options = {}) {
    this.pollEndpoint = typeof options.pollEndpoint === 'string' ? options.pollEndpoint.trim() : '';
    this.streamId = typeof options.streamId === 'string' ? options.streamId.trim() : '';
    this.accessToken = options.accessToken || null;
    this.getAccessToken = typeof options.getAccessToken === 'function' ? options.getAccessToken : null;
    this.verificationKey = options.verificationKey || null;
    this.jwks = options.jwks || null;
    this.expectedIssuer = options.expectedIssuer || undefined;
    this.expectedAudience = options.expectedAudience || undefined;
    this.clockSkewSeconds = typeof options.clockSkewSeconds === 'number' ? options.clockSkewSeconds : 60;
    this.flushAckImmediately = Boolean(options.flushAckImmediately);
    this.sessionGuard = options.sessionGuard || null;
    this.defaultHeaders = isPlainObject(options.headers) ? { ...options.headers } : {};
    this._crypto = options.crypto || undefined;
    this._fetch = options.fetch ? resolveFetch(options.fetch) : null;

    this._pendingAcks = new Set();
    this._pendingSetErrs = new Map();
    this._processedJtis = new Set();
    this._listeners = new Map();
  }

  getPendingAcks() {
    return [...this._pendingAcks];
  }

  getPendingSetErrs() {
    return Object.fromEntries(this._pendingSetErrs);
  }

  on(eventName, listener) {
    if (typeof listener !== 'function') {
      throw new TypeError('SSFReceiverClient.on requires a listener function');
    }
    const key = normalizeEventSelector(eventName);
    let bucket = this._listeners.get(key);
    if (!bucket) {
      bucket = new Set();
      this._listeners.set(key, bucket);
    }
    bucket.add(listener);
    return () => this.off(eventName, listener);
  }

  once(eventName, listener) {
    if (typeof listener !== 'function') {
      throw new TypeError('SSFReceiverClient.once requires a listener function');
    }
    const wrapper = (detail) => {
      this.off(eventName, wrapper);
      listener(detail);
    };
    return this.on(eventName, wrapper);
  }

  off(eventName, listener) {
    const key = normalizeEventSelector(eventName);
    const bucket = this._listeners.get(key);
    if (!bucket) return false;
    const deleted = bucket.delete(listener);
    if (bucket.size === 0) {
      this._listeners.delete(key);
    }
    return deleted;
  }

  onAny(listener) {
    return this.on('*', listener);
  }

  _dispatchVerifiedSet(verifiedSet) {
    const duplicate = this._processedJtis.has(verifiedSet.jti);
    if (!duplicate) {
      this._processedJtis.add(verifiedSet.jti);
    }

    let guardState = null;
    if (this.sessionGuard && typeof this.sessionGuard.ingestVerifiedSET === 'function') {
      guardState = this.sessionGuard.ingestVerifiedSET(verifiedSet);
    }

    const dispatched = [];
    for (const [eventUri, payload] of Object.entries(verifiedSet.events || {})) {
      const shortName = EVENT_URI_TO_SHORT_NAME[eventUri] || null;
      const detail = {
        jti: verifiedSet.jti,
        eventUri,
        eventType: shortName || eventUri,
        payload,
        sub_id: verifiedSet.sub_id || null,
        sub: verifiedSet.sub || null,
        iss: verifiedSet.iss,
        aud: verifiedSet.aud,
        iat: verifiedSet.iat,
        toe: verifiedSet.toe ?? null,
        txn: verifiedSet.txn ?? null,
        duplicate,
        guardState,
        set: verifiedSet,
      };
      dispatched.push(detail);

      if (!duplicate) {
        const specific = this._listeners.get(eventUri);
        if (specific) {
          for (const fn of [...specific]) {
            fn(detail);
          }
        }
        const wildcard = this._listeners.get('*');
        if (wildcard) {
          for (const fn of [...wildcard]) {
            fn(detail);
          }
        }
      }
    }

    return { duplicate, guardState, dispatched };
  }

  async verifySecurityEventToken(tokenStr, overrides = {}) {
    return verifySecurityEventToken(tokenStr, {
      verificationKey: overrides.verificationKey ?? this.verificationKey,
      jwks: overrides.jwks ?? this.jwks,
      expectedIssuer: overrides.expectedIssuer ?? this.expectedIssuer,
      expectedAudience: overrides.expectedAudience ?? this.expectedAudience,
      allowExpClaim: Boolean(overrides.allowExpClaim),
      clockSkewSeconds: overrides.clockSkewSeconds ?? this.clockSkewSeconds,
      nowSeconds: overrides.nowSeconds,
      crypto: overrides.crypto ?? this._crypto,
    });
  }

  async receivePushEvent(rawSetJwt, overrides = {}) {
    const verified = await this.verifySecurityEventToken(rawSetJwt, overrides);
    const dispatchResult = this._dispatchVerifiedSet(verified);
    return {
      status: 202,
      verifiedSet: verified,
      ...dispatchResult,
    };
  }

  async _postPollRequest(endpoint, bodyObj, extraHeaders = null, fetchOverride = null) {
    const fetchImpl = fetchOverride ? resolveFetch(fetchOverride) : (this._fetch || resolveFetch());
    const headers = {
      'Content-Type': 'application/json',
      Accept: 'application/json',
      ...this.defaultHeaders,
      ...(extraHeaders || {}),
    };
    const token = this.getAccessToken ? await this.getAccessToken() : this.accessToken;
    if (token) {
      headers.Authorization = `Bearer ${token}`;
    }
    const resp = await fetchImpl(endpoint, {
      method: 'POST',
      headers,
      body: JSON.stringify(bodyObj),
    });
    const parsed = await resp.json().catch(() => ({}));
    if (!resp.ok) {
      const err = new Error(parsed.description || parsed.err || `SSF poll failed with HTTP ${resp.status}`);
      err.code = parsed.err || 'ssf_poll_error';
      err.status = resp.status;
      throw err;
    }
    return parsed;
  }

  async flushAcks(options = {}) {
    const endpoint = options.pollEndpoint || this.pollEndpoint;
    if (!endpoint) {
      throw new Error('SSFReceiverClient.flushAcks requires pollEndpoint');
    }
    const ackToSend = [...this._pendingAcks];
    const errsToSend = Object.fromEntries(this._pendingSetErrs);
    if (ackToSend.length === 0 && Object.keys(errsToSend).length === 0) {
      return { acked: [], setErrs: {} };
    }

    const reqBody = {
      returnImmediately: true,
      maxEvents: 0,
    };
    const streamId = options.streamId ?? this.streamId;
    if (streamId) reqBody.stream_id = streamId;
    if (ackToSend.length > 0) reqBody.ack = ackToSend;
    if (Object.keys(errsToSend).length > 0) reqBody.setErrs = errsToSend;

    await this._postPollRequest(endpoint, reqBody, options.headers, options.fetch);
    for (const jti of ackToSend) this._pendingAcks.delete(jti);
    for (const jti of Object.keys(errsToSend)) this._pendingSetErrs.delete(jti);
    return { acked: ackToSend, setErrs: errsToSend };
  }

  async pollEvents(options = {}) {
    const endpoint = options.pollEndpoint || this.pollEndpoint;
    if (!endpoint) {
      throw new Error('SSFReceiverClient.pollEvents requires pollEndpoint');
    }

    const outgoingAckSet = new Set(this._pendingAcks);
    if (Array.isArray(options.ack)) {
      for (const jti of options.ack) {
        if (typeof jti === 'string' && jti.trim()) outgoingAckSet.add(jti.trim());
      }
    }
    const outgoingAck = [...outgoingAckSet];

    const outgoingErrs = {
      ...Object.fromEntries(this._pendingSetErrs),
      ...(isPlainObject(options.setErrs) ? options.setErrs : {}),
    };

    const reqBody = {
      returnImmediately: options.returnImmediately !== undefined ? Boolean(options.returnImmediately) : true,
    };
    const streamId = options.streamId ?? this.streamId;
    if (streamId) reqBody.stream_id = streamId;
    if (outgoingAck.length > 0) reqBody.ack = outgoingAck;
    if (Object.keys(outgoingErrs).length > 0) reqBody.setErrs = outgoingErrs;
    if (typeof options.maxEvents === 'number' && options.maxEvents >= 0) {
      reqBody.maxEvents = Math.floor(options.maxEvents);
    }

    const body = await this._postPollRequest(endpoint, reqBody, options.headers, options.fetch);

    // Outgoing acks & setErrs were accepted by the transmitter
    for (const jti of outgoingAck) this._pendingAcks.delete(jti);
    for (const jti of Object.keys(outgoingErrs)) this._pendingSetErrs.delete(jti);

    const sets = isPlainObject(body.sets) ? body.sets : {};
    const verifiedSets = [];
    const verificationErrors = {};
    const dispatchedEvents = [];

    for (const [jti, rawSet] of Object.entries(sets)) {
      try {
        const verified = await this.verifySecurityEventToken(rawSet, options);
        const ackJti = verified.jti || jti;
        this._pendingAcks.add(ackJti);
        verifiedSets.push(verified);
        const { dispatched } = this._dispatchVerifiedSet(verified);
        dispatchedEvents.push(...dispatched);
      } catch (err) {
        const errPayload = {
          err: String(err?.message || '').includes('signature') ? 'authentication_failed' : 'invalid_request',
          description: err?.message || 'SET verification failed',
        };
        this._pendingSetErrs.set(jti, errPayload);
        verificationErrors[jti] = errPayload;
      }
    }

    const flushImmediate = options.flushAckImmediately ?? this.flushAckImmediately;
    let flushed = null;
    if (flushImmediate && (this._pendingAcks.size > 0 || this._pendingSetErrs.size > 0)) {
      flushed = await this.flushAcks(options);
    }

    return {
      sets,
      verifiedSets,
      dispatchedEvents,
      verificationErrors,
      sentAck: outgoingAck,
      pendingAcks: this.getPendingAcks(),
      flushed,
      moreAvailable: Boolean(body.moreAvailable),
    };
  }
}
