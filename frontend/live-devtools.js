// resources/assets/js/live-devtools.js
// RawNode Live DevTools overlay. Zero dependencies. Development-only by convention.

(() => {
  const G = typeof globalThis !== 'undefined' ? globalThis : window;
  const D = G.document;
  if (!D || G.RawNodeLiveDevtoolsLoaded) return;
  G.RawNodeLiveDevtoolsLoaded = true;

  function live() {
    return G.RawNode && (G.RawNode.Live || G.RawNode.liveEngine || G.RawNode.live);
  }

  function connectionState() {
    try {
      if (G.RawNode?.connectionState) return G.RawNode.connectionState();
      const engine = live();
      if (engine?.connectionState) return engine.connectionState();
    } catch {}
    return { state: 'unknown', connected: false, queuedPackets: 0, queuedBytes: 0, droppedPackets: 0 };
  }

  function componentCount() {
    const engine = live();
    try {
      if (engine?._components?.size != null) return engine._components.size;
      if (engine?.components?.size != null) return engine.components.size;
      return D.querySelectorAll('[raw-live],[rn-component],[data-rn-cid]').length;
    } catch { return 0; }
  }

  function pendingCount() {
    const engine = live();
    try {
      if (engine?._pending?.size != null) return engine._pending.size;
      if (engine?._pendingActions?.size != null) return engine._pendingActions.size;
    } catch {}
    return 0;
  }

  function packetStats() {
    const engine = live();
    return {
      queuedPackets: connectionState().queuedPackets || 0,
      queuedBytes: connectionState().queuedBytes || 0,
      droppedPackets: connectionState().droppedPackets || 0,
      pending: pendingCount(),
      renderBuffers: engine?._responseBuffers?.size || 0,
    };
  }

  function createEl(tag, attrs = {}, children = []) {
    const el = D.createElement(tag);
    for (const [key, value] of Object.entries(attrs)) {
      if (key === 'style') Object.assign(el.style, value);
      else if (key === 'text') el.textContent = value;
      else el.setAttribute(key, value);
    }
    for (const child of [].concat(children)) if (child) el.appendChild(typeof child === 'string' ? D.createTextNode(child) : child);
    return el;
  }

  function styles() {
    if (D.getElementById('rn-live-devtools-style')) return;
    const style = createEl('style', { id: 'rn-live-devtools-style' });
    style.textContent = `
      .rn-live-devtools{position:fixed;right:16px;bottom:16px;z-index:2147483000;width:360px;max-width:calc(100vw - 32px);font:12px/1.45 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;background:#101114;color:#f3f4f6;border:1px solid #343844;border-radius:12px;box-shadow:0 14px 50px rgba(0,0,0,.35);overflow:hidden}
      .rn-live-devtools[hidden]{display:none}.rn-live-devtools__bar{display:flex;align-items:center;justify-content:space-between;padding:10px 12px;background:#181b22;border-bottom:1px solid #343844}.rn-live-devtools button{font:inherit;color:#f3f4f6;background:#272b35;border:1px solid #3b4150;border-radius:8px;padding:4px 8px;cursor:pointer}.rn-live-devtools__body{padding:12px}.rn-live-devtools__grid{display:grid;grid-template-columns:1fr auto;gap:6px 12px}.rn-live-devtools__ok{color:#22c55e}.rn-live-devtools__bad{color:#f87171}.rn-live-devtools__muted{color:#9ca3af}.rn-live-devtools__events{max-height:140px;overflow:auto;margin-top:10px;border-top:1px solid #343844;padding-top:8px}.rn-live-devtools__event{white-space:nowrap;overflow:hidden;text-overflow:ellipsis;color:#cbd5e1}`;
    D.head.appendChild(style);
  }

  const eventLog = [];
  function pushEvent(name, detail) {
    eventLog.unshift({ name, detail, at: new Date().toLocaleTimeString() });
    if (eventLog.length > 40) eventLog.length = 40;
    render();
  }

  let panel = null;
  let timer = null;

  function render() {
    if (!panel || panel.hidden) return;
    const state = connectionState();
    const stats = packetStats();
    const body = panel.querySelector('.rn-live-devtools__body');
    if (!body) return;
    body.innerHTML = '';

    const grid = createEl('div', { class: 'rn-live-devtools__grid' });
    const row = (k, v, cls = '') => {
      grid.appendChild(createEl('div', { text: k, class: 'rn-live-devtools__muted' }));
      grid.appendChild(createEl('div', { text: String(v), class: cls }));
    };
    row('connection', state.state || 'unknown', state.connected ? 'rn-live-devtools__ok' : 'rn-live-devtools__bad');
    row('components', componentCount());
    row('queued packets', stats.queuedPackets);
    row('queued bytes', stats.queuedBytes);
    row('dropped packets', stats.droppedPackets, stats.droppedPackets ? 'rn-live-devtools__bad' : '');
    row('pending actions', stats.pending);
    row('response buffers', stats.renderBuffers);
    body.appendChild(grid);

    const events = createEl('div', { class: 'rn-live-devtools__events' });
    events.appendChild(createEl('div', { class: 'rn-live-devtools__muted', text: 'recent events' }));
    for (const evt of eventLog.slice(0, 12)) events.appendChild(createEl('div', { class: 'rn-live-devtools__event', text: `${evt.at} ${evt.name}` }));
    body.appendChild(events);
  }

  function open() {
    styles();
    if (!panel) {
      panel = createEl('div', { class: 'rn-live-devtools' }, [
        createEl('div', { class: 'rn-live-devtools__bar' }, [
          createEl('strong', { text: 'RawNode Live' }),
          createEl('div', {}, [
            createEl('button', { type: 'button', text: 'refresh', 'data-rn-live-refresh': '1' }),
            createEl('button', { type: 'button', text: 'close', 'data-rn-live-close': '1' }),
          ]),
        ]),
        createEl('div', { class: 'rn-live-devtools__body' }),
      ]);
      panel.addEventListener('click', (event) => {
        if (event.target?.hasAttribute?.('data-rn-live-close')) close();
        if (event.target?.hasAttribute?.('data-rn-live-refresh')) render();
      });
      D.body.appendChild(panel);
    }
    panel.hidden = false;
    render();
    if (!timer) timer = setInterval(render, 1000);
  }

  function close() {
    if (panel) panel.hidden = true;
    if (timer) clearInterval(timer);
    timer = null;
  }

  ['raw:updated', 'raw:page', 'raw:page-loaded', 'raw:live:queued', 'raw:live:backpressure', 'raw:live:offline', 'raw:live:recovered', 'raw:live:queue-flushed'].forEach((name) => {
    D.addEventListener(name, (event) => pushEvent(name, event.detail));
  });

  G.RawNode = G.RawNode || {};
  G.RawNode.liveDevtools = { open, close, render, state: connectionState, events: () => [...eventLog] };

  D.addEventListener('keydown', (event) => {
    if ((event.ctrlKey || event.metaKey) && event.shiftKey && String(event.key).toLowerCase() === 'l') {
      if (panel && !panel.hidden) close(); else open();
    }
  });
})();