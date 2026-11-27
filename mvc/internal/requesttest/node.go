package requesttest

// NodeCSRFSetup supplies the real cookie/token exchange to optional Node HTTP
// conformance fixtures. It does not mock fetch, authentication, or server results.
// Call installCSRFTransport after declaring the fixture's base URL. Tokens are
// sent only on unsafe same-origin requests; caller session cookies are retained.
const NodeCSRFSetup = `
async function installCSRFTransport(baseURL, bearerToken = '') {
  const nativeFetch = globalThis.fetch;
  const bootstrap = await nativeFetch(baseURL + '/healthz');
  const cookie = bootstrap.headers.getSetCookie().find(value => value.startsWith('rawgo_csrf='))?.split(';')[0];
  await bootstrap.arrayBuffer();
  if (!cookie) throw new Error('CSRF fixture bootstrap did not issue its signed cookie');
  const token = cookie.slice('rawgo_csrf='.length);
  const origin = new URL(baseURL).origin;
  globalThis.fetch = async (input, options = {}) => {
    const url = new URL(typeof input === 'string' || input instanceof URL ? input : input.url, baseURL);
    const method = (options.method || input.method || 'GET').toUpperCase();
    if (url.origin !== origin) return nativeFetch(input, options);
    const headers = new Headers(options.headers || input.headers);
    if (bearerToken && !headers.has('Authorization')) {
      headers.set('Authorization', 'Bearer ' + bearerToken);
    }
    if (['GET', 'HEAD', 'OPTIONS'].includes(method)) return nativeFetch(input, { ...options, headers });
    const cookies = (headers.get('Cookie') || '').split(';').map(value => value.trim()).filter(value => value && !value.startsWith('rawgo_csrf='));
    cookies.push(cookie);
    headers.set('Cookie', cookies.join('; '));
    headers.set('X-CSRF-Token', token);
    return nativeFetch(input, { ...options, headers });
  };
}
`
