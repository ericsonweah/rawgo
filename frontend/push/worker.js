import { handlePushEvent, handleNotificationClick } from './index.js';
import { navigationContext } from './payload.js';

const installed = new WeakMap();

/** Install synchronously from an approved module in the application's existing worker. */
export function installPushWorker(scope, options) {
  const navigation = navigationContext(options);
  const registration = scope.registration;
  const workerScope = new URL(registration.scope);
  if (navigation.origin !== scope.location.origin || workerScope.origin !== navigation.origin || navigation.prefixes.some(prefix => prefix !== workerScope.pathname.replace(/\/$/, '') && !prefix.startsWith(workerScope.pathname))) throw new TypeError('PUSH_WORKER_SCOPE');
  const signature = JSON.stringify(navigation);
  const existing = installed.get(scope);
  if (existing) {
    if (existing.signature !== signature) throw new TypeError('PUSH_WORKER_ALREADY_INSTALLED');
    return existing.dispose;
  }
  const context = { applicationOrigin: navigation.origin, allowedPathPrefixes: Object.freeze([...navigation.prefixes]), registration, navigate: async url => {
    const clients = await scope.clients.matchAll({ type: 'window', includeUncontrolled: true });
    const client = clients.find(item => item.url === url);
    if (client) { await client.focus(); return; }
    await scope.clients.openWindow(url);
  } };
  const handlers = {
    push: event => event.waitUntil(handlePushEvent(event, context)),
    notificationclick: event => event.waitUntil(handleNotificationClick(event, context).catch(() => event.notification.close())),
    pushsubscriptionchange: event => event.waitUntil(scope.clients.matchAll({ type: 'window', includeUncontrolled: true }).then(clients => {
      for (const client of clients) if (client.url.startsWith(registration.scope)) client.postMessage({ type: 'rawnode-push-subscription-change' });
    })),
  };
  for (const [name, handler] of Object.entries(handlers)) scope.addEventListener(name, handler);
  let disposed = false;
  const dispose = () => { if (disposed) return; disposed = true; for (const [name, handler] of Object.entries(handlers)) scope.removeEventListener(name, handler); installed.delete(scope); };
  installed.set(scope, { signature, dispose });
  return dispose;
}
