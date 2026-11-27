'use strict';

import { assertPayloadBytes, boundedInteger, cloneBounded, withTimeout } from '../shared/safe.js';

export class LiveCommandExecutor {
  constructor(options = {}) {
    this.registry = options.registry;
    this.ownership = options.ownership || null;
    this.graph = options.graph || null;
    this.lifecycle = options.lifecycle || null;
    this.diagnostics = options.diagnostics || null;
    this.maxCommands = boundedInteger(options.maxCommandsPerBatch, 64, 1, 10_000);
    this.maxPayloadBytes = boundedInteger(options.maxPayloadBytes, 256 * 1024, 1, 16 * 1024 * 1024);
    this.timeoutMs = boundedInteger(options.timeoutMs, 5_000, 0, 120_000);
    this.allowed = options.allowed ? new Set(options.allowed.map(String)) : null;
    this.closed = false;
  }

  async execute(commands, context = {}) {
    if (this.closed) throw Object.assign(new Error('Command executor is closed.'), { code: 'LIVE_COMMAND_EXECUTOR_CLOSED' });
    const list = Array.isArray(commands) ? commands : [commands];
    if (list.length > this.maxCommands) throw Object.assign(new Error('Browser command batch exceeds limit.'), { code: 'LIVE_COMMAND_BATCH_LIMIT' });
    assertPayloadBytes(list, this.maxPayloadBytes, 'browser command batch');
    const results = [];
    for (const input of list) results.push(await this.executeOne(input, context));
    return results;
  }

  async executeOne(input, context = {}) {
    const command = normalizeCommand(input);
    if (this.allowed && !this.allowed.has(command.name)) throw Object.assign(new Error(`Browser command is not allowed: ${command.name}`), { code: 'LIVE_COMMAND_NOT_ALLOWED' });
    const definition = this.registry?.get?.(command.name);
    if (!definition) throw Object.assign(new Error(`Unknown browser command: ${command.name}`), { code: 'LIVE_COMMAND_UNKNOWN' });
    const root = resolveRoot(context, this.graph);
    const target = resolveTarget(command.target, root, context.document || globalThis.document);
    if (target && this.ownership && !this.ownership.canMutate(target, { actorRoot: root, actorOwner: command.owner || 'live' })) {
      throw Object.assign(new Error('Browser command target is outside the permitted ownership boundary.'), { code: 'LIVE_COMMAND_OWNERSHIP_DENIED' });
    }
    const payload = cloneBounded(command.payload, { maxDepth: 16, maxKeys: 2_000, maxBytes: this.maxPayloadBytes });
    const started = now();
    await this.lifecycle?.emit?.('command:before', { name: command.name, componentId: context.componentId || null });
    try {
      const result = await withTimeout(
        (signal) => definition.handler({ ...context, command, payload, root, target, signal, executor: this }),
        command.timeoutMs ?? this.timeoutMs,
        { signal: context.signal, code: 'LIVE_COMMAND_TIMEOUT', message: `Browser command timed out: ${command.name}` },
      );
      this.diagnostics?.inc?.('command_total');
      this.diagnostics?.time?.('command_duration_ms', now() - started);
      await this.lifecycle?.emit?.('command:after', { name: command.name, componentId: context.componentId || null, ok: true });
      return { ok: true, name: command.name, result };
    } catch (error) {
      this.diagnostics?.inc?.('command_errors_total');
      this.diagnostics?.record?.('command:error', { name: command.name, error: error?.message || String(error) });
      await this.lifecycle?.emit?.('command:after', { name: command.name, componentId: context.componentId || null, ok: false, error: error?.message || String(error) });
      throw error;
    }
  }

  close() { this.closed = true; }
}

function normalizeCommand(input) {
  if (typeof input === 'string') return { name: input, payload: Object.create(null), target: null, owner: 'live' };
  if (!input || typeof input !== 'object') throw new TypeError('Browser command must be a string or object.');
  return {
    name: String(input.name || input.command || input.type || '').trim(),
    payload: input.payload ?? input.data ?? Object.create(null),
    target: input.target ?? null,
    owner: input.owner || 'live',
    timeoutMs: input.timeoutMs,
  };
}
function resolveRoot(context, graph) { return context.root || (context.componentId ? graph?.get?.(context.componentId)?.root : null) || null; }
function resolveTarget(selector, root, document) {
  if (!selector) return root;
  if (selector?.nodeType) return selector;
  const value = String(selector);
  if (value === ':root' || value === '$component') return root;
  try { return root?.querySelector?.(value) || document?.querySelector?.(value) || null; }
  catch { throw Object.assign(new Error(`Invalid browser command selector: ${value}`), { code: 'LIVE_COMMAND_SELECTOR_INVALID' }); }
}
function now() { return globalThis.performance?.now?.() ?? Date.now(); }

export default LiveCommandExecutor;
