<?php
declare(strict_types=1);

/**
 * RawPHP Cross-Language Bridge Worker (PHP 8.4+ stdlib stream sockets only).
 * Implements the binary 24-byte rawgo.bridge/v1 ("RBG1") wire contract over Unix
 * domain sockets or loopback TCP with zero third-party Composer packages.
 */

const MAGIC = "RBG1";
const CONTRACT = "rawgo.bridge/v1";
const HEADER_SIZE = 24;

const FRAME_HELLO        = 0x01;
const FRAME_HELLO_ACK    = 0x02;
const FRAME_CALL         = 0x03;
const FRAME_RESPONSE     = 0x04;
const FRAME_STREAM_CHUNK = 0x05;
const FRAME_STREAM_END   = 0x06;
const FRAME_CANCEL       = 0x07;
const FRAME_PING         = 0x08;
const FRAME_PONG         = 0x09;
const FRAME_ERROR        = 0x0A;
const FRAME_GOAWAY       = 0x0B;

$unixPath = '';
$tcpAddr = '';
$contractOverride = CONTRACT;

for ($i = 1; $i < $argc; $i++) {
    if ($argv[$i] === '--unix' && isset($argv[$i + 1])) {
        $unixPath = $argv[++$i];
    } elseif ($argv[$i] === '--tcp' && isset($argv[$i + 1])) {
        $tcpAddr = $argv[++$i];
    } elseif ($argv[$i] === '--contract' && isset($argv[$i + 1])) {
        $contractOverride = $argv[++$i];
    }
}

if ($unixPath === '' && $tcpAddr === '') {
    fwrite(STDERR, "usage: php rawphp_bridge_worker.php --unix <path> | --tcp <host:port>\n");
    exit(2);
}

$running = true;
if (function_exists('pcntl_async_signals')) {
    pcntl_async_signals(true);
    pcntl_signal(SIGTERM, static function () use (&$running, $unixPath): void {
        $running = false;
        if ($unixPath !== '' && file_exists($unixPath)) {
            @unlink($unixPath);
        }
        exit(0);
    });
    pcntl_signal(SIGINT, static function () use (&$running, $unixPath): void {
        $running = false;
        if ($unixPath !== '' && file_exists($unixPath)) {
            @unlink($unixPath);
        }
        exit(0);
    });
}

if ($unixPath !== '') {
    if (file_exists($unixPath)) {
        @unlink($unixPath);
    }
    $uri = 'unix://' . $unixPath;
} else {
    $uri = 'tcp://' . $tcpAddr;
}

$errno = 0;
$errstr = '';
$server = @stream_socket_server($uri, $errno, $errstr);
if ($server === false) {
    fwrite(STDERR, "bind failed ({$errno}): {$errstr}\n");
    exit(1);
}
if ($unixPath !== '') {
    @chmod($unixPath, 0600);
}

function read_exact($stream, int $len): ?string {
    if ($len === 0) {
        return '';
    }
    $buf = '';
    while (strlen($buf) < $len) {
        $chunk = fread($stream, $len - strlen($buf));
        if ($chunk === false || $chunk === '') {
            return null;
        }
        $buf .= $chunk;
    }
    return $buf;
}

function write_frame($stream, int $type, int $flags, int $corrId, array|object|null $meta, string $payload = ''): bool {
    $metaBytes = $meta !== null ? json_encode($meta, JSON_UNESCAPED_SLASHES) : '';
    $hdr = pack(
        'a4CCCCJNN',
        MAGIC,
        1,
        0,
        $type,
        $flags,
        $corrId,
        strlen($metaBytes),
        strlen($payload)
    );
    $packet = $hdr . $metaBytes . $payload;
    $total = strlen($packet);
    $written = 0;
    while ($written < $total) {
        $n = @fwrite($stream, substr($packet, $written));
        if ($n === false || $n === 0) {
            return false;
        }
        $written += $n;
    }
    fflush($stream);
    return true;
}

function read_frame($stream): ?array {
    $hdr = read_exact($stream, HEADER_SIZE);
    if ($hdr === null) {
        return null;
    }
    $u = unpack('a4magic/Cmajor/Cminor/Ctype/Cflags/Jcorr/NmetaLen/NpayLen', $hdr);
    if ($u === false || $u['magic'] !== MAGIC || $u['major'] !== 1) {
        return ['invalid_magic_or_version' => true];
    }
    $metaRaw = read_exact($stream, (int)$u['metaLen']);
    if ($metaRaw === null) {
        return null;
    }
    $payload = read_exact($stream, (int)$u['payLen']);
    if ($payload === null) {
        return null;
    }
    $meta = $metaRaw !== '' ? json_decode($metaRaw, true) : [];
    return [
        'type' => (int)$u['type'],
        'flags' => (int)$u['flags'],
        'corr' => (int)$u['corr'],
        'meta' => is_array($meta) ? $meta : [],
        'payload' => $payload,
    ];
}

function process_client_frame($conn, int $id, array &$handshook, string $contractName): bool {
    $f = read_frame($conn);
    if ($f === null || !empty($f['invalid_magic_or_version'])) {
        return false;
    }

    if (empty($handshook[$id])) {
        if ($f['type'] !== FRAME_HELLO) {
            return false;
        }
        $peerContract = (string)($f['meta']['contract'] ?? '');
        if ($peerContract !== $contractName) {
            write_frame($conn, FRAME_HELLO_ACK, 0, 0, [
                'accepted' => false,
                'contract' => $contractName,
                'runtime' => 'php-' . PHP_VERSION,
                'reject_code' => 'INCOMPATIBLE_CONTRACT',
                'reject_reason' => "worker speaks {$contractName}, peer sent {$peerContract}",
            ]);
            return false;
        }

        if (!write_frame($conn, FRAME_HELLO_ACK, 0, 0, [
            'accepted' => true,
            'contract' => $contractName,
            'runtime' => 'php-' . PHP_VERSION,
            'service' => 'rawphp-bridge-worker',
            'capabilities' => ['unary', 'streaming', 'cancel', 'goaway'],
            'max_meta_bytes' => 65536,
            'max_payload_bytes' => 4194304,
        ])) {
            return false;
        }
        $handshook[$id] = true;
        return true;
    }

    $type = $f['type'];
    $corr = $f['corr'];

    if ($type === FRAME_PING) {
        return write_frame($conn, FRAME_PONG, 0, $corr, null, $f['payload']);
    }
    if ($type === FRAME_CANCEL) {
        return true;
    }
    if ($type !== FRAME_CALL) {
        return true;
    }

    $op = (string)($f['meta']['operation'] ?? '');
    $in = $f['payload'] !== '' ? json_decode($f['payload'], true) : [];
    if (!is_array($in)) {
        $in = [];
    }

    if ($op === 'php.render_block') {
        $block = (string)($in['block'] ?? 'hero');
        $title = htmlspecialchars((string)($in['title'] ?? 'RawPHP'), ENT_QUOTES, 'UTF-8');
        $html = "<section data-block=\"{$block}\"><h1>{$title}</h1></section>";
        $out = json_encode([
            'runtime' => 'php-' . PHP_VERSION,
            'pid' => getmypid(),
            'block' => $block,
            'html' => $html,
        ], JSON_UNESCAPED_SLASHES);
        return write_frame($conn, FRAME_RESPONSE, 0x01, $corr, [
            'status' => 200,
            'content_type' => 'application/json',
        ], $out);
    }

    if ($op === 'php.hmac_sign') {
        $key = getenv('RAW_WORKER_HMAC_KEY') ?: 'default-dev-key';
        $msg = (string)($in['message'] ?? '');
        $sig = hash_hmac('sha256', $msg, $key);
        $out = json_encode([
            'runtime' => 'php-' . PHP_VERSION,
            'signature' => $sig,
        ], JSON_UNESCAPED_SLASHES);
        return write_frame($conn, FRAME_RESPONSE, 0x01, $corr, [
            'status' => 200,
            'content_type' => 'application/json',
        ], $out);
    }

    if ($op === 'php.stream_blocks') {
        $items = $in['blocks'] ?? ['header', 'body', 'footer'];
        $seq = 0;
        foreach ($items as $blk) {
            $seq++;
            $chunk = json_encode(['seq' => $seq, 'rendered' => "<div data-part=\"{$blk}\">ok</div>"]);
            if (!write_frame($conn, FRAME_STREAM_CHUNK, 0x04, $corr, ['seq' => $seq, 'content_type' => 'application/json'], $chunk)) {
                return false;
            }
        }
        $summary = json_encode(['completed_chunks' => $seq, 'runtime' => 'php-' . PHP_VERSION]);
        return write_frame($conn, FRAME_STREAM_END, 0x01, $corr, ['status' => 200, 'content_type' => 'application/json'], $summary);
    }

    return write_frame($conn, FRAME_ERROR, 0, $corr, [
        'category' => 'selection_rejected',
        'code' => 'UNKNOWN_PHP_OPERATION',
        'message' => "unsupported PHP operation: {$op}",
        'retryable' => false,
    ]);
}

$clients = [];
$handshook = [];

while ($running) {
    $read = array_merge([$server], array_values($clients));
    $write = null;
    $except = null;
    $ready = @stream_select($read, $write, $except, 1, 0);
    if ($ready === false || $ready === 0) {
        continue;
    }

    foreach ($read as $sock) {
        if ($sock === $server) {
            $conn = @stream_socket_accept($server, 0);
            if ($conn !== false) {
                $id = (int)$conn;
                $clients[$id] = $conn;
                $handshook[$id] = false;
            }
            continue;
        }

        $id = (int)$sock;
        if (!process_client_frame($sock, $id, $handshook, $contractOverride)) {
            @fclose($sock);
            unset($clients[$id], $handshook[$id]);
        }
    }
}

foreach ($clients as $c) {
    @fclose($c);
}
@fclose($server);
