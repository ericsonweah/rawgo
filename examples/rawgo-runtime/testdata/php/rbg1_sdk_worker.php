<?php
declare(strict_types=1);

require_once __DIR__ . '/../../sdk/php/RawGoBridge.php';

use RawGo\Bridge\BridgeWorker;
use RawGo\Bridge\CallContext;
use RawGo\Bridge\EventContext;

$rawphpAutoload = getenv('RAWPHP_AUTOLOAD') ?: '';
if ($rawphpAutoload !== '' && is_file($rawphpAutoload)) {
    require_once $rawphpAutoload;
}

$unixPath = '';
$versionLabel = getenv('WORKER_VERSION') ?: 'v1';
$failMode = getenv('FAIL_ALL_CALLS') === '1';

for ($i = 1; $i < $argc; $i++) {
    if ($argv[$i] === '--unix' && isset($argv[$i + 1])) {
        $unixPath = $argv[++$i];
    } elseif ($argv[$i] === '--version' && isset($argv[$i + 1])) {
        $versionLabel = $argv[++$i];
    }
}
if ($unixPath === '') {
    fwrite(STDERR, "usage: php rbg1_sdk_worker.php --unix <socket_path>\n");
    exit(2);
}

$worker = new BridgeWorker('rawphp-sdk-' . $versionLabel, autoReportSpans: true);

// Wildcard Polyglot Event Mesh subscription over binary RBG1 FrameEvent (0x0C)
$handleMeshEvent = static function (EventContext $ev) use ($versionLabel): void {
    $record = [
        'event_id'    => $ev->eventId,
        'topic'       => $ev->topic,
        'source'      => $ev->source,
        'trace_id'    => $ev->traceId,
        'span_id'     => $ev->spanId,
        'worker_pid'  => getmypid(),
        'version'     => $versionLabel,
        'payload'     => $ev->json(),
    ];
    $encoded = (string)json_encode($record, JSON_UNESCAPED_SLASHES);
    $ev->callHost('host.kv.put', (string)json_encode([
        'key'   => 'event:php:' . $ev->eventId,
        'value' => $encoded,
    ], JSON_UNESCAPED_SLASHES));
    $ev->callHost('host.kv.put', (string)json_encode([
        'key'   => 'event:php:latest',
        'value' => $encoded,
    ], JSON_UNESCAPED_SLASHES));
};
$worker->onEvent('orders.*', $handleMeshEvent);
$worker->onEvent('mesh.**', $handleMeshEvent);

$worker->on('php.checkout', static function (CallContext $ctx) use ($versionLabel, $failMode): array {
    if ($failMode) {
        throw new \RuntimeException('simulated canary failure in ' . $versionLabel);
    }
    $in = $ctx->json();
    $orderId = (string)($in['order_id'] ?? 'ord-1');

    // Bidirectional callback #1: Store order metadata in Go host KV store over the same RBG1 socket!
    $ctx->callHost('host.kv.put', (string)json_encode([
        'key'   => 'order:' . $orderId,
        'value' => 'processed-by-php-' . $versionLabel,
    ], JSON_UNESCAPED_SLASHES));

    // Bidirectional callback #2: Read shared config/feature state from Go host KV store!
    $discountResp = $ctx->callHost('host.kv.get', (string)json_encode([
        'key' => 'config:discount_bps',
    ], JSON_UNESCAPED_SLASHES));
    $discount = json_decode((string)$discountResp['payload'], true) ?? [];

    return [
        'status'       => 200,
        'content_type' => 'application/json',
        'payload'      => (string)json_encode([
            'ok'            => true,
            'runtime'       => 'php-' . PHP_VERSION,
            'rawphp_loaded' => class_exists('RawPHP\\Validation\\Validator'),
            'version'       => $versionLabel,
            'pid'           => getmypid(),
            'order_id'      => $orderId,
            'discount_bps'  => $discount['value'] ?? '0',
            'trace_id'      => $ctx->traceId,
            'span_id'       => $ctx->spanId,
        ], JSON_UNESCAPED_SLASHES),
    ];
});

// Publish a cross-language event directly from PHP over binary FrameEvent (0x0C)
$worker->on('php.publish_event', static function (CallContext $ctx): array {
    $in = $ctx->json();
    $topic = (string)($in['topic'] ?? 'orders.created');
    $eventId = (string)($in['event_id'] ?? '');
    $payload = $in['payload'] ?? ['from' => 'rawphp-sdk'];
    $headers = is_array($in['headers'] ?? null) ? $in['headers'] : [];
    $ok = $ctx->publishEvent($topic, $payload, $headers, $eventId);
    return [
        'status'       => $ok ? 200 : 502,
        'content_type' => 'application/json',
        'payload'      => (string)json_encode([
            'ok'       => $ok,
            'topic'    => $topic,
            'event_id' => $eventId,
            'trace_id' => $ctx->traceId,
        ], JSON_UNESCAPED_SLASHES),
    ];
});

// Durable Polyglot Queue Job Handler (normal execution)
$worker->on('php.job.invoice', static function (CallContext $ctx) use ($versionLabel): array {
    $env = $ctx->json();
    $jobId = (string)($env['job_id'] ?? 'unknown');
    $payload = is_array($env['payload'] ?? null) ? $env['payload'] : [];
    $record = [
        'job_id'          => $jobId,
        'attempt'         => (int)($env['attempt'] ?? 1),
        'idempotency_key' => (string)($env['idempotency_key'] ?? ''),
        'order_id'        => (string)($payload['order_id'] ?? ''),
        'runtime'         => 'php-' . PHP_VERSION,
        'version'         => $versionLabel,
        'trace_id'        => $ctx->traceId,
    ];
    $ctx->callHost('host.kv.put', (string)json_encode([
        'key'   => 'job:php:' . $jobId,
        'value' => (string)json_encode($record, JSON_UNESCAPED_SLASHES),
    ], JSON_UNESCAPED_SLASHES));

    return [
        'status'       => 200,
        'content_type' => 'application/json',
        'payload'      => (string)json_encode(['ok' => true, 'job_id' => $jobId], JSON_UNESCAPED_SLASHES),
    ];
});

// Durable Polyglot Queue Job Handler proving non-idempotent post-commit worker crash -> StatusUncertain (zero replay)
$worker->on('php.job.charge_crash_once', static function (CallContext $ctx): array {
    $env = $ctx->json();
    $jobId = (string)($env['job_id'] ?? 'unknown');
    $payload = is_array($env['payload'] ?? null) ? $env['payload'] : [];
    $effectFile = (string)($payload['effect_file'] ?? '');

    $count = 0;
    if ($effectFile !== '') {
        $fp = fopen($effectFile, 'c+');
        if ($fp !== false) {
            flock($fp, LOCK_EX);
            $raw = stream_get_contents($fp);
            $count = ((int)trim((string)$raw)) + 1;
            ftruncate($fp, 0);
            rewind($fp);
            fwrite($fp, (string)$count);
            fflush($fp);
            flock($fp, LOCK_UN);
            fclose($fp);
        }
    }

    if (!empty($payload['crash_after_side_effect'])) {
        // Simulate external side-effect committed followed by immediate process crash BEFORE sending RBG1 RESPONSE!
        exit(1);
    }

    return [
        'status'       => 200,
        'content_type' => 'application/json',
        'payload'      => (string)json_encode([
            'ok'           => true,
            'job_id'       => $jobId,
            'effect_count' => $count,
        ], JSON_UNESCAPED_SLASHES),
    ];
});

// Cross-Language Compensating Saga Step 1 (Forward + Reverse Compensate)
$worker->on('php.saga.reserve_credit', static function (CallContext $ctx): array {
    $env = $ctx->json();
    $input = is_array($env['input'] ?? null) ? $env['input'] : [];
    $orderId = (string)($input['order_id'] ?? 'ord-saga');
    $amountCents = (int)($input['amount_cents'] ?? 1000);
    $resId = 'cred-' . $orderId;

    $ctx->callHost('host.kv.put', (string)json_encode([
        'key'   => 'saga:credit:' . $orderId,
        'value' => 'reserved:' . $amountCents,
    ], JSON_UNESCAPED_SLASHES));

    return [
        'status'       => 200,
        'content_type' => 'application/json',
        'payload'      => (string)json_encode([
            'credit_reservation_id' => $resId,
            'credit_status'         => 'reserved',
            'php_trace_id'          => $ctx->traceId,
        ], JSON_UNESCAPED_SLASHES),
    ];
});

$worker->on('php.saga.release_credit', static function (CallContext $ctx): array {
    $env = $ctx->json();
    $input = is_array($env['input'] ?? null) ? $env['input'] : [];
    $state = is_array($env['state'] ?? null) ? $env['state'] : [];
    $orderId = (string)($input['order_id'] ?? 'ord-saga');
    $resId = (string)($state['credit_reservation_id'] ?? ('cred-' . $orderId));

    $ctx->callHost('host.kv.put', (string)json_encode([
        'key'   => 'saga:credit:' . $orderId,
        'value' => 'compensated_released:' . $resId,
    ], JSON_UNESCAPED_SLASHES));

    return [
        'status'       => 200,
        'content_type' => 'application/json',
        'payload'      => (string)json_encode([
            'credit_status' => 'released',
            'released_id'   => $resId,
        ], JSON_UNESCAPED_SLASHES),
    ];
});

$worker->serveUri('unix://' . $unixPath, $unixPath);
