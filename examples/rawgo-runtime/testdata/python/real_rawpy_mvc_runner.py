#!/usr/bin/env python3
"""
Operational Profile Bootstrapper: Real RawPy MVC + HTTP + WebSocket Application

Boots the real checked-out RawPy `examples/inventory_app` application (`RawPyApp` + `rawpy-http`
+ `rawpy-db` SQLite + `rawpy-ws` `/ws/inventory`) with all database and storage files confined to
`RAWPY_TMP_DIR` so zero files inside `RAWPY_ROOT` are ever created or modified.
"""

from __future__ import annotations

import argparse
import asyncio
import glob
import os
import signal
import sys
from pathlib import Path


def _configure_rawpy_paths(rawpy_root: Path) -> None:
    if not rawpy_root.is_dir():
        raise SystemExit(f"RAWPY_ROOT does not exist: {rawpy_root}")
    candidates = [
        str(rawpy_root),
        str(rawpy_root / "examples" / "inventory_app"),
    ]
    for pkg_src in sorted(glob.glob(str(rawpy_root / "packages" / "*" / "src"))):
        candidates.append(pkg_src)
    for entry in reversed(candidates):
        if entry not in sys.path:
            sys.path.insert(0, entry)


async def _run(host: str, port: int, unix_path: str | None, tmp_dir: Path) -> None:
    from app import create_app  # Imported from RAWPY_ROOT/examples/inventory_app/app.py
    from migrations import ProductRepository

    tmp_dir.mkdir(parents=True, exist_ok=True)
    db_path = tmp_dir / "inventory.sqlite3"
    storage_dir = tmp_dir / "storage"
    storage_dir.mkdir(parents=True, exist_ok=True)

    app = create_app(
        database_path=db_path,
        storage_dir=storage_dir,
        secret_key="rawgo-real-rawpy-mvc-secret-key-0123456789abcdef",
        seed_on_startup=True,
    )
    await app.startup()

    repo = app.make(ProductRepository)
    if repo.count_products() == 0:
        repo.create_product(
            sku="RAWGO-EDGE-01",
            name="RawGo Multiprotocol Gateway",
            category="networking",
            quantity=15,
            unit_price_cents=25000,
            description="Seeded in ephemeral test SQLite DB",
        )
        repo.create_product(
            sku="RAWPY-NODE-02",
            name="RawPy Telemetry Worker",
            category="hardware",
            quantity=10,
            unit_price_cents=12000,
            description="Seeded in ephemeral test SQLite DB",
        )

    if unix_path:
        server = app.create_server(unix_path=unix_path)
    else:
        server = app.create_server(host=host, port=port)

    stop_event = asyncio.Event()
    loop = asyncio.get_running_loop()
    for sig in (signal.SIGTERM, signal.SIGINT):
        try:
            loop.add_signal_handler(sig, stop_event.set)
        except NotImplementedError:
            pass

    await server.start()
    try:
        await stop_event.wait()
    finally:
        await server.stop()
        await app.shutdown()


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--addr", default="", help="TCP host:port to bind")
    parser.add_argument("--unix", default="", help="Unix domain socket path to bind")
    args = parser.parse_args()

    rawpy_root = Path(os.environ.get("RAWPY_ROOT", ""))
    _configure_rawpy_paths(rawpy_root)

    tmp_dir = Path(os.environ.get("RAWPY_TMP_DIR", "/tmp/rawgo-real-rawpy-mvc"))
    host, port = "127.0.0.1", 0
    if args.addr:
        h, p = args.addr.rsplit(":", 1)
        host, port = h, int(p)

    asyncio.run(_run(host, port, args.unix or None, tmp_dir))


if __name__ == "__main__":
    main()
