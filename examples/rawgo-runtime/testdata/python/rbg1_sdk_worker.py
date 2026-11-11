#!/usr/bin/env python3
"""Python 3.12+ Worker powered by the reusable rawgo_bridge SDK."""

import argparse
import json
import os
import sys

SDK_DIR = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", "..", "sdk", "python"))
if SDK_DIR not in sys.path:
    sys.path.insert(0, SDK_DIR)

from rawgo_bridge import BridgeWorker, CallContext  # noqa: E402


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--unix", required=True)
    ap.add_argument("--version", default=os.environ.get("WORKER_VERSION", "v1"))
    args = ap.parse_args()

    fail_mode = os.environ.get("FAIL_ALL_CALLS") == "1"
    worker = BridgeWorker(service_name=f"rawpy-sdk-{args.version}", auto_report_spans=True)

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

    worker.serve_unix(args.unix)


if __name__ == "__main__":
    main()
