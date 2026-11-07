'use strict';

// resources/assets/js/browser-client.js

import { RawSocketClient } from '#ws';

const root = document.querySelector(
  '[data-ws-demo]',
);

const configurationElement =
  document.getElementById(
    'ws-demo-config',
  );

if (!root) {
  throw Object.assign(
    new Error(
      'The WebSocket demo root element was not found.',
    ),
    {
      code: 'WS_DEMO_ROOT_MISSING',
    },
  );
}

if (!configurationElement) {
  throw Object.assign(
    new Error(
      'The WebSocket demo configuration was not found.',
    ),
    {
      code: 'WS_DEMO_CONFIG_MISSING',
    },
  );
}

let configuration;

try {
  configuration = JSON.parse(
    configurationElement.textContent || '{}',
  );
} catch (cause) {
  throw Object.assign(
    new Error(
      'The WebSocket demo configuration is invalid.',
      {
        cause,
      },
    ),
    {
      code: 'WS_DEMO_CONFIG_INVALID',
    },
  );
}

const statusElement =
  root.querySelector('#ws-demo-status');

const form =
  root.querySelector('#ws-demo-form');

const roomInput =
  root.querySelector('#ws-demo-room');

const messageInput =
  root.querySelector('#ws-demo-message');

const submitButton =
  root.querySelector('#ws-demo-submit');

const messagesElement =
  root.querySelector('#ws-demo-messages');

const logElement =
  root.querySelector('#ws-demo-log');

function createEndpoint(pathname) {
  const protocol =
    window.location.protocol === 'https:'
      ? 'wss:'
      : 'ws:';

  return new URL(
    String(pathname || '/realtime'),
    `${protocol}//${window.location.host}`,
  ).toString();
}

function setStatus(state, text) {
  if (!statusElement) {
    return;
  }

  statusElement.dataset.state = state;
  statusElement.textContent = text;
}

function stringify(value) {
  if (typeof value === 'string') {
    return value;
  }

  try {
    return JSON.stringify(value);
  } catch {
    return String(value);
  }
}

function appendLog(event, payload = null) {
  if (!logElement) {
    return;
  }

  const details =
    payload === null ||
    payload === undefined
      ? ''
      : ` ${stringify(payload)}`;

  logElement.textContent +=
    `[${new Date().toISOString()}] ` +
    `${event}${details}\n`;

  logElement.scrollTop =
    logElement.scrollHeight;
}

function appendMessage(message, own = false) {
  if (!messagesElement) {
    return;
  }

  const item =
    document.createElement('li');

  item.className =
    'list-group-item';

  const author = own
    ? 'You'
    : String(
        message?.userId ||
        'Unknown user',
      );

  const room = String(
    message?.room ||
    configuration.room ||
    'general',
  );

  const text = String(
    message?.text ||
    '',
  );

  /*
   * textContent prevents chat content from becoming executable HTML.
   */
  item.textContent =
    `[${room}] ${author}: ${text}`;

  messagesElement.appendChild(item);
}

function selectedRoom() {
  return String(
    roomInput?.value ||
    configuration.room ||
    'general',
  ).trim() || 'general';
}

const socket = new RawSocketClient(
  createEndpoint(configuration.path),
  {
    autoConnect: false,

    namespace:
      configuration.namespace ||
      '/chat',

    query: {
      token:
        configuration.token ||
        '',

      userId:
        configuration.userId ||
        'browser-user-1',
    },

    reconnection: true,
    reconnectionAttempts: 10,
    reconnectionDelay: 250,
    reconnectionDelayMax: 5_000,

    ackTimeout: 5_000,

    offlineQueue: true,
    maxQueueMessages: 1_000,
    maxQueueBytes: 1024 * 1024,
  },
);

socket.on('connect', async () => {
  setStatus(
    'connected',
    'Connected',
  );

  appendLog('connect');

  try {
    const joined = await socket
      .timeout(5_000)
      .emitWithAck('room:join', {
        room: selectedRoom(),
      });

    appendLog(
      'room:join acknowledged',
      joined,
    );

    const probe = await socket
      .timeout(5_000)
      .emitWithAck('server:probe', {
        source: 'ws-demo-page',
      });

    appendLog(
      'server:probe acknowledged',
      probe,
    );
  } catch (error) {
    appendLog(
      'connection initialization failed',
      {
        code: error?.code || null,
        message:
          error?.message ||
          String(error),
      },
    );
  }
});

socket.on('chat:ready', (payload) => {
  appendLog(
    'chat:ready',
    payload,
  );
});

socket.on('message:new', (message) => {
  appendMessage(message);
  appendLog(
    'message:new',
    message,
  );
});

socket.on('rawnode:error', (payload) => {
  appendLog(
    'rawnode:error',
    payload,
  );
});

socket.on('disconnect', (information) => {
  setStatus(
    'disconnected',
    'Disconnected',
  );

  appendLog(
    'disconnect',
    information,
  );
});

socket.on('error', (error) => {
  setStatus(
    'error',
    'Connection error',
  );

  appendLog(
    'error',
    {
      code: error?.code || null,
      message:
        error?.message ||
        String(error),
    },
  );
});

form?.addEventListener(
  'submit',
  async (event) => {
    event.preventDefault();

    const text = String(
      messageInput?.value ||
      '',
    ).trim();

    if (!text) {
      messageInput?.focus();
      return;
    }

    const room = selectedRoom();

    if (submitButton) {
      submitButton.disabled = true;
    }

    try {
      /*
       * Join the selected room before sending in case the user changed the
       * room field after connecting.
       */
      await socket
        .timeout(5_000)
        .emitWithAck('room:join', {
          room,
        });

      const acknowledgement =
        await socket
          .timeout(5_000)
          .emitWithAck(
            'message:send',
            {
              room,
              text,
            },
          );

      appendLog(
        'message:send acknowledged',
        acknowledgement,
      );

      /*
       * ChatController excludes the sender from message:new, so display the
       * sender's acknowledged message locally.
       */
      if (acknowledgement?.message) {
        appendMessage(
          acknowledgement.message,
          true,
        );
      }

      if (messageInput) {
        messageInput.value = '';
        messageInput.focus();
      }
    } catch (error) {
      appendLog(
        'message:send failed',
        {
          code: error?.code || null,
          message:
            error?.message ||
            String(error),
        },
      );
    } finally {
      if (submitButton) {
        submitButton.disabled = false;
      }
    }
  },
);

setStatus(
  'connecting',
  'Connecting…',
);

socket.connect();

window.rawnodeSocket = socket;

window.addEventListener(
  'pagehide',
  () => {
    try {
      socket.disconnect?.();
    } catch {
      // Best-effort page cleanup.
    }
  },
  {
    once: true,
  },
);