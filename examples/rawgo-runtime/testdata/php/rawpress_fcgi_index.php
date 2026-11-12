<?php
declare(strict_types=1);

/**
 * RawPress FastCGI Front Controller (verified live under php-fpm 8.4+).
 * Proves native FastCGI (fpm-fcgi) execution, httpoxy protection, W3C HTTP_TRACEPARENT
 * extraction & child span header emission, Set-Cookie preservation, WordPress/RawPress
 * REST + HTML lifecycle semantics, and Runtime v3 Polyglot Event/Queue/Saga integration
 * without any PHP-side reverse proxy glue.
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
$stateFile = (string)(getenv('RAWPRESS_STATE_FILE') ?: ($_SERVER['RAWPRESS_STATE_FILE'] ?? ''));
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

$emitRemoteSpan = static function (string $spanName, string $status = 'OK') use ($traceId, $parentSpanId, $spanId, $startNs, $path): void {
    if ($traceId === '' || $parentSpanId === '') {
        return;
    }
    $endNs = max($startNs + 5000, (int)(microtime(true) * 1_000_000_000));
    header('X-RawGo-Remote-Span: ' . json_encode([
        'trace_id'        => $traceId,
        'span_id'         => $spanId,
        'parent_span_id'  => $parentSpanId,
        'name'            => $spanName,
        'service'         => 'rawpress-fcgi',
        'start_unix_nano' => $startNs,
        'end_unix_nano'   => $endNs,
        'status'          => $status,
        'attributes'      => [
            'runtime'     => 'php-fpm',
            'sapi'        => PHP_SAPI,
            'php.version' => PHP_VERSION,
            'http.path'   => $path,
        ],
    ], JSON_UNESCAPED_SLASHES));
};

/**
 * @param callable(array<string,mixed>):array<string,mixed> $mutator
 * @return array<string,mixed>
 */
$updateMeshState = static function (callable $mutator) use ($stateFile): array {
    if ($stateFile === '') {
        return $mutator(['events' => [], 'jobs' => [], 'sagas' => []]);
    }
    $fp = fopen($stateFile, 'c+');
    if ($fp === false) {
        return ['events' => [], 'jobs' => [], 'sagas' => []];
    }
    flock($fp, LOCK_EX);
    $raw = stream_get_contents($fp);
    $current = is_string($raw) && trim($raw) !== '' ? (json_decode($raw, true) ?? []) : [];
    if (!is_array($current)) {
        $current = [];
    }
    $current['events'] = is_array($current['events'] ?? null) ? $current['events'] : [];
    $current['jobs'] = is_array($current['jobs'] ?? null) ? $current['jobs'] : [];
    $current['sagas'] = is_array($current['sagas'] ?? null) ? $current['sagas'] : [];
    $updated = $mutator($current);
    ftruncate($fp, 0);
    rewind($fp);
    fwrite($fp, (string)json_encode($updated, JSON_UNESCAPED_SLASHES));
    fflush($fp);
    flock($fp, LOCK_UN);
    fclose($fp);
    return $updated;
};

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

if ($path === '/wp-json/rawpress/v1/mesh-state') {
    $snap = $updateMeshState(static fn(array $st): array => $st);
    header('Content-Type: application/json');
    echo json_encode($snap, JSON_UNESCAPED_SLASHES);
    exit;
}

$rawBody = (string)file_get_contents('php://input');
$decodedBody = $rawBody !== '' ? (json_decode($rawBody, true) ?? []) : [];
if (!is_array($decodedBody)) {
    $decodedBody = [];
}

// 1. Polyglot Event Mesh FastCGI webhook subscriber
if ($path === '/_events' && $method === 'POST') {
    $eventId = (string)($decodedBody['event_id'] ?? ($_SERVER['HTTP_X_RAWGO_EVENT_ID'] ?? 'evt-unknown'));
    $topic = (string)($decodedBody['topic'] ?? ($_SERVER['HTTP_X_RAWGO_EVENT_TOPIC'] ?? ''));
    $updateMeshState(static function (array $st) use ($eventId, $topic, $decodedBody, $traceId, $spanId): array {
        $st['events'][$eventId] = [
            'event_id'   => $eventId,
            'topic'      => $topic,
            'source'     => (string)($decodedBody['source'] ?? ''),
            'trace_id'   => $traceId,
            'span_id'    => $spanId,
            'worker_pid' => getmypid(),
            'payload'    => $decodedBody['payload'] ?? [],
        ];
        return $st;
    });
    $emitRemoteSpan('php-fpm.rawpress.event');
    header('Content-Type: application/json');
    echo json_encode([
        'ok'                => true,
        'framework'         => 'rawpress',
        'sapi'              => PHP_SAPI,
        'received_event_id' => $eventId,
        'topic'             => $topic,
        'trace_id'          => $traceId,
    ], JSON_UNESCAPED_SLASHES);
    exit;
}

// 2. FastCGI event emission via X-RawGo-Publish-Event response header
if ($path === '/wp-json/rawpress/v1/events/emit' && $method === 'POST') {
    $emitEvent = [
        'event_id' => (string)($decodedBody['event_id'] ?? ('rp-evt-' . bin2hex(random_bytes(4)))),
        'topic'    => (string)($decodedBody['topic'] ?? 'orders.published'),
        'source'   => 'rawpress-fpm',
        'trace_id' => $traceId,
        'headers'  => $traceId !== '' ? ['traceparent' => sprintf('00-%s-%s-01', $traceId, $spanId)] : [],
        'payload'  => $decodedBody['payload'] ?? ['origin' => 'rawpress-php-fpm'],
    ];
    header('X-RawGo-Publish-Event: ' . json_encode($emitEvent, JSON_UNESCAPED_SLASHES));
    $emitRemoteSpan('php-fpm.rawpress.emit_event');
    header('Content-Type: application/json');
    echo json_encode([
        'ok'       => true,
        'emitted'  => $emitEvent['event_id'],
        'topic'    => $emitEvent['topic'],
        'trace_id' => $traceId,
    ], JSON_UNESCAPED_SLASHES);
    exit;
}

// 3. Durable Polyglot Queue Job Handler over FastCGI
if ($path === '/wp-json/rawpress/v1/jobs/sync-catalog' && $method === 'POST') {
    $jobId = (string)($decodedBody['job_id'] ?? ($_SERVER['HTTP_X_RAWGO_JOB_ID'] ?? 'job-unknown'));
    $updateMeshState(static function (array $st) use ($jobId, $decodedBody, $traceId): array {
        $st['jobs'][$jobId] = [
            'job_id'          => $jobId,
            'attempt'         => (int)($decodedBody['attempt'] ?? 1),
            'idempotency_key' => (string)($decodedBody['idempotency_key'] ?? ''),
            'payload'         => $decodedBody['payload'] ?? [],
            'trace_id'        => $traceId,
            'sapi'            => PHP_SAPI,
        ];
        return $st;
    });
    $emitRemoteSpan('php-fpm.rawpress.job.sync_catalog');
    header('Content-Type: application/json');
    echo json_encode(['ok' => true, 'job_id' => $jobId, 'sapi' => PHP_SAPI], JSON_UNESCAPED_SLASHES);
    exit;
}

// 4. Cross-Language Compensating Saga Step 3 over FastCGI (Forward + Compensate)
if ($path === '/wp-json/rawpress/v1/saga/publish-order' && $method === 'POST') {
    $input = is_array($decodedBody['input'] ?? null) ? $decodedBody['input'] : [];
    $state = is_array($decodedBody['state'] ?? null) ? $decodedBody['state'] : [];
    $orderId = (string)($input['order_id'] ?? 'ord-saga');
    $failPublish = !empty($input['fail_publish']);

    if ($failPublish) {
        $updateMeshState(static function (array $st) use ($orderId, $state): array {
            $st['sagas'][$orderId] = [
                'status' => 'rejected_publish',
                'credit' => $state['credit_reservation_id'] ?? '',
                'stock'  => $state['stock_allocation_id'] ?? '',
            ];
            return $st;
        });
        $emitRemoteSpan('php-fpm.rawpress.saga.publish_order', 'ERROR');
        http_response_code(422);
        header('Content-Type: application/json');
        echo json_encode([
            'error'    => 'rawpress_publish_rejected',
            'order_id' => $orderId,
        ], JSON_UNESCAPED_SLASHES);
        exit;
    }

    $postId = 'wp-order-' . $orderId;
    $updateMeshState(static function (array $st) use ($orderId, $postId, $state): array {
        $st['sagas'][$orderId] = [
            'status'      => 'published',
            'cms_post_id' => $postId,
            'credit'      => $state['credit_reservation_id'] ?? '',
            'stock'       => $state['stock_allocation_id'] ?? '',
        ];
        return $st;
    });
    $emitRemoteSpan('php-fpm.rawpress.saga.publish_order');
    header('Content-Type: application/json');
    echo json_encode([
        'cms_post_id'      => $postId,
        'cms_status'       => 'published',
        'rawpress_sapi'    => PHP_SAPI,
        'rawpress_trace'   => $traceId,
    ], JSON_UNESCAPED_SLASHES);
    exit;
}

if ($path === '/wp-json/rawpress/v1/saga/revert-order' && $method === 'POST') {
    $input = is_array($decodedBody['input'] ?? null) ? $decodedBody['input'] : [];
    $orderId = (string)($input['order_id'] ?? 'ord-saga');
    $updateMeshState(static function (array $st) use ($orderId): array {
        $st['sagas'][$orderId] = ['status' => 'reverted'];
        return $st;
    });
    $emitRemoteSpan('php-fpm.rawpress.saga.revert_order');
    header('Content-Type: application/json');
    echo json_encode(['cms_status' => 'reverted', 'order_id' => $orderId], JSON_UNESCAPED_SLASHES);
    exit;
}

// Default RawPress REST / front-controller route
$postTitle = (string)($decodedBody['title'] ?? 'Hello from RawPress php-fpm');
$emitRemoteSpan('php-fpm.rawpress.dispatch');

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
