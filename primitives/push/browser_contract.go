package push

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// PayloadSchemaVersion identifies the versioned RawGo Web Push browser payload contract.
const PayloadSchemaVersion = "rawgo.webpush.v1"

// ErrInvalidClickURL indicates a notification click navigation target is unsafe (e.g. javascript:, data:, or cross-origin).
var ErrInvalidClickURL = errors.New("push: unsafe notification click navigation URL")

// ErrInvalidNotificationPayload indicates a WebPushNotificationPayload failed validation.
var ErrInvalidNotificationPayload = errors.New("push: invalid notification payload")

// WebPushNotificationPayload defines the versioned ("rawgo.webpush.v1") JSON payload contract
// between the application server and the browser Service Worker.
type WebPushNotificationPayload struct {
	Version            string            `json:"version"`
	ID                 string            `json:"id,omitempty"`
	Title              string            `json:"title"`
	Body               string            `json:"body,omitempty"`
	Tag                string            `json:"tag,omitempty"`
	Icon               string            `json:"icon,omitempty"`
	Badge              string            `json:"badge,omitempty"`
	ActionURL          string            `json:"action_url,omitempty"`
	RequireInteraction bool              `json:"require_interaction,omitempty"`
	Renotify           bool              `json:"renotify,omitempty"`
	Timestamp          int64             `json:"timestamp,omitempty"`
	Data               map[string]string `json:"data,omitempty"`
}

// ValidateSafeClickURL validates a notification navigation URL against XSS and open-redirect vectors.
// By default (allowExternalHTTPS == false), only relative same-origin paths starting with a single "/"
// (not "//" or "/\") are permitted. When allowExternalHTTPS is true, absolute "https://" URLs without
// credentials are also permitted. Schemes such as "javascript:", "data:", "vbscript:", "file:", and "blob:"
// are unconditionally rejected.
func ValidateSafeClickURL(target string, allowExternalHTTPS bool) (string, error) {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return "/", nil
	}
	if len(trimmed) > 1024 {
		return "", fmt.Errorf("%w: URL exceeds 1024 characters", ErrInvalidClickURL)
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] <= 0x1f || trimmed[i] == 0x7f {
			return "", fmt.Errorf("%w: URL contains control characters", ErrInvalidClickURL)
		}
	}
	if strings.Contains(trimmed, `\`) {
		return "", fmt.Errorf("%w: backslashes are forbidden in navigation URL", ErrInvalidClickURL)
	}
	if strings.HasPrefix(trimmed, "//") {
		return "", fmt.Errorf("%w: protocol-relative URLs (//...) are forbidden", ErrInvalidClickURL)
	}
	if strings.HasPrefix(trimmed, "/") {
		u, err := url.Parse(trimmed)
		if err != nil || u == nil || u.Scheme != "" || u.Host != "" || u.User != nil {
			return "", fmt.Errorf("%w: malformed relative path %q", ErrInvalidClickURL, target)
		}
		return trimmed, nil
	}

	u, err := url.Parse(trimmed)
	if err != nil || u == nil {
		return "", fmt.Errorf("%w: malformed URL", ErrInvalidClickURL)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" || !allowExternalHTTPS {
		return "", fmt.Errorf("%w: scheme %q is forbidden (same-origin path required)", ErrInvalidClickURL, u.Scheme)
	}
	if u.User != nil || strings.TrimSpace(u.Hostname()) == "" {
		return "", fmt.Errorf("%w: invalid https navigation target", ErrInvalidClickURL)
	}
	return u.String(), nil
}

// SanitizeNotificationText strips ASCII control characters (except newline and tab) and trims whitespace.
func SanitizeNotificationText(s string, maxRunes int) string {
	var sb strings.Builder
	count := 0
	for _, r := range s {
		if maxRunes > 0 && count >= maxRunes {
			break
		}
		if r == '\n' || r == '\t' || (r >= 0x20 && r != 0x7f) {
			sb.WriteRune(r)
			count++
		}
	}
	return strings.TrimSpace(sb.String())
}

// NormalizeAndValidate sanitizes text fields, validates ActionURL, sets Version="rawgo.webpush.v1",
// and verifies the serialized JSON fits within the 3993-byte RFC 8291 plaintext limit.
func (p *WebPushNotificationPayload) NormalizeAndValidate(allowExternalHTTPS bool) ([]byte, error) {
	if p == nil {
		return nil, ErrInvalidNotificationPayload
	}
	if p.Version == "" {
		p.Version = PayloadSchemaVersion
	}
	if p.Version != PayloadSchemaVersion {
		return nil, fmt.Errorf("%w: unsupported schema version %q (expected %q)", ErrInvalidNotificationPayload, p.Version, PayloadSchemaVersion)
	}
	p.Title = SanitizeNotificationText(p.Title, 200)
	if p.Title == "" {
		return nil, fmt.Errorf("%w: title is required", ErrInvalidNotificationPayload)
	}
	p.Body = SanitizeNotificationText(p.Body, 2000)
	p.Tag = SanitizeNotificationText(p.Tag, 64)

	if p.ActionURL != "" {
		cleanURL, err := ValidateSafeClickURL(p.ActionURL, allowExternalHTTPS)
		if err != nil {
			return nil, err
		}
		p.ActionURL = cleanURL
	} else {
		p.ActionURL = "/"
	}
	if p.Icon != "" {
		cleanIcon, err := ValidateSafeClickURL(p.Icon, allowExternalHTTPS)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid icon URL: %v", ErrInvalidNotificationPayload, err)
		}
		p.Icon = cleanIcon
	}
	if p.Badge != "" {
		cleanBadge, err := ValidateSafeClickURL(p.Badge, allowExternalHTTPS)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid badge URL: %v", ErrInvalidNotificationPayload, err)
		}
		p.Badge = cleanBadge
	}
	if p.Timestamp <= 0 {
		p.Timestamp = time.Now().UTC().UnixMilli()
	}

	encoded, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidNotificationPayload, err)
	}
	if err := ValidatePayloadSize(len(encoded), 0, MaxEncryptedBodyBytes); err != nil {
		return nil, err
	}
	return encoded, nil
}

// ParseNotificationPayload parses and validates a versioned WebPushNotificationPayload JSON buffer.
func ParseNotificationPayload(raw []byte, allowExternalHTTPS bool) (*WebPushNotificationPayload, error) {
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(raw)))
	dec.DisallowUnknownFields()
	var p WebPushNotificationPayload
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidNotificationPayload, err)
	}
	if _, err := p.NormalizeAndValidate(allowExternalHTTPS); err != nil {
		return nil, err
	}
	return &p, nil
}

// ServiceWorkerScript returns a zero-dependency, standards-compliant vanilla JavaScript
// Service Worker implementing Web Push ('push', 'notificationclick', and 'pushsubscriptionchange')
// for the "rawgo.webpush.v1" payload contract.
//
// Security & Lifetime Notes:
//   - Serve this script with Content-Type "application/javascript; charset=utf-8" and
//     "Cache-Control: no-cache" at the root scope ("/sw.js") or with "Service-Worker-Allowed: /".
//   - All asynchronous work inside 'push' and 'notificationclick' is wrapped in event.waitUntil(...)
//     so the browser does not terminate the Service Worker before showNotification or navigation completes.
//   - Navigation targets are validated to same-origin paths (starting with a single "/", never "//" or "/\")
//     before calling clients.openWindow.
func ServiceWorkerScript() string {
	return `'use strict';

const RAWGO_PUSH_SCHEMA = 'rawgo.webpush.v1';

function sanitizeSameOriginPath(rawUrl) {
  if (typeof rawUrl !== 'string') return '/';
  const trimmed = rawUrl.trim();
  if (!trimmed || !trimmed.startsWith('/') || trimmed.startsWith('//') || trimmed.includes('\\')) {
    return '/';
  }
  try {
    const parsed = new URL(trimmed, self.location.origin);
    if (parsed.origin !== self.location.origin) {
      return '/';
    }
    return parsed.pathname + parsed.search + parsed.hash;
  } catch (_) {
    return '/';
  }
}

self.addEventListener('install', (event) => {
  event.waitUntil(self.skipWaiting());
});

self.addEventListener('activate', (event) => {
  event.waitUntil(self.clients.claim());
});

self.addEventListener('push', (event) => {
  const work = (async () => {
    let payload = {
      version: RAWGO_PUSH_SCHEMA,
      title: 'Notification',
      body: '',
      tag: 'rawgo-default',
      action_url: '/',
      require_interaction: false,
      renotify: false,
      timestamp: Date.now(),
      data: {}
    };

    if (event.data) {
      let rawText = '';
      try {
        rawText = event.data.text();
      } catch (_) {
        rawText = '';
      }
      if (rawText) {
        try {
          const parsed = JSON.parse(rawText);
          if (parsed && typeof parsed === 'object') {
            if (typeof parsed.title === 'string' && parsed.title.trim() !== '') {
              payload.title = parsed.title.trim().slice(0, 200);
            }
            if (typeof parsed.body === 'string') {
              payload.body = parsed.body.slice(0, 2000);
            }
            if (typeof parsed.tag === 'string' && parsed.tag.trim() !== '') {
              payload.tag = parsed.tag.trim().slice(0, 64);
            }
            if (typeof parsed.icon === 'string') {
              payload.icon = sanitizeSameOriginPath(parsed.icon);
            }
            if (typeof parsed.badge === 'string') {
              payload.badge = sanitizeSameOriginPath(parsed.badge);
            }
            payload.action_url = sanitizeSameOriginPath(parsed.action_url || '/');
            payload.require_interaction = Boolean(parsed.require_interaction);
            payload.renotify = Boolean(parsed.renotify);
            if (typeof parsed.timestamp === 'number' && Number.isFinite(parsed.timestamp)) {
              payload.timestamp = parsed.timestamp;
            }
            if (parsed.data && typeof parsed.data === 'object') {
              payload.data = parsed.data;
            }
          }
        } catch (_) {
          payload.body = rawText.slice(0, 500);
        }
      }
    }

    const options = {
      body: payload.body,
      tag: payload.tag,
      requireInteraction: payload.require_interaction,
      renotify: payload.renotify,
      timestamp: payload.timestamp,
      data: {
        schema: RAWGO_PUSH_SCHEMA,
        action_url: payload.action_url,
        meta: payload.data || {}
      }
    };
    if (payload.icon) options.icon = payload.icon;
    if (payload.badge) options.badge = payload.badge;

    await self.registration.showNotification(payload.title, options);

    const winClients = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
    for (const client of winClients) {
      client.postMessage({
        type: 'rawgo:push:received',
        payload: {
          title: payload.title,
          body: payload.body,
          tag: payload.tag,
          action_url: payload.action_url,
          timestamp: payload.timestamp
        }
      });
    }
  })();

  event.waitUntil(work);
});

self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  const rawTarget = (event.notification && event.notification.data && event.notification.data.action_url) || '/';
  const safePath = sanitizeSameOriginPath(rawTarget);
  const targetUrl = new URL(safePath, self.location.origin).href;

  const navWork = (async () => {
    const winClients = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
    for (const client of winClients) {
      try {
        const clientUrl = new URL(client.url);
        if (clientUrl.origin === self.location.origin && 'focus' in client) {
          await client.focus();
          client.postMessage({ type: 'rawgo:push:clicked', action_url: safePath });
          return;
        }
      } catch (_) {}
    }
    if (self.clients.openWindow) {
      await self.clients.openWindow(targetUrl);
    }
  })();

  event.waitUntil(navWork);
});
`
}

// BrowserClientScript returns a zero-dependency vanilla JavaScript helper (window.RawGoPush)
// for feature detection, base64url applicationServerKey decoding, explicit-gesture subscription,
// unsubscription, and page-visit subscription reconciliation.
func BrowserClientScript() string {
	return `'use strict';

(function (global) {
  function urlBase64ToUint8Array(base64String) {
    const cleaned = String(base64String || '').trim().replace(/-/g, '+').replace(/_/g, '/');
    const padLen = (4 - (cleaned.length % 4)) % 4;
    const padded = cleaned + '='.repeat(padLen);
    const rawData = global.atob(padded);
    const outputArray = new Uint8Array(rawData.length);
    for (let i = 0; i < rawData.length; ++i) {
      outputArray[i] = rawData.charCodeAt(i);
    }
    return outputArray;
  }

  function detectSupport() {
    const secureContext = Boolean(global.isSecureContext);
    const hasSW = typeof navigator !== 'undefined' && 'serviceWorker' in navigator;
    const hasPush = 'PushManager' in global;
    const hasNotification = 'Notification' in global;
    const permission = hasNotification ? Notification.permission : 'unsupported';
    return {
      supported: secureContext && hasSW && hasPush && hasNotification,
      secureContext,
      hasServiceWorker: hasSW,
      hasPushManager: hasPush,
      hasNotification,
      permission
    };
  }

  async function registerServiceWorker(swUrl, scope) {
    const support = detectSupport();
    if (!support.supported) {
      throw new Error('Web Push requires a Secure Context (HTTPS or localhost) with Service Worker, PushManager, and Notification APIs.');
    }
    const reg = await navigator.serviceWorker.register(swUrl || '/sw.js', { scope: scope || '/' });
    await navigator.serviceWorker.ready;
    return reg;
  }

  async function subscribeUser(opts) {
    const support = detectSupport();
    if (!support.supported) {
      return { status: 'unsupported', support };
    }
    const permission = await Notification.requestPermission();
    if (permission !== 'granted') {
      return { status: 'permission_denied', permission };
    }
    const reg = await registerServiceWorker(opts.serviceWorkerUrl, opts.scope);
    const appServerKey = urlBase64ToUint8Array(opts.vapidPublicKey);
    const sub = await reg.pushManager.subscribe({
      userVisibleOnly: true,
      applicationServerKey: appServerKey
    });
    const subJSON = sub.toJSON();
    const res = await fetch(opts.subscribeEndpoint || '/api/push/subscribe', {
      method: 'POST',
      credentials: 'same-origin',
      headers: {
        'Content-Type': 'application/json',
        'X-CSRF-Token': opts.csrfToken || ''
      },
      body: JSON.stringify({
        endpoint: subJSON.endpoint,
        expirationTime: subJSON.expirationTime || null,
        keys: subJSON.keys,
        vapid_key_id: opts.vapidKeyId || '',
        device_id: opts.deviceId || ''
      })
    });
    const data = await res.json();
    if (!res.ok) {
      throw new Error((data && data.error) || ('Subscribe failed with HTTP ' + res.status));
    }
    return { status: 'subscribed', subscription: subJSON, server: data };
  }

  async function unsubscribeUser(opts) {
    const support = detectSupport();
    if (!support.supported) {
      return { status: 'unsupported' };
    }
    const reg = await navigator.serviceWorker.getRegistration(opts.scope || '/');
    let endpoint = '';
    if (reg) {
      const sub = await reg.pushManager.getSubscription();
      if (sub) {
        endpoint = sub.endpoint;
        await sub.unsubscribe();
      }
    }
    const res = await fetch(opts.unsubscribeEndpoint || '/api/push/unsubscribe', {
      method: 'POST',
      credentials: 'same-origin',
      headers: {
        'Content-Type': 'application/json',
        'X-CSRF-Token': opts.csrfToken || ''
      },
      body: JSON.stringify({ endpoint: endpoint || opts.endpoint || '' })
    });
    const data = await res.json();
    return { status: 'unsubscribed', endpoint, server: data };
  }

  async function reconcileSubscription(opts) {
    const support = detectSupport();
    if (!support.supported || support.permission !== 'granted') {
      return { status: 'skipped', support };
    }
    const reg = await registerServiceWorker(opts.serviceWorkerUrl, opts.scope);
    const sub = await reg.pushManager.getSubscription();
    if (!sub) {
      return { status: 'no_browser_subscription', support };
    }
    const subJSON = sub.toJSON();
    const res = await fetch(opts.reconcileEndpoint || '/api/push/reconcile', {
      method: 'POST',
      credentials: 'same-origin',
      headers: {
        'Content-Type': 'application/json',
        'X-CSRF-Token': opts.csrfToken || ''
      },
      body: JSON.stringify({
        endpoint: subJSON.endpoint,
        expirationTime: subJSON.expirationTime || null,
        keys: subJSON.keys,
        vapid_key_id: opts.vapidKeyId || ''
      })
    });
    const data = await res.json();
    if (data && data.should_resubscribe) {
      await sub.unsubscribe();
      return await subscribeUser(opts);
    }
    return { status: 'reconciled', subscription: subJSON, server: data };
  }

  global.RawGoPush = {
    urlBase64ToUint8Array,
    detectSupport,
    registerServiceWorker,
    subscribeUser,
    unsubscribeUser,
    reconcileSubscription
  };
})(window);
`
}

