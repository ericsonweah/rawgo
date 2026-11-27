<?php

declare(strict_types=1);

/**
 * Operational Profile Bootstrapper: Real RawPress Front Controller (Zero-Mutation)
 *
 * Boots the real checked-out RawPress application (RAWPRESS_ROOT/bootstrap/app.php) under
 * php-fpm (FastCGI v1) or php -S while redirecting all Laravel storage, compiled Blade views,
 * sessions, caches, SQLite DB, and bootstrap manifest caches into RAWPRESS_STORAGE_DIR so zero
 * files inside RAWPRESS_ROOT are ever written or modified.
 */

$expectedSecret = (string) (getenv('RAW_SOCKET_SECRET') ?: ($_SERVER['RAW_SOCKET_SECRET'] ?? ''));
if ($expectedSecret !== '') {
    $gotSecret = (string) ($_SERVER['HTTP_X_RAW_SECRET'] ?? '');
    if ($gotSecret === '' || !hash_equals($expectedSecret, $gotSecret)) {
        http_response_code(401);
        header('Content-Type: application/json; charset=utf-8');
        echo json_encode([
            'ok' => false,
            'framework' => 'RawPress',
            'error' => 'unauthorized_bridge_secret',
        ], JSON_UNESCAPED_SLASHES);
        exit(0);
    }
}

$rawpressRoot = (string) (getenv('RAWPRESS_ROOT') ?: ($_SERVER['RAWPRESS_ROOT'] ?? ''));
if ($rawpressRoot === '' || !is_file($rawpressRoot . '/bootstrap/app.php')) {
    http_response_code(500);
    header('Content-Type: application/json; charset=utf-8');
    echo json_encode(['ok' => false, 'error' => 'invalid_rawpress_root']);
    exit(0);
}

$storageDir = (string) (getenv('RAWPRESS_STORAGE_DIR') ?: ($_SERVER['RAWPRESS_STORAGE_DIR'] ?? ''));
if ($storageDir === '') {
    $storageDir = sys_get_temp_dir() . '/rawgo-real-rawpress-storage';
}

foreach ([
    $storageDir . '/app/public',
    $storageDir . '/framework/cache/data',
    $storageDir . '/framework/sessions',
    $storageDir . '/framework/testing',
    $storageDir . '/framework/views',
    $storageDir . '/logs',
    $storageDir . '/bootstrap_cache',
] as $dir) {
    if (!is_dir($dir)) {
        @mkdir($dir, 0700, true);
    }
}

$sqliteFile = $storageDir . '/rawpress_ephemeral.sqlite';
if (!is_file($sqliteFile)) {
    @touch($sqliteFile);
}

$envOverrides = [
    'APP_NAME' => 'RawPress',
    'APP_ENV' => 'testing',
    'APP_DEBUG' => 'false',
    'APP_KEY' => 'base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=',
    'APP_URL' => 'http://127.0.0.1',
    'LOG_CHANNEL' => 'stderr',
    'DB_CONNECTION' => 'sqlite',
    'DB_DATABASE' => $sqliteFile,
    'SESSION_DRIVER' => 'array',
    'CACHE_STORE' => 'array',
    'QUEUE_CONNECTION' => 'sync',
    'VIEW_COMPILED_PATH' => $storageDir . '/framework/views',
    'APP_SERVICES_CACHE' => $storageDir . '/bootstrap_cache/services.php',
    'APP_PACKAGES_CACHE' => $storageDir . '/bootstrap_cache/packages.php',
    'APP_CONFIG_CACHE' => $storageDir . '/bootstrap_cache/config.php',
    'APP_ROUTES_CACHE' => $storageDir . '/bootstrap_cache/routes-v7.php',
    'APP_EVENTS_CACHE' => $storageDir . '/bootstrap_cache/events.php',
];
foreach ($envOverrides as $k => $v) {
    putenv("{$k}={$v}");
    $_ENV[$k] = $v;
    $_SERVER[$k] = $v;
}

// Normalize SCRIPT_NAME / PHP_SELF so Laravel routes relative to '/' regardless of FastCGI script path.
$_SERVER['SCRIPT_NAME'] = '/index.php';
$_SERVER['PHP_SELF'] = '/index.php';

define('LARAVEL_START', microtime(true));

require_once $rawpressRoot . '/vendor/autoload.php';

/** @var \Illuminate\Foundation\Application $app */
$app = require $rawpressRoot . '/bootstrap/app.php';
$app->useStoragePath($storageDir);

header('X-RawGo-Framework: RawPress');
header('X-RawGo-PHP-SAPI: ' . PHP_SAPI);

$app->handleRequest(\Illuminate\Http\Request::capture());
