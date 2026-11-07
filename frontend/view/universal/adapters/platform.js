'use strict';

export function installSdspaLifecycle(runtime, options = {}) {
  const document = options.document || globalThis.document;
  if (!document?.addEventListener) return () => {};
  const leaving = (event) => { void runtime.deactivatePage(event.detail || {}).catch((error) => runtime.reportError(error, { phase: 'sdspa:leaving' })); };
  const committed = (event) => { void runtime.activatePage(event.detail || {}).catch((error) => runtime.reportError(error, { phase: 'sdspa:committed' })); };
  document.addEventListener('sdspa:page:leaving', leaving);
  document.addEventListener('sdspa:dom:committed', committed);
  document.addEventListener('sdspa:navigation:ready', committed);
  return () => {
    document.removeEventListener('sdspa:page:leaving', leaving);
    document.removeEventListener('sdspa:dom:committed', committed);
    document.removeEventListener('sdspa:navigation:ready', committed);
  };
}

export function installPageLifecycleGlobal(runtime) {
  globalThis.RawNode = globalThis.RawNode || {};
  const previous = globalThis.RawNode.view;
  globalThis.RawNode.view = runtime;
  globalThis.rawnode = globalThis.rawnode || {};
  if (!globalThis.rawnode.view) globalThis.rawnode.view = runtime;
  globalThis.RawGo = globalThis.RawGo || {};
  const previousGo = globalThis.RawGo.view;
  globalThis.RawGo.view = runtime;
  globalThis.rawgo = globalThis.rawgo || {};
  if (!globalThis.rawgo.view) globalThis.rawgo.view = runtime;
  return () => {
    if (globalThis.RawNode?.view === runtime) globalThis.RawNode.view = previous || null;
    if (globalThis.rawnode?.view === runtime) delete globalThis.rawnode.view;
    if (globalThis.RawGo?.view === runtime) globalThis.RawGo.view = previousGo || null;
    if (globalThis.rawgo?.view === runtime) delete globalThis.rawgo.view;
  };
}

export function resolvePlatformRuntime(name) {
  const candidates = {
    live: [globalThis.RawGo?.live, globalThis.RawNode?.live, globalThis.rawgo?.live, globalThis.rawnode?.live, globalThis.RawGoLive, globalThis.RawNodeLive],
    sdspa: [globalThis.RawGo?.sdspa, globalThis.RawNode?.sdspa, globalThis.rawgo?.sdspa, globalThis.rawnode?.sdspa, globalThis.RawGoSdspa, globalThis.RawNodeSdspa],
    editor: [globalThis.RawGo?.editor, globalThis.RawNode?.editor, globalThis.rawgo?.editor, globalThis.rawnode?.editor, globalThis.RawGoEditor, globalThis.RawNodeEditor],
  };
  return (candidates[name] || []).find(Boolean) || null;
}
