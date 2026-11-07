import { decodeNotificationPayload, validatePayload, safeNavigation, navigationContext, viewBytes } from './payload.js';
export { decodeNotificationPayload };

/** Import-safe, passive capability inspection. */
export function inspectPushSupport() {
  const n = globalThis.Notification;
  return Object.freeze({ secureContext: globalThis.isSecureContext === true,
    pushManager: typeof globalThis.PushManager === 'function',
    serviceWorker: Boolean(globalThis.navigator?.serviceWorker), notification: typeof n === 'function',
    permission: n?.permission ?? 'unavailable' });
}

/** Call directly inside a click/tap handler; do not defer it behind network work. */
export function requestPushPermission() {
  const support = inspectPushSupport();
  if (!support.secureContext || !support.notification || !support.pushManager || !support.serviceWorker) return Promise.resolve('unavailable');
  if (support.permission !== 'default') return Promise.resolve(support.permission);
  return globalThis.Notification.requestPermission();
}

function keyBytes(value) {
  const slice = viewBytes(value, 65, 65, 'PUSH_PUBLIC_KEY_INVALID');
  if (slice[0] !== 4) throw new TypeError('PUSH_PUBLIC_KEY_INVALID');
  return new Uint8Array(slice);
}
function toBase64url(bytes) {
  let text = '';
  for (const byte of bytes) text += String.fromCharCode(byte);
  return btoa(text).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
}

export async function subscribePush(registration, applicationServerKey) {
  const key = keyBytes(applicationServerKey);
  if (globalThis.isSecureContext !== true || globalThis.Notification?.permission !== 'granted') throw new Error('PUSH_PERMISSION_REQUIRED');
  if (typeof registration?.pushManager?.getSubscription !== 'function' || typeof registration.pushManager.subscribe !== 'function') throw new TypeError('PUSH_REGISTRATION_REQUIRED');
  const existing = await registration.pushManager.getSubscription();
  if (existing) return assertPushSubscriptionBinding(existing, key);
  return registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key });
}

/** Passive binding validation; never creates a subscription during reconciliation. */
export function assertPushSubscriptionBinding(subscription, applicationServerKey) {
  const key = keyBytes(applicationServerKey), old = subscription?.options?.applicationServerKey;
  if (!(old instanceof ArrayBuffer)) throw new Error('PUSH_EXISTING_BINDING_UNVERIFIABLE');
  const previous = new Uint8Array(old);
  if (previous.length !== key.length || previous.some((value, index) => value !== key[index])) throw new Error('PUSH_SUBSCRIPTION_REBIND_REQUIRED');
  return subscription;
}

export function exportPushSubscription(subscription) {
  if (typeof subscription?.endpoint !== 'string' || subscription.endpoint.length > 4096 || typeof subscription.getKey !== 'function') throw new TypeError('PUSH_SUBSCRIPTION_INVALID');
  const url = new URL(subscription.endpoint);
  if (url.protocol !== 'https:' || url.username || url.password || subscription.endpoint.includes('#')) throw new TypeError('PUSH_SUBSCRIPTION_INVALID');
  const publicKey = subscription.getKey('p256dh'), auth = subscription.getKey('auth');
  if (!(publicKey instanceof ArrayBuffer) || publicKey.byteLength !== 65 || !(auth instanceof ArrayBuffer) || auth.byteLength !== 16) throw new TypeError('PUSH_SUBSCRIPTION_INVALID');
  const key = keyBytes(new Uint8Array(publicKey));
  const expiry = subscription.expirationTime ?? null;
  if (expiry !== null && (!Number.isSafeInteger(expiry) || expiry < 0)) throw new TypeError('PUSH_SUBSCRIPTION_INVALID');
  return Object.freeze({ endpoint: subscription.endpoint, expirationTime: expiry,
    keys: Object.freeze({ p256dh: toBase64url(key), auth: toBase64url(new Uint8Array(auth)) }) });
}
export function unsubscribePush(subscription) {
  if (typeof subscription?.unsubscribe !== 'function') return Promise.reject(new TypeError('PUSH_SUBSCRIPTION_INVALID'));
  return subscription.unsubscribe();
}

/** Host owns the listener and must call event.waitUntil() synchronously. */
export async function handlePushEvent(event, context) {
  const navigation = navigationContext(context);
  let payload;
  try {
    if (!event.data) throw new Error('empty');
    payload = decodeNotificationPayload(new Uint8Array(event.data.arrayBuffer()), context);
  } catch {
    // Malformed pushes still produce a generic user-visible notification, never remote instructions.
    payload = Object.freeze({ v: 1, id: 'invalid-payload', title: 'New notification',
      body: 'Open the app to view it.', url: navigation.prefixes[0] });
  }
  await context.registration.showNotification(payload.title, { body: payload.body, data: payload });
}
export async function handleNotificationClick(event, context) {
  const payload = validatePayload(event.notification.data, context);
  const destination = safeNavigation(payload.url, context);
  event.notification.close();
  await context.navigate(destination);
}
