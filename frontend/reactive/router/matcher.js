
// NEW
/* eslint-env browser */
"use strict";

// resources/assets/js/reactive/router/matcher.js

/**
 * Tiny route compiler/matcher with ranking.
 * Supports: static, :param, :param?, trailing splat '*', and '(.*)' catch-all.
 */

function trimSlashes(s) {
  return (s || '').replace(/\/+$/,'').replace(/^\/+/, '');
}

function joinPaths(parentFull, childPath) {
  const a = (parentFull || '').replace(/\/+$/,'');
  const b = (childPath || '').replace(/^\/+/,'');
  const out = (a ? a + '/' : '/') + b;
  return out === '//' ? '/' : out.replace(/\/+$/,'') || '/';
}

export function normalizeBase(base) {
  if (!base) return '';
  return base.endsWith('/') ? base.slice(0, -1) : base;
}

function segScore(seg) {
  if (seg === '*') return -10;                 // worst
  if (seg === '(.*)') return -9;
  if (/^:.+\?$/.test(seg)) return 0;          // optional param
  if (/^:/.test(seg)) return 1;               // dynamic
  return 2;                                   // static
}

function rankPath(pattern) {
  const parts = trimSlashes(pattern).split('/').filter(Boolean);
  let score = 0;
  for (let i=0;i<parts.length;i++) score += segScore(parts[i]);
  return { len: parts.length, score };
}

function compilePattern(pattern) {
  // Build regex + keys
  const parts = trimSlashes(pattern).split('/').filter(Boolean);
  const keys = [];
  let rx = '^';
  if (parts.length === 0) {
    rx += '/?$';
    return { re: new RegExp(rx), keys };
  }
  for (let i=0;i<parts.length;i++) {
    rx += '/';
    const seg = parts[i];
    if (seg === '*') {
      keys.push('*');
      rx += '(.*)?';
      break; // trailing only
    } else if (seg === '(.*)') {
      keys.push('*');
      rx += '(.*)';
      break;
    } else if (seg.startsWith(':')) {
      const opt = seg.endsWith('?');
      const name = seg.replace(/^:/,'').replace(/\?$/,'');
      keys.push(name);
      if (opt) rx += '(?:([^/]+))?';
      else rx += '([^/]+)';
    } else {
      rx += seg.replace(/([.+*?=^!:${}()[\]|/\\])/g, '\\$1');
    }
  }
  rx += '/?$';
  return { re: new RegExp(rx), keys };
}

function buildRecord(user, parent) {
  const full = user.path && user.path.startsWith('/')
    ? (user.path === '/' ? '/' : user.path.replace(/\/+$/,''))
    : joinPaths(parent ? parent.fullPath : '', user.path || '');

  const cmp = compilePattern(full || '/');
  const rank = rankPath(full || '/');

  return {
    path: user.path || '',
    fullPath: full || '/',
    component: user.component || null,
    layout: user.layout || null,
    error: user.error || null,         // NEW error boundary
    load: typeof user.load === 'function' ? user.load : null,
    children: Array.isArray(user.children) ? user.children : null,
    beforeEnter: typeof user.beforeEnter === 'function' ? user.beforeEnter : null,
    beforeLeave: typeof user.beforeLeave === 'function' ? user.beforeLeave : null,
    parent: parent || null,
    _compiled: cmp,
    _rank: rank
  };
}

export function buildRecords(routes, parent=null) {
  const out = [];
  for (let i=0;i<(routes||[]).length;i++) {
    const r = routes[i];
    const rec = buildRecord(r, parent);
    out.push(rec);
    if (rec.children) out.push(...buildRecords(rec.children, rec));
  }
  // stable sort by ranking (higher score first; tie-breaker: longer len; stable index preserved)
  out.sort((a,b) => (b._rank.score - a._rank.score) || (b._rank.len - a._rank.len));
  return out;
}

function safeDecode(value) {
  try { return decodeURIComponent(value); } catch { return value; }
}

export function matchOne(path, record) {
  const { re, keys } = record._compiled;
  const m = path.match(re);
  if (!m) return null;
  const params = {};
  for (let i=0;i<keys.length;i++) {
    const key = keys[i];
    if (key === '__proto__' || key === 'constructor' || key === 'prototype') continue;
    params[key] = safeDecode(m[i+1] || '');
  }
  return { record, params };
}

export function chainFrom(rec) {
  const chain = [];
  let cur = rec;
  while (cur) { chain.unshift(cur); cur = cur.parent; }
  return chain;
}

export function sameChain(a,b) {
  if (!a || !b || a.length !== b.length) return false;
  for (let i=0;i<a.length;i++) if (a[i].fullPath !== b[i].fullPath) return false;
  return true;
}
