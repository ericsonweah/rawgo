#!/usr/bin/env python3
"""
rawgo_bridge — Reusable Zero-Dependency Python 3.10+ Guest SDK for rawgo.bridge/v1 ("RBG1" v1.1).

Provides both threaded (`BridgeWorker`) and `asyncio` (`AsyncBridgeWorker`) implementations with:
  - Binary 24-byte "RBG1" framing over Unix domain sockets or TCP streams
  - HELLO / HELLO_ACK capability & size-bound negotiation
  - Multiplexed unary & server-streaming handlers + cooperative wire CANCEL
  - Bidirectional Worker -> Go Host callbacks (`ctx.call_host(...)` / `await ctx.call_host(...)`)
  - W3C Trace Context (`traceparent`) extraction, child span generation, and remote span reporting
"""

from __future__ import annotations

import asyncio
import json
import os
import secrets
import signal
import socket
import struct
import sys
import threading
import time
from typing import Any, Awaitable, Callable

MAGIC = b"RBG1"
CONTRACT = "rawgo.bridge/v1"
VERSION_MAJOR = 1
VERSION_MINOR = 1
HEADER_STRUCT = struct.Struct(">4sBBBBQII")

FRAME_HELLO = 0x01
FRAME_HELLO_ACK = 0x02
FRAME_CALL = 0x03
FRAME_RESPONSE = 0x04
FRAME_STREAM_CHUNK = 0x05
FRAME_STREAM_END = 0x06
FRAME_CANCEL = 0x07
FRAME_PING = 0x08
FRAME_PONG = 0x09
FRAME_ERROR = 0x0A
FRAME_GOAWAY = 0x0B

FLAG_END_STREAM = 0x01
FLAG_IDEMPOTENT = 0x02
FLAG_STREAMING = 0x04


def parse_traceparent(raw: str) -> tuple[str, str, str] | None:
    parts = raw.strip().lower().split("-")
    if len(parts) != 4:
        return None
    _, trace_id, parent_id, flags = parts
    if len(trace_id) != 32 or len(parent_id) != 16:
        return None
    if trace_id == "0" * 32 or parent_id == "0" * 16:
        return None
    return (trace_id, parent_id, flags)


class HostCallError(RuntimeError):
    def __init__(self, code: str, message: str):
        super().__init__(f"{code}: {message}")
        self.code = code


class CallContext:
    def __init__(
        self,
        correlation_id: int,
        operation: str,
        payload: bytes,
        content_type: str,
        headers: dict[str, str],
        wire_trace_id: str,
        cancel_event: threading.Event,
        call_host_fn: Callable[[str, bytes, dict[str, str], int], dict[str, Any]],
        send_chunk_fn: Callable[[int, str, bytes], bool],
    ):
        self.correlation_id = correlation_id
        self.operation = operation
        self.payload = payload
        self.content_type = content_type
        self.headers = headers or {}
        self._cancel_event = cancel_event
        self._call_host_fn = call_host_fn
        self._send_chunk_fn = send_chunk_fn
        self._seq = 0

        tp = self.headers.get("traceparent") or self.headers.get("Traceparent") or ""
        parsed = parse_traceparent(tp) if tp else None
        self.span_id = secrets.token_hex(8)
        if parsed is not None:
            self.trace_id, self.parent_span_id, _ = parsed
        elif len(wire_trace_id) == 32:
            self.trace_id = wire_trace_id.lower()
            self.parent_span_id = ""
        else:
            self.trace_id = secrets.token_hex(16)
            self.parent_span_id = ""
        self.child_traceparent = f"00-{self.trace_id}-{self.span_id}-01"

    def json(self) -> Any:
        if not self.payload:
            return {}
        return json.loads(self.payload.decode("utf-8"))

    def is_cancelled(self) -> bool:
        return self._cancel_event.is_set()

    def send_chunk(self, payload: bytes | str, content_type: str = "application/octet-stream") -> bool:
        if isinstance(payload, str):
            payload = payload.encode("utf-8")
        self._seq += 1
        return self._send_chunk_fn(self._seq, content_type, payload)

    def call_host(
        self,
        operation: str,
        payload: bytes | str = b"",
        headers: dict[str, str] | None = None,
        deadline_ms: int = 5000,
    ) -> dict[str, Any]:
        if isinstance(payload, str):
            payload = payload.encode("utf-8")
        hdrs = dict(headers or {})
        hdrs["traceparent"] = self.child_traceparent
        return self._call_host_fn(operation, payload, hdrs, deadline_ms)


class _SyncConnSession:
    def __init__(self, sock: socket.socket, worker: "BridgeWorker"):
        self.sock = sock
        self.worker = worker
        self.write_lock = threading.Lock()
        self.state_lock = threading.Lock()
        self.cancels: dict[int, threading.Event] = {}
        self.pending_host: dict[int, tuple[threading.Event, dict[str, Any]]] = {}
        self.next_host_corr = 0
        self.peer_supports_bidi = False
        self.neg_meta = 65536
        self.neg_pay = 16777216
        self.closed = False

    def _recv_exact(self, n: int) -> bytes | None:
        if n <= 0:
            return b""
        buf = bytearray()
        while len(buf) < n:
            try:
                chunk = self.sock.recv(n - len(buf))
            except OSError:
                return None
            if not chunk:
                return None
            buf.extend(chunk)
        return bytes(buf)

    def send_frame(self, ftype: int, flags: int, corr_id: int, meta: dict | None, payload: bytes = b"") -> bool:
        meta_bytes = json.dumps(meta, separators=(",", ":")).encode("utf-8") if meta is not None else b""
        hdr = HEADER_STRUCT.pack(
            MAGIC, VERSION_MAJOR, VERSION_MINOR, ftype, flags, corr_id, len(meta_bytes), len(payload)
        )
        pkt = hdr + meta_bytes + payload
        with self.write_lock:
            try:
                self.sock.sendall(pkt)
                return True
            except OSError:
                return False

    def read_frame(self):
        raw_hdr = self._recv_exact(HEADER_STRUCT.size)
        if raw_hdr is None:
            return None
        magic, major, _minor, ftype, flags, corr_id, meta_len, pay_len = HEADER_STRUCT.unpack(raw_hdr)
        if magic != MAGIC or major != VERSION_MAJOR or meta_len > self.neg_meta or pay_len > self.neg_pay:
            return ("INVALID", 0, 0, {}, b"")
        meta_raw = self._recv_exact(meta_len)
        if meta_raw is None:
            return None
        payload = self._recv_exact(pay_len)
        if payload is None:
            return None
        meta = json.loads(meta_raw.decode("utf-8")) if meta_raw else {}
        return (ftype, flags, corr_id, meta, payload)

    def call_host(self, operation: str, payload: bytes, headers: dict[str, str], deadline_ms: int) -> dict[str, Any]:
        ev = threading.Event()
        holder: dict[str, Any] = {}
        with self.state_lock:
            if self.closed:
                raise HostCallError("BRIDGE_CLOSED", "connection closed")
            self.next_host_corr += 1
            corr_id = self.next_host_corr
            self.pending_host[corr_id] = (ev, holder)

        ok = self.send_frame(
            FRAME_CALL,
            FLAG_END_STREAM,
            corr_id,
            {
                "operation": operation,
                "deadline_ms": deadline_ms,
                "content_type": headers.get("content-type", "application/json"),
                "headers": headers,
            },
            payload,
        )
        if not ok:
            with self.state_lock:
                self.pending_host.pop(corr_id, None)
            raise HostCallError("WRITE_FAILED", f"failed writing host CALL for {operation}")

        timeout_s = max(0.2, deadline_ms / 1000.0)
        if not ev.wait(timeout=timeout_s):
            self.send_frame(FRAME_CANCEL, 0, corr_id, None, b"")
            with self.state_lock:
                self.pending_host.pop(corr_id, None)
            raise HostCallError("HOST_CALL_TIMEOUT", f"host call {operation} timed out")

        if "error" in holder:
            err = holder["error"]
            raise HostCallError(err.get("code", "HOST_ERROR"), err.get("message", "host error"))
        return holder["response"]

    def serve(self) -> None:
        try:
            first = self.read_frame()
            if first is None or first[0] != FRAME_HELLO:
                return
            _, _, _, hmeta, _ = first
            if hmeta.get("contract") != CONTRACT:
                self.send_frame(
                    FRAME_HELLO_ACK,
                    0,
                    0,
                    {
                        "accepted": False,
                        "contract": CONTRACT,
                        "runtime": f"python-{sys.version_info.major}.{sys.version_info.minor}",
                        "service": self.worker.service_name,
                        "reject_code": "INCOMPATIBLE_CONTRACT",
                        "reject_reason": "Unsupported contract",
                    },
                )
                return

            peer_caps = hmeta.get("capabilities") or []
            self.peer_supports_bidi = "bidirectional" in peer_caps
            if hmeta.get("max_meta_bytes", 0) > 0:
                self.neg_meta = min(self.neg_meta, int(hmeta["max_meta_bytes"]))
            if hmeta.get("max_payload_bytes", 0) > 0:
                self.neg_pay = min(self.neg_pay, int(hmeta["max_payload_bytes"]))

            self.send_frame(
                FRAME_HELLO_ACK,
                0,
                0,
                {
                    "accepted": True,
                    "contract": CONTRACT,
                    "runtime": f"python-{sys.version_info.major}.{sys.version_info.minor}",
                    "service": self.worker.service_name,
                    "capabilities": ["unary", "streaming", "cancel", "goaway", "bidirectional"],
                    "max_meta_bytes": self.neg_meta,
                    "max_payload_bytes": self.neg_pay,
                },
            )

            while True:
                frame = self.read_frame()
                if frame is None or frame[0] == "INVALID":
                    break
                ftype, flags, corr_id, meta, payload = frame
                if ftype == FRAME_PING:
                    self.send_frame(FRAME_PONG, 0, corr_id, None, payload)
                elif ftype == FRAME_GOAWAY:
                    break
                elif ftype == FRAME_CANCEL:
                    with self.state_lock:
                        ev = self.cancels.get(corr_id)
                    if ev is not None:
                        ev.set()
                elif ftype == FRAME_RESPONSE:
                    with self.state_lock:
                        item = self.pending_host.pop(corr_id, None)
                    if item is not None:
                        ev, holder = item
                        holder["response"] = {
                            "status": meta.get("status", 200),
                            "content_type": meta.get("content_type", ""),
                            "headers": meta.get("headers") or {},
                            "payload": payload,
                        }
                        ev.set()
                elif ftype == FRAME_ERROR:
                    with self.state_lock:
                        item = self.pending_host.pop(corr_id, None)
                    if item is not None:
                        ev, holder = item
                        holder["error"] = meta
                        ev.set()
                elif ftype == FRAME_CALL:
                    cancel_ev = threading.Event()
                    with self.state_lock:
                        self.cancels[corr_id] = cancel_ev
                    threading.Thread(
                        target=self._run_inbound_call,
                        args=(flags, corr_id, meta, payload, cancel_ev),
                        daemon=True,
                    ).start()
        finally:
            with self.state_lock:
                self.closed = True
                for _, (ev, holder) in list(self.pending_host.items()):
                    holder["error"] = {"code": "BRIDGE_CLOSED", "message": "connection closed"}
                    ev.set()
                self.pending_host.clear()
            try:
                self.sock.close()
            except OSError:
                pass

    def _run_inbound_call(
        self, flags: int, corr_id: int, meta: dict[str, Any], payload: bytes, cancel_ev: threading.Event
    ) -> None:
        try:
            op = str(meta.get("operation") or "")
            is_stream = bool(flags & FLAG_STREAMING) or (op in self.worker.stream_handlers)
            handler = self.worker.stream_handlers.get(op) if is_stream else self.worker.unary_handlers.get(op)
            if handler is None:
                self.send_frame(
                    FRAME_ERROR,
                    0,
                    corr_id,
                    {"category": "SELECTION_REJECTED", "code": "UNKNOWN_OPERATION", "message": f"unknown op {op}"},
                )
                return

            ctx = CallContext(
                correlation_id=corr_id,
                operation=op,
                payload=payload,
                content_type=str(meta.get("content_type") or ""),
                headers=meta.get("headers") or {},
                wire_trace_id=str(meta.get("trace_id") or ""),
                cancel_event=cancel_ev,
                call_host_fn=self.call_host,
                send_chunk_fn=lambda seq, ct, pay: self.send_frame(
                    FRAME_STREAM_CHUNK, 0, corr_id, {"seq": seq, "content_type": ct}, pay
                ),
            )
            start_ns = time.time_ns()
            result = handler(ctx)
            end_ns = time.time_ns()

            if self.worker.auto_report_spans and self.peer_supports_bidi and ctx.parent_span_id:
                try:
                    span_doc = json.dumps(
                        {
                            "trace_id": ctx.trace_id,
                            "span_id": ctx.span_id,
                            "parent_span_id": ctx.parent_span_id,
                            "name": f"python.{op}",
                            "service": self.worker.service_name,
                            "start_unix_nano": start_ns,
                            "end_unix_nano": max(start_ns + 1000, end_ns),
                            "status": "OK",
                            "attributes": {
                                "runtime": "python",
                                "python.version": f"{sys.version_info.major}.{sys.version_info.minor}",
                                "operation": op,
                            },
                        }
                    ).encode("utf-8")
                    self.call_host("host.telemetry.span", span_doc, {"content-type": "application/json"}, 1500)
                except Exception:
                    pass

            resp_payload = result.get("payload", b"")
            if isinstance(resp_payload, str):
                resp_payload = resp_payload.encode("utf-8")
            resp_headers = dict(result.get("headers") or {})
            resp_headers["x-rawgo-span-id"] = ctx.span_id
            out_type = FRAME_STREAM_END if is_stream else FRAME_RESPONSE
            self.send_frame(
                out_type,
                FLAG_END_STREAM,
                corr_id,
                {
                    "status": int(result.get("status", 200)),
                    "content_type": str(result.get("content_type", "application/json")),
                    "headers": resp_headers,
                },
                resp_payload,
            )
        except Exception as exc:
            self.send_frame(
                FRAME_ERROR,
                0,
                corr_id,
                {"category": "UPSTREAM_PROTOCOL_ERROR", "code": "PYTHON_HANDLER_ERROR", "message": str(exc)},
            )
        finally:
            with self.state_lock:
                self.cancels.pop(corr_id, None)


class BridgeWorker:
    """Threaded zero-dependency Python 3.10+ rawgo.bridge/v1 worker."""

    def __init__(self, service_name: str = "rawpy-sdk-worker", auto_report_spans: bool = True):
        self.service_name = service_name
        self.auto_report_spans = auto_report_spans
        self.unary_handlers: dict[str, Callable[[CallContext], dict[str, Any]]] = {}
        self.stream_handlers: dict[str, Callable[[CallContext], dict[str, Any]]] = {}

    def on(self, operation: str):
        def decorator(fn: Callable[[CallContext], dict[str, Any]]):
            self.unary_handlers[operation] = fn
            return fn

        return decorator

    def on_stream(self, operation: str):
        def decorator(fn: Callable[[CallContext], dict[str, Any]]):
            self.stream_handlers[operation] = fn
            return fn

        return decorator

    def serve_unix(self, unix_path: str) -> None:
        if os.path.exists(unix_path):
            os.unlink(unix_path)
        srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        srv.bind(unix_path)
        os.chmod(unix_path, 0o600)
        srv.listen(64)
        self._serve_accept_loop(srv, unix_path)

    def serve_tcp(self, host: str, port: int) -> None:
        srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        srv.bind((host, port))
        srv.listen(64)
        self._serve_accept_loop(srv, None)

    def _serve_accept_loop(self, srv: socket.socket, cleanup_unix: str | None) -> None:
        stop = False

        def _handle_sig(_signum, _frame):
            nonlocal stop
            stop = True
            try:
                srv.close()
            except OSError:
                pass
            if cleanup_unix and os.path.exists(cleanup_unix):
                try:
                    os.unlink(cleanup_unix)
                except OSError:
                    pass
            os._exit(0)

        signal.signal(signal.SIGTERM, _handle_sig)
        signal.signal(signal.SIGINT, _handle_sig)

        while not stop:
            try:
                conn, _ = srv.accept()
            except OSError:
                break
            sess = _SyncConnSession(conn, self)
            threading.Thread(target=sess.serve, daemon=True).start()


class AsyncBridgeWorker:
    """Asyncio zero-dependency Python 3.10+ rawgo.bridge/v1 worker."""

    def __init__(self, service_name: str = "rawpy-async-worker"):
        self.service_name = service_name
        self.unary_handlers: dict[str, Callable[[dict[str, Any]], Awaitable[dict[str, Any]]]] = {}

    def on(self, operation: str):
        def decorator(fn: Callable[[dict[str, Any]], Awaitable[dict[str, Any]]]):
            self.unary_handlers[operation] = fn
            return fn

        return decorator

    async def handle_client(self, reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
        write_lock = asyncio.Lock()
        pending_host: dict[int, asyncio.Future] = {}
        next_corr = 0

        async def send_frame(ftype: int, flags: int, corr_id: int, meta: dict | None, payload: bytes = b"") -> None:
            meta_bytes = json.dumps(meta, separators=(",", ":")).encode("utf-8") if meta is not None else b""
            hdr = HEADER_STRUCT.pack(
                MAGIC, VERSION_MAJOR, VERSION_MINOR, ftype, flags, corr_id, len(meta_bytes), len(payload)
            )
            async with write_lock:
                writer.write(hdr + meta_bytes + payload)
                await writer.drain()

        async def read_frame():
            raw_hdr = await reader.readexactly(HEADER_STRUCT.size)
            magic, major, _minor, ftype, flags, corr_id, meta_len, pay_len = HEADER_STRUCT.unpack(raw_hdr)
            if magic != MAGIC or major != VERSION_MAJOR:
                raise ValueError("bad magic/version")
            meta_raw = await reader.readexactly(meta_len)
            payload = await reader.readexactly(pay_len)
            meta = json.loads(meta_raw.decode("utf-8")) if meta_raw else {}
            return (ftype, flags, corr_id, meta, payload)

        async def call_host(op: str, payload: bytes = b"", headers: dict[str, str] | None = None) -> dict[str, Any]:
            nonlocal next_corr
            next_corr += 1
            cid = next_corr
            loop = asyncio.get_running_loop()
            fut = loop.create_future()
            pending_host[cid] = fut
            await send_frame(
                FRAME_CALL,
                FLAG_END_STREAM,
                cid,
                {"operation": op, "headers": headers or {}, "content_type": "application/json"},
                payload,
            )
            return await asyncio.wait_for(fut, timeout=5.0)

        try:
            ftype, _, _, hmeta, _ = await read_frame()
            if ftype != FRAME_HELLO or hmeta.get("contract") != CONTRACT:
                return
            await send_frame(
                FRAME_HELLO_ACK,
                0,
                0,
                {
                    "accepted": True,
                    "contract": CONTRACT,
                    "runtime": "python-asyncio",
                    "service": self.service_name,
                    "capabilities": ["unary", "bidirectional", "cancel", "goaway"],
                },
            )
            while True:
                ftype, _flags, corr_id, meta, payload = await read_frame()
                if ftype == FRAME_PING:
                    await send_frame(FRAME_PONG, 0, corr_id, None, payload)
                elif ftype == FRAME_RESPONSE:
                    fut = pending_host.pop(corr_id, None)
                    if fut and not fut.done():
                        fut.set_result({"meta": meta, "payload": payload})
                elif ftype == FRAME_ERROR:
                    fut = pending_host.pop(corr_id, None)
                    if fut and not fut.done():
                        fut.set_exception(HostCallError(meta.get("code", "ERR"), meta.get("message", "")))
                elif ftype == FRAME_CALL:
                    op = meta.get("operation", "")
                    fn = self.unary_handlers.get(op)
                    if fn is None:
                        await send_frame(FRAME_ERROR, 0, corr_id, {"code": "UNKNOWN_OPERATION", "message": op})
                        continue

                    async def _run(cid: int, m: dict, pay: bytes, handler_fn):
                        res = await handler_fn({"meta": m, "payload": pay, "call_host": call_host})
                        out_pay = res.get("payload", b"")
                        if isinstance(out_pay, str):
                            out_pay = out_pay.encode("utf-8")
                        await send_frame(
                            FRAME_RESPONSE,
                            FLAG_END_STREAM,
                            cid,
                            {"status": res.get("status", 200), "content_type": res.get("content_type", "application/json")},
                            out_pay,
                        )

                    asyncio.create_task(_run(corr_id, meta, payload, fn))
        except (asyncio.IncompleteReadError, ConnectionError, OSError):
            pass
        finally:
            writer.close()
