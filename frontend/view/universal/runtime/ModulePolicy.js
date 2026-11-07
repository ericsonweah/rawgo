'use strict';

import { UniversalViewModuleError } from '../errors/UniversalViewBrowserError.js';
import { deepFreeze, utf8Bytes } from '../support/safe.js';

function currentBaseUrl(explicit = null) {
  if (explicit) return String(explicit);
  if (globalThis.document?.baseURI) return String(globalThis.document.baseURI);
  if (globalThis.location?.href) return String(globalThis.location.href);
  return null;
}

function hasPathTraversal(value) {
  let decoded = String(value || '').replaceAll('\\', '/');
  for (let pass = 0; pass < 3; pass++) {
    try {
      const next = decodeURIComponent(decoded);
      if (next === decoded) break;
      decoded = next.replaceAll('\\', '/');
    } catch { break; }
  }
  return decoded.split('/').some((segment) => segment === '..');
}

export class ModulePolicy {
  constructor(options = {}) {
    this.sameOrigin = options.sameOrigin !== false;
    this.allowAliases = options.allowAliases !== false;
    this.allowedPrefixes = Object.freeze([
      ...(options.allowedPrefixes
        || ['#', '/_frontend/', '/_js/', '/_view/', '/__rnv__/views/', '/assets/js/', './', '@rawgo/', '@rawnode/']),
    ]);
    this.allowedOrigins = new Set(options.allowedOrigins || []);
    this.maxSpecifierBytes = Number(options.maxSpecifierBytes) || 2_048;
    this.loader = typeof options.loader === 'function' ? options.loader : null;
    this.baseUrl = currentBaseUrl(options.baseUrl);
    this.requireAuthorization = options.requireAuthorization === true;
    this.authorized = new Set(options.authorizedModules || []);
    this.metrics = {
      validated: 0,
      imported: 0,
      denied: 0,
      failed: 0,
    };
  }

  authorize(specifier) {
    const value = String(specifier || '').trim();
    if (!value) return this;
    this.authorized.add(value);
    try {
      const normalized = this._normalize(value, { authorizeCheck: false });
      this.authorized.add(normalized);
    } catch {}
    return this;
  }

  authorizeMany(specifiers = []) {
    for (const specifier of specifiers || []) this.authorize(specifier);
    return this;
  }

  revoke(specifier) {
    const value = String(specifier || '').trim();
    this.authorized.delete(value);
    try { this.authorized.delete(this._normalize(value, { authorizeCheck: false })); }
    catch {}
    return this;
  }

  isAuthorized(specifier) {
    const value = String(specifier || '').trim();
    if (this.authorized.has(value)) return true;
    try { return this.authorized.has(this._normalize(value, { authorizeCheck: false })); }
    catch { return false; }
  }

  _prefixAllowed(value) {
    return this.allowedPrefixes.some((prefix) => (
      prefix === '#'
        ? value.startsWith('#')
        : value.startsWith(prefix)
    ));
  }

  _normalize(specifier, options = {}) {
    const value = String(specifier || '').trim();
    if (!value || value.includes('\0')) {
      throw new UniversalViewModuleError(
        'Module specifier is empty or invalid.',
        { code: 'UNIVERSAL_VIEW_MODULE_SPECIFIER_INVALID' },
      );
    }
    if (utf8Bytes(value) > this.maxSpecifierBytes) {
      throw new UniversalViewModuleError(
        'Module specifier exceeds the byte limit.',
        {
          code: 'UNIVERSAL_VIEW_MODULE_SPECIFIER_BYTES',
          details: {
            bytes: utf8Bytes(value),
            maxSpecifierBytes: this.maxSpecifierBytes,
          },
        },
      );
    }

    let normalized = value;
    if (value.startsWith('#')) {
      if (!this.allowAliases || !this._prefixAllowed(value)) {
        throw new UniversalViewModuleError(
          `Module alias is denied: ${value}.`,
          { code: 'UNIVERSAL_VIEW_MODULE_ALIAS_DENIED' },
        );
      }
    } else if (
      value.startsWith('/')
      || value.startsWith('./')
      || value.startsWith('../')
    ) {
      if (hasPathTraversal(value)) {
        throw new UniversalViewModuleError(
          `Module path traversal is denied: ${value}.`,
          { code: 'UNIVERSAL_VIEW_MODULE_TRAVERSAL' },
        );
      }
      if (!this._prefixAllowed(value)) {
        throw new UniversalViewModuleError(
          `Module path prefix is denied: ${value}.`,
          { code: 'UNIVERSAL_VIEW_MODULE_PREFIX_DENIED' },
        );
      }
      if (this.baseUrl) normalized = new URL(value, this.baseUrl).href;
      if (this.sameOrigin && globalThis.location?.origin) {
        const resolved = new URL(normalized, globalThis.location.href);
        if (
          resolved.origin !== globalThis.location.origin
          && !this.allowedOrigins.has(resolved.origin)
        ) {
          throw new UniversalViewModuleError(
            'Cross-origin module import is denied.',
            {
              code: 'UNIVERSAL_VIEW_MODULE_CROSS_ORIGIN',
              details: { origin: resolved.origin },
            },
          );
        }
      }
    } else {
      let url;
      try { url = new URL(value, this.baseUrl || undefined); }
      catch (cause) {
        throw new UniversalViewModuleError(
          `Invalid module URL: ${value}.`,
          {
            cause,
            code: 'UNIVERSAL_VIEW_MODULE_URL_INVALID',
          },
        );
      }
      if (
        this.sameOrigin
        && globalThis.location?.origin
        && url.origin !== globalThis.location.origin
        && !this.allowedOrigins.has(url.origin)
      ) {
        throw new UniversalViewModuleError(
          `Cross-origin module is denied: ${url.origin}.`,
          {
            code: 'UNIVERSAL_VIEW_MODULE_CROSS_ORIGIN',
            details: { origin: url.origin },
          },
        );
      }
      normalized = url.href;
    }

    if (
      options.authorizeCheck !== false
      && this.requireAuthorization
      && !this.authorized.has(value)
      && !this.authorized.has(normalized)
    ) {
      throw new UniversalViewModuleError(
        `Module is not authorized by the Universal View descriptor or registry: ${value}.`,
        {
          code: 'UNIVERSAL_VIEW_MODULE_UNAUTHORIZED',
          details: { specifier: value, normalized },
        },
      );
    }
    return normalized;
  }

  validate(specifier) {
    try {
      const value = this._normalize(specifier);
      this.metrics.validated++;
      return value;
    } catch (error) {
      this.metrics.denied++;
      throw error;
    }
  }

  async import(specifier, context = {}) {
    const safe = this.validate(specifier);
    try {
      const module = this.loader
        ? await this.loader(safe, context)
        : await import(safe);
      this.metrics.imported++;
      return module;
    } catch (cause) {
      this.metrics.failed++;
      throw new UniversalViewModuleError(
        `Failed to import Universal View module '${safe}'.`,
        {
          cause,
          code: 'UNIVERSAL_VIEW_MODULE_IMPORT_FAILED',
          descriptorId: context.descriptorId || null,
          details: { specifier: safe },
        },
      );
    }
  }

  snapshot() {
    return deepFreeze({
      sameOrigin: this.sameOrigin,
      allowAliases: this.allowAliases,
      allowedPrefixes: [...this.allowedPrefixes],
      allowedOrigins: [...this.allowedOrigins].sort(),
      maxSpecifierBytes: this.maxSpecifierBytes,
      requireAuthorization: this.requireAuthorization,
      authorized: [...this.authorized].sort(),
      metrics: { ...this.metrics },
    });
  }
}

export default ModulePolicy;
