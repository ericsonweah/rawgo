#!/usr/bin/env node
'use strict';

import { createReactiveRuntime, runDoctor } from '../index.js';
const runtime = createReactiveRuntime({ profile: 'test', assets: { document: null } });
try {
  await runtime.boot();
  const result = await runDoctor(runtime, { requireDom: false, requireWebSocket: false });
  process.stdout.write(`${JSON.stringify(result, null, 2)}\n`);
  if (!result.ok) process.exitCode = 1;
} finally {
  await runtime.close();
}
