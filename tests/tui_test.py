"""Exercise the actual terminal UI with a generated source and a private MQTT broker."""

import argparse
from contextlib import contextmanager, nullcontext
import fcntl
import json
import os
from pathlib import Path
import pty
import re
import select
import signal
import socket
import struct
import subprocess
import sys
import tempfile
import termios
import time


class Terminal:
    def __init__(self, process, master, slave, original):
        self.process, self.master, self.slave = process, master, slave
        self.original = original
        self.output = b""

    def send(self, keys):
        os.write(self.master, keys.encode())

    def expect(self, text, timeout=8):
        self.expect_pattern(re.escape(text.encode()), timeout)

    def expect_pattern(self, pattern, timeout=8):
        deadline = time.monotonic() + timeout
        match = re.search(pattern, self.output)
        while match is None:
            remaining = max(0, deadline - time.monotonic())
            ready, _, _ = select.select([self.master], [], [], remaining)
            if not ready:
                raise AssertionError(f"Missing {pattern!r} in terminal output: {self.output[-4096:]!r}")
            self.output += os.read(self.master, 4096)
            match = re.search(pattern, self.output)
        self.output = self.output[match.end():]

    def assert_restored(self):
        restored = termios.tcgetattr(self.slave)
        # Darwin may set PENDIN while switching back to canonical mode. The
        # line discipline clears that bookkeeping bit on the next input.
        pending = getattr(termios, "PENDIN", 0)
        restored[3] &= ~pending
        self.original[3] &= ~pending
        assert restored == self.original, "terminal attributes changed"

    def fill_output_queue(self):
        flags = os.O_WRONLY | os.O_NONBLOCK | os.O_NOCTTY
        output = os.open(os.ttyname(self.slave), flags)
        try:
            remaining = 1024 * 1024
            while remaining > 0:
                remaining -= os.write(output, b" " * min(remaining, 4096))
        except BlockingIOError:
            return
        finally:
            os.close(output)
        raise AssertionError("PTY output queue did not become full")

    def closed(self):
        assert self.process.wait(timeout=8) == 0
        self.assert_restored()
        self.expect("\x1b[?25h\x1b[?1049l")


@contextmanager
def terminal(binary, env, *args):
    master, slave = pty.openpty()
    try:
        fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 16, 50, 0, 0))
        original = termios.tcgetattr(slave)
        with subprocess.Popen([binary, *args], stdin=slave, stdout=slave, stderr=slave, env=env) as process:
            try:
                yield Terminal(process, master, slave, original)
            finally:
                if process.poll() is None:
                    process.terminate()
                    try:
                        process.wait(timeout=4)
                    except subprocess.TimeoutExpired:
                        process.kill()
                        process.wait(timeout=4)
    finally:
        os.close(master)
        os.close(slave)


@contextmanager
def broker(mosquitto, root):
    with socket.socket() as reserve:
        reserve.bind(("127.0.0.1", 0))
        port = reserve.getsockname()[1]
    config = root / "mosquitto.conf"
    config.write_text(f"listener {port} 127.0.0.1\nallow_anonymous true\npersistence false\n")
    with subprocess.Popen([mosquitto, "-c", config], stdout=subprocess.DEVNULL,
                          stderr=subprocess.DEVNULL) as process:
        try:
            for _ in range(100):
                if process.poll() is not None:
                    raise RuntimeError("The private loopback broker exited")
                try:
                    with socket.create_connection(("127.0.0.1", port), timeout=0.1):
                        break
                except OSError:
                    time.sleep(0.05)
            else:
                raise RuntimeError("The private loopback broker did not start")
            yield port
        finally:
            process.terminate()
            process.wait(timeout=8)


def import_test_profiles(binary, env, root, mqtt):
    fixture = root / "fixture.json"
    script = root / "source.py"
    script.write_text(
        "import os, sys, time\n"
        "with open(sys.argv[1], 'w') as state:\n"
        "    state.write(str(os.getpid()))\n"
        "while True:\n"
        "    print('{\"mock\":true,\"value\":1}')\n"
        "    if sys.argv[2] == 'once':\n"
        "        time.sleep(120)\n"
        "    time.sleep(.2)\n"
    )
    document = {
        "schema": 1, "profile": "generic", "mock": True, "metric_allowlist": ["value"],
        "mqtt": mqtt,
        "generic": {
            "time_basis": "receive_time", "stale_after_ms": 1600, "mock_path": "/mock",
            "metrics": [{"id": "value", "name": "Fixture", "path": "/value", "type": "number"}],
        },
        "launch": {
            "kind": "command", "executable": str(Path(sys.executable).resolve()),
            "args": [],
        },
    }
    for i, name in enumerate(("fixture-a", "fixture-b"), start=1):
        document["device_id"] = f"{i:024d}"
        style = "once" if name == "fixture-b" else "continuous"
        document["launch"]["args"] = ["-u", str(script), str(root / f"{name}.pid"), style]
        fixture.write_text(json.dumps(document))
        subprocess.run([binary, "import", fixture, name], env=env, check=True, timeout=5)


def headless_stderr_shutdown(binary, env, root):
    document = json.loads((root / "fixture.json").read_text())
    with socket.socket() as endpoint:
        endpoint.bind(("127.0.0.1", 0))
        endpoint.listen()
        endpoint.settimeout(4)
        document["mqtt"]["address"] = f"127.0.0.1:{endpoint.getsockname()[1]}"
        config = root / "blocked-stderr.json"
        config.write_text(json.dumps(document))
        read_fd, write_fd = os.pipe()
        try:
            os.set_blocking(write_fd, False)
            for size in (4096, 1):
                try:
                    while True:
                        os.write(write_fd, b"x" * size)
                except BlockingIOError:
                    pass
            os.set_blocking(write_fd, True)
            with subprocess.Popen([binary, "-config", config], env=env,
                                  stdin=subprocess.PIPE, stdout=subprocess.DEVNULL,
                                  stderr=write_fd) as process:
                try:
                    # Reject the connection to trigger the MQTT retry diagnostic.
                    connection, _ = endpoint.accept()
                    connection.close()
                    time.sleep(0.35)
                    process.terminate()
                    assert process.wait(timeout=4) == 0
                    assert os.get_blocking(write_fd)
                finally:
                    if process.poll() is None:
                        process.kill()
                        process.wait(timeout=4)
        finally:
            os.close(write_fd)
            os.close(read_fd)


def verify(binary, mosquitto=None, mqtt=None):
    with tempfile.TemporaryDirectory(prefix="pipej-tui-") as directory:
        root = Path(directory).resolve()
        env = {**os.environ, "HOME": str(root), "XDG_CONFIG_HOME": str(root / "config"),
               "TERM": "xterm-256color", "NO_COLOR": "1"}
        env.pop("XDG_RUNTIME_DIR", None)
        with terminal(binary, env) as tty:
            tty.expect("Kein gültiges Profil. Mit Enter einrichten.")
            tty.send("\r")
            tty.expect("Profilname")
            tty.send("temporary\n")
            tty.expect("1/3 Quelle und Metriken")
            tty.send(":cancel\n")
            tty.expect("Einrichtung abgebrochen.")
            tty.send("q")
            tty.closed()
        with terminal(binary, env, "setup", "temporary") as tty:
            tty.expect("Telemetry profile")
            tty.fill_output_queue()
            termios.tcflow(tty.slave, termios.TCOOFF)
            try:
                tty.send("asmond\n")
                time.sleep(0.25)
                tty.process.terminate()
                assert tty.process.wait(timeout=4) == 0
                tty.assert_restored()
            finally:
                termios.tcflow(tty.slave, termios.TCOON)
        with (broker(mosquitto, root) if mqtt is None else nullcontext()) as port:
            if mqtt is None:
                mqtt = {"address": f"127.0.0.1:{port}", "local_plaintext": True}
            import_test_profiles(binary, env, root, mqtt)
            headless_stderr_shutdown(binary, env, root)
            with terminal(binary, env) as tty:
                tty.expect("Aktiver Lauf: –")
                tty.send("\x1b[B?")
                tty.expect("Hilfe · Profil einrichten")
                tty.send("\x1b")
                tty.expect("> 2 Profil einrichten")
                tty.send("\x1b[200~4q\x1b[201~\x1b[B")
                tty.expect("Aktiver Lauf: –")
                tty.send("4")
                tty.expect("MQTT: verbunden")
                tty.expect_pattern(rb"Letzter PUBACK: \d\d:\d\d:\d\d")
                tty.send("1")
                tty.expect("> fixture-a")
                tty.send("\x1b[B\r")
                tty.expect("Ausgewählt: fixture-b")
                tty.expect("Aktiver Lauf: fixture-a")
                tty.send("7")
                tty.expect_pattern(rb"Snapshots best\xc3\xa4tigt: [1-9]")
                tty.expect("Letzter PUBACK:")
                tty.send("\x1b")
                tty.expect("Aktiver Lauf: fixture-a")
                tty.send("6")
                tty.expect("fixture-a wird gestoppt")
                tty.expect("fixture-a startet.")
                tty.send("3")
                tty.expect("MQTT-Anmeldung testen")
                tty.send("y\n")
                tty.expect("MQTT-Anmeldung bestätigt.")
                tty.send("5")
                tty.expect("fixture-a beendet.")
                tty.send("4")
                tty.expect("Aktiver Lauf: fixture-b")
                tty.expect("Daten: 1/1 verfügbar")
                tty.expect("Daten: abgelaufen")
                tty.expect("MQTT: verbunden")
                process_id = int((root / "fixture-b.pid").read_text())
                tty.send("q")
                tty.closed()
                assert_child_stopped(process_id)
            for stop in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP, signal.SIGTSTP):
                with terminal(binary, env) as tty:
                    tty.expect("Aktiver Lauf: –")
                    tty.send("4")
                    tty.expect("Daten: 1/1 verfügbar")
                    process_id = int((root / "fixture-a.pid").read_text())
                    os.kill(tty.process.pid, stop)
                    tty.closed()
                    assert_child_stopped(process_id)
            for stop in (signal.SIGTERM, "q"):
                with terminal(binary, env) as tty:
                    tty.expect("Aktiver Lauf: –")
                    tty.send("4")
                    tty.expect("Daten: 1/1 verfügbar")
                    process_id = int((root / "fixture-a.pid").read_text())
                    flags = fcntl.fcntl(tty.slave, fcntl.F_GETFL)
                    tty.fill_output_queue()
                    if stop == "q":
                        tty.send("q")
                    else:
                        tty.send("?")
                        time.sleep(0.35)
                        tty.process.send_signal(stop)
                    # Wait without draining the queue. Screen restoration is best effort.
                    assert tty.process.wait(timeout=4) == 0
                    tty.assert_restored()
                    assert fcntl.fcntl(tty.slave, fcntl.F_GETFL) == flags
                    assert_child_stopped(process_id)
            for stop in (signal.SIGTERM, signal.SIGHUP):
                with terminal(binary, env, "start", "fixture-a", "--monitor") as tty:
                    tty.expect("MQTT connected")
                    process_id = int((root / "fixture-a.pid").read_text())
                    flags = fcntl.fcntl(tty.slave, fcntl.F_GETFL)
                    termios.tcflow(tty.slave, termios.TCOOFF)
                    try:
                        # Give the monitor time to try another refresh on the stalled PTY.
                        time.sleep(1.2)
                        tty.process.send_signal(stop)
                        assert tty.process.wait(timeout=3) == 0
                        assert fcntl.fcntl(tty.slave, fcntl.F_GETFL) == flags
                    finally:
                        termios.tcflow(tty.slave, termios.TCOON)
                    assert_child_stopped(process_id)
                # Starting the same profile again verifies that its lock was released.
            with terminal(binary, env, "start", "fixture-a", "--monitor") as tty:
                tty.expect("MQTT connected")
                tty.process.send_signal(signal.SIGTERM)
                tty.closed()


def assert_child_stopped(pid):
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return
    raise AssertionError(f"Generated source {pid} survived after closing pipej")



if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=lambda value: Path(value).resolve())
    parser.add_argument("mosquitto", nargs="?", type=lambda value: Path(value).resolve())
    parser.add_argument("--tls-fixture", type=Path)
    options = parser.parse_args()
    if (options.mosquitto is None) == (options.tls_fixture is None):
        parser.error("provide Mosquitto or a generated TLS fixture")
    mqtt = json.loads(options.tls_fixture.read_text()) if options.tls_fixture else None
    verify(options.binary, options.mosquitto, mqtt)
    print("Terminal interaction and cleanup passed.")
