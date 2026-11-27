
'use strict';

export class AssetGraph {
  constructor(manifest) { this.manifest = manifest; }
  plan(requested = []) {
    const roots = Array.isArray(requested) ? requested : [requested];
    const visiting = new Set(); const visited = new Set(); const ordered = [];
    const visit = (input, chain = []) => {
      const descriptor = this.manifest.resolve(input);
      if (visited.has(descriptor.id)) return;
      if (visiting.has(descriptor.id)) throw new Error(`Circular asset dependency: ${[...chain, descriptor.id].join(' -> ')}`);
      visiting.add(descriptor.id);
      for (const dependency of descriptor.dependencies) visit(dependency, [...chain, descriptor.id]);
      visiting.delete(descriptor.id); visited.add(descriptor.id); ordered.push(descriptor);
    };
    for (const root of roots) visit(root);
    return ordered;
  }
}
