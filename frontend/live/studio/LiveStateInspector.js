'use strict';

const REDACT = /(secret|password|token|signature|verification.?code)/i;
function sanitize(value, depth = 0) {
  if (depth > 8) return '[TRUNCATED]';
  if (Array.isArray(value)) return value.slice(0, 100).map((entry) => sanitize(entry, depth + 1));
  if (!value || typeof value !== 'object') return value;
  const output = {};
  for (const [key, entry] of Object.entries(value)) output[key] = REDACT.test(key) ? '[REDACTED]' : sanitize(entry, depth + 1);
  return output;
}

export class LiveStateInspector {
  constructor({ engine = null } = {}) { this.engine = engine; }
  snapshot(identity = null) {
    const source = this.engine?.state?.snapshot?.(identity) ?? this.engine?.inspect?.(identity) ?? null;
    return sanitize(source);
  }
}
export default LiveStateInspector;
