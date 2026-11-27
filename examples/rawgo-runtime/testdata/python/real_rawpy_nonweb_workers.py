#!/usr/bin/env python3
"""
Operational Profile Bootstrapper & Client Verifier: Real RawPy Non-Web TCP (`RPT1`) & UDP (`RPU1`)

Exercises `rawpy-tcp` (`AsyncTCPServer` / `AsyncTCPClient`, `RPT1` binary envelope) and `rawpy-udp`
(`AsyncUDPServer` / `AsyncUDPClient`, `RPU1` binary envelope with `SharedKeyAuthenticator` HMAC-SHA256)
from the real checked-out RawPy repository (`RAWPY_ROOT`) routed concurrently through RawGo's single
shared `rawgo-unified` TCP+UDP IP and numeric port.
"""

from __future__ import annotations

import argparse
import asyncio
import glob
import json
import os
import signal
import sys
from pathlib import Path
from typing import Any, AsyncIterator


SHARED_UDP_KEY_ID = "telemetry-k1"
SHARED_UDP_SECRET = b"rawpy-udp-shared-telemetry-key-32b!!"


def _configure_rawpy_paths(rawpy_root: Path) -> None:
    if not rawpy_root.is_dir():
        raise SystemExit(f"RAWPY_ROOT does not exist: {rawpy_root}")
    for pkg_src in sorted(glob.glob(str(rawpy_root / "packages" / "*" / "src"))):
        if pkg_src not in sys.path:
            sys.path.insert(0, pkg_src)


async def _run_tcp_server(host: str, port: int) -> None:
    from rawpy_tcp import AsyncTCPServer, TCPRequestContext, TCPRouter, TCPServerConfig

    router = TCPRouter()

    @router.route(
        "jobs.execute",
        validator={"job_id": str, "values": list},
    )
    async def execute_job(ctx: TCPRequestContext) -> dict[str, Any]:
        vals = [float(v) for v in ctx.payload["values"]]
        total = sum(vals)
        return {
            "ok": True,
            "protocol": "RPT1",
            "framework": "RawPy-TCP",
            "job_id": ctx.payload["job_id"],
            "count": len(vals),
            "sum": total,
            "mean": (total / len(vals)) if vals else 0.0,
        }

    @router.stream(
        "jobs.stream",
        validator={"job_id": str, "steps": int},
    )
    async def stream_job(ctx: TCPRequestContext) -> AsyncIterator[dict[str, Any]]:
        steps = max(1, min(16, int(ctx.payload["steps"])))
        for idx in range(steps):
            await asyncio.sleep(0.005)
            yield {
                "job_id": ctx.payload["job_id"],
                "step": idx + 1,
                "total_steps": steps,
            }

    srv = AsyncTCPServer(
        config=TCPServerConfig(
            host=host,
            port=port,
            auth_required=False,
        ),
        router=router,
    )

    stop_event = asyncio.Event()
    loop = asyncio.get_running_loop()
    for sig in (signal.SIGTERM, signal.SIGINT):
        try:
            loop.add_signal_handler(sig, stop_event.set)
        except NotImplementedError:
            pass

    await srv.start()
    try:
        await stop_event.wait()
    finally:
        await srv.stop()


async def _run_udp_server(host: str, port: int) -> None:
    from rawpy_udp import (
        AsyncUDPServer,
        SharedKeyAuthenticator,
        UDPRequestContext,
        UDPRouter,
        UDPServerConfig,
    )

    state: dict[str, Any] = {
        "ingested_packets": 0,
        "oneway_packets": 0,
        "metrics_sum": 0.0,
        "series": {},
    }

    auth = SharedKeyAuthenticator({SHARED_UDP_KEY_ID: SHARED_UDP_SECRET})
    router = UDPRouter()

    @router.route("telemetry.ingest", auth_required=True, idempotent=True)
    async def ingest_metric(ctx: UDPRequestContext) -> dict[str, Any]:
        body = ctx.payload if isinstance(ctx.payload, dict) else {}
        metric = str(body.get("metric", "unknown"))
        val = float(body.get("value", 0.0))
        state["ingested_packets"] += 1
        state["metrics_sum"] += val
        state["series"][metric] = state["series"].get(metric, 0.0) + val
        return {
            "ok": True,
            "protocol": "RPU1",
            "framework": "RawPy-UDP",
            "principal": ctx.principal.principal_id if ctx.principal else "",
            "ingested_packets": state["ingested_packets"],
            "metric_total": state["series"][metric],
        }

    @router.route("telemetry.oneway", auth_required=True)
    async def ingest_oneway(ctx: UDPRequestContext) -> None:
        state["oneway_packets"] += 1
        return None

    @router.route("telemetry.snapshot", auth_required=True, idempotent=True)
    async def snapshot_metrics(_ctx: UDPRequestContext) -> dict[str, Any]:
        return {
            "ok": True,
            "protocol": "RPU1",
            "framework": "RawPy-UDP",
            "ingested_packets": state["ingested_packets"],
            "oneway_packets": state["oneway_packets"],
            "metrics_sum": state["metrics_sum"],
            "series": dict(state["series"]),
        }

    srv = AsyncUDPServer(
        UDPServerConfig(
            host=host,
            port=port,
            auth_required=False,
            unverified_peer_policy="strict_budget",
            max_unverified_amplification_factor=2.0,
        ),
        router=router,
        authenticator=auth,
    )

    stop_event = asyncio.Event()
    loop = asyncio.get_running_loop()
    for sig in (signal.SIGTERM, signal.SIGINT):
        try:
            loop.add_signal_handler(sig, stop_event.set)
        except NotImplementedError:
            pass

    await srv.start()
    try:
        await stop_event.wait()
    finally:
        await srv.close()


async def _verify_clients_against_unified_port(host: str, port: int) -> None:
    from rawpy_tcp import AsyncTCPClient, TCPClientConfig
    from rawpy_udp import AsyncUDPClient, SharedKeyAuthenticator, UDPClientConfig

    auth = SharedKeyAuthenticator({SHARED_UDP_KEY_ID: SHARED_UDP_SECRET})

    # 1. Exercise real RawPy AsyncTCPClient (`RPT1`) against the shared rawgo-unified port!
    tcp_cfg = TCPClientConfig(host=host, port=port, connect_timeout=3.0, request_timeout=5.0)
    chunks: list[dict[str, Any]] = []
    async with AsyncTCPClient(tcp_cfg) as tcp_cli:
        ping_res = await tcp_cli.ping({"probe": "rpt1-over-rawgo-unified"})
        unary_res = await tcp_cli.request(
            "jobs.execute",
            {"job_id": "job-rpt1-42", "values": [10, 20, 30, 40]},
            idempotent=True,
        )
        async for chunk in tcp_cli.request_stream(
            "jobs.stream",
            {"job_id": "job-rpt1-stream", "steps": 4},
        ):
            chunks.append(chunk)

    # 2. Exercise real RawPy AsyncUDPClient (`RPU1` + HMAC-SHA256) against the EXACT SAME port!
    udp_cli = AsyncUDPClient(
        UDPClientConfig(
            remote_host=host,
            remote_port=port,
            request_timeout=3.0,
            sender_id="rawpy-cli-verifier",
        ),
        authenticator=auth,
    )
    await udp_cli.start()
    try:
        rtt_ms = await udp_cli.ping()
        r1 = await udp_cli.request(
            "telemetry.ingest",
            {"metric": "cpu.load", "value": 12.5},
            idempotent=True,
        )
        r2 = await udp_cli.request(
            "telemetry.ingest",
            {"metric": "cpu.load", "value": 27.5},
            idempotent=True,
        )
        await udp_cli.send_oneway("telemetry.oneway", {"event": "tick"})
        await asyncio.sleep(0.03)
        snap = await udp_cli.request("telemetry.snapshot", {}, idempotent=True)
    finally:
        await udp_cli.close()

    print(
        json.dumps(
            {
                "ok": True,
                "shared_unified_target": f"{host}:{port}",
                "tcp_rpt1": {
                    "ping": ping_res,
                    "unary": unary_res,
                    "stream_chunks": len(chunks),
                    "last_chunk": chunks[-1] if chunks else None,
                },
                "udp_rpu1": {
                    "ping_rtt_ms": rtt_ms,
                    "first_ingest": r1.payload,
                    "second_ingest": r2.payload,
                    "snapshot": snap.payload,
                },
            }
        ),
        flush=True,
    )


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument(
        "--mode",
        required=True,
        choices=("tcp-server", "udp-server", "verify-clients"),
    )
    parser.add_argument("--addr", required=True, help="host:port")
    args = parser.parse_args()

    rawpy_root = Path(os.environ.get("RAWPY_ROOT", ""))
    _configure_rawpy_paths(rawpy_root)

    host, port_s = args.addr.rsplit(":", 1)
    port = int(port_s)

    if args.mode == "tcp-server":
        asyncio.run(_run_tcp_server(host, port))
    elif args.mode == "udp-server":
        asyncio.run(_run_udp_server(host, port))
    else:
        asyncio.run(_verify_clients_against_unified_port(host, port))


if __name__ == "__main__":
    main()
