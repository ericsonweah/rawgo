#!/usr/bin/env python3
"""
Python 3.12+ Non-Web Cross-Language Bridge Worker (stdlib only).
Implements the binary 24-byte rawgo.bridge/v1 ("RBG1") wire contract with:
  - HELLO / HELLO_ACK contract & capability negotiation
  - Multiplexed concurrent CALL frames per socket
  - Cooperative wire FrameCancel (0x07) halting active streaming/compute mid-flight
  - Fault injection (py.stall, py.record_once with abort_after_record) to prove
    timeout isolation and 3-stage StageDispatchedUncertain non-replay.
"""

import argparse
import hashlib
import json
import os
import signal
import socket
import statistics
import struct
import sys
import threading
import time

MAGIC = b"RBG1"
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
FLAG_STREAMING = 0x04

state_lock = threading.Lock()


def update_state_file(path: str, mutate_fn) -> dict:
    if not path:
        data = {"recorded_count": 0, "cancelled_Ids": []}
        mutate_fn(data)
        return data
    with state_lock:
        data = {"recorded_count": 0, "cancelled_ids": []}
        if os.path.exists(path):
            try:
                with open(path, "r", encoding="utf-8") as f:
                    data = json.load(f)
            except Exception:
                pass
        mutate_fn(data)
        tmp = f"{path}.tmp.{os.getpid()}.{threading.get_ident()}"
        with open(tmp, "w", encoding="utf-8") as f:
            json.dump(data, f)
        os.replace(tmp, path)
        return data


def recv_exact(sock: socket.socket, n: int) -> bytes | None:
    if n == 0:
        return b""
    chunks = bytearray()
    while len(chunks) < n:
        chunk = sock.recv(n - len(chunks))
        if not chunk:
            return None
        chunks.extend(chunk)
    return bytes(chunks)


class BridgeConnection:
    def __init__(self, sock: socket.socket, contract: str, capabilities: list[str], state_file: str):
        self.sock = sock
        self.contract = contract
        self.capabilities = capabilities
        self.state_file = state_file
        self.write_lock = threading.Lock()
        self.cancel_lock = threading.Lock()
        self.cancels: dict[int, threading.Event] = {}

    def send_frame(self, ftype: int, flags: int, corr_id: int, meta: dict | None, payload: bytes = b"") -> bool:
        meta_bytes = json.dumps(meta, separators=(",", ":")).encode("utf-8") if meta is not None else b""
        hdr = HEADER_STRUCT.pack(MAGIC, 1, 0, ftype, flags, corr_id, len(meta_bytes), len(payload))
        pkt = hdr + meta_bytes + payload
        with self.write_lock:
            try:
                self.sock.sendall(pkt)
                return True
            except OSError:
                return False

    def read_frame(self):
        raw_hdr = recv_exact(self.sock, HEADER_STRUCT.size)
        if raw_hdr is None:
            return None
        magic, major, minor, ftype, flags, corr_id, meta_len, pay_len = HEADER_STRUCT.unpack(raw_hdr)
        if magic != MAGIC or major != 1:
            return ("INVALID", 0, 0, {}, b"")
        meta_raw = recv_exact(self.sock, meta_len)
        if meta_raw is None:
            return None
        payload = recv_exact(self.sock, pay_len)
        if payload is None:
            return None
        meta = json.loads(meta_raw.decode("utf-8")) if meta_raw else {}
        return (ftype, flags, corr_id, meta, payload)

    def serve(self):
        try:
            first = self.read_frame()
            if first is None or first[0] != FRAME_HELLO:
                return
            _, _, _, hmeta, _ = first
            peer_contract = hmeta.get("contract", "")
            if self.contract != "rawgo.bridge/v1" or peer_contract != self.contract:
                self.send_frame(
                    FRAME_HELLO_ACK,
                    0,
                    0,
                    {
                        "accepted": False,
                        "contract": self.contract,
                        "runtime": f"python-{sys.version.split()[0]}",
                        "reject_code": "INCOMPATIBLE_CONTRACT",
                        "reject_reason": f"worker requires {self.contract}, peer requested {peer_contract}",
                    },
                )
                return

            self.send_frame(
                FRAME_HELLO_ACK,
                0,
                0,
                {
                    "accepted": True,
                    "contract": self.contract,
                    "runtime": f"python-{sys.version.split()[0]}",
                    "service": "python-compute-worker",
                    "capabilities": self.capabilities,
                    "max_meta_bytes": 65536,
                    "max_payload_bytes": 4194304,
                },
            )

            while True:
                frame = self.read_frame()
                if frame is None or frame[0] == "INVALID":
                    break
                ftype, flags, corr_id, meta, payload = frame
                if ftype == FRAME_PING:
                    self.send_frame(FRAME_PONG, 0, corr_id, None, payload)
                elif ftype == FRAME_CANCEL:
                    with self.cancel_lock:
                        ev = self.cancels.get(corr_id)
                    if ev is not None:
                        ev.set()
                    update_state_file(
                        self.state_file,
                        lambda d: d.setdefault("cancelled_ids", []).append(corr_id),
                    )
                elif ftype == FRAME_CALL:
                    cancel_ev = threading.Event()
                    with self.cancel_lock:
                        self.cancels[corr_id] = cancel_ev
                    t = threading.Thread(
                        target=self.handle_call,
                        args=(flags, corr_id, meta, payload, cancel_ev),
                        daemon=True,
                    )
                    t.start()
        finally:
            with self.cancel_lock:
                for ev in self.cancels.values():
                    ev.set()
            try:
                self.sock.close()
            except OSError:
                pass

    def handle_call(self, flags: int, corr_id: int, meta: dict, payload: bytes, cancel_ev: threading.Event):
        try:
            op = meta.get("operation", "")
            req = json.loads(payload.decode("utf-8")) if payload else {}

            if op == "py.compute_stats":
                values = [float(x) for x in req.get("values", [1, 2, 3, 4, 5])]
                values_sorted = sorted(values)
                p95_idx = min(len(values_sorted) - 1, max(0, int(round(0.95 * (len(values_sorted) - 1)))))
                digest = hashlib.sha256(payload).hexdigest()
                body = json.dumps(
                    {
                        "runtime": f"python-{sys.version.split()[0]}",
                        "pid": os.getpid(),
                        "count": len(values),
                        "mean": round(statistics.fmean(values), 4),
                        "median": round(statistics.median(values_sorted), 4),
                        "p95": round(values_sorted[p95_idx], 4),
                        "payload_sha256": digest,
                    }
                ).encode("utf-8")
                self.send_frame(
                    FRAME_RESPONSE,
                    FLAG_END_STREAM,
                    corr_id,
                    {"status": 200, "content_type": "application/json"},
                    body,
                )

            elif op == "py.record_once":
                updated = update_state_file(
                    self.state_file,
                    lambda d: d.__setitem__("recorded_count", int(d.get("recorded_count", 0)) + 1),
                )
                if req.get("abort_after_record"):
                    # Drop the connection after side-effect commit BEFORE sending FrameResponse
                    # so Go caller observes StageDispatchedUncertain and NEVER silently replays!
                    try:
                        self.sock.shutdown(socket.SHUT_RDWR)
                    except OSError:
                        pass
                    self.sock.close()
                    return
                body = json.dumps(
                    {
                        "ok": True,
                        "recorded_count": updated["recorded_count"],
                        "pid": os.getpid(),
                    }
                ).encode("utf-8")
                self.send_frame(
                    FRAME_RESPONSE,
                    FLAG_END_STREAM,
                    corr_id,
                    {"status": 200, "content_type": "application/json"},
                    body,
                )

            elif op == "py.stall":
                dur_sec = float(req.get("duration_ms", 2000)) / 1000.0
                cancelled = cancel_ev.wait(timeout=dur_sec)
                if cancelled:
                    return
                self.send_frame(
                    FRAME_RESPONSE,
                    FLAG_END_STREAM,
                    corr_id,
                    {"status": 200, "content_type": "application/json"},
                    b'{"stalled":true}',
                )

            elif op == "py.stream_stages":
                stages = int(req.get("stages", 5))
                interval_sec = float(req.get("interval_ms", 25)) / 1000.0
                emitted = 0
                for seq in range(1, stages + 1):
                    if cancel_ev.is_set():
                        return
                    emitted = seq
                    chunk = json.dumps(
                        {"seq": seq, "stage": f"step-{seq}", "pid": os.getpid()}
                    ).encode("utf-8")
                    if not self.send_frame(
                        FRAME_STREAM_CHUNK,
                        FLAG_STREAMING,
                        corr_id,
                        {"seq": seq, "content_type": "application/json"},
                        chunk,
                    ):
                        return
                    if seq < stages and cancel_ev.wait(timeout=interval_sec):
                        return

                summary = json.dumps(
                    {"completed": True, "emitted_chunks": emitted, "runtime": f"python-{sys.version.split()[0]}"}
                ).encode("utf-8")
                self.send_frame(
                    FRAME_STREAM_END,
                    FLAG_END_STREAM,
                    corr_id,
                    {"status": 200, "content_type": "application/json"},
                    summary,
                )

            else:
                self.send_frame(
                    FRAME_ERROR,
                    0,
                    corr_id,
                    {
                        "category": "selection_rejected",
                        "code": "UNKNOWN_PY_OPERATION",
                        "message": f"unknown Python operation {op!r}",
                        "retryable": False,
                    },
                )
        finally:
            with self.cancel_lock:
                self.cancels.pop(corr_id, None)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--unix", default="")
    parser.add_argument("--tcp", default="")
    parser.add_argument("--contract", default="rawgo.bridge/v1")
    parser.add_argument("--capabilities", default="unary,streaming,cancel,goaway")
    args = parser.parse_args()

    state_file = os.environ.get("PY_WORKER_STATE_FILE", "")
    caps = [c.strip() for c in args.capabilities.split(",") if c.strip()]

    if args.unix:
        if os.path.exists(args.unix):
            try:
                os.unlink(args.unix)
            except OSError:
                pass
        srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        srv.bind(args.unix)
        os.chmod(args.unix, 0o600)
    elif args.tcp:
        host, port_s = args.tcp.rsplit(":", 1)
        srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        srv.bind((host, int(port_s)))
    else:
        sys.stderr.write("must specify --unix or --tcp\n")
        sys.exit(2)

    srv.listen(64)

    def handle_sig(_signum, _frame):
        try:
            srv.close()
        except OSError:
            pass
        if args.unix and os.path.exists(args.unix):
            try:
                os.unlink(args.unix)
            except OSError:
                pass
        sys.exit(0)

    signal.signal(signal.SIGTERM, handle_sig)
    signal.signal(signal.SIGINT, handle_sig)

    while True:
        try:
            conn, _ = srv.accept()
        except OSError:
            break
        bc = BridgeConnection(conn, args.contract, caps, state_file)
        threading.Thread(target=bc.serve, daemon=True).start()


if __name__ == "__main__":
    main()
