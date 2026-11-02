
'use strict';

export class SourceGraphDoctor {
  constructor(options = {}) { this.imports = options.imports || []; this.exports = options.exports || []; }
  run() { const missing = this.imports.filter((entry) => entry.exists === false); const duplicate = findDuplicates(this.exports.map((entry) => entry.name || entry)); return { ok: !missing.length && !duplicate.length, missing, duplicate }; }
}
function findDuplicates(values) { const seen = new Set(); const duplicate = new Set(); for (const value of values) { if (seen.has(value)) duplicate.add(value); seen.add(value); } return [...duplicate]; }
