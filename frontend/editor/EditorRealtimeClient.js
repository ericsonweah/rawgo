// resources/assets/js/editor/EditorRealtimeClient.js

function defaultRealtimeUrl() {
  const protocol = window.location.protocol === 'https:' ? 'wss' : 'ws';
  return `${protocol}://${window.location.host}`;
}

function parseMessage(raw) {
  let value = raw;

  if (typeof raw === 'string') {
    try {
      value = JSON.parse(raw);
    } catch {
      return null;
    }
  }

  if (Array.isArray(value)) {
    return {
      event: value[0],
      payload: value[1] || {},
    };
  }

  if (value && typeof value === 'object') {
    return {
      event: value.event || value.type,
      payload: value.payload || value.data || value,
    };
  }

  return null;
}

export class EditorRealtimeClient {
  constructor({
    url = '',
    documentId,
    actorId,
    onJoined = null,
    onOperation = null,
    onCursor = null,
    onError = null,
    logger = console,
  } = {}) {
    this.url = url || defaultRealtimeUrl();
    this.documentId = String(documentId || '');
    this.actorId = actorId ? String(actorId) : null;

    this.onJoined = onJoined;
    this.onOperation = onOperation;
    this.onCursor = onCursor;
    this.onError = onError;
    this.logger = logger || console;

    this.socket = null;
    this.queue = [];
    this.connected = false;
    this.closed = false;
  }

  connect() {
    if (this.socket || this.closed) return this;

    this.socket = new WebSocket(this.url);

    this.socket.addEventListener('open', () => {
      this.connected = true;
      this.send('editor:join', {
        documentId: this.documentId,
        actorId: this.actorId,
      });
      this.flush();
    });

    this.socket.addEventListener('message', (event) => {
      const message = parseMessage(event.data);
      if (!message?.event) return;

      this.handle(message.event, message.payload || {});
    });

    this.socket.addEventListener('error', (event) => {
      this.onError?.(event);
    });

    this.socket.addEventListener('close', () => {
      this.connected = false;
      this.socket = null;
    });

    return this;
  }

  handle(event, payload) {
    if (event === 'editor:joined') {
      this.onJoined?.(payload);
      return;
    }

    if (event === 'editor:op') {
      this.onOperation?.(payload);
      return;
    }

    if (event === 'editor:cursor') {
      this.onCursor?.(payload);
      return;
    }

    if (event === 'editor:op:error') {
      this.onError?.(payload);
    }
  }

  send(event, payload = {}) {
    const frame = JSON.stringify([event, payload]);

    if (!this.socket || this.socket.readyState !== WebSocket.OPEN) {
      this.queue.push(frame);
      return false;
    }

    this.socket.send(frame);
    return true;
  }

  flush() {
    if (!this.socket || this.socket.readyState !== WebSocket.OPEN) return;

    while (this.queue.length) {
      this.socket.send(this.queue.shift());
    }
  }

  cursor(cursor) {
    return this.send('editor:cursor', {
      documentId: this.documentId,
      actorId: this.actorId,
      cursor,
    });
  }

  close() {
    this.closed = true;

    try {
      this.send('editor:leave', {
        documentId: this.documentId,
        actorId: this.actorId,
      });
    } catch {
      // ignore
    }

    try {
      this.socket?.close?.();
    } catch {
      // ignore
    }

    this.socket = null;
    this.connected = false;
    this.queue.length = 0;
  }
}