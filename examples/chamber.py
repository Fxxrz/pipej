"""Generate one JSONL chamber observation per second, with no external inputs."""
from datetime import datetime, timezone
import json
import time

try:
    i = 0
    while True:
        frame = {
            "when": datetime.now(timezone.utc).isoformat(),
            "mock": True,
            "air/sensors": [{"temp~c": 23.25, "rh": 48.5, "rh_ok": i % 12 < 8}],
        }
        print(json.dumps(frame), flush=True)
        i += 1
        time.sleep(1)
except (BrokenPipeError, KeyboardInterrupt):
    pass
