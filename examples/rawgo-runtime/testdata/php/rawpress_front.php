<?php
declare(strict_types=1);

/**
 * RawPress / RawPHP Front-Controller Reference Workload (PHP 8.4+ stdlib only).
 * Exercises WordPress/RawPress lifecycle hooks, constant-time X-Raw-Secret
 * verification, JSON mutations with side-effect counters, and chunked SSE streams
 * while retaining full ownership of PHP's native entry point and semantics.
 */

$GLOBALS['__rawpress_actions'] = [];
$GLOBALS['__rawpress_filters'] = [];

function add_action(string $hook, callable $fn): void {
    $GLOBALS['__rawpress_actions'][$hook][] = $fn;
}

function do_action(string $hook, mixed ...$args): void {
    foreach ($GLOBALS['__rawpress_actions'][$hook] ?? [] as $fn) {
        $fn(...$args);
    }
}

function add_filter(string $hook, callable $fn): void {
    $GLOBALS['__rawpress_filters'][$hook][] = $fn;
}

function apply_filters(string $hook, mixed $value, mixed ...$args): mixed {
    foreach ($GLOBALS['__rawpress_filters'][$hook] ?? [] as $fn) {
        $value = $fn($value, ...$args);
    }
    return $value;
}

add_action('init', static function (): void {
    $GLOBALS['__rawpress_booted'] = true;
});

add_filter('the_title', static function (string $title): string {
    return trim($title) . ' [RawPress]';
});

do_action('init');

$method = $_SERVER['REQUEST_METHOD'] ?? 'GET';
$uri = parse_url($_SERVER['REQUEST_URI'] ?? '/', PHP_URL_PATH) ?: '/';
$expectedSecret = getenv('RAW_SOCKET_SECRET') ?: '';
$stateFile = getenv('RAWPRESS_STATE_FILE') ?: (sys_get_temp_dir() . '/rawpress_state_' . getmypid() . '.json');

function read_state(string $file): array {
    if (!is_file($file)) {
        return ['published_count' => 0, 'items' => []];
    }
    $raw = @file_get_contents($file);
    if ($raw === false || $raw === '') {
        return ['published_count' => 0, 'items' => []];
    }
    $decoded = json_decode($raw, true);
    return is_array($decoded) ? $decoded : ['published_count' => 0, 'items' => []];
}

function write_state(string $file, array $state): void {
    $tmp = $file . '.tmp.' . bin2hex(random_bytes(4));
    file_put_contents($tmp, json_encode($state, JSON_UNESCAPED_SLASHES));
    rename($tmp, $file);
}

if ($uri === '/__rawpress/status') {
    $provided = $_SERVER['HTTP_X_RAW_SECRET'] ?? '';
    if ($expectedSecret !== '' && !hash_equals($expectedSecret, $provided)) {
        http_response_code(401);
        header('Content-Type: application/json');
        echo json_encode([
            'ok' => false,
            'error' => 'UNAUTHORIZED_RAW_SECRET',
        ]);
        exit;
    }
    header('Content-Type: application/json');
    echo json_encode([
        'ok' => true,
        'framework' => 'rawpress-front',
        'php_version' => PHP_VERSION,
        'pid' => getmypid(),
        'booted' => (bool)($GLOBALS['__rawpress_booted'] ?? false),
        'forwarded_proto' => $_SERVER['HTTP_X_FORWARDED_PROTO'] ?? '',
    ]);
    exit;
}

if ($uri === '/posts' && $method === 'GET') {
    $state = read_state($stateFile);
    $posts = [
        [
            'id' => 1,
            'title' => apply_filters('the_title', 'Unified Multiprotocol Architecture'),
        ],
    ];
    foreach ($state['items'] as $idx => $item) {
        $posts[] = [
            'id' => $idx + 2,
            'title' => apply_filters('the_title', (string)($item['title'] ?? 'Untitled')),
        ];
    }
    header('Content-Type: application/json');
    echo json_encode([
        'framework' => 'rawpress-front',
        'php_version' => PHP_VERSION,
        'published_count' => (int)$state['published_count'],
        'posts' => $posts,
    ]);
    exit;
}

if ($uri === '/actions/publish' && $method === 'POST') {
    $rawBody = file_get_contents('php://input') ?: '{}';
    $payload = json_decode($rawBody, true);
    if (!is_array($payload)) {
        $payload = [];
    }
    $state = read_state($stateFile);
    $state['published_count'] = ((int)$state['published_count']) + 1;
    $title = (string)($payload['title'] ?? ('Post #' . $state['published_count']));
    $state['items'][] = ['title' => $title];
    write_state($stateFile, $state);

    // Fault-injection hook: simulate abrupt upstream worker disconnect AFTER side-effect commit
    // so bridge tests prove StageDispatchedUncertain (X-Rawgo-Bridge-Uncertain: true) and ZERO replay!
    if (!empty($payload['abort_after_commit'])) {
        if (function_exists('posix_kill')) {
            posix_kill(getmypid(), 9);
        }
        exit(1);
    }

    http_response_code(201);
    header('Content-Type: application/json');
    echo json_encode([
        'ok' => true,
        'published_count' => $state['published_count'],
        'rendered_title' => apply_filters('the_title', $title),
    ]);
    exit;
}

if ($uri === '/events' && $method === 'GET') {
    $count = isset($_GET['count']) ? max(1, min(10, (int)$_GET['count'])) : 3;
    header('Content-Type: text/event-stream');
    header('Cache-Control: no-cache');
    header('X-Accel-Buffering: no');
    while (ob_get_level() > 0) {
        ob_end_flush();
    }
    for ($i = 1; $i <= $count; $i++) {
        echo "id: {$i}\n";
        echo "event: rawpress.tick\n";
        echo 'data: ' . json_encode(['seq' => $i, 'php' => PHP_VERSION]) . "\n\n";
        flush();
        usleep(15000);
    }
    exit;
}

http_response_code(404);
header('Content-Type: application/json');
echo json_encode(['error' => 'NOT_FOUND', 'path' => $uri]);
