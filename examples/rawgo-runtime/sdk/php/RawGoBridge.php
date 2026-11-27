<?php
declare(strict_types=1);

namespace RawGo\Bridge;

/**
 * RawGoBridge — Reusable Zero-Dependency PHP 8.1+ Guest SDK for rawgo.bridge/v1 ("RBG1" v1.2).
 *
 * Capabilities:
 *  - Binary 24-byte "RBG1" framing over Unix domain sockets or TCP streams
 *  - HELLO / HELLO_ACK capability & size-bound negotiation (v1.0, v1.1, and v1.2 compatible)
 *  - Unary handlers, ordered server-streaming ($ctx->sendChunk), cooperative wire CANCEL
 *  - Bidirectional Worker -> Go Host RPC ($ctx->callHost) with deferred frame queueing
 *    so multiplexed inbound calls or events never deadlock a single-threaded PHP worker
 *  - Asynchronous bidirectional pub/sub event push (FRAME_EVENT = 0x0C, "event_push"):
 *    $worker->onEvent($pattern, $fn), $worker->subscribeTopics([...]), $ctx->publishEvent(...)
 *  - Polyglot durable queue & compensating saga helpers: $ctx->enqueueJob(...), $ctx->executeSaga(...)
 *  - W3C Trace Context (traceparent) extraction, child span generation, and remote span reporting
 */
final class Wire
{
    public const MAGIC = 'RBG1';
    public const CONTRACT = 'rawgo.bridge/v1';
    public const VERSION_MAJOR = 1;
    public const VERSION_MINOR = 2;
    public const HEADER_SIZE = 24;

    public const FRAME_HELLO        = 0x01;
    public const FRAME_HELLO_ACK    = 0x02;
    public const FRAME_CALL         = 0x03;
    public const FRAME_RESPONSE     = 0x04;
    public const FRAME_STREAM_CHUNK = 0x05;
    public const FRAME_STREAM_END   = 0x06;
    public const FRAME_CANCEL       = 0x07;
    public const FRAME_PING         = 0x08;
    public const FRAME_PONG         = 0x09;
    public const FRAME_ERROR        = 0x0A;
    public const FRAME_GOAWAY       = 0x0B;
    public const FRAME_EVENT        = 0x0C;

    public const FLAG_END_STREAM = 0x01;
    public const FLAG_IDEMPOTENT = 0x02;
    public const FLAG_STREAMING  = 0x04;

    public static function readExact($stream, int $len): ?string
    {
        if ($len <= 0) {
            return '';
        }
        $buf = '';
        while (strlen($buf) < $len) {
            $chunk = @fread($stream, $len - strlen($buf));
            if ($chunk === false || $chunk === '') {
                return null;
            }
            $buf .= $chunk;
        }
        return $buf;
    }

    public static function readFrame($stream, int $maxMeta = 65536, int $maxPayload = 16777216): ?array
    {
        $hdrRaw = self::readExact($stream, self::HEADER_SIZE);
        if ($hdrRaw === null) {
            return null;
        }
        $hdr = unpack('a4magic/Cmajor/Cminor/Ctype/Cflags/Jcorr/Nmeta/Npayload', $hdrRaw);
        if (!is_array($hdr) || $hdr['magic'] !== self::MAGIC || $hdr['major'] !== self::VERSION_MAJOR) {
            return ['invalid' => true, 'raw' => $hdr];
        }
        $metaLen = (int)$hdr['meta'];
        $payLen = (int)$hdr['payload'];
        if ($metaLen > $maxMeta || $payLen > $maxPayload) {
            return ['invalid' => true, 'oversize' => true];
        }
        $metaRaw = self::readExact($stream, $metaLen);
        if ($metaRaw === null) {
            return null;
        }
        $payload = self::readExact($stream, $payLen);
        if ($payload === null) {
            return null;
        }
        $meta = $metaRaw !== '' ? (json_decode($metaRaw, true) ?? []) : [];
        return [
            'invalid' => false,
            'type'    => (int)$hdr['type'],
            'flags'   => (int)$hdr['flags'],
            'corr'    => (int)$hdr['corr'],
            'meta'    => is_array($meta) ? $meta : [],
            'payload' => $payload,
        ];
    }

    public static function writeFrame($stream, int $type, int $flags, int $corrId, ?array $meta, string $payload = ''): bool
    {
        $metaBytes = $meta !== null ? (string)json_encode($meta, JSON_UNESCAPED_SLASHES) : '';
        $hdr = pack(
            'a4CCCCJNN',
            self::MAGIC,
            self::VERSION_MAJOR,
            self::VERSION_MINOR,
            $type,
            $flags,
            $corrId,
            strlen($metaBytes),
            strlen($payload)
        );
        $pkt = $hdr . $metaBytes . $payload;
        $total = strlen($pkt);
        $written = 0;
        while ($written < $total) {
            $n = @fwrite($stream, substr($pkt, $written));
            if ($n === false || $n === 0) {
                return false;
            }
            $written += $n;
        }
        return true;
    }

    public static function parseTraceparent(string $tp): ?array
    {
        $parts = explode('-', trim(strtolower($tp)));
        if (count($parts) !== 4) {
            return null;
        }
        if (strlen($parts[1]) !== 32 || strlen($parts[2]) !== 16) {
            return null;
        }
        if ($parts[1] === str_repeat('0', 32) || $parts[2] === str_repeat('0', 16)) {
            return null;
        }
        return [
            'version'   => $parts[0],
            'trace_id'  => $parts[1],
            'parent_id' => $parts[2],
            'flags'     => $parts[3],
        ];
    }

    public static function randomHex(int $bytes): string
    {
        return bin2hex(random_bytes($bytes));
    }

    public static function matchesTopic(string $pattern, string $topic): bool
    {
        $pattern = trim($pattern);
        $topic = trim($topic);
        if ($pattern === '' || $topic === '') {
            return false;
        }
        if ($pattern === '**' || $pattern === $topic) {
            return true;
        }
        $pParts = explode('.', $pattern);
        $tParts = explode('.', $topic);
        return self::matchSegments($pParts, 0, $tParts, 0);
    }

    /**
     * @param list<string> $p
     * @param list<string> $t
     */
    private static function matchSegments(array $p, int $pi, array $t, int $ti): bool
    {
        while ($pi < count($p)) {
            $seg = $p[$pi];
            if ($seg === '**') {
                if ($pi === count($p) - 1) {
                    return true;
                }
                for ($k = $ti; $k <= count($t); $k++) {
                    if (self::matchSegments($p, $pi + 1, $t, $k)) {
                        return true;
                    }
                }
                return false;
            }
            if ($ti >= count($t)) {
                return false;
            }
            if ($seg !== '*' && $seg !== $t[$ti]) {
                return false;
            }
            $pi++;
            $ti++;
        }
        return $ti === count($t);
    }
}

final class CallContext
{
    private int $seq = 0;
    public readonly string $spanId;
    public readonly string $traceId;
    public readonly string $parentSpanId;
    public readonly string $childTraceparent;

    /** @param callable(string,string,array<string,string>,int):array $callHostFn */
    /** @param callable(int,string,string):bool $sendChunkFn */
    /** @param callable(int):bool $isCancelledFn */
    /** @param null|callable(string,string,string,array<string,string>,string):bool $publishEventFn */
    public function __construct(
        public readonly int $correlationId,
        public readonly string $operation,
        public readonly string $payload,
        public readonly string $contentType,
        public readonly array $headers,
        string $wireTraceId,
        private $callHostFn,
        private $sendChunkFn,
        private $isCancelledFn,
        private $publishEventFn = null,
    ) {
        $tpHeader = (string)($headers['traceparent'] ?? $headers['Traceparent'] ?? '');
        $parsed = $tpHeader !== '' ? Wire::parseTraceparent($tpHeader) : null;
        $this->spanId = Wire::randomHex(8);
        if ($parsed !== null) {
            $this->traceId = $parsed['trace_id'];
            $this->parentSpanId = $parsed['parent_id'];
        } elseif (strlen($wireTraceId) === 32) {
            $this->traceId = strtolower($wireTraceId);
            $this->parentSpanId = '';
        } else {
            $this->traceId = Wire::randomHex(16);
            $this->parentSpanId = '';
        }
        $this->childTraceparent = sprintf('00-%s-%s-01', $this->traceId, $this->spanId);
    }

    public function json(): array
    {
        if ($this->payload === '') {
            return [];
        }
        $decoded = json_decode($this->payload, true);
        return is_array($decoded) ? $decoded : [];
    }

    public function callHost(string $operation, string $payload = '', array $headers = [], int $deadlineMs = 5000): array
    {
        $headers['traceparent'] = $this->childTraceparent;
        return ($this->callHostFn)($operation, $payload, $headers, $deadlineMs);
    }

    public function publishEvent(
        string $topic,
        string|array $payload = '',
        array $headers = [],
        string $eventId = '',
        string $contentType = 'application/json'
    ): bool {
        $rawPayload = is_array($payload)
            ? (string)json_encode($payload, JSON_UNESCAPED_SLASHES)
            : $payload;
        $headers['traceparent'] = $this->childTraceparent;
        if ($this->publishEventFn !== null) {
            return ($this->publishEventFn)($topic, $rawPayload, $contentType, $headers, $eventId);
        }
        $res = $this->callHost('host.event.publish', (string)json_encode([
            'event_id'     => $eventId,
            'topic'        => $topic,
            'content_type' => $contentType,
            'headers'      => $headers,
            'payload'      => is_array($payload) ? $payload : $rawPayload,
        ], JSON_UNESCAPED_SLASHES), ['content-type' => 'application/json']);
        return ($res['status'] ?? 500) < 400;
    }

    public function enqueueJob(string $jobType, array|string $payload = [], array $options = [], int $deadlineMs = 5000): array
    {
        $req = array_merge($options, [
            'type'    => $jobType,
            'payload' => $payload,
        ]);
        $res = $this->callHost(
            'host.queue.enqueue',
            (string)json_encode($req, JSON_UNESCAPED_SLASHES),
            ['content-type' => 'application/json'],
            $deadlineMs
        );
        $decoded = json_decode((string)($res['payload'] ?? ''), true);
        return is_array($decoded) ? $decoded : ['status' => $res['status'] ?? 200];
    }

    public function executeSaga(string $sagaName, array|string $input = [], array $options = [], int $deadlineMs = 10000): array
    {
        $req = array_merge($options, [
            'saga'  => $sagaName,
            'input' => $input,
        ]);
        $res = $this->callHost(
            'host.saga.execute',
            (string)json_encode($req, JSON_UNESCAPED_SLASHES),
            ['content-type' => 'application/json'],
            $deadlineMs
        );
        $decoded = json_decode((string)($res['payload'] ?? ''), true);
        return is_array($decoded) ? $decoded : ['status' => $res['status'] ?? 200];
    }

    public function sendChunk(string $payload, string $contentType = 'application/octet-stream'): bool
    {
        $this->seq++;
        return ($this->sendChunkFn)($this->seq, $contentType, $payload);
    }

    public function isCancelled(): bool
    {
        return ($this->isCancelledFn)($this->correlationId);
    }
}

final class EventContext
{
    public readonly string $spanId;
    public readonly string $traceId;
    public readonly string $parentSpanId;
    public readonly string $childTraceparent;

    /** @param callable(string,string,array<string,string>,int):array $callHostFn */
    /** @param null|callable(string,string,string,array<string,string>,string):bool $publishEventFn */
    public function __construct(
        public readonly string $eventId,
        public readonly string $topic,
        public readonly string $source,
        public readonly int $timestampMs,
        public readonly string $payload,
        public readonly string $contentType,
        public readonly array $headers,
        string $wireTraceId,
        private $callHostFn,
        private $publishEventFn = null,
    ) {
        $tpHeader = (string)($headers['traceparent'] ?? $headers['Traceparent'] ?? '');
        $parsed = $tpHeader !== '' ? Wire::parseTraceparent($tpHeader) : null;
        $this->spanId = Wire::randomHex(8);
        if ($parsed !== null) {
            $this->traceId = $parsed['trace_id'];
            $this->parentSpanId = $parsed['parent_id'];
        } elseif (strlen($wireTraceId) === 32) {
            $this->traceId = strtolower($wireTraceId);
            $this->parentSpanId = '';
        } else {
            $this->traceId = Wire::randomHex(16);
            $this->parentSpanId = '';
        }
        $this->childTraceparent = sprintf('00-%s-%s-01', $this->traceId, $this->spanId);
    }

    public function json(): array
    {
        if ($this->payload === '') {
            return [];
        }
        $decoded = json_decode($this->payload, true);
        return is_array($decoded) ? $decoded : [];
    }

    public function callHost(string $operation, string $payload = '', array $headers = [], int $deadlineMs = 5000): array
    {
        $headers['traceparent'] = $this->childTraceparent;
        return ($this->callHostFn)($operation, $payload, $headers, $deadlineMs);
    }

    public function publishEvent(
        string $topic,
        string|array $payload = '',
        array $headers = [],
        string $eventId = '',
        string $contentType = 'application/json'
    ): bool {
        $rawPayload = is_array($payload)
            ? (string)json_encode($payload, JSON_UNESCAPED_SLASHES)
            : $payload;
        $headers['traceparent'] = $this->childTraceparent;
        if ($this->publishEventFn !== null) {
            return ($this->publishEventFn)($topic, $rawPayload, $contentType, $headers, $eventId);
        }
        return false;
    }

    public function enqueueJob(string $jobType, array|string $payload = [], array $options = [], int $deadlineMs = 5000): array
    {
        $req = array_merge($options, ['type' => $jobType, 'payload' => $payload]);
        $res = $this->callHost(
            'host.queue.enqueue',
            (string)json_encode($req, JSON_UNESCAPED_SLASHES),
            ['content-type' => 'application/json'],
            $deadlineMs
        );
        $decoded = json_decode((string)($res['payload'] ?? ''), true);
        return is_array($decoded) ? $decoded : ['status' => $res['status'] ?? 200];
    }

    public function executeSaga(string $sagaName, array|string $input = [], array $options = [], int $deadlineMs = 10000): array
    {
        $req = array_merge($options, ['saga' => $sagaName, 'input' => $input]);
        $res = $this->callHost(
            'host.saga.execute',
            (string)json_encode($req, JSON_UNESCAPED_SLASHES),
            ['content-type' => 'application/json'],
            $deadlineMs
        );
        $decoded = json_decode((string)($res['payload'] ?? ''), true);
        return is_array($decoded) ? $decoded : ['status' => $res['status'] ?? 200];
    }
}

final class BridgeWorker
{
    /** @var array<string, callable(CallContext):array> */
    private array $unaryHandlers = [];
    /** @var array<string, callable(CallContext):array> */
    private array $streamHandlers = [];
    /** @var list<array{pattern: string, handler: callable(EventContext):void}> */
    private array $eventHandlers = [];
    /** @var list<string> */
    private array $subscribedTopics = [];

    public function __construct(
        private readonly string $serviceName = 'rawphp-sdk-worker',
        private readonly bool $autoReportSpans = true,
    ) {}

    public function on(string $operation, callable $handler): self
    {
        $this->unaryHandlers[$operation] = $handler;
        return $this;
    }

    public function onStream(string $operation, callable $handler): self
    {
        $this->streamHandlers[$operation] = $handler;
        return $this;
    }

    public function onEvent(string $topicPattern, callable $handler): self
    {
        $this->eventHandlers[] = ['pattern' => $topicPattern, 'handler' => $handler];
        if (!in_array($topicPattern, $this->subscribedTopics, true)) {
            $this->subscribedTopics[] = $topicPattern;
        }
        return $this;
    }

    /**
     * @param list<string> $topics
     */
    public function subscribeTopics(array $topics): self
    {
        foreach ($topics as $t) {
            $trimmed = trim((string)$t);
            if ($trimmed !== '' && !in_array($trimmed, $this->subscribedTopics, true)) {
                $this->subscribedTopics[] = $trimmed;
            }
        }
        return $this;
    }

    public function serveUri(string $listenUri, ?string $unixCleanupPath = null): void
    {
        $running = true;
        if (function_exists('pcntl_async_signals')) {
            pcntl_async_signals(true);
            $sigHandler = static function () use (&$running, $unixCleanupPath): void {
                $running = false;
                if ($unixCleanupPath !== null && $unixCleanupPath !== '' && file_exists($unixCleanupPath)) {
                    @unlink($unixCleanupPath);
                }
                exit(0);
            };
            pcntl_signal(SIGTERM, $sigHandler);
            pcntl_signal(SIGINT, $sigHandler);
        }

        if ($unixCleanupPath !== null && $unixCleanupPath !== '' && file_exists($unixCleanupPath)) {
            @unlink($unixCleanupPath);
        }
        $errno = 0;
        $errstr = '';
        $server = @stream_socket_server($listenUri, $errno, $errstr);
        if ($server === false) {
            fwrite(STDERR, "RawGoBridge bind failed ({$errno}): {$errstr}\n");
            exit(1);
        }
        if ($unixCleanupPath !== null && $unixCleanupPath !== '') {
            @chmod($unixCleanupPath, 0600);
        }

        stream_set_blocking($server, false);
        /** @var array<int, array<string, mixed>> $clients */
        $clients = [];

        while ($running) {
            // Drain any already-deferred frames on active clients before blocking in stream_select.
            foreach ($clients as $cid => &$stCheck) {
                while (!empty($stCheck['deferred'])) {
                    $df = array_shift($stCheck['deferred']);
                    if (!$this->processClientFrame($stCheck, $df)) {
                        @fclose($stCheck['conn']);
                        unset($clients[$cid]);
                        break;
                    }
                }
            }
            unset($stCheck);

            $read = [$server];
            foreach ($clients as $st) {
                $read[] = $st['conn'];
            }
            $write = null;
            $except = null;
            $ready = @stream_select($read, $write, $except, 1, 0);
            if ($ready === false || $ready === 0) {
                continue;
            }

            foreach ($read as $sock) {
                if ($sock === $server) {
                    while (($conn = @stream_socket_accept($server, 0)) !== false) {
                        stream_set_blocking($conn, true);
                        $id = (int)$conn;
                        $clients[$id] = [
                            'conn'                  => $conn,
                            'handshaked'            => false,
                            'peerSupportsBidi'      => false,
                            'peerSupportsEventPush' => false,
                            'negMeta'               => 65536,
                            'negPay'                => 16777216,
                            'deferred'              => [],
                            'cancelled'             => [],
                            'ignoredHostCorrs'      => [],
                            'nextHostCorr'          => 0,
                        ];
                    }
                    continue;
                }

                $id = (int)$sock;
                if (!isset($clients[$id])) {
                    continue;
                }
                $st = &$clients[$id];
                if (!$st['handshaked']) {
                    if (!$this->completeHandshake($st)) {
                        @fclose($sock);
                        unset($clients[$id]);
                    }
                    unset($st);
                    continue;
                }

                $frame = Wire::readFrame($sock, $st['negMeta'], $st['negPay']);
                if ($frame === null || $frame['invalid']) {
                    @fclose($sock);
                    unset($clients[$id]);
                    unset($st);
                    continue;
                }
                if (!$this->processClientFrame($st, $frame)) {
                    @fclose($sock);
                    unset($clients[$id]);
                }
                unset($st);
            }
        }

        foreach ($clients as $st) {
            @fclose($st['conn']);
        }
        @fclose($server);
    }

    /**
     * @param array<string, mixed> $st
     */
    private function completeHandshake(array &$st): bool
    {
        $conn = $st['conn'];
        $first = Wire::readFrame($conn);
        if ($first === null || $first['invalid'] || $first['type'] !== Wire::FRAME_HELLO) {
            Wire::writeFrame($conn, Wire::FRAME_HELLO_ACK, 0, 0, [
                'accepted'      => false,
                'contract'      => Wire::CONTRACT,
                'runtime'       => 'php-' . PHP_VERSION,
                'service'       => $this->serviceName,
                'reject_code'   => 'EXPECTED_HELLO',
                'reject_reason' => 'Expected rawgo.bridge/v1 HELLO frame',
            ]);
            return false;
        }
        $helloMeta = $first['meta'];
        if (($helloMeta['contract'] ?? '') !== Wire::CONTRACT) {
            Wire::writeFrame($conn, Wire::FRAME_HELLO_ACK, 0, 0, [
                'accepted'      => false,
                'contract'      => Wire::CONTRACT,
                'runtime'       => 'php-' . PHP_VERSION,
                'service'       => $this->serviceName,
                'reject_code'   => 'INCOMPATIBLE_CONTRACT',
                'reject_reason' => 'Unsupported contract',
            ]);
            return false;
        }

        $peerCaps = is_array($helloMeta['capabilities'] ?? null) ? $helloMeta['capabilities'] : [];
        $st['peerSupportsBidi'] = in_array('bidirectional', $peerCaps, true);
        $st['peerSupportsEventPush'] = in_array('event_push', $peerCaps, true);
        $st['negMeta'] = min(65536, max(4096, (int)($helloMeta['max_meta_bytes'] ?? 65536)));
        $st['negPay'] = min(16777216, max(4096, (int)($helloMeta['max_payload_bytes'] ?? 16777216)));
        $st['handshaked'] = true;

        $ok = Wire::writeFrame($conn, Wire::FRAME_HELLO_ACK, 0, 0, [
            'accepted'          => true,
            'contract'          => Wire::CONTRACT,
            'runtime'           => 'php-' . PHP_VERSION,
            'service'           => $this->serviceName,
            'capabilities'      => ['unary', 'streaming', 'cancel', 'goaway', 'bidirectional', 'event_push'],
            'max_meta_bytes'    => $st['negMeta'],
            'max_payload_bytes' => $st['negPay'],
        ]);
        if ($ok && $st['peerSupportsBidi'] && !empty($this->subscribedTopics)) {
            $subCorr = ++$st['nextHostCorr'];
            $st['ignoredHostCorrs'][$subCorr] = true;
            Wire::writeFrame($conn, Wire::FRAME_CALL, Wire::FLAG_END_STREAM, $subCorr, [
                'operation'    => 'host.event.subscribe',
                'deadline_ms'  => 3000,
                'content_type' => 'application/json',
            ], (string)json_encode([
                'service' => $this->serviceName,
                'topics'  => $this->subscribedTopics,
            ], JSON_UNESCAPED_SLASHES));
        }
        return $ok;
    }

    /**
     * @param array<string, mixed> $st
     * @param array<string, mixed> $frame
     */
    private function processClientFrame(array &$st, array $frame): bool
    {
        $conn = $st['conn'];
        $negMeta = (int)$st['negMeta'];
        $negPay = (int)$st['negPay'];
        $peerSupportsBidi = (bool)$st['peerSupportsBidi'];
        $peerSupportsEventPush = (bool)$st['peerSupportsEventPush'];

        $type = $frame['type'];
        $corr = $frame['corr'];
        if ($type === Wire::FRAME_PING) {
            Wire::writeFrame($conn, Wire::FRAME_PONG, 0, $corr, null, $frame['payload']);
            return true;
        }
        if ($type === Wire::FRAME_CANCEL) {
            $st['cancelled'][$corr] = true;
            return true;
        }
        if ($type === Wire::FRAME_GOAWAY) {
            return false;
        }
        if ($type === Wire::FRAME_RESPONSE || $type === Wire::FRAME_ERROR) {
            unset($st['ignoredHostCorrs'][$corr]);
            return true;
        }

        $callHost = function (string $op, string $payload, array $headers, int $deadlineMs) use (
            $conn, $negMeta, $negPay, &$st
        ): array {
            $hCorr = ++$st['nextHostCorr'];
            $ok = Wire::writeFrame($conn, Wire::FRAME_CALL, Wire::FLAG_END_STREAM, $hCorr, [
                'operation'    => $op,
                'deadline_ms'  => $deadlineMs,
                'trace_id'     => $headers['x-trace-id'] ?? '',
                'content_type' => $headers['content-type'] ?? 'application/json',
                'headers'      => $headers,
            ], $payload);
            if (!$ok) {
                throw new \RuntimeException("Failed writing reverse CALL frame for {$op}");
            }

            while (true) {
                $f = Wire::readFrame($conn, $negMeta, $negPay);
                if ($f === null || $f['invalid']) {
                    throw new \RuntimeException("Connection closed awaiting host response for {$op}");
                }
                if ($f['type'] === Wire::FRAME_PING) {
                    Wire::writeFrame($conn, Wire::FRAME_PONG, 0, $f['corr'], null, $f['payload']);
                    continue;
                }
                if ($f['type'] === Wire::FRAME_CANCEL) {
                    $st['cancelled'][$f['corr']] = true;
                    continue;
                }
                if (($f['type'] === Wire::FRAME_RESPONSE || $f['type'] === Wire::FRAME_ERROR) && !empty($st['ignoredHostCorrs'][$f['corr']])) {
                    unset($st['ignoredHostCorrs'][$f['corr']]);
                    continue;
                }
                if ($f['type'] === Wire::FRAME_RESPONSE && $f['corr'] === $hCorr) {
                    return [
                        'status'       => (int)($f['meta']['status'] ?? 200),
                        'content_type' => (string)($f['meta']['content_type'] ?? ''),
                        'headers'      => is_array($f['meta']['headers'] ?? null) ? $f['meta']['headers'] : [],
                        'payload'      => $f['payload'],
                    ];
                }
                if ($f['type'] === Wire::FRAME_ERROR && $f['corr'] === $hCorr) {
                    $code = (string)($f['meta']['code'] ?? 'HOST_ERROR');
                    $msg = (string)($f['meta']['message'] ?? 'host callback error');
                    throw new \RuntimeException("{$code}: {$msg}");
                }
                // Queue interleaved inbound CALL or EVENT frames for safe outer-loop execution.
                $st['deferred'][] = $f;
            }
        };

        $publishEvent = function (
            string $topic,
            string $rawPayload,
            string $contentType,
            array $headers,
            string $eventId
        ) use ($conn, $peerSupportsEventPush, $peerSupportsBidi, &$st, $callHost): bool {
            $eid = $eventId !== '' ? $eventId : ('evt-' . Wire::randomHex(8));
            if ($peerSupportsEventPush) {
                $evCorr = ++$st['nextHostCorr'];
                $tp = (string)($headers['traceparent'] ?? '');
                $parsedTp = $tp !== '' ? Wire::parseTraceparent($tp) : null;
                return Wire::writeFrame($conn, Wire::FRAME_EVENT, Wire::FLAG_END_STREAM, $evCorr, [
                    'event_id'     => $eid,
                    'topic'        => $topic,
                    'source'       => $this->serviceName,
                    'trace_id'     => $parsedTp['trace_id'] ?? '',
                    'timestamp_ms' => (int)(microtime(true) * 1000),
                    'content_type' => $contentType,
                    'headers'      => $headers,
                ], $rawPayload);
            }
            if ($peerSupportsBidi) {
                $res = $callHost('host.event.publish', (string)json_encode([
                    'event_id'     => $eid,
                    'topic'        => $topic,
                    'source'       => $this->serviceName,
                    'content_type' => $contentType,
                    'headers'      => $headers,
                    'payload_raw'  => base64_encode($rawPayload),
                ], JSON_UNESCAPED_SLASHES), $headers, 3000);
                return ($res['status'] ?? 500) < 400;
            }
            return false;
        };

        if ($type === Wire::FRAME_EVENT) {
            $meta = $frame['meta'];
            $topic = (string)($meta['topic'] ?? '');
            if ($topic === '') {
                return true;
            }
            $headers = is_array($meta['headers'] ?? null) ? $meta['headers'] : [];
            $evCtx = new EventContext(
                eventId: (string)($meta['event_id'] ?? ''),
                topic: $topic,
                source: (string)($meta['source'] ?? ''),
                timestampMs: (int)($meta['timestamp_ms'] ?? 0),
                payload: $frame['payload'],
                contentType: (string)($meta['content_type'] ?? ''),
                headers: $headers,
                wireTraceId: (string)($meta['trace_id'] ?? ''),
                callHostFn: $callHost,
                publishEventFn: $publishEvent,
            );
            $matched = false;
            $startNs = (int)(microtime(true) * 1_000_000_000);
            foreach ($this->eventHandlers as $entry) {
                if (Wire::matchesTopic($entry['pattern'], $topic)) {
                    $matched = true;
                    try {
                        ($entry['handler'])($evCtx);
                    } catch (\Throwable) {
                        // Event listener exceptions are isolated per subscriber.
                    }
                }
            }
            $endNs = (int)(microtime(true) * 1_000_000_000);
            if ($matched && $this->autoReportSpans && $peerSupportsBidi && $evCtx->parentSpanId !== '') {
                try {
                    $callHost('host.telemetry.span', (string)json_encode([
                        'trace_id'        => $evCtx->traceId,
                        'span_id'         => $evCtx->spanId,
                        'parent_span_id'  => $evCtx->parentSpanId,
                        'name'            => 'php.event.' . $topic,
                        'service'         => $this->serviceName,
                        'start_unix_nano' => $startNs,
                        'end_unix_nano'   => max($startNs + 1000, $endNs),
                        'status'          => 'OK',
                        'attributes'      => [
                            'runtime' => 'php',
                            'topic'   => $topic,
                        ],
                    ], JSON_UNESCAPED_SLASHES), ['content-type' => 'application/json'], 1500);
                } catch (\Throwable) {
                }
            }
            return true;
        }

        if ($type !== Wire::FRAME_CALL) {
            return true;
        }

        $meta = $frame['meta'];
        $op = (string)($meta['operation'] ?? '');
        $isStream = (($frame['flags'] & Wire::FLAG_STREAMING) !== 0) || isset($this->streamHandlers[$op]);
        $headers = is_array($meta['headers'] ?? null) ? $meta['headers'] : [];

        $ctx = new CallContext(
            correlationId: $corr,
            operation: $op,
            payload: $frame['payload'],
            contentType: (string)($meta['content_type'] ?? ''),
            headers: $headers,
            wireTraceId: (string)($meta['trace_id'] ?? ''),
            callHostFn: $callHost,
            sendChunkFn: static fn(int $seq, string $ct, string $pay): bool => Wire::writeFrame(
                $conn,
                Wire::FRAME_STREAM_CHUNK,
                0,
                $corr,
                ['seq' => $seq, 'content_type' => $ct],
                $pay
            ),
            isCancelledFn: static function (int $cid) use (&$st, $conn, $negMeta, $negPay): bool {
                if (!empty($st['cancelled'][$cid])) {
                    return true;
                }
                $r = [$conn];
                $w = null;
                $e = null;
                if (@stream_select($r, $w, $e, 0, 0) > 0) {
                    $peek = Wire::readFrame($conn, $negMeta, $negPay);
                    if ($peek !== null && !$peek['invalid']) {
                        if ($peek['type'] === Wire::FRAME_CANCEL) {
                            $st['cancelled'][$peek['corr']] = true;
                        } else {
                            $st['deferred'][] = $peek;
                        }
                    }
                }
                return !empty($st['cancelled'][$cid]);
            },
            publishEventFn: $publishEvent,
        );

        $startNs = (int)(microtime(true) * 1_000_000_000);
        $handler = $isStream ? ($this->streamHandlers[$op] ?? null) : ($this->unaryHandlers[$op] ?? null);
        if ($handler === null) {
            Wire::writeFrame($conn, Wire::FRAME_ERROR, 0, $corr, [
                'category' => 'SELECTION_REJECTED',
                'code'     => 'UNKNOWN_OPERATION',
                'message'  => "Unknown PHP SDK operation: {$op}",
            ]);
            return true;
        }

        try {
            $res = $handler($ctx);
            $endNs = (int)(microtime(true) * 1_000_000_000);
            if ($this->autoReportSpans && $peerSupportsBidi && $ctx->parentSpanId !== '') {
                try {
                    $callHost('host.telemetry.span', (string)json_encode([
                        'trace_id'        => $ctx->traceId,
                        'span_id'         => $ctx->spanId,
                        'parent_span_id'  => $ctx->parentSpanId,
                        'name'            => 'php.' . $op,
                        'service'         => $this->serviceName,
                        'start_unix_nano' => $startNs,
                        'end_unix_nano'   => max($startNs + 1000, $endNs),
                        'status'          => 'OK',
                        'attributes'      => [
                            'runtime'     => 'php',
                            'php.version' => PHP_VERSION,
                            'operation'   => $op,
                        ],
                    ], JSON_UNESCAPED_SLASHES), ['content-type' => 'application/json'], 1500);
                } catch (\Throwable) {
                    // Telemetry reporting is best-effort and never breaks business responses.
                }
            }

            $status = (int)($res['status'] ?? 200);
            $ctype = (string)($res['content_type'] ?? 'application/json');
            $respHeaders = is_array($res['headers'] ?? null) ? $res['headers'] : [];
            $respHeaders['x-rawgo-span-id'] = $ctx->spanId;
            $respPayload = (string)($res['payload'] ?? '');

            $outFrameType = $isStream ? Wire::FRAME_STREAM_END : Wire::FRAME_RESPONSE;
            Wire::writeFrame($conn, $outFrameType, Wire::FLAG_END_STREAM, $corr, [
                'status'       => $status,
                'content_type' => $ctype,
                'headers'      => $respHeaders,
            ], $respPayload);
        } catch (\Throwable $e) {
            Wire::writeFrame($conn, Wire::FRAME_ERROR, 0, $corr, [
                'category' => 'UPSTREAM_PROTOCOL_ERROR',
                'code'     => 'PHP_HANDLER_EXCEPTION',
                'message'  => $e->getMessage(),
            ]);
        }
        return true;
    }
}
