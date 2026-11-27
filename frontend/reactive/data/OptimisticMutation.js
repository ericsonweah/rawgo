
'use strict';

export class OptimisticMutation {
  constructor(options = {}) { this.apply = options.apply; this.commit = options.commit; this.rollback = options.rollback; this.state = 'created'; this.previous = undefined; this.optimistic = undefined; }
  async run(input) { this.state = 'applying'; const result = await this.apply?.(input); this.previous = result?.previous; this.optimistic = result?.value ?? result; try { this.state = 'committing'; const value = await this.commit?.(this.optimistic, input); this.state = 'committed'; return value ?? this.optimistic; } catch (error) { this.state = 'rolling-back'; await this.rollback?.(this.previous, error, input); this.state = 'rolled-back'; throw error; } }
}
