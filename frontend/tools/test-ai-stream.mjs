#!/usr/bin/env node
'use strict';

import assert from 'node:assert/strict';
import { AIStreamClient, AIStreamError, parseSSEBuffer } from '../ai/index.js';

function createChunkedStream(chunks) {
  const encoder = new TextEncoder();
  let idx = 0;
  return new ReadableStream({
    pull(controller) {
      if (idx >= chunks.length) {
        controller.close();
        return;
      }
      const item = chunks[idx++];
      controller.enqueue(typeof item === 'string' ? encoder.encode(item) : item);
    },
  });
}

// 1. Test multi-byte UTF-8 & arbitrary chunk boundary SSE streaming
{
  const deltas = [];
  const emojiBytes = new TextEncoder().encode('event: text.delta\ndata: {"type":"text.delta","interaction_id":"int_js_1","model":"gemini-3.8-flash","delta":"🚀 RawGo AI"}\n\n');
  const splitPoint = emojiBytes.indexOf(0xf0) + 2; // Split right inside 4-byte 🚀 UTF-8 sequence!

  const client = new AIStreamClient({
    endpoint: 'https://app.test/api/ai/stream',
    fetchImpl: async () => ({
      ok: true,
      status: 200,
      body: createChunkedStream([
        'event: interaction.created\ndata: {"type":"interaction.created","interaction_id":"int_js_1","model":"gemini-3.8-flash"}\n\n',
        'event: thought.delta\ndata: {"type":"thought.de',
        'lta","delta":"Analyzing..."}\n\n',
        emojiBytes.slice(0, splitPoint),
        emojiBytes.slice(splitPoint),
        'event: interaction.completed\ndata: {"type":"interaction.completed","interaction_id":"int_js_1","usage":{"total_tokens":24}}\n\ndata: [DONE]\n\n',
      ]),
    }),
  });

  const res = await client.stream(
    { prompt: 'Hello' },
    {
      onTextDelta: (d) => deltas.push(d),
    },
  );
  assert.equal(res.id, 'int_js_1');
  assert.equal(res.model, 'gemini-3.8-flash');
  assert.equal(res.thought, 'Analyzing...');
  assert.equal(res.text, '🚀 RawGo AI');
  assert.equal(res.usage.total_tokens, 24);
  assert.deepEqual(deltas, ['🚀 RawGo AI']);
}

// 2. Test fail-closed ERR_UNCERTAIN_STREAM_OUTCOME on mid-stream disconnect
{
  const client = new AIStreamClient({
    fetchImpl: async () => ({
      ok: true,
      status: 200,
      body: createChunkedStream([
        'event: text.delta\ndata: {"type":"text.delta","delta":"Partial..."}\n\n',
      ]),
    }),
  });

  await assert.rejects(
    () => client.stream({ prompt: 'Truncated' }),
    (err) => {
      assert.ok(err instanceof AIStreamError);
      assert.equal(err.code, 'ERR_UNCERTAIN_STREAM_OUTCOME');
      assert.equal(err.uncertainOutcome, true);
      assert.equal(err.retryable, false);
      return true;
    },
  );
}

// 3. Test parseSSEBuffer comment & multi-line data framing
{
  const { frames, remainder } = parseSSEBuffer(': keepalive\nevent: custom\ndata: line1\ndata: line2\n\npartial', false);
  assert.equal(frames.length, 1);
  assert.equal(frames[0].event, 'custom');
  assert.equal(frames[0].data, 'line1\nline2');
  assert.equal(remainder, 'partial');
}

process.stdout.write('Verified @rawgo/frontend/ai AIStreamClient UTF-8 chunking & uncertain-outcome guards: OK\n');
