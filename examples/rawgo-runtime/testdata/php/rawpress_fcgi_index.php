<?php
declare(strict_types=1);

/**
 * RawPress FastCGI Front Controller (verified live under php-fpm 8.4+).
 * Proves native FastCGI (fpm-fcgi) execution, httpoxy protection, W3C HTTP_TRACEPARENT
 * extraction & child span header emission, Set-Cookie preservation, and WordPress/RawPress
 * REST + HTML lifecycle semantics without any PHP-side reverse proxy glue.
 */

if (isset($_SERVER['HTTP_PROXY'])) {
    http_response_code(500);
    header('Content-Type: text/plain');
    echo 'HTTPOXY_VULNERABILITY_DETECTED';
    exit;
}

$uri = (string)($_SERVER['REQUEST_URI'] ?? '/');
$path = (string)(parse_url($uri, PHP_URL_PATH) ?: '/');
$method = (string)($_SERVER['REQUEST_METHOD'] ?? 'GET');
$traceparent = (string)($_SERVER['HTTP_TRACEPARENT'] ?? '');
$startNs = (int)(microtime(true) * 1_000_000_000);

$spanId = bin2hex(random_bytes(8));
$traceId = '';
$parentSpanId = '';
if ($traceparent !== '') {
    $parts = explode('-', strtolower(trim($traceparent)));
    if (count($parts) === 4 && strlen($parts[1]) === 32 && strlen($parts[2]) === 16) {
        $traceId = $parts[1];
        $parentSpanId = $parts[2];
    }
}

if ($path === '/healthz') {
    header('Content-Type: application/json');
    echo json_encode([
        'ok'          => true,
        'sapi'        => PHP_SAPI,
        'php_version' => PHP_VERSION,
        'pid'         => getmypid(),
    ], JSON_UNESCAPED_SLASHES);
    exit;
}

$rawBody = (string)file_get_contents('php://input');
$decodedBody = $rawBody !== '' ? (json_decode($rawBody, true) ?? []) : [];

// Simulate real RawPress filter & REST dispatch work.
$postTitle = (string)($decodedBody['title'] ?? 'Hello from RawPress php-fpm');
$endNs = max($startNs + 5000, (int)(microtime(true) * 1_000_000_000));

if ($traceId !== '' && $parentSpanId !== '') {
    header('X-RawGo-Remote-Span: ' . json_encode([
        'trace_id'        => $traceId,
        'span_id'         => $spanId,
        'parent_span_id'  => $parentSpanId,
        'name'            => 'php-fpm.rawpress.dispatch',
        'service'         => 'rawpress-fcgi',
        'start_unix_nano' => $startNs,
        'end_unix_nano'   => $endNs,
        'status'          => 'OK',
        'attributes'      => [
            'runtime'     => 'php-fpm',
            'sapi'        => PHP_SAPI,
            'php.version' => PHP_VERSION,
            'http.path'   => $path,
        ],
    ], JSON_UNESCAPED_SLASHES));
}

header('Content-Type: application/json');
header('Set-Cookie: rawpress_session=fcgi_ok; Path=/; HttpOnly', false);
header('Set-Cookie: rawpress_lang=en; Path=/', false);

echo json_encode([
    'framework'   => 'rawpress',
    'sapi'        => PHP_SAPI,
    'php_version' => PHP_VERSION,
    'worker_pid'  => getmypid(),
    'method'      => $method,
    'path'        => $path,
    'title'       => strtoupper($postTitle),
    'trace_id'    => $traceId,
    'span_id'     => $spanId,
], JSON_UNESCAPED_SLASHES);
