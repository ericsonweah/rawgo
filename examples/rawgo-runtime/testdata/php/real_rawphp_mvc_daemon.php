<?php

declare(strict_types=1);

/**
 * Operational Profile Bootstrapper: Real RawPHP MVC + Validation + HttpServer Daemon
 *
 * Boots the real checked-out RawPHP framework (RAWPHP_ROOT) without modifying a single byte
 * inside RAWPHP_ROOT. All compiled views and transient order state live inside RAWPHP_TMP_DIR.
 */

$rawphpRoot = (string) getenv('RAWPHP_ROOT');
if ($rawphpRoot === '' || !is_dir($rawphpRoot)) {
    fwrite(STDERR, "RAWPHP_ROOT is missing or invalid: {$rawphpRoot}\n");
    exit(2);
}

$tmpDir = (string) getenv('RAWPHP_TMP_DIR');
if ($tmpDir === '') {
    $tmpDir = sys_get_temp_dir() . '/rawgo-real-rawphp-' . getmypid();
}
$viewsDir = $tmpDir . '/views';
if (!is_dir($viewsDir) && !mkdir($viewsDir, 0700, true) && !is_dir($viewsDir)) {
    fwrite(STDERR, "Failed creating temporary views directory: {$viewsDir}\n");
    exit(2);
}
$ordersFile = $tmpDir . '/orders.json';

require_once $rawphpRoot . '/packages/validation/autoload.php';
require_once $rawphpRoot . '/packages/mvc/autoload.php';
require_once $rawphpRoot . '/packages/http-server/autoload.php';

use RawPHP\HttpServer\HttpServer;
use RawPHP\Mvc\Application;
use RawPHP\Mvc\Bridge\HttpServerKernelBridge;
use RawPHP\Mvc\Config\AppConfig;
use RawPHP\Mvc\Http\Response;
use RawPHP\Mvc\Http\ServerRequest;
use RawPHP\Validation\FieldRule;
use RawPHP\Validation\RuleSet;
use RawPHP\Validation\Validator;

$host = '127.0.0.1';
$port = 0;
for ($i = 1; $i < $argc; $i++) {
    if ($argv[$i] === '--addr' && isset($argv[$i + 1])) {
        $parts = explode(':', $argv[++$i], 2);
        $host = $parts[0];
        $port = (int) ($parts[1] ?? 0);
    }
}
if ($port <= 0) {
    fwrite(STDERR, "Usage: php real_rawphp_mvc_daemon.php --addr HOST:PORT\n");
    exit(2);
}

$expectedSecret = (string) getenv('RAW_SOCKET_SECRET');

$cfg = AppConfig::fromArray([
    'app_name' => 'RawGo-Real-RawPHP-Bridge-Check',
    'profile' => 'strict',
    'max_body_bytes' => 65536,
    'request_timeout_ms' => 5000,
    'views_path' => $viewsDir,
]);

$app = new Application($cfg);

$orderValidator = new Validator(new RuleSet([
    FieldRule::field('sku')->required()->string()->trim()->uppercase()->nonEmpty()->length(min: 3, max: 32),
    FieldRule::field('quantity')->required()->integer(coerceCanonicalString: true),
]));

$verifyBridgeSecret = static function (ServerRequest $req) use ($expectedSecret): ?Response {
    if ($expectedSecret === '') {
        return null;
    }
    $got = (string) ($req->header('x-raw-secret') ?? '');
    if ($got === '' || !hash_equals($expectedSecret, $got)) {
        return Response::json([
            'ok' => false,
            'error' => 'bridge_secret_mismatch',
        ], 401);
    }
    return null;
};

$app->router()->get('/identity', static function (ServerRequest $req) use ($verifyBridgeSecret): Response {
    if (($denied = $verifyBridgeSecret($req)) !== null) {
        return $denied;
    }
    return Response::json([
        'ok' => true,
        'framework' => 'RawPHP',
        'mvc_version' => Application::VERSION,
        'validator_version' => Validator::VERSION,
        'php_version' => PHP_VERSION,
        'sapi' => PHP_SAPI,
        'secret_verified' => true,
        'forwarded_proto' => $req->header('x-forwarded-proto') ?? 'http',
    ]);
});

$app->router()->post('/orders', static function (ServerRequest $req) use ($verifyBridgeSecret, $orderValidator, $ordersFile): Response {
    if (($denied = $verifyBridgeSecret($req)) !== null) {
        return $denied;
    }
    $body = $req->parsedBody();
    if (!is_array($body)) {
        return Response::json([
            'ok' => false,
            'error' => $req->bodyDecodeError() ?? 'invalid_body',
        ], 400);
    }

    $validation = $orderValidator->validate($body);
    if (!$validation->isValid()) {
        return Response::json([
            'ok' => false,
            'framework' => 'RawPHP',
            'issues' => $validation->issuesByField(),
        ], 422);
    }

    $normalized = $validation->normalized();
    $qty = (int) ($normalized['quantity'] ?? 0);
    if ($qty < 1 || $qty > 10000) {
        return Response::json([
            'ok' => false,
            'framework' => 'RawPHP',
            'issues' => [
                'quantity' => [['code' => 'field.out_of_range', 'message' => 'Quantity must be between 1 and 10000']],
            ],
        ], 422);
    }

    $existing = [];
    if (is_file($ordersFile)) {
        $raw = (string) file_get_contents($ordersFile);
        $decoded = json_decode($raw, true);
        if (is_array($decoded)) {
            $existing = $decoded;
        }
    }
    $order = [
        'id' => count($existing) + 1,
        'sku' => $normalized['sku'],
        'quantity' => $qty,
    ];
    $existing[] = $order;
    file_put_contents($ordersFile, (string) json_encode($existing, JSON_UNESCAPED_SLASHES));

    return Response::json([
        'ok' => true,
        'framework' => 'RawPHP',
        'mvc_version' => Application::VERSION,
        'order' => $order,
        'total_orders' => count($existing),
    ], 201);
});

$server = new HttpServer(
    HttpServerKernelBridge::forMvcApplication($app, sandboxPerRequest: true),
    host: $host,
    port: $port,
);

$stop = false;
if (function_exists('pcntl_async_signals') && function_exists('pcntl_signal')) {
    pcntl_async_signals(true);
    pcntl_signal(SIGTERM, static function () use (&$stop): void {
        $stop = true;
    });
    pcntl_signal(SIGINT, static function () use (&$stop): void {
        $stop = true;
    });
}

$server->start();
try {
    while (!$stop) {
        $server->tick(15);
    }
} finally {
    $server->stop();
}
