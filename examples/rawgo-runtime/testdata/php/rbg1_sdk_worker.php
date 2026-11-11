<?php
declare(strict_types=1);

require_once __DIR__ . '/../../sdk/php/RawGoBridge.php';

use RawGo\Bridge\BridgeWorker;
use RawGo\Bridge\CallContext;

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
            'ok'           => true,
            'runtime'      => 'php-' . PHP_VERSION,
            'version'      => $versionLabel,
            'pid'          => getmypid(),
            'order_id'     => $orderId,
            'discount_bps' => $discount['value'] ?? '0',
            'trace_id'     => $ctx->traceId,
            'span_id'      => $ctx->spanId,
        ], JSON_UNESCAPED_SLASHES),
    ];
});

$worker->serveUri('unix://' . $unixPath, $unixPath);
