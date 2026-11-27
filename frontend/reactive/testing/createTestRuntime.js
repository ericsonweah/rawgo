
'use strict';
import { ReactiveRuntime } from '../runtime/ReactiveRuntime.js';
import { FakeScheduler } from './FakeScheduler.js';
export async function createTestRuntime(options = {}) { const runtime = new ReactiveRuntime({ profile: 'test', ...options, scheduler: new FakeScheduler(options.scheduler) }); await runtime.boot(); return runtime; }
