#!/usr/bin/env python3
"""
Python 3.12+ Non-Web UDP Datagram Telemetry Collector (stdlib only).
Preserves exact 1-to-1 datagram boundaries behind rawgo-unified + rawgo-bridge UDPRelay.
"""

import argparse
import os
import signal
import socket
import sys


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--addr", required=True, help="127.0.0.1:<port>")
    args = parser.parse_args()

    host, port_s = args.addr.rsplit(":", 1)
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock.bind((host, int(port_s)))

    def handle_sig(_signum, _frame):
        try:
            sock.close()
        except OSError:
            pass
        sys.exit(0)

    signal.signal(signal.SIGTERM, handle_sig)
    signal.signal(signal.SIGINT, handle_sig)

    seq = 0
    while True:
        try:
            data, peer = sock.recvfrom(65535)
        except OSError:
            break
        seq += 1
        text = data.decode("utf-8", errors="replace")
        # Preserve exact per-datagram boundary and echo deterministic telemetry receipt.
        body = text[5:] if text.startswith("UTEL:") else text
        reply = f"UTEL_ACK:{seq}:{len(data)}:{os.getpid()}:{body}".encode("utf-8")
        try:
            sock.sendto(reply, peer)
        except OSError:
            pass


if __name__ == "__main__":
    main()
