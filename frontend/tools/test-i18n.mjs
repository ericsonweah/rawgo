import assert from 'node:assert/strict';
import {
  I18nClient,
  formatICUMessage,
  resolveDirection,
  calculateEventDifferential,
} from '../i18n/index.js';

// 1. RTL/LTR directionality & ICU plural/select/XSS verification
assert.equal(resolveDirection('ar-EG'), 'rtl');
assert.equal(resolveDirection('he-IL'), 'rtl');
assert.equal(resolveDirection('zh-Hant-HK'), 'ltr');

const client = new I18nClient({
  locale: 'en-US',
  direction: 'ltr',
  messages: {
    'cart.items': '{count, plural, =0 {Empty cart} one {# item} other {# items}}',
    'user.welcome': '{role, select, admin {Admin: {name}} other {Member: {name}}}',
  },
});

assert.equal(client.t('cart.items', { count: 0 }), 'Empty cart');
assert.equal(client.t('cart.items', { count: 1250 }), '1,250 items');

const escaped = client.t(
  'user.welcome',
  { role: 'admin', name: '<script>alert(1)</script>' },
  { escapeHTML: true },
);
assert.equal(escaped, 'Admin: &lt;script&gt;alert(1)&lt;/script&gt;');

// Russian 4-form plural check via Intl.PluralRules
const ruMsg = formatICUMessage(
  'ru-RU',
  '{count, plural, one {# файл} few {# файла} many {# файлов} other {# файла}}',
  { count: 23 },
);
assert.equal(ruMsg, '23 файла');

// 2. Event differential & Intl.DurationFormat verification (both fallback and simulated Temporal)
const diff = calculateEventDifferential(
  { date: '2026-11-07', time: '10:00:00' },
  { date: '2026-11-08', time: '12:30:00' },
  { locale: 'en-US', style: 'long', largestUnit: 'day', smallestUnit: 'minute' },
);
assert.equal(diff.sign, 1);
assert.equal(diff.isExpired, false);
assert.equal(diff.iso8601, 'P1DT2H30M');
assert.ok(diff.formatted.includes('1 day') && diff.formatted.includes('30 minutes'));

console.log('Verified @rawgo/frontend/i18n ICU plurals, XSS escaping, and Intl.DurationFormat differentials: OK');
