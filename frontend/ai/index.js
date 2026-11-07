'use strict';

export class AIStreamError extends Error {
  constructor(message, options = {}) {
    super(message);
    this.name = 'AIStreamError';
    this.code = options.code || 'ERR_AI_STREAM';
    this.status = options.status || 0;
    this.retryable = Boolean(options.retryable);
    this.uncertainOutcome = Boolean(options.uncertainOutcome);
  }
}

/**
 * Incrementally parses W3C Server-Sent Events (text/event-stream) blocks across arbitrary chunk splits.
 * @param {string} buffer
 * @param {boolean} [flush=false]
 * @returns {{ frames: Array<{event: string, data: string, id: string}>, remainder: string }}
 */
export function parseSSEBuffer(buffer, flush = false) {
  const normalized = String(buffer || '').replace(/\r\n/g, '\n');
  const blocks = normalized.split('\n\n');
  const remainder = flush ? '' : blocks.pop() ?? '';
  const frames = [];

  for (const block of blocks) {
    if (!block.trim()) continue;
    let event = 'message';
    let id = '';
    const dataLines = [];
    let hasField = false;

    for (const line of block.split('\n')) {
      if (!line || line.startsWith(':')) continue;
      const colonIdx = line.indexOf(':');
      const field = colonIdx === -1 ? line : line.slice(0, colonIdx);
      let val = colonIdx === -1 ? '' : line.slice(colonIdx + 1);
      if (val.startsWith(' ')) val = val.slice(1);

      if (field === 'event') {
        event = val;
        hasField = true;
      } else if (field === 'data') {
        dataLines.push(val);
        hasField = true;
      } else if (field === 'id') {
        id = val;
        hasField = true;
      }
    }

    if (hasField) {
      frames.push({ event, data: dataLines.join('\n'), id });
    }
  }

  return { frames, remainder };
}

/**
 * Zero-dependency browser & Node ESM streaming client for `primitives/ai` (`WriteSSEResponse`).
 */
export class AIStreamClient {
  constructor(options = {}) {
    this.endpoint = options.endpoint || '/api/ai/stream';
    this.fetchImpl = options.fetchImpl || globalThis.fetch?.bind(globalThis);
    this.csrfToken = options.csrfToken || '';
    this.headers = { ...(options.headers || {}) };
    this._activeController = null;
  }

  _resolveCSRFToken() {
    if (this.csrfToken) return this.csrfToken;
    if (typeof globalThis.document?.querySelector === 'function') {
      const meta = globalThis.document.querySelector('meta[name="csrf-token"]');
      if (meta && typeof meta.content === 'string') return meta.content;
    }
    return '';
  }

  abort() {
    if (this._activeController) {
      this._activeController.abort();
      this._activeController = null;
    }
  }

  async stream(request, callbacks = {}) {
    if (typeof this.fetchImpl !== 'function') {
      throw new AIStreamError('Fetch API is not available in this runtime', { code: 'ERR_NO_FETCH' });
    }
    if (callbacks.abortPrevious !== false) {
      this.abort();
    }

    const controller = new AbortController();
    this._activeController = controller;
    if (callbacks.signal) {
      if (callbacks.signal.aborted) {
        controller.abort(callbacks.signal.reason);
      } else {
        callbacks.signal.addEventListener('abort', () => controller.abort(callbacks.signal.reason), { once: true });
      }
    }

    let emittedCount = 0;
    let completed = false;
    let id = '';
    let model = '';
    let text = '';
    let thought = '';
    const signatures = [];
    const toolCalls = [];
    let usage = null;

    try {
      const csrf = this._resolveCSRFToken();
      const reqHeaders = {
        'Content-Type': 'application/json',
        Accept: 'text/event-stream',
        ...this.headers,
      };
      if (csrf && !reqHeaders['X-CSRF-Token']) {
        reqHeaders['X-CSRF-Token'] = csrf;
      }
      const response = await this.fetchImpl(this.endpoint, {
        method: 'POST',
        credentials: 'same-origin',
        headers: reqHeaders,
        body: JSON.stringify(request || {}),
        signal: controller.signal,
      });

      if (!response.ok) {
        const errText = await response.text().catch(() => '');
        const retryable = response.status === 429 || response.status === 502 || response.status === 503 || response.status === 504;
        throw new AIStreamError(errText || `HTTP ${response.status}`, {
          code: response.status === 429 ? 'ERR_RATE_LIMITED' : 'ERR_HTTP_STATUS',
          status: response.status,
          retryable,
          uncertainOutcome: false,
        });
      }

      if (!response.body || typeof response.body.getReader !== 'function') {
        throw new AIStreamError('Response does not provide a ReadableStream body', { code: 'ERR_NO_STREAM' });
      }

      const reader = response.body.getReader();
      const decoder = new TextDecoder('utf-8');
      let buffer = '';

      const processFrames = (frames) => {
        for (const frame of frames) {
          if (frame.event === 'done' || frame.data === '[DONE]') {
            completed = true;
            continue;
          }
          if (frame.event === 'error') {
            let msg = frame.data;
            try {
              const parsedErr = JSON.parse(frame.data);
              if (parsedErr?.error) msg = parsedErr.error;
            } catch {
              // keep raw frame data
            }
            throw new AIStreamError(msg, {
              code: emittedCount > 0 ? 'ERR_UNCERTAIN_STREAM_OUTCOME' : 'ERR_STREAM_EVENT',
              retryable: false,
              uncertainOutcome: emittedCount > 0,
            });
          }

          const payload = JSON.parse(frame.data);
          const evType = payload.type || frame.event;
          if (payload.interaction_id) id = payload.interaction_id;
          if (payload.model) model = payload.model;

          switch (evType) {
            case 'interaction.created':
              callbacks.onCreated?.(payload);
              break;
            case 'text.delta':
              emittedCount++;
              text += payload.delta || '';
              callbacks.onTextDelta?.(payload.delta || '', text, payload);
              break;
            case 'thought.delta':
              emittedCount++;
              thought += payload.delta || '';
              callbacks.onThoughtDelta?.(payload.delta || '', thought, payload);
              break;
            case 'thought.signature':
              emittedCount++;
              if (payload.signature) signatures.push(payload.signature);
              callbacks.onThoughtSignature?.(payload.signature || '', payload);
              break;
            case 'tool.call':
              emittedCount++;
              if (payload.tool_call) toolCalls.push(payload.tool_call);
              callbacks.onToolCall?.(payload.tool_call, payload);
              break;
            case 'interaction.completed':
              completed = true;
              usage = payload.usage || null;
              callbacks.onCompleted?.(payload);
              break;
            default:
              break;
          }
        }
      };

      while (true) {
        const { value, done } = await reader.read();
        if (done) {
          buffer += decoder.decode();
          const finalBatch = parseSSEBuffer(buffer, true);
          processFrames(finalBatch.frames);
          break;
        }
        buffer += decoder.decode(value, { stream: true });
        const batch = parseSSEBuffer(buffer, false);
        buffer = batch.remainder;
        processFrames(batch.frames);
      }

      if (emittedCount > 0 && !completed) {
        throw new AIStreamError('Stream disconnected after partial output before interaction.completed', {
          code: 'ERR_UNCERTAIN_STREAM_OUTCOME',
          retryable: false,
          uncertainOutcome: true,
        });
      }

      return { id, model, text, thought, signatures, toolCalls, usage };
    } finally {
      if (this._activeController === controller) {
        this._activeController = null;
      }
    }
  }

  /**
   * Progressively enhances a server-rendered form to stream AI deltas into an accessible live region.
   */
  bindForm(formEl, outputEl, options = {}) {
    if (!formEl || !outputEl) return () => {};
    outputEl.setAttribute('aria-live', outputEl.getAttribute('aria-live') || 'polite');

    const onSubmit = async (event) => {
      event.preventDefault();
      const formData = new FormData(formEl);
      const prompt = String(formData.get(options.promptField || 'prompt') || '').trim();
      if (!prompt) return;

      outputEl.setAttribute('aria-busy', 'true');
      outputEl.textContent = '';
      try {
        await this.stream(
          {
            prompt,
            provider: String(formData.get('provider') || options.provider || '').trim() || undefined,
            model: String(formData.get('model') || options.model || '').trim() || undefined,
          },
          {
            onTextDelta: (_delta, fullText) => {
              outputEl.textContent = fullText;
            },
            onCompleted: (ev) => options.onCompleted?.(ev),
          },
        );
      } catch (err) {
        if (err?.name !== 'AbortError') {
          options.onError?.(err);
        }
      } finally {
        outputEl.setAttribute('aria-busy', 'false');
      }
    };

    formEl.addEventListener('submit', onSubmit);
    return () => {
      formEl.removeEventListener('submit', onSubmit);
      this.abort();
    };
  }
}

export default {
  AIStreamClient,
  AIStreamError,
  parseSSEBuffer,
};
