
'use strict';

class TrustedValue {
  constructor(value, metadata = null) { this.value = String(value ?? ''); this.metadata = metadata ? { ...metadata } : null; }
  toString() { return this.value; }
  valueOf() { return this.value; }
  [Symbol.toPrimitive]() { return this.value; }
}
export class TrustedHtml extends TrustedValue { constructor(value, metadata) { super(value, metadata); this.__rnTrustedHtml = true; Object.freeze(this); } }
export class TrustedModule extends TrustedValue { constructor(value, metadata) { super(value, metadata); this.__rnTrustedModule = true; Object.freeze(this); } }
export class TrustedStyle extends TrustedValue { constructor(value, metadata) { super(value, metadata); this.__rnTrustedStyle = true; Object.freeze(this); } }
export class TrustedUrl extends TrustedValue { constructor(value, metadata) { super(value, metadata); this.__rnTrustedUrl = true; Object.freeze(this); } }
export function isTrustedHtml(value) { return value instanceof TrustedHtml || value?.__rnTrustedHtml === true || value?.__rnSafeHtml === 1; }
export function isTrustedModule(value) { return value instanceof TrustedModule || value?.__rnTrustedModule === true; }
export function isTrustedStyle(value) { return value instanceof TrustedStyle || value?.__rnTrustedStyle === true; }
export function isTrustedUrl(value) { return value instanceof TrustedUrl || value?.__rnTrustedUrl === true; }
