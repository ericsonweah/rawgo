#!/usr/bin/env python3
"""Python 3.12+ Worker powered by the reusable rawgo_bridge SDK (v1.2)."""

import argparse
import json
import os
import sys

SDK_DIR = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", "..", "sdk", "python"))
if SDK_DIR not in sys.path:
    sys.path.insert(0, SDK_DIR)

RAWPY_ROOT = os.environ.get("RAWPY_ROOT", "")
if RAWPY_ROOT and os.path.isdir(RAWPY_ROOT) and RAWPY_ROOT not in sys.path:
    sys.path.insert(0, RAWPY_ROOT)

from rawgo_bridge import BridgeWorker, CallContext, EventContext  # noqa: E402


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--unix", required=True)
    ap.add_argument("--version", default=os.environ.get("WORKER_VERSION", "v1"))
    args = ap.parse_args()

    fail_mode = os.environ.get("FAIL_ALL_CALLS") == "1"
    worker = BridgeWorker(service_name=f"rawpy-sdk-{args.version}", auto_report_spans=True)

    def _record_mesh_event(ev: EventContext) -> None:
        doc = {
            "event_id": ev.event_id,
            "topic": ev.topic,
            "source": ev.source,
            "trace_id": ev.trace_id,
            "span_id": ev.span_id,
            "worker_pid": os.getpid(),
            "version": args.version,
            "payload": ev.json(),
        }
        encoded = json.dumps(doc, separators=(",", ":"))
        ev.call_host(
            "host.kv.put",
            json.dumps({"key": f"event:py:{ev.event_id}", "value": encoded}),
            {"content-type": "application/json"},
        )
        ev.call_host(
            "host.kv.put",
            json.dumps({"key": "event:py:latest", "value": encoded}),
            {"content-type": "application/json"},
        )

    @worker.on_event("orders.*")
    def on_order_event(ev: EventContext) -> None:
        _record_mesh_event(ev)

    @worker.on_event("mesh.**")
    def on_mesh_event(ev: EventContext) -> None:
        _record_mesh_event(ev)

    @worker.on("py.score_order")
    def score_order(ctx: CallContext) -> dict:
        if fail_mode:
            raise RuntimeError(f"simulated canary failure in {args.version}")
        data = ctx.json()
        order_id = str(data.get("order_id", "ord-1"))

        # Bidirectional callback to Go host KV service over the same persistent RBG1 Unix socket!
        kv_resp = ctx.call_host(
            "host.kv.get",
            json.dumps({"key": f"order:{order_id}"}),
            {"content-type": "application/json"},
        )
        kv_doc = json.loads(kv_resp["payload"].decode("utf-8")) if kv_resp.get("payload") else {}

        return {
            "status": 200,
            "content_type": "application/json",
            "payload": json.dumps(
                {
                    "ok": True,
                    "runtime": f"python-{sys.version_info.major}.{sys.version_info.minor}",
                    "version": args.version,
                    "pid": os.getpid(),
                    "order_id": order_id,
                    "php_upstream_state": kv_doc.get("value", ""),
                    "risk_score": 0.04,
                    "trace_id": ctx.trace_id,
                    "span_id": ctx.span_id,
                }
            ),
        }

    @worker.on("py.publish_event")
    def publish_event_op(ctx: CallContext) -> dict:
        data = ctx.json()
        topic = str(data.get("topic", "orders.scored"))
        event_id = str(data.get("event_id", ""))
        payload = data.get("payload", {"from": "rawpy-sdk"})
        headers = data.get("headers") if isinstance(data.get("headers"), dict) else {}
        ok = ctx.publish_event(topic, payload=payload, headers=headers, event_id=event_id)
        return {
            "status": 200 if ok else 502,
            "content_type": "application/json",
            "payload": json.dumps(
                {"ok": ok, "topic": topic, "event_id": event_id, "trace_id": ctx.trace_id}
            ),
        }

    @worker.on("py.job.fulfill")
    def job_fulfill(ctx: CallContext) -> dict:
        env = ctx.json()
        job_id = str(env.get("job_id", "unknown"))
        payload = env.get("payload") if isinstance(env.get("payload"), dict) else {}
        rec = {
            "job_id": job_id,
            "attempt": int(env.get("attempt", 1)),
            "idempotency_key": str(env.get("idempotency_key", "")),
            "order_id": str(payload.get("order_id", "")),
            "runtime": f"python-{sys.version_info.major}.{sys.version_info.minor}",
            "version": args.version,
            "trace_id": ctx.trace_id,
        }
        ctx.call_host(
            "host.kv.put",
            json.dumps({"key": f"job:py:{job_id}", "value": json.dumps(rec, separators=(",", ":"))}),
            {"content-type": "application/json"},
        )
        return {
            "status": 200,
            "content_type": "application/json",
            "payload": json.dumps({"ok": True, "job_id": job_id}),
        }

    @worker.on("py.saga.allocate_stock")
    def saga_allocate_stock(ctx: CallContext) -> dict:
        env = ctx.json()
        inp = env.get("input") if isinstance(env.get("input"), dict) else {}
        state = env.get("state") if isinstance(env.get("state"), dict) else {}
        order_id = str(inp.get("order_id", "ord-saga"))
        sku = str(inp.get("sku", "SKU-1"))
        credit_res_id = str(state.get("credit_reservation_id", ""))
        alloc_id = f"stk-{order_id}"

        ctx.call_host(
            "host.kv.put",
            json.dumps(
                {
                    "key": f"saga:stock:{order_id}",
                    "value": f"allocated:{sku}:credit={credit_res_id}",
                }
            ),
            {"content-type": "application/json"},
        )
        return {
            "status": 200,
            "content_type": "application/json",
            "payload": json.dumps(
                {
                    "stock_allocation_id": alloc_id,
                    "stock_status": "allocated",
                    "seen_credit_reservation_id": credit_res_id,
                    "py_trace_id": ctx.trace_id,
                }
            ),
        }

    @worker.on("py.saga.deallocate_stock")
    def saga_deallocate_stock(ctx: CallContext) -> dict:
        env = ctx.json()
        inp = env.get("input") if isinstance(env.get("input"), dict) else {}
        state = env.get("state") if isinstance(env.get("state"), dict) else {}
        order_id = str(inp.get("order_id", "ord-saga"))
        alloc_id = str(state.get("stock_allocation_id", f"stk-{order_id}"))

        ctx.call_host(
            "host.kv.put",
            json.dumps(
                {
                    "key": f"saga:stock:{order_id}",
                    "value": f"compensated_deallocated:{alloc_id}",
                }
            ),
            {"content-type": "application/json"},
        )
        return {
            "status": 200,
            "content_type": "application/json",
            "payload": json.dumps(
                {
                    "stock_status": "deallocated",
                    "deallocated_id": alloc_id,
                }
            ),
        }

    worker.serve_unix(args.unix)


if __name__ == "__main__":
    main()
