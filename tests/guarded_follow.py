"""Invoke the explicitly selected Asmond development checkout with synthetic-only guards."""
import argparse
from pathlib import Path
import socket
import sys
from unittest import mock

cli = argparse.ArgumentParser()
cli.add_argument("checkout", type=Path)
cli.add_argument("session", type=Path)
cli.add_argument("--record-seconds", type=int)
args = cli.parse_args()
sys.path.insert(0, str(args.checkout.resolve(strict=True)))

attempted_network = False

def deny_network(*_args, **_kwargs):
    global attempted_network
    attempted_network = True
    raise AssertionError("synthetic Asmond integration attempted network access")

try:
    with mock.patch.object(socket, "socket", deny_network):
        # The upstream test module also guards Asmond's initial import.
        import test_asmond

        asmond = test_asmond.asmond
        with test_asmond.guard_test_boundaries():
            path = str(args.session.resolve(strict=True))
            if args.record_seconds is not None:
                raise SystemExit(asmond.main([
                    "record", "--mock", "--output-dir", path, "--groups",
                    "cpu,power,memory,temperatures,battery", "--interval", "1",
                    "--duration", str(args.record_seconds), "--max-size-mib", "1",
                ]))
            raise SystemExit(asmond.main(["follow", path, "--once"]))
finally:
    if attempted_network:
        raise SystemExit("synthetic Asmond integration violated its network guard")
