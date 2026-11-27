
'use strict';

import { Scheduler } from '../scheduler/Scheduler.js';
export class FakeScheduler extends Scheduler { constructor(options = {}) { super({ budgetMs: Infinity, maxTasksPerSlice: Infinity, ...options }); } async tick() { await this.flushAll(); } }
