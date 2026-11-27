const FIELDS = ['v','id','title','body','url'];
const STRING = /"(?:[^"\\\u0000-\u001f]|\\(?:["\\/bfnrt]|u[0-9a-fA-F]{4}))*"/y;
const NUMBER = /-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?/y;
const bad = () => { throw new TypeError('PUSH_NOTIFICATION_INVALID'); };
const typedArray = Object.getPrototypeOf(Uint8Array.prototype);
const bufferGetter = Object.getOwnPropertyDescriptor(typedArray, 'buffer').get;
const lengthGetter = Object.getOwnPropertyDescriptor(typedArray, 'byteLength').get;
const offsetGetter = Object.getOwnPropertyDescriptor(typedArray, 'byteOffset').get;
const resizableGetter = Object.getOwnPropertyDescriptor(ArrayBuffer.prototype, 'resizable')?.get;

export function viewBytes(value, min, max, code = 'PUSH_NOTIFICATION_INVALID') {
  if (!(value instanceof Uint8Array)) throw new TypeError(code);
  let buffer, size, offset;
  try {
    buffer = bufferGetter.call(value);
    size = lengthGetter.call(value);
    offset = offsetGetter.call(value);
  } catch { throw new TypeError(code); }
  if (!(buffer instanceof ArrayBuffer) || resizableGetter?.call(buffer) === true || !Number.isSafeInteger(size) || size < min || size > max) {
    throw new TypeError(code);
  }
  return new Uint8Array(buffer, offset, size);
}

/** A bounded flat JSON decoder rejects duplicate keys before JSON.parse can erase them. */
function parseFlat(text) {
  let cursor = 0;
  const whitespace = () => { while (cursor < text.length && /[ \t\r\n]/.test(text[cursor])) cursor++; };
  const string = () => {
    STRING.lastIndex = cursor;
    const match = STRING.exec(text);
    if (!match) bad();
    cursor = STRING.lastIndex;
    return JSON.parse(match[0]);
  };
  whitespace(); if (text[cursor++] !== '{') bad(); whitespace();
  const result = Object.create(null);
  if (text[cursor] === '}') bad();
  for (;;) {
    const key = string();
    if (!FIELDS.includes(key) || Object.hasOwn(result, key)) bad();
    whitespace(); if (text[cursor++] !== ':') bad(); whitespace();
    let value;
    if (text[cursor] === '"') value = string();
    else {
      NUMBER.lastIndex = cursor;
      const match = NUMBER.exec(text);
      if (!match) bad();
      cursor = NUMBER.lastIndex; value = Number(match[0]);
    }
    result[key] = value;
    whitespace(); const separator = text[cursor++];
    if (separator === '}') break;
    if (separator !== ',') bad();
    whitespace();
  }
  whitespace(); if (cursor !== text.length) bad();
  return result;
}

export function navigationContext(context) {
  let origin;
  try {
    origin = new URL(context.applicationOrigin);
    if (!['https:','http:'].includes(origin.protocol) || origin.origin !== context.applicationOrigin) bad();
    if (origin.protocol === 'http:' && !['localhost','127.0.0.1','[::1]'].includes(origin.hostname)) bad();
  } catch { bad(); }
  const paths = context.allowedPathPrefixes;
  if (!Array.isArray(paths) || paths.length < 1 || paths.length > 32) bad();
  const prefixes = paths.map(path => {
    if (typeof path !== 'string' || path.length > 1024 || !path.startsWith('/') || path.startsWith('//') || /[\\%?#\x00-\x20\x7f]/.test(path)) bad();
    if (new URL(path, origin).pathname !== path) bad();
    return path === '/' ? '/' : path.replace(/\/$/, '');
  });
  return { origin: origin.origin, prefixes };
}

export function safeNavigation(path, context) {
  const { origin, prefixes } = navigationContext(context);
  if (typeof path !== 'string' || path.length > 2048 || !path.startsWith('/') || path.startsWith('//') || /[\\#\x00-\x20\x7f]/.test(path)) bad();
  const pathname = path.split('?')[0];
  // Reject ambiguous path encodings, including recursively encoded separators/dot traversal.
  if (/%(?:2e|2f|5c|25)/i.test(pathname) || /%(?![0-9a-f]{2})/i.test(path)) bad();
  const url = new URL(path, origin);
  if (url.origin !== origin || url.pathname !== pathname) bad();
  if (!prefixes.some(prefix => prefix === '/' || url.pathname === prefix || url.pathname.startsWith(`${prefix}/`))) bad();
  return url.href;
}

export function validatePayload(value, context) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) bad();
  const proto = Object.getPrototypeOf(value);
  if (proto !== null && proto !== Object.prototype) bad();
  const keys = Reflect.ownKeys(value);
  if (keys.length !== FIELDS.length || keys.some(key => !FIELDS.includes(key))) bad();
  for (const key of keys) {
    const d = Object.getOwnPropertyDescriptor(value, key);
    if (!d.enumerable || !Object.hasOwn(d, 'value')) bad();
  }
  if (value.v !== 1 || typeof value.id !== 'string' || !/^[A-Za-z0-9._:-]{1,128}$/.test(value.id)) bad();
  const encoder = new TextEncoder();
  if (typeof value.title !== 'string' || value.title.length > 256 || encoder.encode(value.title).length < 1 || encoder.encode(value.title).length > 256 || /[\x00-\x1f\x7f]/.test(value.title)) bad();
  if (typeof value.body !== 'string' || value.body.length > 2048 || encoder.encode(value.body).length > 2048 || /[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]/.test(value.body)) bad();
  safeNavigation(value.url, context);
  return Object.freeze({ v: 1, id: value.id, title: value.title, body: value.body, url: value.url });
}

export function decodeNotificationPayload(bytes, context) {
  const slice = viewBytes(bytes, 1, 3993, 'PUSH_NOTIFICATION_INVALID');
  let text;
  try { text = new TextDecoder('utf-8', { fatal: true }).decode(slice); } catch { bad(); }
  return validatePayload(parseFlat(text), context);
}
